package controller

import (
	"app/entity"
	"app/entity/view"
	"app/esindex"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"micro_service/services"
	"net/http"
	"regexp"
	"time"
	"web-api/common"
	"web-api/dao"

	"github.com/gin-gonic/gin"
	"github.com/olivere/elastic/v7"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/metadata"
)

var errStorageNotConfigured = fmt.Errorf("storage credential not configured")
var settlementHash = regexp.MustCompile("^[a-f0-9]{32}$")
var instanceUUID = regexp.MustCompile("^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-4[0-9a-fA-F]{3}-[89abAB][0-9a-fA-F]{3}-[0-9a-fA-F]{12}$")

type replayRef struct {
	RoomType       int    `json:"roomType"`
	RoomID         int64  `json:"roomId"`
	RoomInstanceID string `json:"roomInstanceId"`
	Inning         int64  `json:"inning"`
	InningID       string `json:"inningId"`
	EndedAt        int64  `json:"endedAt"`
	GameID         string `json:"gameId"`
}
type replayQuery struct {
	replayRef
	UserID   int64  `json:"userId"`
	AgentID  int64  `json:"agentId"`
	Currency string `json:"currency"`
}
type replayRead func(context.Context, replayQuery, int64) (gin.H, error)

func settlementReplay(token string, agentRoute bool) gin.HandlerFunc {
	return func(c *gin.Context) {
		serveReplay(c, dao.Es(), agentRoute, func(ctx context.Context, q replayQuery, played int64) (gin.H, error) {
			if canReadTableSnapshot(c, agentRoute) {
				return readSettlementSnapshot(ctx, dao.RedisIns(), token, q, played, c.Query("hash"))
			}
			return readPlayerReplay(ctx, dao.RedisIns(), token, q, played)
		})
	}
}

// Scope is derived exclusively from the authenticated account and route.
func canReadTableSnapshot(c *gin.Context, agentRoute bool) bool {
	role := common.ACCOUNT_TYPE(c.GetInt("accountType"))
	return !agentRoute && (role == common.M || role == common.A)
}

// Resolve the identity from a server-side settlement. A browser may only
// select a document it can already see, never supply the viewer or room.
func serveReplay(c *gin.Context, es *elastic.Client, agentRoute bool, read replayRead) {
	c.Header("Cache-Control", "no-store")
	reply := func(code int, msg string, data any) {
		c.JSON(http.StatusOK, entity.Response{Code: code, Msg: msg, Data: data})
	}
	hash, agent := c.Query("hash"), c.GetInt64("agentId")
	if !settlementHash.MatchString(hash) {
		reply(400, "无效的注单索引", nil)
		return
	}
	if agentRoute && agent <= 0 {
		reply(403, "无权查看该注单", nil)
		return
	}
	ctx, cancel := context.WithTimeout(c.Request.Context(), 8*time.Second)
	defer cancel()
	if es == nil {
		reply(503, "注单服务暂不可用", nil)
		return
	}
	doc, err := es.Get().Index(esindex.Settlement()).Id(hash).Do(ctx)
	if err != nil && !elastic.IsNotFound(err) {
		reply(503, "读取注单失败", nil)
		return
	}
	var row view.Settlement
	if doc == nil || !doc.Found || doc.Id != hash || json.Unmarshal(doc.Source, &row) != nil || row.Hash != hash || row.UserId <= 0 || row.AgentId <= 0 ||
		(agent > 0 && row.AgentId != agent) || (agentRoute && row.IsTourist > 0) {
		reply(404, "未找到该注单", nil)
		return
	}
	var log struct {
		Center *replayRef             `json:"userCenter"`
		Legacy *struct{ replayQuery } `json:"completedDisplayReport"`
	}
	personal := func(reason string) { reply(200, "成功", gin.H{"scope": "personal", "reason": reason}) }
	if json.Unmarshal([]byte(row.Log), &log) != nil || !row.Complete {
		personal("此注单没有已结算的回顾记录")
		return
	}
	ref := log.Center
	if ref == nil && log.Legacy != nil && log.Legacy.UserID == row.UserId && log.Legacy.AgentID == row.AgentId && log.Legacy.Currency == row.CurrencyType {
		ref = &log.Legacy.replayRef
	}
	if ref == nil || ref.RoomID <= 0 || ref.Inning <= 0 || !instanceUUID.MatchString(ref.RoomInstanceID) ||
		ref.InningID != fmt.Sprintf("%s:%d", ref.RoomInstanceID, ref.Inning) || ref.EndedAt <= 0 || row.BeginTime <= 0 {
		personal("历史注单缺少完整的房间实例信息")
		return
	}
	switch ref.RoomType {
	case 19, 24, 25, 26, 27, 28, 30, 31, 32:
	default:
		personal("该玩法使用注单内的结算记录")
		return
	}
	q := replayQuery{replayRef: *ref, UserID: row.UserId, AgentID: row.AgentId, Currency: row.CurrencyType}
	result, err := read(ctx, q, row.BeginTime)
	if err != nil {
		if err == errStorageNotConfigured {
			personal("管理服务尚未配置 data-center 存储凭证")
		} else {
			personal("桌面快照暂不可用")
		}
		return
	}
	if result == nil {
		personal("未找到这手牌的全桌记录")
		return
	}
	reply(200, "成功", gin.H{"scope": "table", "hash": hash, "detail": result})
}

func readPlayerReplay(ctx context.Context, rd *dao.RedisDao, token string, q replayQuery, played int64) (gin.H, error) {
	return readSettlementSnapshot(ctx, rd, token, q, played, "")
}

func readSettlementSnapshot(ctx context.Context, rd *dao.RedisDao, token string, q replayQuery, played int64, adminHash string) (gin.H, error) {
	if token == "" {
		return nil, errStorageNotConfigured
	}
	if rd == nil || rd.Client == nil {
		return nil, fmt.Errorf("replay service unavailable")
	}
	// Include both timestamps since accounting and room snapshots can straddle a second.
	start, end := min(q.EndedAt, played), max(q.EndedAt, played)
	if end-start > 30*86400000 {
		return nil, fmt.Errorf("invalid settlement window")
	}
	payload, err := json.Marshal(gin.H{"kind": "round", "userId": q.UserID, "agentId": q.AgentID, "currency": q.Currency,
		"roomId": q.RoomID, "roomType": q.RoomType, "roomInstanceId": q.RoomInstanceID, "inning": q.Inning,
		"startTime": start, "endTime": end, "page": 1, "size": 2})
	if err != nil {
		return nil, err
	}
	operation := "userCenter"
	if adminHash != "" {
		operation = "adminSettlementSnapshot"
		payload, err = json.Marshal(gin.H{"hash": adminHash, "agentId": q.AgentID, "userId": q.UserID})
		if err != nil {
			return nil, err
		}
	}
	// Never serve full table cards to the player-scoped route or a reused hash.
	identity, err := json.Marshal(q)
	if err != nil {
		return nil, err
	}
	cacheKey := fmt.Sprintf("admin:replay:v2:%s:%x", operation, sha256.Sum256(append(payload, identity...)))
	if raw, err := rd.Client.Get(ctx, cacheKey).Result(); err == nil {
		var cached gin.H
		if json.Unmarshal([]byte(raw), &cached) == nil && cached != nil {
			return cached, nil
		}
	}
	target, err := discoverServiceAddress(ctx, rd.Client, esindex.ServiceName("datacenter"))
	if err != nil {
		return nil, err
	}
	conn, err := grpc.NewClient("passthrough:///"+target, grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		return nil, err
	}
	defer conn.Close()
	call := metadata.AppendToOutgoingContext(ctx, "x-gogame-storage-token", token)
	resp, err := services.NewGogameStorageServiceClient(conn).Call(call, &services.GogameStorageRequest{Operation: operation, Payload: string(payload)})
	if err != nil {
		return nil, err
	}
	result := replaySnapshot([]byte(resp.Payload), q, adminHash != "")
	if result != nil && result["partial"] != true {
		if data, err := json.Marshal(result); err == nil {
			rd.Client.Set(ctx, cacheKey, data, 180*time.Second)
		}
	}
	return result, nil
}

// Only the internal admin operation can provide all hands.
func replaySnapshot(raw []byte, expected replayQuery, fullTable bool) gin.H {
	var page struct {
		Records []struct {
			replayQuery
			Detail map[string]any `json:"detail"`
			Room   map[string]any `json:"room"`
		} `json:"records"`
	}
	if json.Unmarshal(raw, &page) != nil || len(page.Records) != 1 {
		return nil
	}
	record := page.Records[0]
	if record.replayQuery != expected {
		return nil
	}
	players, _ := record.Detail["firstGameList"].([]any)
	if len(players) == 0 {
		return nil
	}
	visible := make([]gin.H, 0, len(players))
	found := false
	for _, value := range players {
		p, ok := value.(map[string]any)
		if !ok {
			return nil
		}
		own := p["uid"] == float64(expected.UserID)
		found = found || own
		clean := displayFields(p, "uid", "userName", "name", "pos", "posName", "banker", "score", "isWin", "xiaZhuData", "insuranceBet", "insuranceProfit", "insuranceAmount", "totalInsuranceAmount", "winInsuranceScore", "raiseMultiple", "grabBankerPoint", "multipleAnte", "totalWater", "totalFan", "showCards", "commonPoker")
		if fullTable {
			clean["isBot"] = p["isBot"] == true
			clean["folded"] = p["folded"] == true
		}
		if !fullTable && !own && (expected.RoomType == 19 || expected.RoomType == 25) {
			clean["handPais"] = p["showCards"]
			count := 2
			if expected.RoomType == 25 {
				count = 3
			}
			if cards, ok := p["showCards"].([]any); ok && len(cards) == count {
				shown := true
				for _, card := range cards {
					id, ok := card.(float64)
					shown = shown && ok && id >= 0 && id < 52
				}
				if shown {
					clean["cardTypeId"] = p["cardTypeId"]
				}
			}
		} else {
			for k, v := range displayFields(p, "handPais", "handCards", "cardList", "frontCards", "middleCards", "backCards", "handResults", "groupCards", "huCard", "niuJi", "niuType", "cardTypeId") {
				clean[k] = v
			}
		}
		visible = append(visible, clean)
	}
	if !found {
		return nil
	}
	detail := displayFields(record.Detail, "pot", "totalInsurance", "commonCards", "bankerPos", "winUid", "dianPaoUid", "dealerResults")
	detail["firstGameList"] = visible
	if fullTable {
		detail["adminTable"] = true
		detail["partial"] = record.Detail["partial"] == true
	}
	detail["room"] = displayFields(record.Room, "smallBlind", "bigBlind", "ante", "initialBet")
	replay, _ := record.Detail["replay"].(map[string]any)
	// The native blackjack dealer is represented by seat zero in the saved snapshot.
	if expected.RoomType == 31 && detail["dealerResults"] == nil {
		native, _ := record.Detail["nativeHistory"].(map[string]any)
		row, _ := native["row"].(map[string]any)
		seats, _ := row["firstGameList"].([]any)
		for _, seat := range seats {
			p, _ := seat.(map[string]any)
			if p["uid"] == float64(0) && p["banker"] == true {
				detail["dealerResults"] = p["handResults"]
				break
			}
		}
	}
	if replay["pot"] != nil {
		detail["pot"] = replay["pot"]
	}
	return detail
}

func displayFields(src map[string]any, keys ...string) gin.H {
	dst := gin.H{}
	for _, key := range keys {
		if val, ok := src[key]; ok {
			dst[key] = val
		}
	}
	return dst
}

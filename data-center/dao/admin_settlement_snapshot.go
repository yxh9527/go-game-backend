package dao

import (
	"app/entity"
	"app/esindex"
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"strconv"

	"github.com/olivere/elastic/v7"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// AdminSnapshotQuery is accepted only by the internal settlement endpoint.
// Never enable this projection via a player-facing UserCenterQuery flag.
type AdminSnapshotQuery struct {
	Hash    string `json:"hash"`
	AgentID uint32 `json:"agentId"`
	UserID  uint32 `json:"userId"`
}

var snapshotHash = regexp.MustCompile("^[a-f0-9]{32}$")

func (es *ESDao) AdminSettlementSnapshot(ctx context.Context, q AdminSnapshotQuery) (any, error) {
	if !snapshotHash.MatchString(q.Hash) || q.AgentID == 0 || q.UserID == 0 {
		return nil, status.Error(codes.InvalidArgument, "invalid settlement identity")
	}
	doc, err := es.es.Get().Index(esindex.Settlement()).Id(q.Hash).Do(ctx)
	if err != nil {
		return nil, err
	}
	var order entity.CacheRecordsReq
	if doc == nil || !doc.Found || doc.Id != q.Hash || json.Unmarshal(doc.Source, &order) != nil ||
		order.Hash != q.Hash || !order.Complete || order.UserId != q.UserID || order.AgentId != q.AgentID {
		return nil, status.Error(codes.NotFound, "settlement unavailable")
	}
	return es.SettlementSnapshotForOrder(ctx, &order, true)
}

// SettlementSnapshotForOrder uses the caller's existing ES client. The caller
// must first authorize the stored order and select the view from server-side roles.
func (es *ESDao) SettlementSnapshotForOrder(ctx context.Context, order *entity.CacheRecordsReq, fullTable bool) (any, error) {
	if order == nil || !order.Complete || order.UserId == 0 || order.AgentId == 0 || !snapshotHash.MatchString(order.Hash) {
		return nil, status.Error(codes.InvalidArgument, "invalid settlement identity")
	}
	ref, err := settlementHistoryRecord(order)
	if err != nil {
		return nil, err
	}
	if ref == nil || !tableCenterRoom(ref.RoomType) || !roomInstancePattern.MatchString(ref.RoomInstanceID) ||
		ref.InningID != fmt.Sprintf("%s:%d", ref.RoomInstanceID, ref.Inning) {
		return nil, nil
	}
	key := roomHistoryDocumentID(RoomHandHistoryRecord{AgentID: ref.AgentID, InningID: ref.InningID})
	hand, err := es.es.Get().Index(roomHistoryIndex()).Id(key).Do(ctx)
	if err != nil && !elastic.IsNotFound(err) {
		return nil, err
	}
	if hand == nil || !hand.Found {
		if !fullTable {
			return nil, nil
		}
		return es.snapshotFromOrders(ctx, ref, order)
	}
	var room RoomHandHistoryRecord
	if hand.Id != key || json.Unmarshal(hand.Source, &room) != nil ||
		room.AgentID != ref.AgentID || room.Currency != ref.Currency || room.GameID != ref.GameID ||
		room.RoomType != ref.RoomType || room.RoomID != ref.RoomID || room.RoomInstanceID != ref.RoomInstanceID ||
		room.ID != ref.InningID || room.InningID != ref.InningID || room.Inning != ref.Inning || room.EndedAt != ref.EndedAt {
		return nil, status.Error(codes.FailedPrecondition, "settlement hand mismatch")
	}
	if !fullTable {
		players, detail, err := roomHistoryDetailForViewer(room, ref.UserID)
		if err != nil {
			return nil, err
		}
		ref.Players, ref.Detail, ref.Room = players, detail, room.Room
		return map[string]any{"records": []*UserCenterRecord{ref}}, nil
	}
	var seats []map[string]any
	if err := json.Unmarshal(room.Players, &seats); err != nil {
		return nil, err
	}
	detail := room.DetailsByUser[strconv.FormatUint(uint64(ref.UserID), 10)]
	return adminSnapshot(ref, room.Room, detail, seats, false)
}

// Missing shared records can only be supplemented from confirmed orders
// sharing the original financial identity AND the same hand. Bots have no orders.
func (es *ESDao) snapshotFromOrders(ctx context.Context, ref *UserCenterRecord, order *entity.CacheRecordsReq) (any, error) {
	var stored struct {
		FirstGameList []map[string]any `json:"firstGameList"`
	}
	if json.Unmarshal(ref.Detail, &stored) == nil && len(stored.FirstGameList) > 1 {
		return adminSnapshot(ref, ref.Room, ref.Detail, stored.FirstGameList, true)
	}
	financial := order.SettlementRoundKey()
	if financial == "" {
		return nil, nil
	}
	filter := elastic.NewBoolQuery().Filter(
		elastic.NewTermQuery("agentId", order.AgentId), elastic.NewTermQuery("gameId", order.GameId), elastic.NewTermQuery("complete", true),
		elastic.NewBoolQuery().Should(elastic.NewTermQuery("financialRoundID.keyword", financial), elastic.NewTermQuery("financialRoundID", financial),
			elastic.NewTermQuery("roundID.keyword", financial), elastic.NewTermQuery("roundID", financial)).MinimumNumberShouldMatch(1),
	)
	page, err := es.es.Search().Index(esindex.Settlement()).Query(filter).Size(32).Do(ctx)
	if err != nil {
		return nil, err
	}
	if page == nil || page.Hits == nil {
		return nil, nil
	}
	var seats []map[string]any
	seen := map[uint32]bool{}
	for _, hit := range page.Hits.Hits {
		var item entity.CacheRecordsReq
		if json.Unmarshal(hit.Source, &item) != nil || !item.Complete || item.AgentId != ref.AgentID || item.Currency != ref.Currency ||
			item.GameId != order.GameId || item.SettlementRoundKey() != financial || seen[item.UserId] {
			continue
		}
		peer, e := settlementHistoryRecord(&item)
		if e != nil || peer == nil || peer.InningID != ref.InningID || peer.RoomID != ref.RoomID || peer.GameID != ref.GameID ||
			peer.RoomType != ref.RoomType || peer.EndedAt != ref.EndedAt {
			continue
		}
		var detail struct {
			PersonalPlayer map[string]any `json:"personalPlayer"`
		}
		if json.Unmarshal(peer.Detail, &detail) != nil || detail.PersonalPlayer["uid"] != float64(item.UserId) {
			continue
		}
		p := detail.PersonalPlayer
		p["score"], p["xiaZhuData"] = peer.Net, peer.EffectiveBet
		seats = append(seats, p)
		seen[item.UserId] = true
	}
	if len(seats) < 2 {
		return nil, nil
	}
	return adminSnapshot(ref, ref.Room, ref.Detail, seats, true)
}

func snapshotFields(src map[string]any, fields ...string) map[string]any {
	out := map[string]any{}
	for _, key := range fields {
		if v, ok := src[key]; ok {
			out[key] = v
		}
	}
	return out
}

func adminSnapshot(ref *UserCenterRecord, room map[string]any, raw json.RawMessage, seats []map[string]any, partial bool) (any, error) {
	var own map[string]any
	if len(raw) == 0 {
		raw = ref.Detail
	}
	if err := json.Unmarshal(raw, &own); err != nil {
		return nil, err
	}
	// Keep only the final fold status, never the raw action log.
	folded := map[int64]bool{}
	replay, _ := own["replay"].(map[string]any)
	if ref.RoomType == 19 {
		events, _ := replay["roundEvents"].([]any)
		for _, event := range events {
			action, _ := event.(map[string]any)
			if gogameNumber(action["operationType"]) == 6 || gogameNumber(action["operate"]) == 6 {
				folded[gogameNumber(action["uid"])] = true
			}
		}
	}
	players := make([]map[string]any, 0, len(seats))
	found := false
	for _, p := range seats {
		if p["uid"] == float64(ref.UserID) {
			found = true
		}
		// Never return the raw room, wallet balances, action histories or private reports.
		seat := snapshotFields(p, "uid", "userName", "name", "isBot", "pos", "posName", "banker", "score", "isWin", "xiaZhuData",
			"insuranceBet", "insuranceProfit", "insuranceAmount", "totalInsuranceAmount", "winInsuranceScore",
			"handPais", "handCards", "cardList", "showCards", "frontCards", "middleCards", "backCards", "handResults",
			"groupCards", "huCard", "niuJi", "niuType", "cardTypeId", "totalFan", "totalWater", "raiseMultiple", "grabBankerPoint", "multipleAnte")
		if seat["userName"] == nil {
			if info, ok := p["userInfo"].(map[string]any); ok {
				seat["userName"] = info["name"]
			}
		}
		if folded[gogameNumber(p["uid"])] || p["folded"] == true {
			seat["folded"] = true
		}
		players = append(players, seat)
	}
	if !found {
		return nil, status.Error(codes.PermissionDenied, "order owner not seated")
	}
	detail := snapshotFields(own, "commonCards", "pot", "totalInsurance", "bankerPos", "winUid", "dianPaoUid", "dealerResults")
	if replay["pot"] != nil {
		detail["pot"] = replay["pot"]
	}
	detail["firstGameList"] = players
	detail["partial"] = partial
	return map[string]any{
		"records": []any{map[string]any{
			"agentId": ref.AgentID, "userId": ref.UserID, "currency": ref.Currency, "gameId": ref.GameID, "roomType": ref.RoomType,
			"roomId": ref.RoomID, "roomInstanceId": ref.RoomInstanceID, "inning": ref.Inning, "inningId": ref.InningID, "endedAt": ref.EndedAt,
			"detail": detail, "room": snapshotFields(room, "smallBlind", "bigBlind", "initialBet", "ante"),
		}},
	}, nil
}

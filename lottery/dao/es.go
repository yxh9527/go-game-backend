package dao

import (
	"app/config"
	"app/entity"
	"app/esindex"
	"context"
	"crypto/md5"
	"fmt"
	"time"

	"github.com/olivere/elastic/v7"
	"go.uber.org/zap"
)

func InitES(c *config.RunConfig) (*elastic.Client, error) {
	strs := []string{}
	strs = append(strs, c.Elastic.Host...)
	if client, err := elastic.NewClient(elastic.SetURL(strs...), elastic.SetBasicAuth(c.Elastic.UserName, c.Elastic.Password), elastic.SetSniff(false)); err == nil {
		return client, nil
	} else {
		zap.L().Error("创建es客户端失败", zap.Error(err), zap.Any("strs", c.Elastic), zap.Any("strs", strs))
		return nil, err
	}
}

type ESDao struct {
	Client *elastic.Client
}

func NewESDao(client *elastic.Client) *ESDao {
	return &ESDao{Client: client}
}

type PoolRecordLog struct {
	AgentId    uint32  `json:"agentId"`
	Symbol     string  `json:"symbol"`
	AreaId     uint32  `json:"areaId"`
	PoolValue  float64 `json:"poolValue"`
	Normal     float64 `json:"normal"`
	NormalRate float64 `json:"normalRate"`
	Min        float64 `json:"min"`
	MinRate    float64 `json:"minRate"`
	Max        float64 `json:"max"`
	MaxRate    float64 `json:"maxRate"`
	Ctl        float64 `json:"ctl"`
	Revenue    float64 `json:"revenue"`
	CreateTime int64   `json:"createTime"`
}

func (e *ESDao) Add(log *PoolRecordLog) {
	if _, err := e.Client.Index().Index(esindex.PoolRecordLog()).BodyJson(log).Do(context.Background()); err != nil {
		zap.L().Error("数据入库失败", zap.Error(err))
		return
	}
}

// PoolControlDecisionKind 复用 pool_record_log 索引时的文档类型标记。
const PoolControlDecisionKind = "pool_control_decision"

// PoolControlDecisionLog 池控决策审计；写入 esindex.PoolRecordLog()，以 Kind 区分普通水池快照。
type PoolControlDecisionLog struct {
	Kind                 string `json:"kind"`
	DecisionId           string `json:"decisionId"`
	Reason               string `json:"reason"`
	RequestId            string `json:"requestId"`
	RoundId              string `json:"roundId"`
	GameId               uint32 `json:"gameId"`
	Agent                uint32 `json:"agent"`
	Level                uint32 `json:"level"`
	Mode                 string `json:"mode"`
	SelectedCandidateId  string `json:"selectedCandidateId"`
	SelectedNetPayoutCny string `json:"selectedNetPayoutCny"`
	PoolAvailableCny     string `json:"poolAvailableCny"`
	Affordable           bool   `json:"affordable"`
	Shadow               bool   `json:"shadow"` // Legacy audit field; new decisions always use real affordability.
	CandidateCount       int    `json:"candidateCount"`
	Ts                   int64  `json:"ts"`
}

// AddPoolControlDecision 写入决策审计；无 client 或失败只打日志，不重试、不返回错误。
func (e *ESDao) AddPoolControlDecision(log *PoolControlDecisionLog) {
	if e == nil || e.Client == nil || log == nil {
		return
	}
	if log.Kind == "" {
		log.Kind = PoolControlDecisionKind
	}
	if _, err := e.Client.Index().Index(esindex.PoolRecordLog()).BodyJson(log).Do(context.Background()); err != nil {
		zap.L().Error("pool control decision audit ES write failed", zap.Error(err),
			zap.String("decisionId", log.DecisionId),
			zap.String("requestId", log.RequestId),
		)
	}
}

func (esDao *ESDao) BulkRecordsSave(data []*entity.CacheRecordsReq) error {
	if len(data) == 0 {
		return nil
	}
	rows, err := entity.PublicRoundRows(data, func(script string, keys []string) ([]string, error) {
		rds := RedisIns()
		if rds == nil || rds.cli == nil {
			return nil, fmt.Errorf("round counter Redis unavailable")
		}
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		return rds.cli.Eval(ctx, script, keys).StringSlice()
	})
	if err != nil {
		// Never lose a confirmed settlement just because numbering is unavailable.
		zap.L().Error("public round unavailable, retaining original IDs", zap.Error(err))
		rows = data
	}
	bulk := esDao.Client.Bulk().Retrier(elastic.NewStopRetrier())
	for i, req := range rows {
		if req == nil || req.RoundID == "" {
			return fmt.Errorf("record identity missing")
		}
		req.Hash = fmt.Sprintf("%x", md5.Sum([]byte(fmt.Sprintf("%d|%d|%s", req.AgentId, req.UserId, req.SettlementRoundKey()))))
		data[i].Hash = req.Hash
		bulk.Add(elastic.NewBulkIndexRequest().Index(esindex.Settlement()).Id(req.Hash).Doc(req))
	}
	return saveCheckedBulk(bulk, len(data))
}

func (esDao *ESDao) BulkBillsSave(data []*entity.CacheBillsReq) error {
	if len(data) == 0 {
		return nil
	}
	bulk := esDao.Client.Bulk().Retrier(elastic.NewStopRetrier())
	for _, req := range data {
		if req == nil || req.FlowingWaterOn == "" {
			return fmt.Errorf("bill identity missing")
		}
		id := fmt.Sprintf("%x", md5.Sum([]byte(fmt.Sprintf("%d|%d|%s", req.AgentId, req.UserId, req.FlowingWaterOn))))
		bulk.Add(elastic.NewBulkIndexRequest().Index(esindex.FlowingWater()).Id(id).Doc(req))
	}
	return saveCheckedBulk(bulk, len(data))
}

func saveCheckedBulk(bulk *elastic.BulkService, count int) error {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	response, err := bulk.Do(ctx)
	if err != nil {
		return err
	}
	if response == nil || len(response.Items) != count {
		return fmt.Errorf("incomplete ES bulk response")
	}
	for _, item := range response.Items {
		if len(item) != 1 {
			return fmt.Errorf("invalid ES bulk item")
		}
		for _, result := range item {
			if result == nil || result.Error != nil || result.Status < 200 || result.Status >= 300 {
				return fmt.Errorf("ES bulk item failed")
			}
		}
	}
	if response.Errors {
		return fmt.Errorf("ES bulk errors")
	}
	return nil
}

// func (esDao *ESDao) GetGameState(req *services.SlotsGetGameStateReq) *services.SlotsSaveGameStateReq {
// 	querys := make([]elastic.Query, 0)
// 	querys = append(querys, elastic.NewTermQuery("userId", req.UserId))
// 	querys = append(querys, elastic.NewTermQuery("symbol", req.Symbol))
// 	querys = append(querys, elastic.NewMatchPhraseQuery("currency", req.Currency))
// 	// zap.L().Debug("获取游戏状态", zap.Any("req", req))
// 	boolQuery := elastic.NewBoolQuery().Must(querys...)
// 	resp, err := esDao.Client.Search().Index(esindex.GameStates()).
// 		Query(boolQuery).
// 		Pretty(true).
// 		Do(context.Background())
// 	if err != nil {
// 		zap.L().Error("获取游戏状态失败", zap.Any("err", err))
// 		return nil
// 	}
// 	records := make([]*services.SlotsSaveGameStateReq, 0, 8)
// 	for _, v := range resp.Hits.Hits {
// 		b, _ := v.Source.MarshalJSON()
// 		r := &services.SlotsSaveGameStateReq{}
// 		json.Unmarshal(b, r)
// 		records = append(records, r)
// 	}
// 	if len(records) > 0 {
// 		return records[0]
// 	}
// 	return nil
// }

package v2

import (
	"app/entity"
	"app/entity/view"
	"app/esindex"
	"context"
	"crypto/md5"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"web-api/common"
	"web-api/dao"

	"github.com/gin-gonic/gin"
	"github.com/olivere/elastic/v7"
	"go.uber.org/zap"
)

var publicBillRound = regexp.MustCompile(`^[1-9][0-9]{0,15}-[1-9][0-9]{0,15}$`)

func billRoundFilter(ctx context.Context, es *elastic.Client, number string, account []elastic.Query) (elastic.Query, error) {
	direct := elastic.NewMatchPhraseQuery("roundId", number)
	if !publicBillRound.MatchString(number) || len(account) == 0 {
		return direct, nil
	}

	// Public round IDs belong to settlement documents. Flowing water retains
	// the original financial round ID for deduplication and reconciliation.
	query := elastic.NewBoolQuery().Filter(account...).Filter(elastic.NewBoolQuery().Should(
		elastic.NewTermQuery("roundID.keyword", number),
		elastic.NewMatchPhraseQuery("roundID", number),
	).MinimumNumberShouldMatch(1))
	const limit = 1000
	result, err := es.Search().Index(esindex.Settlement()).Query(query).
		FetchSourceContext(elastic.NewFetchSourceContext(true).Include("roundID", "financialRoundID")).
		Size(limit).TrackTotalHits(true).Do(ctx)
	if err != nil {
		return nil, err
	}
	if result == nil || result.Hits == nil || result.Hits.TotalHits == nil || result.Hits.TotalHits.Value > limit {
		return nil, errors.New("settlement round lookup incomplete")
	}
	filter := elastic.NewBoolQuery().Should(direct).MinimumNumberShouldMatch(1)
	seen := map[string]bool{number: true}
	for _, hit := range result.Hits.Hits {
		var row view.Settlement
		if err := json.Unmarshal(hit.Source, &row); err != nil {
			return nil, err
		}
		if row.OfficeNumber != number || row.FinancialRoundID == "" || seen[row.FinancialRoundID] {
			continue
		}
		seen[row.FinancialRoundID] = true
		filter.Should(elastic.NewMatchPhraseQuery("roundId", row.FinancialRoundID))
	}
	return filter, nil
}

func billDisplayRounds(ctx context.Context, es *elastic.Client, bills []*view.Bill) error {
	source := elastic.NewFetchSourceContext(true).Include("agentId", "userId", "gameId", "roundID", "financialRoundID")
	rows := make(map[string][]*view.Bill)
	lookup := es.MultiGet()
	for _, bill := range bills {
		if !strings.HasPrefix(bill.OfficeNumber, "gg-") || bill.UserId <= 0 {
			continue
		}
		// This is the same document key used by lottery when saving go_gp_settlement.
		key := fmt.Sprintf("%x", md5.Sum([]byte(fmt.Sprintf("%d|%d|%s", bill.AgentId, bill.UserId, bill.OfficeNumber))))
		if len(rows[key]) == 0 {
			lookup.Add(elastic.NewMultiGetItem().Index(esindex.Settlement()).Id(key).FetchSource(source))
		}
		rows[key] = append(rows[key], bill)
	}
	if len(rows) == 0 {
		return nil
	}
	result, err := lookup.Do(ctx)
	if err != nil {
		return err
	}
	for _, doc := range result.Docs {
		if doc == nil || !doc.Found {
			continue
		}
		var settlement view.Settlement
		if err := json.Unmarshal(doc.Source, &settlement); err != nil {
			return err
		}
		if settlement.OfficeNumber == "" || settlement.OfficeNumber == settlement.FinancialRoundID {
			continue
		}
		for _, bill := range rows[doc.Id] {
			if settlement.AgentId == bill.AgentId && settlement.UserId == bill.UserId &&
				settlement.GameId == int64(bill.GameId) && settlement.FinancialRoundID == bill.OfficeNumber {
				bill.FinancialRoundID = bill.OfficeNumber
				bill.OfficeNumber = settlement.OfficeNumber
			}
		}
	}
	return nil
}

// 流水列表
func BillList(ctx *gin.Context) {
	billList(ctx, dao.Es())
}

func billList(ctx *gin.Context, es *elastic.Client) {
	startTime, errStart := strconv.ParseInt(ctx.Query("startTime"), 10, 0)
	endTime, errEnd := strconv.ParseInt(ctx.Query("endTime"), 10, 0)
	symbol := ctx.Query("symbol")
	userId, errUserId := strconv.ParseInt(ctx.Query("userId"), 10, 0)
	officeNumber := strings.TrimSpace(ctx.Query("officeNumber"))
	page, _ := strconv.Atoi(ctx.Query("page"))
	pageSize, _ := strconv.Atoi(ctx.Query("pageSize"))
	if pageSize <= 0 {
		pageSize = 30
	}
	if page < 1 {
		page = 1
	}
	offset := (page - 1) * pageSize
	querys := make([]elastic.Query, 0)
	if symbol != "" {
		querys = append(querys, elastic.NewTermQuery("symbol", symbol))
	}
	account := make([]elastic.Query, 0, 2)
	if errUserId == nil && userId > 0 {
		account = append(account, elastic.NewTermQuery("userId", userId))
	}
	agentId := ctx.GetInt64("agentId")
	if agentId <= 0 {
		agentId, _ = strconv.ParseInt(ctx.Query("agentId"), 10, 64)
	}
	if agentId > 0 {
		account = append(account, elastic.NewTermQuery("agentId", agentId))
	}
	querys = append(querys, account...)
	if errStart == nil && errEnd == nil {
		querys = append(querys, elastic.NewRangeQuery("createTime").Gte(startTime).Lt(endTime))
	}
	if officeNumber != "" {
		filter, err := billRoundFilter(ctx.Request.Context(), es, officeNumber, account)
		if err != nil {
			zap.L().Error("Resolve bill round ID failed", zap.Error(err))
			ctx.JSON(http.StatusOK, &entity.Response{Code: http.StatusServiceUnavailable, Msg: "流水局号查询失败"})
			return
		}
		querys = append(querys, filter)
	}
	boolQuery := elastic.NewBoolQuery().Must(querys...)
	resp, err := es.Search().Index(esindex.FlowingWater()).
		Query(boolQuery).
		Pretty(true).
		Size(pageSize).
		From(offset).
		Sort("createTime", false).
		Do(ctx.Request.Context())
	if err != nil || resp == nil || resp.Hits == nil || resp.Hits.TotalHits == nil {
		zap.L().Error("Query player bills failed", zap.Error(err))
		ctx.JSON(http.StatusOK, &entity.Response{Code: http.StatusServiceUnavailable, Msg: "流水查询失败"})
		return
	}
	bills := make([]*view.Bill, 0, len(resp.Hits.Hits))
	for _, v := range resp.Hits.Hits {
		b, _ := v.Source.MarshalJSON()
		bill := &view.Bill{}
		json.Unmarshal(b, bill)
		bill.Normalize()
		bills = append(bills, bill)
	}
	if err := billDisplayRounds(ctx.Request.Context(), es, bills); err != nil {
		zap.L().Warn("Resolve bill display round failed", zap.Error(err))
	}
	result := &entity.BillList{Data: bills, Total: resp.Hits.TotalHits.Value, LastPage: common.CountPage(resp.Hits.TotalHits.Value, int64(pageSize)), Page: int64(page), PerPage: int64(pageSize)}
	ctx.JSON(http.StatusOK, &entity.Response{Code: http.StatusOK, Data: result, Msg: "成功"})
}

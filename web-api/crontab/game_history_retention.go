package crontab

import (
	"app/esindex"
	"app/tables/gogame"
	"context"
	"fmt"
	"time"
	"web-api/dao"

	"github.com/olivere/elastic/v7"
	"go.uber.org/zap"
	"gorm.io/gorm"
)

const retentionLeaseKey = "gogame:web-api:history-retention:lease"

// Calendar months in UTC; clamp end-of-month instead of rolling into March.
func gameHistoryCutoff(now time.Time) time.Time {
	now = now.UTC()
	month := time.Date(now.Year(), now.Month()-2, 1, 0, 0, 0, 0, time.UTC)
	last := month.AddDate(0, 1, -1).Day()
	return time.Date(month.Year(), month.Month(), min(now.Day(), last), now.Hour(), now.Minute(), now.Second(), now.Nanosecond(), time.UTC)
}

type historyExpiry struct {
	index string
	query elastic.Query
}

func gameHistoryExpirationTargets(cutoff time.Time) []historyExpiry {
	sec, ms := cutoff.Unix(), cutoff.UnixMilli()
	expired := func(field string, until int64) *elastic.RangeQuery {
		return elastic.NewRangeQuery(field).Gt(0).Lt(until)
	}
	legacy := func(current, old string) elastic.Query {
		return elastic.NewBoolQuery().Should(expired(current, sec), elastic.NewBoolQuery().MustNot(elastic.NewExistsQuery(current)).Filter(expired(old, sec))).MinimumNumberShouldMatch(1)
	}
	return []historyExpiry{
		{esindex.Settlement(), expired("playedDate", ms)},
		{esindex.FlowingWater(), expired("createTime", sec)},
		{esindex.FlowingWaterLegacy(), legacy("createTime", "beginTime")},
		{esindex.PoolRecordLog(), elastic.NewBoolQuery().Should(expired("ts", sec), elastic.NewBoolQuery().MustNot(elastic.NewExistsQuery("ts")).Filter(legacy("createTime", "beginTime"))).MinimumNumberShouldMatch(1)},
		{esindex.Name("gogame_records"), expired("endedAt", ms)},
		{esindex.Name("gogame_replays"), expired("endedAt", ms)},
	}
}

func clearExpiredFairProofs(ctx context.Context, db *gorm.DB, cutoff int64) (int64, error) {
	const batchSize = 500
	var total int64
	// LIMIT uses the existing created_at index. Each statement releases its locks
	// before the next batch; a large historical backlog rolls over to later ticks.
	for i := 0; i < 20; i++ {
		result := db.WithContext(ctx).Exec("DELETE FROM "+(&gogame.FairProof{}).TableName()+" WHERE created_at > 0 AND created_at < ? ORDER BY created_at LIMIT ?", cutoff, batchSize)
		if result.Error != nil {
			return total, result.Error
		}
		total += result.RowsAffected
		if result.RowsAffected < batchSize {
			break
		}
	}
	return total, nil
}

func clearSettlementData() {
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Minute)
	defer cancel()
	// Keep the lease until TTL (longer than the entire job budget) so multiple
	// web-api replicas do not scan the same data on the same cron tick.
	locked, err := dao.RedisIns().Client.SetNX(ctx, retentionLeaseKey, "1", 9*time.Minute).Result()
	if err != nil {
		zap.L().Error("game history retention lease failed", zap.Error(err))
		return
	}
	if !locked {
		return
	}
	cutoff := gameHistoryCutoff(time.Now())
	mysqlCtx, stop := context.WithTimeout(ctx, 45*time.Second)
	count, err := clearExpiredFairProofs(mysqlCtx, dao.Mysql().Manager, cutoff.UnixMilli())
	stop()
	if err != nil {
		zap.L().Error("fair proof retention failed", zap.Int64("deleted", count), zap.Error(err))
	} else if count > 0 {
		zap.L().Info("expired fair proofs deleted", zap.Int64("deleted", count))
	}
	for _, target := range gameHistoryExpirationTargets(cutoff) {
		work, done := context.WithTimeout(ctx, 55*time.Second)
		result, err := dao.Es().DeleteByQuery(target.index).Query(target.query).IgnoreUnavailable(true).
			ScrollSize(500).MaxDocs(6000).RequestsPerSecond(200).Conflicts("proceed").WaitForCompletion(true).Do(work)
		done()
		if err == nil && (result == nil || result.TimedOut || len(result.Failures) > 0) {
			err = fmt.Errorf("delete-by-query did not finish cleanly")
		}
		if err != nil {
			zap.L().Error("game history retention failed", zap.String("index", target.index), zap.Error(err))
			continue
		}
		if result.Deleted > 0 {
			zap.L().Info("expired game history deleted", zap.String("index", target.index), zap.Int64("deleted", result.Deleted))
		}
	}
}

package unified

import (
	"context"
	"sync"
	"testing"
	"time"

	"app/config"
	"lottery/dao"
	"micro_service/services"

	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"
	"github.com/shopspring/decimal"
)

func newPrePayFixture(t *testing.T) *LotteryService {
	t.Helper()
	old := config.CfgIns
	config.CfgIns = &config.Configs{
		Lock:     &sync.RWMutex{},
		Currency: &config.CurrencyMgr{Data: map[string]decimal.Decimal{"CNY": decimal.NewFromInt(1)}},
		Pool: &config.PoolMgr{
			Default: map[string]*config.Pool{
				"test-prepay": {Symbol: "test-prepay", GameId: 91002, Pool: map[int32]*config.PoolItem{
					1: {Base: decimal.NewFromInt(1000)},
				}},
			},
			Agent: map[string]*config.Pool{},
		},
	}
	t.Cleanup(func() { config.CfgIns = old })
	svc := &LotteryService{
		roundLock:               &sync.RWMutex{},
		rounds:                  map[string]*financeRound{},
		testSkipPoolSideEffects: true,
	}
	svc.testResolveRuntime = func(agent, game, level uint32) (*roundRuntime, services.ErrorCode) {
		if agent != 7 || game != 91002 || level != 1 {
			return nil, services.ErrorCode_PARAMS_INVALID
		}
		return &roundRuntime{
			AgentID: 7, GameID: 91002, Level: 1,
			Symbol: "test-prepay", PoolSymbol: "test-prepay_1", RoomType: 50,
		}, services.ErrorCode_OK
	}
	svc.testCanAffordRoundNetPayout = func(uint32, uint32, *roundRuntime, decimal.Decimal, decimal.Decimal) bool {
		return true
	}
	return svc
}

func seedBettingRound(svc *LotteryService, roundID string) *financeRound {
	round := &financeRound{
		RoundID:    roundID,
		Agent:      7,
		GameID:     91002,
		Level:      1,
		Symbol:     "test-prepay",
		PoolSymbol: "test-prepay_1",
		State:      string(financeStateBetting),
		Bets: map[string]*financeBetSnapshot{
			"b1": {
				BetID: "b1", UserID: 42, CurrencyType: "CNY",
				Amount: "10.00", AmountCNY: "10", Accepted: true, Status: financeBetStatusActive,
			},
		},
		UpdatedAt: time.Now().Unix(),
	}
	svc.rounds[roundID] = round
	return round
}

func TestPrePaySameRequestIdIsIdempotentAfterLostReceipt(t *testing.T) {
	svc := newPrePayFixture(t)
	round := seedBettingRound(svc, "round-idem")
	digest := svc.roundBetDigest(round)
	req := &services.PrePayRequest{
		RequestId: "req-1", RoundId: round.RoundID, Agent: 7, GameId: 91002, Level: 1,
		BetDigest: digest, OutcomeHash: "outcome-A",
		Items: []*services.PrePayItem{{UserId: 42, CurrencyType: "CNY", Payout: "20.00"}},
	}
	first, err := svc.PrePay(context.Background(), req)
	if err != nil || !first.Success || first.ReservationId == "" {
		t.Fatalf("first PrePay: %+v err=%v", first, err)
	}
	// Simulate lost receipt: client retries the exact same requestId.
	second, err := svc.PrePay(context.Background(), req)
	if err != nil || !second.Success {
		t.Fatalf("retry PrePay: %+v err=%v", second, err)
	}
	if second.ReservationId != first.ReservationId || second.OutcomeHash != "outcome-A" {
		t.Fatalf("idempotent retry mismatch: first=%+v second=%+v", first, second)
	}
}

func TestPrePayLateOldOutcomeCannotOverwrite(t *testing.T) {
	svc := newPrePayFixture(t)
	round := seedBettingRound(svc, "round-late-old")
	digest := svc.roundBetDigest(round)
	lose, err := svc.PrePay(context.Background(), &services.PrePayRequest{
		RequestId: "req-lose", RoundId: round.RoundID, Agent: 7, GameId: 91002, Level: 1,
		BetDigest: digest, OutcomeHash: "outcome-lose",
		Items: []*services.PrePayItem{{UserId: 42, CurrencyType: "CNY", Payout: "0.00"}},
	})
	if err != nil || !lose.Success {
		t.Fatalf("lose PrePay: %+v err=%v", lose, err)
	}
	// Late win PrePay with a different requestId must not REPLACE the lose reservation.
	late, err := svc.PrePay(context.Background(), &services.PrePayRequest{
		RequestId: "req-win-late", RoundId: round.RoundID, Agent: 7, GameId: 91002, Level: 1,
		BetDigest: digest, OutcomeHash: "outcome-win",
		Items: []*services.PrePayItem{{UserId: 42, CurrencyType: "CNY", Payout: "20.00"}},
	})
	if err != nil {
		t.Fatalf("late PrePay err=%v", err)
	}
	if late.Success || late.Reason != "ROUND_CONFLICT" {
		t.Fatalf("late old PrePay must CONFLICT without release: %+v", late)
	}
	if late.ReservationId != lose.ReservationId || late.OutcomeHash != "outcome-lose" {
		t.Fatalf("conflict must return current reservation: %+v want id=%s lose", late, lose.ReservationId)
	}
	if round.Reservation == nil || round.Reservation.OutcomeHash != "outcome-lose" {
		t.Fatalf("round reservation must stay lose: %+v", round.Reservation)
	}
}

func TestPrePayMissingOutcomeHashDoesNotRelease(t *testing.T) {
	svc := newPrePayFixture(t)
	round := seedBettingRound(svc, "round-empty-hash")
	digest := svc.roundBetDigest(round)
	first, err := svc.PrePay(context.Background(), &services.PrePayRequest{
		RequestId: "req-keep", RoundId: round.RoundID, Agent: 7, GameId: 91002, Level: 1,
		BetDigest: digest, OutcomeHash: "outcome-keep",
		Items: []*services.PrePayItem{{UserId: 42, CurrencyType: "CNY", Payout: "15.00"}},
	})
	if err != nil || !first.Success {
		t.Fatalf("seed PrePay: %+v err=%v", first, err)
	}
	oldID := first.ReservationId
	bad, err := svc.PrePay(context.Background(), &services.PrePayRequest{
		RequestId: "req-empty-hash", RoundId: round.RoundID, Agent: 7, GameId: 91002, Level: 1,
		BetDigest: digest, OutcomeHash: "",
		ReplaceReservationId: oldID,
		Items:                []*services.PrePayItem{{UserId: 42, CurrencyType: "CNY", Payout: "0.00"}},
	})
	if err != nil {
		t.Fatalf("empty-hash PrePay err=%v", err)
	}
	if bad.Success || bad.Reason != "INVALID_REQUEST" {
		t.Fatalf("empty outcomeHash must be INVALID_REQUEST: %+v", bad)
	}
	if round.Reservation == nil || round.Reservation.ReservationID != oldID ||
		round.Reservation.OutcomeHash != "outcome-keep" {
		t.Fatalf("empty hash must not release: %+v", round.Reservation)
	}
}

func TestPrePayReplaceIllegalAmountDoesNotRelease(t *testing.T) {
	svc := newPrePayFixture(t)
	round := seedBettingRound(svc, "round-bad-amount")
	digest := svc.roundBetDigest(round)
	first, err := svc.PrePay(context.Background(), &services.PrePayRequest{
		RequestId: "req-keep-amount", RoundId: round.RoundID, Agent: 7, GameId: 91002, Level: 1,
		BetDigest: digest, OutcomeHash: "outcome-keep-amount",
		Items: []*services.PrePayItem{{UserId: 42, CurrencyType: "CNY", Payout: "15.00"}},
	})
	if err != nil || !first.Success {
		t.Fatalf("seed PrePay: %+v err=%v", first, err)
	}
	oldID := first.ReservationId
	bad, err := svc.PrePay(context.Background(), &services.PrePayRequest{
		RequestId: "req-bad-amount", RoundId: round.RoundID, Agent: 7, GameId: 91002, Level: 1,
		BetDigest: digest, OutcomeHash: "outcome-new",
		ReplaceReservationId: oldID,
		Items:                []*services.PrePayItem{{UserId: 42, CurrencyType: "CNY", Payout: "not-a-number"}},
	})
	if err != nil {
		t.Fatalf("illegal-amount PrePay err=%v", err)
	}
	if bad.Success || bad.Reason != "INVALID_REQUEST" {
		t.Fatalf("illegal payout must be INVALID_REQUEST before release: %+v", bad)
	}
	if round.Reservation == nil || round.Reservation.ReservationID != oldID ||
		round.Reservation.OutcomeHash != "outcome-keep-amount" {
		t.Fatalf("illegal amount must not release: %+v", round.Reservation)
	}
}

func TestPrePayExplicitReplaceReservationIdSwaps(t *testing.T) {
	svc := newPrePayFixture(t)
	round := seedBettingRound(svc, "round-replace")
	digest := svc.roundBetDigest(round)
	win, err := svc.PrePay(context.Background(), &services.PrePayRequest{
		RequestId: "req-win", RoundId: round.RoundID, Agent: 7, GameId: 91002, Level: 1,
		BetDigest: digest, OutcomeHash: "outcome-win",
		Items: []*services.PrePayItem{{UserId: 42, CurrencyType: "CNY", Payout: "20.00"}},
	})
	if err != nil || !win.Success {
		t.Fatalf("win PrePay: %+v err=%v", win, err)
	}
	oldID := win.ReservationId
	// force-lose settlement PrePay with explicit ReplaceReservationId.
	lose, err := svc.PrePay(context.Background(), &services.PrePayRequest{
		RequestId: "req-lose", RoundId: round.RoundID, Agent: 7, GameId: 91002, Level: 1,
		BetDigest: digest, OutcomeHash: "outcome-lose",
		ReplaceReservationId: oldID,
		Items:                []*services.PrePayItem{{UserId: 42, CurrencyType: "CNY", Payout: "0.00"}},
	})
	if err != nil || !lose.Success {
		t.Fatalf("lose PrePay after replace: %+v err=%v", lose, err)
	}
	if lose.OutcomeHash != "outcome-lose" {
		t.Fatalf("expected new outcome, got %q", lose.OutcomeHash)
	}
	if lose.ReservationId == "" {
		t.Fatal("expected reservation after replace")
	}
	if round.Reservation == nil || round.Reservation.OutcomeHash != "outcome-lose" {
		t.Fatalf("round reservation not updated: %+v", round.Reservation)
	}
	if round.Reservation.RequestID != "req-lose" {
		t.Fatalf("requestId not replaced: %q (old reservation was %s)", round.Reservation.RequestID, oldID)
	}
}

func TestPrePayReplaceReservationIdMismatchConflicts(t *testing.T) {
	svc := newPrePayFixture(t)
	round := seedBettingRound(svc, "round-bad-replace")
	digest := svc.roundBetDigest(round)
	first, err := svc.PrePay(context.Background(), &services.PrePayRequest{
		RequestId: "req-a", RoundId: round.RoundID, Agent: 7, GameId: 91002, Level: 1,
		BetDigest: digest, OutcomeHash: "outcome-a",
		Items: []*services.PrePayItem{{UserId: 42, CurrencyType: "CNY", Payout: "20.00"}},
	})
	if err != nil || !first.Success {
		t.Fatalf("first PrePay: %+v err=%v", first, err)
	}
	bad, err := svc.PrePay(context.Background(), &services.PrePayRequest{
		RequestId: "req-b", RoundId: round.RoundID, Agent: 7, GameId: 91002, Level: 1,
		BetDigest: digest, OutcomeHash: "outcome-b",
		ReplaceReservationId: "not-the-current-id",
		Items:                []*services.PrePayItem{{UserId: 42, CurrencyType: "CNY", Payout: "0.00"}},
	})
	if err != nil {
		t.Fatalf("mismatch replace err=%v", err)
	}
	if bad.Success || bad.Reason != "ROUND_CONFLICT" {
		t.Fatalf("mismatched ReplaceReservationId must CONFLICT: %+v", bad)
	}
	if round.Reservation == nil || round.Reservation.ReservationID != first.ReservationId {
		t.Fatalf("mismatch must not release: %+v", round.Reservation)
	}
}

func TestPrePayRequestIdIdempotentDoesNotRelease(t *testing.T) {
	svc := newPrePayFixture(t)
	round := seedBettingRound(svc, "round-keep")
	digest := svc.roundBetDigest(round)
	req := &services.PrePayRequest{
		RequestId: "stable-req", RoundId: round.RoundID, Agent: 7, GameId: 91002, Level: 1,
		BetDigest: digest, OutcomeHash: "outcome-A",
		Items: []*services.PrePayItem{{UserId: 42, CurrencyType: "CNY", Payout: "15.00"}},
	}
	first, _ := svc.PrePay(context.Background(), req)
	// Same requestId even if caller mistakenly changes outcomeHash in the retry body
	// must still return the original reservation (lost-receipt safety).
	req.OutcomeHash = "outcome-B"
	second, err := svc.PrePay(context.Background(), req)
	if err != nil || !second.Success {
		t.Fatalf("same requestId retry: %+v err=%v", second, err)
	}
	if second.ReservationId != first.ReservationId || second.OutcomeHash != "outcome-A" {
		t.Fatalf("requestId idempotency lost original outcome: %+v", second)
	}
	_ = dao.ReservationLedgerActive
}

func TestPrePayReplaceInsufficientPoolKeepsOldActive(t *testing.T) {
	mr := miniredis.RunT(t)
	client := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	t.Cleanup(func() { _ = client.Close() })
	rd := dao.NewFinanceRedis(client)
	prevRedis := dao.RedisIns()
	dao.SetRedisDaoForTest(rd)
	t.Cleanup(func() { dao.SetRedisDaoForTest(prevRedis) })
	gcm := dao.NewGameCacheMgrForTest()
	restoreCache := dao.SetCacheInsForTest(gcm)
	t.Cleanup(restoreCache)

	oldCfg := config.CfgIns
	config.CfgIns = &config.Configs{
		Lock:     &sync.RWMutex{},
		Currency: &config.CurrencyMgr{Data: map[string]decimal.Decimal{"CNY": decimal.NewFromInt(1)}},
		Pool: &config.PoolMgr{
			Default: map[string]*config.Pool{
				"test-prepay": {Symbol: "test-prepay", GameId: 91002, Pool: map[int32]*config.PoolItem{
					// Base 100: old 80 fits; replace to 150 must fail and keep old ACTIVE.
					1: {Base: decimal.NewFromInt(100)},
				}},
			},
			Agent: map[string]*config.Pool{},
		},
	}
	t.Cleanup(func() { config.CfgIns = oldCfg })

	svc := &LotteryService{
		rds:       rd,
		roundLock: &sync.RWMutex{},
		rounds:    map[string]*financeRound{},
		testResolveRuntime: func(agent, game, level uint32) (*roundRuntime, services.ErrorCode) {
			return &roundRuntime{
				AgentID: 7, GameID: 91002, Level: 1,
				Symbol: "test-prepay", PoolSymbol: "test-prepay_1", RoomType: 50,
			}, services.ErrorCode_OK
		},
		// 额度由 Redis 预留/原子 REPLACE 校验；此处只绕过 CanAfford 开奖配置依赖。
		testCanAffordRoundNetPayout: func(uint32, uint32, *roundRuntime, decimal.Decimal, decimal.Decimal) bool {
			return true
		},
	}
	round := seedBettingRound(svc, "round-replace-pool")
	digest := svc.roundBetDigest(round)

	first, err := svc.PrePay(context.Background(), &services.PrePayRequest{
		RequestId: "req-old", RoundId: round.RoundID, Agent: 7, GameId: 91002, Level: 1,
		BetDigest: digest, OutcomeHash: "outcome-old",
		Items: []*services.PrePayItem{{UserId: 42, CurrencyType: "CNY", Payout: "80.00"}},
	})
	if err != nil || !first.Success {
		t.Fatalf("seed PrePay: %+v err=%v", first, err)
	}
	oldID := first.ReservationId
	oldAmount := round.Reservation.TotalPayoutCNY
	qBefore := rd.GetAgentReserved(7, "test-prepay_1")

	bad, err := svc.PrePay(context.Background(), &services.PrePayRequest{
		RequestId: "req-new", RoundId: round.RoundID, Agent: 7, GameId: 91002, Level: 1,
		BetDigest: digest, OutcomeHash: "outcome-new",
		ReplaceReservationId: oldID,
		Items:                []*services.PrePayItem{{UserId: 42, CurrencyType: "CNY", Payout: "150.00"}},
	})
	if err != nil {
		t.Fatalf("replace PrePay err=%v", err)
	}
	if bad.Success || bad.Reason != "INSUFFICIENT_POOL" {
		t.Fatalf("oversize REPLACE must be INSUFFICIENT_POOL: %+v", bad)
	}
	if round.Reservation == nil || round.Reservation.ReservationID != oldID ||
		round.Reservation.TotalPayoutCNY != oldAmount ||
		round.Reservation.OutcomeHash != "outcome-old" ||
		round.Reservation.Status != string(financeStateReserved) {
		t.Fatalf("failed REPLACE must keep old reservation: %+v", round.Reservation)
	}
	if !rd.GetAgentReserved(7, "test-prepay_1").Equal(qBefore) {
		t.Fatalf("Q changed after failed REPLACE: before=%s after=%s", qBefore, rd.GetAgentReserved(7, "test-prepay_1"))
	}
	raw, _ := rd.GetReservationLedgerRaw(oldID)
	if dao.ParseReservationLedgerStatus(raw) != dao.ReservationLedgerActive {
		t.Fatalf("old ledger must stay ACTIVE: %q", raw)
	}
}

func newPrePayRedisFixture(t *testing.T) (*LotteryService, *dao.RedisDao) {
	t.Helper()
	mr := miniredis.RunT(t)
	client := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	t.Cleanup(func() { _ = client.Close() })
	rd := dao.NewFinanceRedis(client)
	prevRedis := dao.RedisIns()
	dao.SetRedisDaoForTest(rd)
	t.Cleanup(func() { dao.SetRedisDaoForTest(prevRedis) })
	gcm := dao.NewGameCacheMgrForTest()
	restoreCache := dao.SetCacheInsForTest(gcm)
	t.Cleanup(restoreCache)

	oldCfg := config.CfgIns
	config.CfgIns = &config.Configs{
		Lock:     &sync.RWMutex{},
		Currency: &config.CurrencyMgr{Data: map[string]decimal.Decimal{"CNY": decimal.NewFromInt(1)}},
		Pool: &config.PoolMgr{
			Default: map[string]*config.Pool{
				"test-prepay": {Symbol: "test-prepay", GameId: 91002, Pool: map[int32]*config.PoolItem{
					1: {Base: decimal.NewFromInt(1000)},
				}},
			},
			Agent: map[string]*config.Pool{},
		},
	}
	t.Cleanup(func() { config.CfgIns = oldCfg })

	svc := &LotteryService{
		rds:       rd,
		roundLock: &sync.RWMutex{},
		rounds:    map[string]*financeRound{},
		testResolveRuntime: func(agent, game, level uint32) (*roundRuntime, services.ErrorCode) {
			return &roundRuntime{
				AgentID: 7, GameID: 91002, Level: 1,
				Symbol: "test-prepay", PoolSymbol: "test-prepay_1", RoomType: 50,
			}, services.ErrorCode_OK
		},
		testCanAffordRoundNetPayout: func(uint32, uint32, *roundRuntime, decimal.Decimal, decimal.Decimal) bool {
			return true
		},
	}
	return svc, rd
}

func TestPrePayReplaceSaveRoundFailureDoesNotReportSuccess(t *testing.T) {
	svc := newPrePayFixture(t)
	round := seedBettingRound(svc, "round-replace-persist-fail")
	digest := svc.roundBetDigest(round)
	win, err := svc.PrePay(context.Background(), &services.PrePayRequest{
		RequestId: "req-win-persist", RoundId: round.RoundID, Agent: 7, GameId: 91002, Level: 1,
		BetDigest: digest, OutcomeHash: "outcome-win-persist",
		Items: []*services.PrePayItem{{UserId: 42, CurrencyType: "CNY", Payout: "20.00"}},
	})
	if err != nil || !win.Success {
		t.Fatalf("seed PrePay: %+v err=%v", win, err)
	}
	oldID := win.ReservationId
	oldHash := round.Reservation.OutcomeHash
	svc.testFailNextSaveRound = true
	lose, err := svc.PrePay(context.Background(), &services.PrePayRequest{
		RequestId: "req-lose-persist", RoundId: round.RoundID, Agent: 7, GameId: 91002, Level: 1,
		BetDigest: digest, OutcomeHash: "outcome-lose-persist",
		ReplaceReservationId: oldID,
		Items:                []*services.PrePayItem{{UserId: 42, CurrencyType: "CNY", Payout: "0.00"}},
	})
	if err != nil {
		t.Fatalf("replace PrePay err=%v", err)
	}
	if lose.Success || lose.Reason != "RESERVATION_PERSIST_FAILED" {
		t.Fatalf("saveRound failure must not report success: %+v", lose)
	}
	if lose.Code != services.ErrorCode_SYSTEM_ERROR {
		t.Fatalf("expected SYSTEM_ERROR, got %v", lose.Code)
	}
	if round.Reservation == nil ||
		round.Reservation.ReservationID != oldID ||
		round.Reservation.OutcomeHash != oldHash ||
		round.Reservation.Status != string(financeStateReserved) {
		t.Fatalf("persist failure must restore old reservation in memory: %+v", round.Reservation)
	}
}

func TestPrePayReplacePersistFailureRestoresOldLedgerAndQuota(t *testing.T) {
	svc, rd := newPrePayRedisFixture(t)
	round := seedBettingRound(svc, "round-replace-ledger-restore")
	digest := svc.roundBetDigest(round)

	first, err := svc.PrePay(context.Background(), &services.PrePayRequest{
		RequestId: "req-old-ledger", RoundId: round.RoundID, Agent: 7, GameId: 91002, Level: 1,
		BetDigest: digest, OutcomeHash: "outcome-old-ledger",
		Items: []*services.PrePayItem{{UserId: 42, CurrencyType: "CNY", Payout: "20.00"}},
	})
	if err != nil || !first.Success {
		t.Fatalf("seed PrePay: %+v err=%v", first, err)
	}
	oldID := first.ReservationId
	oldAmount := decimal.RequireFromString(round.Reservation.TotalPayoutCNY)
	qOld := rd.GetAgentReserved(7, "test-prepay_1")
	if !qOld.Equal(oldAmount) {
		t.Fatalf("Q after seed=%s want %s", qOld, oldAmount)
	}

	svc.testFailNextSaveRound = true
	fail, err := svc.PrePay(context.Background(), &services.PrePayRequest{
		RequestId: "req-new-ledger", RoundId: round.RoundID, Agent: 7, GameId: 91002, Level: 1,
		BetDigest: digest, OutcomeHash: "outcome-new-ledger",
		ReplaceReservationId: oldID,
		Items:                []*services.PrePayItem{{UserId: 42, CurrencyType: "CNY", Payout: "35.00"}},
	})
	if err != nil {
		t.Fatalf("replace PrePay err=%v", err)
	}
	if fail.Success || fail.Reason != "RESERVATION_PERSIST_FAILED" {
		t.Fatalf("persist failure must Success=false: %+v", fail)
	}
	if round.Reservation == nil || round.Reservation.ReservationID != oldID {
		t.Fatalf("memory must restore old reservation: %+v", round.Reservation)
	}

	oldRaw, _ := rd.GetReservationLedgerRaw(oldID)
	if dao.ParseReservationLedgerStatus(oldRaw) != dao.ReservationLedgerActive {
		t.Fatalf("old ledger must be ACTIVE after compensate: %q", oldRaw)
	}
	if !rd.GetAgentReserved(7, "test-prepay_1").Equal(oldAmount) {
		t.Fatalf("Q must restore to old amount: got %s want %s",
			rd.GetAgentReserved(7, "test-prepay_1"), oldAmount)
	}
	// 当场补偿成功后意图应清除；Q 已回到旧金额即新账未再占用。
	if left, _ := rd.GetFinanceReconcileIntent(round.RoundID); left != nil {
		t.Fatalf("successful compensate must clear intent: %+v", left)
	}

	// 重载后重试 PrePay 不得 ROUND_CONFLICT。
	svc.rounds = map[string]*financeRound{}
	loaded, ok := svc.loadRoundLocked(round.RoundID)
	if !ok || loaded.Reservation == nil || loaded.Reservation.ReservationID != oldID {
		t.Fatalf("reloaded round reservation: ok=%v %+v", ok, loaded)
	}
	retry, err := svc.PrePay(context.Background(), &services.PrePayRequest{
		RequestId: "req-retry-after-persist-fail", RoundId: round.RoundID, Agent: 7, GameId: 91002, Level: 1,
		BetDigest: digest, OutcomeHash: "outcome-retry",
		ReplaceReservationId: oldID,
		Items:                []*services.PrePayItem{{UserId: 42, CurrencyType: "CNY", Payout: "25.00"}},
	})
	if err != nil || !retry.Success {
		t.Fatalf("retry PrePay after restore must succeed: %+v err=%v", retry, err)
	}
	if retry.Reason == "ROUND_CONFLICT" {
		t.Fatalf("retry must not ROUND_CONFLICT: %+v", retry)
	}
}

func TestPrePayReplacePersistFailureReleaseRetryViaReconcile(t *testing.T) {
	svc, rd := newPrePayRedisFixture(t)
	round := seedBettingRound(svc, "round-replace-release-retry")
	digest := svc.roundBetDigest(round)

	first, err := svc.PrePay(context.Background(), &services.PrePayRequest{
		RequestId: "req-old-retry", RoundId: round.RoundID, Agent: 7, GameId: 91002, Level: 1,
		BetDigest: digest, OutcomeHash: "outcome-old-retry",
		Items: []*services.PrePayItem{{UserId: 42, CurrencyType: "CNY", Payout: "20.00"}},
	})
	if err != nil || !first.Success {
		t.Fatalf("seed PrePay: %+v err=%v", first, err)
	}
	oldID := first.ReservationId
	oldAmount := decimal.RequireFromString(round.Reservation.TotalPayoutCNY)

	svc.testFailNextSaveRound = true
	svc.testFailNextReleaseWithLedger = true
	fail, err := svc.PrePay(context.Background(), &services.PrePayRequest{
		RequestId: "req-new-retry", RoundId: round.RoundID, Agent: 7, GameId: 91002, Level: 1,
		BetDigest: digest, OutcomeHash: "outcome-new-retry",
		ReplaceReservationId: oldID,
		Items:                []*services.PrePayItem{{UserId: 42, CurrencyType: "CNY", Payout: "30.00"}},
	})
	if err != nil {
		t.Fatalf("replace PrePay err=%v", err)
	}
	if fail.Success {
		t.Fatalf("persist failure must not succeed: %+v", fail)
	}

	intent, err := rd.GetFinanceReconcileIntent(round.RoundID)
	if err != nil || intent == nil {
		t.Fatalf("intent must persist when release fails: %+v err=%v", intent, err)
	}
	var newID string
	for _, a := range intent.Actions {
		if a.Type == dao.FinanceReconcileReleaseOrphan {
			newID = a.ReservationID
		}
	}
	if newID == "" {
		t.Fatalf("missing releaseOrphan: %+v", intent.Actions)
	}
	newRaw, _ := rd.GetReservationLedgerRaw(newID)
	if dao.ParseReservationLedgerStatus(newRaw) != dao.ReservationLedgerActive {
		t.Fatalf("new must remain ACTIVE when release injected-fail: %q", newRaw)
	}
	oldRaw, _ := rd.GetReservationLedgerRaw(oldID)
	if dao.ParseReservationLedgerStatus(oldRaw) != dao.ReservationLedgerReleased {
		t.Fatalf("old still RELEASED until drain restores: %q", oldRaw)
	}

	svc.drainFinanceReconcile()

	newRaw, _ = rd.GetReservationLedgerRaw(newID)
	if st := dao.ParseReservationLedgerStatus(newRaw); st == dao.ReservationLedgerActive {
		t.Fatalf("drain must release orphan new: %q", newRaw)
	}
	oldRaw, _ = rd.GetReservationLedgerRaw(oldID)
	if dao.ParseReservationLedgerStatus(oldRaw) != dao.ReservationLedgerActive {
		t.Fatalf("drain must restore old ACTIVE: %q", oldRaw)
	}
	if !rd.GetAgentReserved(7, "test-prepay_1").Equal(oldAmount) {
		t.Fatalf("Q after drain=%s want %s", rd.GetAgentReserved(7, "test-prepay_1"), oldAmount)
	}
	if left, _ := rd.GetFinanceReconcileIntent(round.RoundID); left != nil {
		t.Fatalf("intent must clear after successful drain: %+v", left)
	}
}

func TestPrePayFirstSaveRoundFailureDoesNotReportSuccess(t *testing.T) {
	svc := newPrePayFixture(t)
	round := seedBettingRound(svc, "round-first-persist-fail")
	digest := svc.roundBetDigest(round)
	svc.testFailNextSaveRound = true
	resp, err := svc.PrePay(context.Background(), &services.PrePayRequest{
		RequestId: "req-first-fail", RoundId: round.RoundID, Agent: 7, GameId: 91002, Level: 1,
		BetDigest: digest, OutcomeHash: "outcome-first-fail",
		Items: []*services.PrePayItem{{UserId: 42, CurrencyType: "CNY", Payout: "20.00"}},
	})
	if err != nil {
		t.Fatalf("PrePay err=%v", err)
	}
	if resp.Success || resp.Reason != "RESERVATION_PERSIST_FAILED" {
		t.Fatalf("first PrePay save failure must not report success: %+v", resp)
	}
	if round.Reservation != nil {
		t.Fatalf("persist failure must clear in-memory reservation: %+v", round.Reservation)
	}
	if round.State != string(financeStateBetting) {
		t.Fatalf("round state want BETTING got %s", round.State)
	}
}

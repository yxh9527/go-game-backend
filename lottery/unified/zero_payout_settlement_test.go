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

func newZeroPayoutFixture(t *testing.T) (*LotteryService, *dao.RedisDao, *redis.Client, *miniredis.Miniredis) {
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
				"test-prepay": {
					Symbol: "test-prepay", Name: "test-prepay", GameId: 91002,
					Pool: map[int32]*config.PoolItem{1: {Base: decimal.NewFromInt(1000)}},
				},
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
	return svc, rd, client, mr
}

func seedZeroPayoutPlayer(t *testing.T, client *redis.Client, userID uint32) {
	t.Helper()
	if err := client.HSet(context.Background(), "player_42",
		"id", userID, "agent_id", 7, "currency_type", "CNY", "currency", 100000, "cash_revision", 3,
	).Err(); err != nil {
		t.Fatal(err)
	}
}

func seedZeroPayoutBettingRound(svc *LotteryService, roundID string) *financeRound {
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

func zeroPayoutSettleReq(round *financeRound, digest, settlementID, outcomeHash, reservationID string) *services.SettlementRequest {
	return &services.SettlementRequest{
		RoundId: round.RoundID, SettlementId: settlementID, GameId: 91002, Agent: 7, Level: 1,
		Mode: financeModeNormal, BetDigest: digest, OutcomeHash: outcomeHash, ReservationId: reservationID,
		Items: []*services.SettlementItem{{
			UserId: 42, CurrencyType: "CNY", BetAmount: "10.00", Payout: "0.00", Profit: "-10.00", Pump: "0.00",
			Record: `{"lose":true}`,
		}},
	}
}

func TestIsZeroPayoutSettlementPredicate(t *testing.T) {
	if !isZeroPayoutSettlement(&services.SettlementRequest{
		Mode:  financeModeNormal,
		Items: []*services.SettlementItem{{Payout: "0.00"}, {Payout: "0"}},
	}) {
		t.Fatal("all-zero NORMAL must be zero payout")
	}
	if isZeroPayoutSettlement(&services.SettlementRequest{
		Mode:  financeModeNormal,
		Items: []*services.SettlementItem{{Payout: "0.00"}, {Payout: "1.00"}},
	}) {
		t.Fatal("any positive payout must not be zero payout")
	}
	if isZeroPayoutSettlement(&services.SettlementRequest{
		Mode:  financeModeVoidRefund,
		Items: []*services.SettlementItem{{Payout: "0.00"}},
	}) {
		t.Fatal("VOID_REFUND must not use zero-payout gate")
	}
	if isZeroPayoutSettlement(&services.SettlementRequest{
		Mode:  financeModeSeatNet,
		Items: []*services.SettlementItem{{Payout: "0.00", NetScore: "-1.00"}},
	}) {
		t.Fatal("SEAT_NET must not use NORMAL zero-payout gate")
	}
}

func TestZeroPayoutSettlementWithoutReservation(t *testing.T) {
	svc, _, client, _ := newZeroPayoutFixture(t)
	seedZeroPayoutPlayer(t, client, 42)
	round := seedZeroPayoutBettingRound(svc, "zp-no-res")
	digest := svc.roundBetDigest(round)
	if err := svc.saveRoundLocked(round); err != nil {
		t.Fatal(err)
	}

	resp, err := svc.Settlement(context.Background(), zeroPayoutSettleReq(round, digest, "settle-no-res", "lose-hash", ""))
	if err != nil || resp.Code != services.ErrorCode_OK || resp.State != string(financeStateSettled) {
		t.Fatalf("zero payout without reservation: %+v err=%v", resp, err)
	}
	got := svc.rounds[round.RoundID]
	if got == nil || got.State != string(financeStateSettled) || got.Settlement == nil || got.Settlement.Status != financeSettlementStatusCompleted {
		t.Fatalf("round not settled: %+v", got)
	}
}

func TestEmptyMahjongOfferVoidDoesNotCreatePlayerSettlementReport(t *testing.T) {
	svc, _, client, _ := newZeroPayoutFixture(t)
	seedZeroPayoutPlayer(t, client, 42)
	round := seedZeroPayoutBettingRound(svc, "mahjong-hu-offer-void")
	round.Bets["b1"].Amount = "0.00"
	round.Bets["b1"].AmountCNY = "0"
	digest := svc.roundBetDigest(round)
	if err := svc.saveRoundLocked(round); err != nil {
		t.Fatal(err)
	}

	pre, err := svc.PrePay(context.Background(), &services.PrePayRequest{
		RequestId: "mahjong-hu-offer", RoundId: round.RoundID, Agent: 7, GameId: 91002, Level: 1,
		BetDigest: digest, OutcomeHash: "hu-offer", TimeoutSeconds: 15,
		Items: []*services.PrePayItem{{UserId: 42, CurrencyType: "CNY", Payout: "100.00"}},
	})
	if err != nil || !pre.Success || pre.ReservationId == "" {
		t.Fatalf("reserve HU offer liability: %+v err=%v", pre, err)
	}

	response, err := svc.Settlement(context.Background(), &services.SettlementRequest{
		RoundId: round.RoundID, SettlementId: "mahjong-hu-offer-release", GameId: 91002, Agent: 7, Level: 1,
		Mode: financeModeVoidRefund, BetDigest: digest, OutcomeHash: "hu-offer",
		ReservationId: pre.ReservationId,
		Items: []*services.SettlementItem{{
			UserId: 42, CurrencyType: "CNY", BetAmount: "0.00", Payout: "0.00", Profit: "0.00", Pump: "0.00",
			Record: `{"kind":"mahjong-hu-offer"}`,
		}},
	})
	if err != nil || response.Code != services.ErrorCode_OK || response.State != string(financeStateVoided) {
		t.Fatalf("release HU offer liability: %+v err=%v", response, err)
	}
	if got := svc.rounds[round.RoundID]; got.Settlement == nil || len(got.Settlement.Reports) != 0 {
		t.Fatalf("internal zero-value reservation release created a player report: %+v", got.Settlement)
	}
}

func TestZeroPayoutSettlementWithMismatchedActiveReservationDefersExpire(t *testing.T) {
	svc, rd, client, mr := newZeroPayoutFixture(t)
	seedZeroPayoutPlayer(t, client, 42)
	round := seedZeroPayoutBettingRound(svc, "zp-defer")
	digest := svc.roundBetDigest(round)

	pre, err := svc.PrePay(context.Background(), &services.PrePayRequest{
		RequestId: "req-win", RoundId: round.RoundID, Agent: 7, GameId: 91002, Level: 1,
		BetDigest: digest, OutcomeHash: "win-hash", TimeoutSeconds: 30,
		Items: []*services.PrePayItem{{UserId: 42, CurrencyType: "CNY", Payout: "100.00"}},
	})
	if err != nil || !pre.Success || pre.ReservationId == "" {
		t.Fatalf("seed PrePay: %+v err=%v", pre, err)
	}
	oldID := pre.ReservationId
	qBefore := rd.GetAgentReserved(7, "test-prepay_1")
	if !qBefore.Equal(decimal.RequireFromString("100")) {
		t.Fatalf("Q after PrePay=%s", qBefore)
	}
	raw, _ := rd.GetReservationLedgerRaw(oldID)
	if dao.ParseReservationLedgerStatus(raw) != dao.ReservationLedgerActive {
		t.Fatalf("ledger must be ACTIVE before settle: %q", raw)
	}

	resp, err := svc.Settlement(context.Background(), zeroPayoutSettleReq(round, digest, "settle-defer", "lose-hash", ""))
	if err != nil || resp.Code != services.ErrorCode_OK || resp.State != string(financeStateSettled) {
		t.Fatalf("zero payout with mismatched reservation: %+v err=%v", resp, err)
	}
	got := svc.rounds[round.RoundID]
	if got.State != string(financeStateSettled) || got.Settlement == nil || got.Settlement.Status != financeSettlementStatusCompleted {
		t.Fatalf("expected SETTLED proof: %+v", got)
	}
	if got.Reservation == nil || got.Reservation.ReservationID != oldID ||
		got.Reservation.Status != string(financeStateReserved) || got.Settlement.ReleaseDone {
		t.Fatalf("old reservation must remain RESERVED for expire: %+v releaseDone=%v", got.Reservation, got.Settlement.ReleaseDone)
	}
	if !rd.GetAgentReserved(7, "test-prepay_1").Equal(qBefore) {
		t.Fatalf("settle must not release Q early: before=%s after=%s", qBefore, rd.GetAgentReserved(7, "test-prepay_1"))
	}
	raw, _ = rd.GetReservationLedgerRaw(oldID)
	if dao.ParseReservationLedgerStatus(raw) != dao.ReservationLedgerActive {
		t.Fatalf("ledger must stay ACTIVE until expire: %q", raw)
	}

	// Advance clock past original expiry; expire once; round stays SETTLED.
	mr.FastForward(31 * time.Second)
	// miniredis FastForward does not move time.Now(); force ExpiresAt into the past.
	got.Reservation.ExpiresAt = time.Now().Unix() - 1
	svc.roundLock.Lock()
	released := svc.expireRoundIfNeededLocked(got)
	svc.roundLock.Unlock()
	if !released {
		t.Fatal("expire must release deferred reservation once")
	}
	got = svc.rounds[round.RoundID]
	if got.State != string(financeStateSettled) {
		t.Fatalf("expire must not demote SETTLED: state=%s", got.State)
	}
	if got.Settlement == nil || got.Settlement.SettlementID != "settle-defer" {
		t.Fatalf("expire must keep settlement proof: %+v", got.Settlement)
	}
	if got.Reservation == nil || got.Reservation.Status != string(financeStateExpired) ||
		got.Reservation.ReleaseReason != reservationReleaseReasonExpire {
		t.Fatalf("reservation must be EXPIRED after scan: %+v", got.Reservation)
	}
	if !rd.GetAgentReserved(7, "test-prepay_1").IsZero() {
		t.Fatalf("Q must return to zero after one expire release: %s", rd.GetAgentReserved(7, "test-prepay_1"))
	}
	raw, _ = rd.GetReservationLedgerRaw(oldID)
	if dao.ParseReservationLedgerStatus(raw) != dao.ReservationLedgerReleased {
		t.Fatalf("ledger must be RELEASED once: %q", raw)
	}

	// Second expire is a no-op (idempotent).
	svc.roundLock.Lock()
	again := svc.expireRoundIfNeededLocked(got)
	svc.roundLock.Unlock()
	if again {
		t.Fatal("second expire must not re-release")
	}
	if !rd.GetAgentReserved(7, "test-prepay_1").IsZero() {
		t.Fatalf("Q changed after idempotent expire: %s", rd.GetAgentReserved(7, "test-prepay_1"))
	}
}

func TestZeroPayoutSettlementAfterReservationExpired(t *testing.T) {
	svc, rd, client, _ := newZeroPayoutFixture(t)
	seedZeroPayoutPlayer(t, client, 42)
	round := seedZeroPayoutBettingRound(svc, "zp-expired")
	digest := svc.roundBetDigest(round)

	pre, err := svc.PrePay(context.Background(), &services.PrePayRequest{
		RequestId: "req-win", RoundId: round.RoundID, Agent: 7, GameId: 91002, Level: 1,
		BetDigest: digest, OutcomeHash: "win-hash", TimeoutSeconds: 5,
		Items: []*services.PrePayItem{{UserId: 42, CurrencyType: "CNY", Payout: "100.00"}},
	})
	if err != nil || !pre.Success {
		t.Fatalf("seed PrePay: %+v err=%v", pre, err)
	}
	oldID := pre.ReservationId
	round.Reservation.ExpiresAt = time.Now().Unix() - 1
	svc.roundLock.Lock()
	if !svc.expireRoundIfNeededLocked(round) {
		svc.roundLock.Unlock()
		t.Fatal("pre-expire failed")
	}
	svc.roundLock.Unlock()
	if round.State != string(financeStateExpired) {
		t.Fatalf("expected EXPIRED before settle, got %s", round.State)
	}
	if dao.ParseReservationLedgerStatus(mustLedger(t, rd, oldID)) != dao.ReservationLedgerReleased {
		t.Fatal("ledger should already be RELEASED")
	}

	resp, err := svc.Settlement(context.Background(), zeroPayoutSettleReq(round, digest, "settle-after-expire", "lose-hash", ""))
	if err != nil || resp.Code != services.ErrorCode_OK || resp.State != string(financeStateSettled) {
		t.Fatalf("zero payout after EXPIRED: %+v err=%v", resp, err)
	}
	got := svc.rounds[round.RoundID]
	if got.State != string(financeStateSettled) || got.Settlement == nil {
		t.Fatalf("must settle after expire: %+v", got)
	}
}

func TestPositivePayoutStillRequiresReservationMatch(t *testing.T) {
	svc, rd, client, _ := newZeroPayoutFixture(t)
	seedZeroPayoutPlayer(t, client, 42)
	round := seedZeroPayoutBettingRound(svc, "zp-positive")
	digest := svc.roundBetDigest(round)

	pre, err := svc.PrePay(context.Background(), &services.PrePayRequest{
		RequestId: "req-win", RoundId: round.RoundID, Agent: 7, GameId: 91002, Level: 1,
		BetDigest: digest, OutcomeHash: "win-hash",
		Items: []*services.PrePayItem{{UserId: 42, CurrencyType: "CNY", Payout: "100.00"}},
	})
	if err != nil || !pre.Success {
		t.Fatalf("seed PrePay: %+v err=%v", pre, err)
	}
	qBefore := rd.GetAgentReserved(7, "test-prepay_1")

	bad := &services.SettlementRequest{
		RoundId: round.RoundID, SettlementId: "settle-positive-mismatch", GameId: 91002, Agent: 7, Level: 1,
		Mode: financeModeNormal, BetDigest: digest, OutcomeHash: "other-hash", ReservationId: pre.ReservationId,
		Items: []*services.SettlementItem{{
			UserId: 42, CurrencyType: "CNY", BetAmount: "10.00", Payout: "20.00", Profit: "10.00", Pump: "0.00",
			Record: `{"win":true}`,
		}},
	}
	resp, err := svc.Settlement(context.Background(), bad)
	if err != nil {
		t.Fatalf("err=%v", err)
	}
	if resp.Code == services.ErrorCode_OK {
		t.Fatalf("positive payout must keep reservation match: %+v", resp)
	}
	if round.State != string(financeStateReserved) || round.Reservation == nil ||
		round.Reservation.Status != string(financeStateReserved) {
		t.Fatalf("rejected positive settle must leave RESERVED: state=%s res=%+v", round.State, round.Reservation)
	}
	if !rd.GetAgentReserved(7, "test-prepay_1").Equal(qBefore) {
		t.Fatalf("Q changed after rejected settle: %s", rd.GetAgentReserved(7, "test-prepay_1"))
	}

	// Empty reservation id + positive payout also rejected.
	bad.SettlementId = "settle-positive-no-id"
	bad.ReservationId = ""
	resp, err = svc.Settlement(context.Background(), bad)
	if err != nil || resp.Code == services.ErrorCode_OK {
		t.Fatalf("positive payout without matching id must fail: %+v err=%v", resp, err)
	}
}

func TestSettledRoundRejectsLatePrePay(t *testing.T) {
	svc, _, client, _ := newZeroPayoutFixture(t)
	seedZeroPayoutPlayer(t, client, 42)
	round := seedZeroPayoutBettingRound(svc, "zp-late-prepay")
	digest := svc.roundBetDigest(round)

	pre, err := svc.PrePay(context.Background(), &services.PrePayRequest{
		RequestId: "req-win", RoundId: round.RoundID, Agent: 7, GameId: 91002, Level: 1,
		BetDigest: digest, OutcomeHash: "win-hash",
		Items: []*services.PrePayItem{{UserId: 42, CurrencyType: "CNY", Payout: "100.00"}},
	})
	if err != nil || !pre.Success {
		t.Fatalf("seed PrePay: %+v err=%v", pre, err)
	}
	resp, err := svc.Settlement(context.Background(), zeroPayoutSettleReq(round, digest, "settle-late", "lose-hash", ""))
	if err != nil || resp.Code != services.ErrorCode_OK {
		t.Fatalf("zero payout settle: %+v err=%v", resp, err)
	}

	late, err := svc.PrePay(context.Background(), &services.PrePayRequest{
		RequestId: "req-win-late", RoundId: round.RoundID, Agent: 7, GameId: 91002, Level: 1,
		BetDigest: digest, OutcomeHash: "win-hash",
		Items: []*services.PrePayItem{{UserId: 42, CurrencyType: "CNY", Payout: "100.00"}},
	})
	if err != nil {
		t.Fatalf("late PrePay err=%v", err)
	}
	if late.Success || late.Reason != "ROUND_CONFLICT" {
		t.Fatalf("late PrePay must not resurrect SETTLED: %+v", late)
	}
	got := svc.rounds[round.RoundID]
	if got.State != string(financeStateSettled) {
		t.Fatalf("state resurrected to %s", got.State)
	}
}

func TestZeroPayoutSettlementReplayIdempotent(t *testing.T) {
	svc, rd, client, _ := newZeroPayoutFixture(t)
	seedZeroPayoutPlayer(t, client, 42)
	round := seedZeroPayoutBettingRound(svc, "zp-replay")
	digest := svc.roundBetDigest(round)

	pre, err := svc.PrePay(context.Background(), &services.PrePayRequest{
		RequestId: "req-win", RoundId: round.RoundID, Agent: 7, GameId: 91002, Level: 1,
		BetDigest: digest, OutcomeHash: "win-hash",
		Items: []*services.PrePayItem{{UserId: 42, CurrencyType: "CNY", Payout: "100.00"}},
	})
	if err != nil || !pre.Success {
		t.Fatalf("seed PrePay: %+v err=%v", pre, err)
	}
	balBefore, _ := client.HGet(context.Background(), "player_42", "currency").Int64()
	req := zeroPayoutSettleReq(round, digest, "settle-replay", "lose-hash", "")
	first, err := svc.Settlement(context.Background(), req)
	if err != nil || first.Code != services.ErrorCode_OK {
		t.Fatalf("first settle: %+v err=%v", first, err)
	}
	qAfterFirst := rd.GetAgentReserved(7, "test-prepay_1")
	balAfterFirst, _ := client.HGet(context.Background(), "player_42", "currency").Int64()
	if balAfterFirst != balBefore {
		t.Fatalf("zero payout must not credit wallet: before=%d after=%d", balBefore, balAfterFirst)
	}

	second, err := svc.Settlement(context.Background(), req)
	if err != nil || second.Code != services.ErrorCode_OK || second.State != string(financeStateSettled) {
		t.Fatalf("replay settle: %+v err=%v", second, err)
	}
	balAfterReplay, _ := client.HGet(context.Background(), "player_42", "currency").Int64()
	if balAfterReplay != balAfterFirst {
		t.Fatalf("replay credited wallet again: %d -> %d", balAfterFirst, balAfterReplay)
	}
	if !rd.GetAgentReserved(7, "test-prepay_1").Equal(qAfterFirst) {
		t.Fatalf("replay released reservation early: %s", rd.GetAgentReserved(7, "test-prepay_1"))
	}
	got := svc.rounds[round.RoundID]
	if got.Reservation == nil || got.Reservation.Status != string(financeStateReserved) {
		t.Fatalf("replay must keep deferred reservation: %+v", got.Reservation)
	}
}

func mustLedger(t *testing.T, rd *dao.RedisDao, id string) string {
	t.Helper()
	raw, err := rd.GetReservationLedgerRaw(id)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

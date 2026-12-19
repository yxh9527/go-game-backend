package unified

import (
	"context"
	"fmt"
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

func newBankerZeroPoolFixture(t *testing.T) (*LotteryService, *dao.RedisDao, *redis.Client, *miniredis.Miniredis) {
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
				"test-bank": {
					Symbol: "test-bank", Name: "test-bank", GameId: 92058,
					Pool: map[int32]*config.PoolItem{1: {Base: decimal.NewFromInt(1000)}},
				},
			},
			Agent: map[string]*config.Pool{},
		},
	}
	t.Cleanup(func() { config.CfgIns = oldCfg })

	runtime := &roundRuntime{AgentID: 7, GameID: 92058, Level: 1, Symbol: "test-bank", PoolSymbol: "test-bank_1", RoomType: 58}
	svc := &LotteryService{
		rds: rd, roundLock: &sync.RWMutex{}, rounds: map[string]*financeRound{},
		testResolveRuntime: func(uint32, uint32, uint32) (*roundRuntime, services.ErrorCode) {
			return runtime, services.ErrorCode_OK
		},
	}
	return svc, rd, client, mr
}

func seedBankerZeroPoolPlayers(t *testing.T, client *redis.Client, binding *services.FinanceCarryBinding) {
	t.Helper()
	ctx := context.Background()
	if err := client.HSet(ctx, "player_42", "id", 42, "agent_id", 7, "currency_type", "CNY", "currency", 99000, "cash_revision", 3).Err(); err != nil {
		t.Fatal(err)
	}
	if err := client.HSet(ctx, "player_43", "id", 43, "agent_id", 7, "currency_type", "CNY", "currency", 100000, "cash_revision", 3).Err(); err != nil {
		t.Fatal(err)
	}
	if err := client.Set(ctx, "gogame:cash-carry:7:43:CNY",
		fmt.Sprintf(`{"token":%q,"tableKey":%q,"amount":20000,"revision":%d}`, binding.Token, binding.TableKey, binding.Revision),
		time.Minute).Err(); err != nil {
		t.Fatal(err)
	}
}

func seedBankerZeroPoolRound(svc *LotteryService, roundID string, binding *services.FinanceCarryBinding) *financeRound {
	round := &financeRound{
		RoundID: roundID, Agent: 7, GameID: 92058, Level: 1,
		Symbol: "test-bank", PoolSymbol: "test-bank_1", State: string(financeStateBetting),
		Bets: map[string]*financeBetSnapshot{
			"bettor": {BetID: "bettor", UserID: 42, CurrencyType: "CNY", Amount: "10.00", Accepted: true, Status: financeBetStatusActive, AreaID: "1"},
			"banker": {BetID: "banker", UserID: 43, CurrencyType: "CNY", Amount: "0.00", Accepted: true, Status: financeBetStatusActive, AreaID: "banker:10000", Carry: binding},
		},
		UpdatedAt: time.Now().Unix(),
	}
	svc.rounds[roundID] = round
	return round
}

func bankerZeroPoolSettleReq(round *financeRound, digest, settlementID, outcomeHash, reservationID string, bankerNet int64) *services.SettlementRequest {
	net := decimalFromCent(bankerNet)
	return &services.SettlementRequest{
		SettlementId: settlementID, RoundId: round.RoundID, GameId: 92058, Agent: 7, Level: 1,
		Mode: financeModeBankerNet, BetDigest: digest, ReservationId: reservationID, OutcomeHash: outcomeHash,
		Items: []*services.SettlementItem{
			{UserId: 42, CurrencyType: "CNY", BetAmount: "10.00", Payout: "0.00", Profit: "-10.00", Pump: "0.00", Record: `{"lose":true}`},
			{
				UserId: 43, CurrencyType: "CNY", BetAmount: net.Abs().StringFixed(2),
				Payout: net.Abs().Add(net).StringFixed(2), Profit: net.StringFixed(2), NetScore: net.StringFixed(2),
				Pump: "0.00", Carry: round.Bets["banker"].Carry, Record: `{"banker":true}`,
			},
		},
	}
}

func TestBankerNetNeedsPositivePoolFundingPredicate(t *testing.T) {
	old := config.CfgIns
	config.CfgIns = &config.Configs{Lock: &sync.RWMutex{}, Currency: &config.CurrencyMgr{Data: map[string]decimal.Decimal{"CNY": decimal.NewFromInt(1)}}}
	t.Cleanup(func() { config.CfgIns = old })

	binding := &services.FinanceCarryBinding{Token: "b", TableKey: "t", Revision: 1}
	needs, ok := bankerNetNeedsPositivePoolFunding(&services.SettlementRequest{Items: []*services.SettlementItem{
		{CurrencyType: "CNY", Payout: "0.00"},
		{CurrencyType: "CNY", Payout: "0.00", NetScore: "-2.00", Carry: binding},
	}})
	if !ok || needs {
		t.Fatalf("zero player payout + non-positive banker net must skip pool: needs=%v ok=%v", needs, ok)
	}
	needs, ok = bankerNetNeedsPositivePoolFunding(&services.SettlementRequest{Items: []*services.SettlementItem{
		{CurrencyType: "CNY", Payout: "0.00"},
		{CurrencyType: "CNY", Payout: "5.00", NetScore: "5.00", Carry: binding},
	}})
	if !ok || !needs {
		t.Fatalf("positive banker receivable must need pool: needs=%v ok=%v", needs, ok)
	}
	needs, ok = bankerNetNeedsPositivePoolFunding(&services.SettlementRequest{Items: []*services.SettlementItem{
		{CurrencyType: "CNY", Payout: "12.00"},
		{CurrencyType: "CNY", Payout: "0.00", NetScore: "-12.00", Carry: binding},
	}})
	if !ok || !needs {
		t.Fatalf("positive player payout must need pool: needs=%v ok=%v", needs, ok)
	}

	// Tiny original-currency banker credit must not vanish after FX truncate.
	config.CfgIns = &config.Configs{Lock: &sync.RWMutex{}, Currency: &config.CurrencyMgr{Data: map[string]decimal.Decimal{
		"CNY": decimal.NewFromInt(1),
		"XYZ": decimal.RequireFromString("0.001"),
	}}}
	needs, ok = bankerNetNeedsPositivePoolFunding(&services.SettlementRequest{Items: []*services.SettlementItem{
		{CurrencyType: "XYZ", Payout: "0.00"},
		{CurrencyType: "XYZ", Payout: "0.01", NetScore: "0.01", Carry: binding},
	}})
	if !ok || !needs {
		t.Fatalf("original 0.01 banker receivable must need pool even with tiny FX: needs=%v ok=%v", needs, ok)
	}
}

func TestBankerNetZeroPoolSettlementWithoutReservation(t *testing.T) {
	svc, _, client, _ := newBankerZeroPoolFixture(t)
	binding := &services.FinanceCarryBinding{Token: "banker-43", TableKey: "7:baccarat:123", Revision: 5}
	seedBankerZeroPoolPlayers(t, client, binding)
	round := seedBankerZeroPoolRound(svc, "bn-zp-no-res", binding)
	digest := svc.roundBetDigest(round)
	if err := svc.saveRoundLocked(round); err != nil {
		t.Fatal(err)
	}

	resp, err := svc.Settlement(context.Background(), bankerZeroPoolSettleReq(round, digest, "settle-bn-no-res", "lose-hash", "", -200))
	if err != nil || resp.Code != services.ErrorCode_OK || resp.State != string(financeStateSettled) {
		t.Fatalf("zero-pool without reservation: %+v err=%v", resp, err)
	}
	got := svc.rounds[round.RoundID]
	if got == nil || got.State != string(financeStateSettled) || got.Settlement == nil || got.Settlement.Status != financeSettlementStatusCompleted {
		t.Fatalf("round not settled: %+v", got)
	}
	if got.Settlement.Reservation != "" {
		t.Fatalf("zero-pool path must leave settlement reservation empty: %q", got.Settlement.Reservation)
	}
	if bal, _ := client.HGet(context.Background(), "player_42", "currency").Int64(); bal != 99000 {
		t.Fatalf("losing bettor credited: %d", bal)
	}
	if bal, _ := client.HGet(context.Background(), "player_43", "currency").Int64(); bal != 99800 {
		t.Fatalf("banker net not applied: %d", bal)
	}
}

func TestBankerNetZeroPoolMismatchedReservationDefersExpire(t *testing.T) {
	svc, rd, client, mr := newBankerZeroPoolFixture(t)
	binding := &services.FinanceCarryBinding{Token: "banker-43", TableKey: "7:baccarat:123", Revision: 5}
	seedBankerZeroPoolPlayers(t, client, binding)
	round := seedBankerZeroPoolRound(svc, "bn-zp-defer", binding)
	digest := svc.roundBetDigest(round)

	reserved := decimal.NewFromInt(100)
	oldID := "old-win-reservation"
	round.State = string(financeStateReserved)
	round.Reservation = &financeReservation{
		ReservationID: oldID, BetDigest: digest, OutcomeHash: "win-hash",
		TotalPayoutCNY: reserved.String(), Status: string(financeStateReserved),
		ExpiresAt: time.Now().Add(30 * time.Second).Unix(),
	}
	if err := rd.SeedReservationLedgerActive(7, "test-bank_1", reserved, oldID, round.RoundID); err != nil {
		t.Fatal(err)
	}
	if err := client.ZAdd(context.Background(), "agent_reserved_data", redis.Z{Member: "7_test-bank_1", Score: 100}).Err(); err != nil {
		t.Fatal(err)
	}
	if err := svc.saveRoundLocked(round); err != nil {
		t.Fatal(err)
	}
	qBefore := rd.GetAgentReserved(7, "test-bank_1")
	if !qBefore.Equal(reserved) {
		t.Fatalf("Q after seed=%s", qBefore)
	}

	resp, err := svc.Settlement(context.Background(), bankerZeroPoolSettleReq(round, digest, "settle-bn-defer", "lose-hash", "", -200))
	if err != nil || resp.Code != services.ErrorCode_OK || resp.State != string(financeStateSettled) {
		t.Fatalf("zero-pool with mismatched reservation: %+v err=%v", resp, err)
	}
	got := svc.rounds[round.RoundID]
	if got.State != string(financeStateSettled) || got.Settlement == nil || got.Settlement.Status != financeSettlementStatusCompleted {
		t.Fatalf("expected SETTLED proof: %+v", got)
	}
	if got.Reservation == nil || got.Reservation.ReservationID != oldID ||
		got.Reservation.Status != string(financeStateReserved) || got.Settlement.ReleaseDone ||
		got.Settlement.Reservation != "" {
		t.Fatalf("old reservation must remain RESERVED for expire: res=%+v settlement=%+v", got.Reservation, got.Settlement)
	}
	if !rd.GetAgentReserved(7, "test-bank_1").Equal(qBefore) {
		t.Fatalf("settle must not release Q early: before=%s after=%s", qBefore, rd.GetAgentReserved(7, "test-bank_1"))
	}
	raw, _ := rd.GetReservationLedgerRaw(oldID)
	if dao.ParseReservationLedgerStatus(raw) != dao.ReservationLedgerActive {
		t.Fatalf("ledger must stay ACTIVE until expire: %q", raw)
	}

	mr.FastForward(31 * time.Second)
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
	if got.Settlement == nil || got.Settlement.SettlementID != "settle-bn-defer" {
		t.Fatalf("expire must keep settlement proof: %+v", got.Settlement)
	}
	if got.Reservation == nil || got.Reservation.Status != string(financeStateExpired) ||
		got.Reservation.ReleaseReason != reservationReleaseReasonExpire {
		t.Fatalf("reservation must be EXPIRED after scan: %+v", got.Reservation)
	}
	if !rd.GetAgentReserved(7, "test-bank_1").IsZero() {
		t.Fatalf("Q must return to zero after one expire release: %s", rd.GetAgentReserved(7, "test-bank_1"))
	}
	raw, _ = rd.GetReservationLedgerRaw(oldID)
	if dao.ParseReservationLedgerStatus(raw) != dao.ReservationLedgerReleased {
		t.Fatalf("ledger must be RELEASED once: %q", raw)
	}
}

func TestBankerNetPositiveBankerReceivableRequiresReservation(t *testing.T) {
	svc, _, client, _ := newBankerZeroPoolFixture(t)
	binding := &services.FinanceCarryBinding{Token: "banker-43", TableKey: "7:baccarat:123", Revision: 5}
	seedBankerZeroPoolPlayers(t, client, binding)
	round := seedBankerZeroPoolRound(svc, "bn-zp-need-res", binding)
	digest := svc.roundBetDigest(round)
	if err := svc.saveRoundLocked(round); err != nil {
		t.Fatal(err)
	}

	resp, err := svc.Settlement(context.Background(), bankerZeroPoolSettleReq(round, digest, "settle-bn-need-res", "win-hash", "", 500))
	if err != nil {
		t.Fatalf("err=%v", err)
	}
	if resp.Code == services.ErrorCode_OK {
		t.Fatalf("positive banker net must require matching reservation: %+v", resp)
	}
	if round.State != string(financeStateBetting) {
		t.Fatalf("rejected settle must leave BETTING: %s", round.State)
	}
}

func TestBankerNetZeroPoolSettlementReplayIdempotent(t *testing.T) {
	svc, rd, client, _ := newBankerZeroPoolFixture(t)
	binding := &services.FinanceCarryBinding{Token: "banker-43", TableKey: "7:baccarat:123", Revision: 5}
	seedBankerZeroPoolPlayers(t, client, binding)
	round := seedBankerZeroPoolRound(svc, "bn-zp-replay", binding)
	digest := svc.roundBetDigest(round)

	reserved := decimal.NewFromInt(100)
	oldID := "old-win-replay"
	round.State = string(financeStateReserved)
	round.Reservation = &financeReservation{
		ReservationID: oldID, BetDigest: digest, OutcomeHash: "win-hash",
		TotalPayoutCNY: reserved.String(), Status: string(financeStateReserved),
		ExpiresAt: time.Now().Add(time.Minute).Unix(),
	}
	if err := rd.SeedReservationLedgerActive(7, "test-bank_1", reserved, oldID, round.RoundID); err != nil {
		t.Fatal(err)
	}
	if err := client.ZAdd(context.Background(), "agent_reserved_data", redis.Z{Member: "7_test-bank_1", Score: 100}).Err(); err != nil {
		t.Fatal(err)
	}
	if err := svc.saveRoundLocked(round); err != nil {
		t.Fatal(err)
	}

	req := bankerZeroPoolSettleReq(round, digest, "settle-bn-replay", "lose-hash", "", -200)
	balBettorBefore, _ := client.HGet(context.Background(), "player_42", "currency").Int64()
	balBankerBefore, _ := client.HGet(context.Background(), "player_43", "currency").Int64()
	first, err := svc.Settlement(context.Background(), req)
	if err != nil || first.Code != services.ErrorCode_OK {
		t.Fatalf("first settle: %+v err=%v", first, err)
	}
	qAfterFirst := rd.GetAgentReserved(7, "test-bank_1")
	balBettorAfter, _ := client.HGet(context.Background(), "player_42", "currency").Int64()
	balBankerAfter, _ := client.HGet(context.Background(), "player_43", "currency").Int64()
	if balBettorAfter != balBettorBefore {
		t.Fatalf("zero payout must not credit bettor: before=%d after=%d", balBettorBefore, balBettorAfter)
	}
	if balBankerAfter != balBankerBefore-200 {
		t.Fatalf("banker net once: before=%d after=%d", balBankerBefore, balBankerAfter)
	}

	second, err := svc.Settlement(context.Background(), req)
	if err != nil || second.Code != services.ErrorCode_OK || second.State != string(financeStateSettled) {
		t.Fatalf("replay settle: %+v err=%v", second, err)
	}
	balBankerReplay, _ := client.HGet(context.Background(), "player_43", "currency").Int64()
	if balBankerReplay != balBankerAfter {
		t.Fatalf("replay applied banker net again: %d -> %d", balBankerAfter, balBankerReplay)
	}
	if !rd.GetAgentReserved(7, "test-bank_1").Equal(qAfterFirst) {
		t.Fatalf("replay released reservation early: %s", rd.GetAgentReserved(7, "test-bank_1"))
	}
	got := svc.rounds[round.RoundID]
	if got.Reservation == nil || got.Reservation.Status != string(financeStateReserved) {
		t.Fatalf("replay must keep deferred reservation: %+v", got.Reservation)
	}
}

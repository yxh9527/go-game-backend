package unified

import (
	"app/config"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"
	"github.com/shopspring/decimal"
	"lottery/dao"
	"micro_service/services"
	"strings"
	"sync"
	"testing"
	"time"
)

type scratchFixture struct {
	svc           *LotteryService
	rd            *dao.RedisDao
	client        *redis.Client
	input         scratchInput
	mirrorFailure bool
	mirrors       []*scratchTicket
	sold          map[string]bool
	t             *testing.T
}

func newScratchFixture(t *testing.T) *scratchFixture {
	t.Helper()
	mr := miniredis.RunT(t)
	client := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	t.Cleanup(func() { client.Close() })
	f := &scratchFixture{rd: dao.NewFinanceRedis(client), client: client, t: t, input: scratchInput{ScratchScope: dao.ScratchScope{Agent: 7, GameID: 91061, UserID: 42, Currency: "CNY"}, Level: 1, RoomID: 61010026, GameRoomID: 62010026, RoomType: 61, Kind: "ggl1"}}
	old := config.CfgIns
	config.CfgIns = &config.Configs{Lock: &sync.RWMutex{}, Currency: &config.CurrencyMgr{Data: map[string]decimal.Decimal{"CNY": decimal.NewFromInt(1)}}, Pool: &config.PoolMgr{Default: map[string]*config.Pool{"test-scratch": {Symbol: "test-scratch", GameId: 91061, Pool: map[int32]*config.PoolItem{1: {Base: decimal.NewFromInt(1000000)}}}}, Agent: map[string]*config.Pool{}}}
	t.Cleanup(func() { config.CfgIns = old })
	f.svc = &LotteryService{rds: f.rd, roundLock: &sync.RWMutex{}, rounds: map[string]*financeRound{}, testSkipPoolSideEffects: true}
	f.svc.testResolveRuntime = func(agent, game, level uint32) (*roundRuntime, services.ErrorCode) {
		if agent != 7 || game != 91061 || level != 1 {
			return nil, services.ErrorCode_PARAMS_INVALID
		}
		return &roundRuntime{AgentID: 7, GameID: 91061, Level: 1, Symbol: "test-scratch", PoolSymbol: "test-scratch_1", RoomType: 61}, services.ErrorCode_OK
	}
	// Scratch fixtures have no Redis pool cache; keep NATURAL affordable unless a test overrides.
	f.svc.testCanAffordRoundNetPayout = func(uint32, uint32, *roundRuntime, decimal.Decimal, decimal.Decimal) bool {
		return true
	}
	f.svc.testScratchMirror = func(r *financeRound) error {
		if f.mirrorFailure {
			return errors.New("mysql unavailable")
		}
		raw, _ := json.Marshal(r.Scratch)
		copy := &scratchTicket{}
		json.Unmarshal(raw, copy)
		f.mirrors = append(f.mirrors, copy)
		if f.sold == nil {
			f.sold = map[string]bool{}
		}
		f.sold[fmt.Sprintf("%d:%d:%s", r.Agent, r.GameID, r.Scratch.Serial)] = true
		return nil
	}
	f.svc.testScratchSold = func(_ context.Context, scope dao.ScratchScope, serials []string) (map[string]bool, error) {
		result := map[string]bool{}
		for _, serial := range serials {
			result[serial] = f.sold[scope.Market()+":"+serial]
		}
		return result, nil
	}
	for _, uid := range []uint32{42, 43} {
		if err := client.HSet(context.Background(), fmt.Sprintf("player_%d", uid), "id", uid, "agent_id", 7, "currency_type", "CNY", "currency", 100000, "cash_revision", 0).Err(); err != nil {
			t.Fatal(err)
		}
	}
	return f
}
func (f *scratchFixture) call(op string, input scratchInput) (map[string]any, *services.ScratchActionResponse) {
	f.t.Helper()
	raw, _ := json.Marshal(input)
	response, err := f.svc.ScratchAction(context.Background(), &services.ScratchActionRequest{Operation: op, Payload: string(raw)})
	if err != nil {
		f.t.Fatal(err)
	}
	var value map[string]any
	if response.Payload != "" && json.Unmarshal([]byte(response.Payload), &value) != nil {
		f.t.Fatal("invalid response JSON")
	}
	return value, response
}
func (f *scratchFixture) balance(uid uint32) int64 {
	f.t.Helper()
	value, err := f.client.HGet(context.Background(), fmt.Sprintf("player_%d", uid), "currency").Int64()
	if err != nil {
		f.t.Fatal(err)
	}
	return value
}
func (f *scratchFixture) purchase(book bool) (scratchInput, string) {
	f.t.Helper()
	input := f.input
	op := "allocate"
	if book {
		op = "search"
		input.SearchType = "BOOK_TAIL"
		input.BookTail = "789"
	}
	data, response := f.call(op, input)
	if !response.Success {
		f.t.Fatalf("offer: %+v", response)
	}
	ref := data["matchedSerials"].([]any)[0].(string)
	offers, err := f.rd.ScratchOfferMap(f.input.ScratchScope)
	if err != nil {
		f.t.Fatal(err)
	}
	serials := offers[ref].Serials
	input = f.input
	input.RequestID = "purchase-" + ref
	input.Face = 100
	input.PurchaseMode = "RANDOM_SINGLE"
	if book {
		input.PurchaseMode = "FULL_BOOK"
	}
	input.Refs = []string{ref}
	return input, serials[0]
}

func scratchRevealMask(hitCount int) []int {
	mask := make([]int, 20)
	for i := range mask {
		mask[i] = 2
		if i < hitCount {
			mask[i] = 1
		}
	}
	return mask
}

const scratchTestReelVersion = "0123456789012345678901234567890123456789012345678901234567890123"

// revealCandidates builds NATURAL(+optional WIN)+LOSE plans for one owned serial.
func (f *scratchFixture) revealCandidates(serial string, naturalHits, loseHits int, withWin bool) []scratchCandidate {
	f.t.Helper()
	makeCandidate := func(id, mode string, hits int) scratchCandidate {
		return scratchCandidate{
			ID:   id,
			Mode: mode,
			Tickets: []scratchPlan{{
				Serial: serial, RoundID: "ignored-" + id, Mask: scratchRevealMask(hits), ReelVersion: scratchTestReelVersion,
			}},
		}
	}
	out := []scratchCandidate{
		makeCandidate("NATURAL", "NATURAL", naturalHits),
		makeCandidate("PLAYER_LOSE", "PLAYER_LOSE", loseHits),
	}
	if withWin {
		out = append(out, makeCandidate("PLAYER_WIN", "PLAYER_WIN", 4))
	}
	return out
}

func (f *scratchFixture) revealInput(serial string) scratchInput {
	f.t.Helper()
	claim := f.input
	claim.Serial = serial
	// Default: NATURAL wins 2x (3 hits → odds 200), LOSE is 0.
	claim.Candidates = f.revealCandidates(serial, 3, 0, false)
	return claim
}
func TestScratchPaidTicketLifecycleIsPrivatePersistentAndIdempotent(t *testing.T) {
	f := newScratchFixture(t)
	input, serial := f.purchase(false)
	data, response := f.call("issue", input)
	if !response.Success {
		t.Fatalf("purchase: %+v", response)
	}
	if f.balance(42) != 99900 || len(data["newTickets"].([]any)) != 1 {
		t.Fatal("purchase did not debit exactly once")
	}
	public := data["newTickets"].([]any)[0].(map[string]any)
	if public["huMask"] != nil || public["winAmount"] != nil {
		t.Fatal("unrevealed ticket leaked prize")
	}
	_, response = f.call("issue", input)
	if !response.Success || f.balance(42) != 99900 || len(f.mirrors) != 1 {
		t.Fatal("purchase replay charged or mirrored twice")
	}
	id, _ := f.rd.ScratchSerialRound(input.ScratchScope, serial)
	round := f.svc.rounds[id]
	round.Reservation.ExpiresAt = time.Now().Unix() - 10
	if f.svc.expireRoundIfNeededLocked(round) || round.State != "RESERVED" {
		t.Fatal("paid unclaimed liability expired")
	}
	round.Reservation.ExpiresAt = 0
	wrong := f.revealInput(serial)
	wrong.UserID = 43
	_, response = f.call("reveal", wrong)
	if response.Success || f.balance(43) != 100000 {
		t.Fatal("another user claimed a ticket")
	}
	// Reconstruct the handler after sale, using only persisted Redis state.
	old := f.svc
	f.svc = &LotteryService{rds: f.rd, roundLock: &sync.RWMutex{}, rounds: map[string]*financeRound{}, testSkipPoolSideEffects: true, testResolveRuntime: old.testResolveRuntime, testScratchMirror: old.testScratchMirror, testScratchSold: old.testScratchSold, testCanAffordRoundNetPayout: old.testCanAffordRoundNetPayout, testScratchPoolDecision: old.testScratchPoolDecision}
	state, response := f.call("state", f.input)
	if !response.Success || len(state["pendingTickets"].([]any)) != 1 {
		t.Fatal("paid ticket did not survive handler reconstruction")
	}
	claim := f.revealInput(serial)
	data, response = f.call("reveal", claim)
	if !response.Success {
		t.Fatalf("claim: %+v", response)
	}
	if data["faceValue"] != float64(100) || data["winAmount"] != float64(200) || f.balance(42) != 100100 {
		t.Fatalf("claim result %v balance %d", data, f.balance(42))
	}
	id, _ = f.rd.ScratchSerialRound(input.ScratchScope, serial)
	if locked := f.svc.rounds[id]; locked == nil || locked.Scratch == nil || locked.Scratch.OutcomePending {
		t.Fatal("reveal did not lock outcome")
	}
	_, response = f.call("reveal", claim)
	if !response.Success || f.balance(42) != 100100 {
		t.Fatal("claim replay credited twice")
	}
	totals, _ := f.rd.ScratchTotals(f.input.ScratchScope)
	if totals["GGL1"] != 200 {
		t.Fatal("replay changed accumulated prize")
	}
	if !f.rd.GetAgentReserved(7, "test-scratch_1").IsZero() {
		t.Fatal("reservation was not released")
	}
	state, response = f.call("state", f.input)
	if !response.Success || len(state["pendingTickets"].([]any)) != 0 {
		t.Fatal("claimed ticket still pending")
	}
	if keys := f.client.Keys(context.Background(), "gogame:scratch:history*").Val(); len(keys) != 0 {
		t.Fatal("claim created a Redis history copy", keys)
	}
	_, response = f.call("history", f.input)
	if response.Success || response.Reason != "INVALID_OPERATION" {
		t.Fatal("old Redis history RPC is still available", response)
	}
	if len(f.mirrors) != 2 || !f.mirrors[1].Claimed {
		t.Fatal("claimed ownership was not mirrored")
	}
}

func TestFirstScratchPurchaseStillChecksTicketOwnershipStorageBeforeDebit(t *testing.T) {
	f := newScratchFixture(t)
	input, serial := f.purchase(false)
	f.svc.testScratchMirror = nil
	before := f.balance(42)
	_, err := f.svc.issueScratch(context.Background(), input, &roundRuntime{AgentID: 7, GameID: 91061, Level: 1, Symbol: "test-scratch", PoolSymbol: "test-scratch_1", RoomType: 61})
	if err == nil || !strings.Contains(err.Error(), "scratch ownership database unavailable") {
		t.Fatal("new purchase did not check original ticket ownership storage", err)
	}
	_, response := f.call("issue", input)
	if response.Success || f.balance(42) != before || len(f.svc.rounds) != 0 {
		t.Fatal("unavailable SQL accepted a fresh purchase", response)
	}
	if _, err := f.rd.ScratchReceipt(input.ScratchScope, input.RequestID); err != redis.Nil {
		t.Fatal("rejected purchase persisted a receipt", err)
	}
	if _, err := f.rd.ScratchSerialRound(input.ScratchScope, serial); err != redis.Nil {
		t.Fatal("rejected purchase acquired ticket ownership", err)
	}
}

func TestOriginalScratchReceiptIsReturnedBeforeNewPurchaseReportingGate(t *testing.T) {
	f := newScratchFixture(t)
	input, serial := f.purchase(false)
	first, response := f.call("issue", input)
	if !response.Success {
		t.Fatal(response)
	}
	balance := f.balance(42)
	f.svc.testScratchMirror = nil
	repeated, response := f.call("issue", input)
	if !response.Success || f.balance(42) != balance {
		t.Fatal("reporting outage invalidated an original paid receipt", response)
	}
	one, _ := json.Marshal(first["newTickets"])
	two, _ := json.Marshal(repeated["newTickets"])
	if string(one) != string(two) {
		t.Fatal("retry changed sold tickets")
	}
	owner, err := f.rd.ScratchSerialRound(input.ScratchScope, serial)
	if err != nil || owner == "" {
		t.Fatal(owner, err)
	}
}
func TestPaidScratchTicketCannotBeMutatedByOrdinaryFinanceRPCs(t *testing.T) {
	f := newScratchFixture(t)
	input, serial := f.purchase(false)
	if _, response := f.call("issue", input); !response.Success {
		t.Fatal(response)
	}
	id, _ := f.rd.ScratchSerialRound(input.ScratchScope, serial)
	round := f.svc.rounds[id]
	before, _ := f.client.HGet(context.Background(), "lottery_finance_rounds", id).Result()
	reserved := f.rd.GetAgentReserved(7, "test-scratch_1")
	ctx := context.Background()
	bet, err := f.svc.Bet(ctx, &services.BetRequest{RequestId: "extra", RoundId: id, Agent: 7, GameId: 91061, Level: 1,
		Items: []*services.BetItem{{BetId: "extra", UserId: 42, CurrencyType: "CNY", Amount: "1.00"}}})
	if err != nil || bet.Code == services.ErrorCode_OK {
		t.Fatal("ordinary Bet changed an owned ticket", bet, err)
	}
	prepay, err := f.svc.PrePay(ctx, &services.PrePayRequest{RequestId: "extra", RoundId: id, Agent: 7, GameId: 91061, Level: 1,
		BetDigest: round.Scratch.Digest, OutcomeHash: round.Scratch.OutcomeHash,
		Items: []*services.PrePayItem{{UserId: 42, CurrencyType: "CNY", Payout: "2.00"}}})
	if err != nil || prepay.Code == services.ErrorCode_OK {
		t.Fatal("ordinary PrePay changed an owned ticket", prepay, err)
	}
	renew, err := f.svc.RenewReservation(ctx, &services.RenewReservationRequest{RequestId: "extra", RoundId: id, Agent: 7, GameId: 91061, Level: 1,
		ReservationId: round.Reservation.ReservationID, ExtendSeconds: 300})
	if err != nil || renew.Code == services.ErrorCode_OK {
		t.Fatal("ordinary renewal changed an owned ticket", renew, err)
	}
	cancel, err := f.svc.CancelBet(ctx, &services.CancelBetRequest{RequestId: "extra", RoundId: id, Agent: 7, GameId: 91061, Level: 1,
		UserId: 42, CurrencyType: "CNY"})
	if err != nil || cancel.Code == services.ErrorCode_OK {
		t.Fatal("ordinary cancellation refunded an owned ticket", cancel, err)
	}
	after, _ := f.client.HGet(ctx, "lottery_finance_rounds", id).Result()
	if before != after || f.balance(42) != 99900 || !reserved.Equal(f.rd.GetAgentReserved(7, "test-scratch_1")) {
		t.Fatal("rejected mutation changed ownership, funds, or pool reservation")
	}
	claim := f.revealInput(serial)
	if _, response := f.call("reveal", claim); !response.Success || f.balance(42) != 100100 {
		t.Fatal("rejected mutation blocked original prize", response)
	}
}

func TestScratchWholeBookPurchaseIsAtomicAndMirrorFailureKeepsOwnership(t *testing.T) {
	f := newScratchFixture(t)
	input, serial := f.purchase(true)
	f.mirrorFailure = true
	_, response := f.call("issue", input)
	if response.Success || f.balance(42) != 98000 {
		t.Fatalf("expected committed ownership with mirror failure: %+v", response)
	}
	ids, _ := f.rd.ScratchPending(input.ScratchScope)
	if len(ids) != 20 {
		t.Fatal("paid book disappeared after mysql error")
	}
	f.mirrorFailure = false
	_, response = f.call("issue", input)
	if !response.Success || f.balance(42) != 98000 || len(f.mirrors) != 20 {
		t.Fatal("mirror recovery redrew or recharged the book")
	}
	changed := input
	changed.Face = 200
	_, response = f.call("issue", changed)
	if response.Success || f.balance(42) != 98000 {
		t.Fatal("same purchase ID accepted changed face value")
	}
	claim := f.revealInput(serial)
	f.mirrorFailure = true
	_, response = f.call("reveal", claim)
	if response.Success || f.balance(42) != 98200 {
		t.Fatal("prize not committed exactly once before mirror error")
	}
	f.mirrorFailure = false
	_, response = f.call("reveal", claim)
	if !response.Success || f.balance(42) != 98200 {
		t.Fatal("claim mirror recovery changed money")
	}
}
func TestScratchSalePreflightDoesNotSpendReservedSeatChipsOrPartiallySell(t *testing.T) {
	f := newScratchFixture(t)
	input, _ := f.purchase(true)
	f.client.Set(context.Background(), "gogame:cash-carry:7:42:CNY", `{"token":"seat","tableKey":"7:holdem:1","revision":1,"amount":99000}`, time.Minute)
	_, response := f.call("issue", input)
	if response.Success || f.balance(42) != 100000 {
		t.Fatal("scratch spent seat-reserved balance")
	}
	ids, _ := f.rd.ScratchPending(input.ScratchScope)
	if len(ids) != 0 {
		t.Fatal("failed purchase installed partial tickets")
	}
	f.client.Del(context.Background(), "gogame:cash-carry:7:42:CNY")
	offers, err := f.rd.ScratchOfferMap(input.ScratchScope)
	if err != nil {
		t.Fatal(err)
	}
	serials := offers[input.Refs[0]].Serials
	last := serials[len(serials)-1]
	f.client.Set(context.Background(), "gogame:scratch:sold:"+input.ScratchScope.Market()+":"+last, "other-owner", 0)
	_, response = f.call("issue", input)
	if response.Success || f.balance(42) != 100000 {
		t.Fatal("last sold ticket caused partial debit")
	}
}

func TestScratchManualWholeRefundClosesTheTicketWithoutASecondClaim(t *testing.T) {
	f := newScratchFixture(t)
	input, serial := f.purchase(false)
	_, response := f.call("issue", input)
	if !response.Success {
		t.Fatal(response)
	}
	id, _ := f.rd.ScratchSerialRound(input.ScratchScope, serial)
	round := f.svc.rounds[id]
	ticket := round.Scratch
	req := &services.SettlementRequest{SettlementId: "scratch:" + id + ":void", RoundId: id, GameId: round.GameID, Agent: round.Agent, Level: round.Level, ReservationId: round.Reservation.ReservationID, BetDigest: ticket.Digest, OutcomeHash: ticket.OutcomeHash, Mode: financeModeVoidRefund,
		Items: []*services.SettlementItem{{UserId: 42, CurrencyType: "CNY", BetAmount: "1.00", Payout: "1.00", Profit: "0.00", Pump: "0.00", Record: ticket.Record}}}
	refund, err := f.svc.Settlement(context.Background(), req)
	if err != nil || refund.Code != services.ErrorCode_OK || f.balance(42) != 100000 {
		t.Fatalf("refund: %+v %v", refund, err)
	}
	_, response = f.call("state", f.input)
	if !response.Success {
		t.Fatal(response)
	}
	ids, _ := f.rd.ScratchPending(f.input.ScratchScope)
	if len(ids) != 0 {
		t.Fatal("refunded ticket still pending")
	}
	claim := f.revealInput(serial)
	_, response = f.call("reveal", claim)
	if response.Success || f.balance(42) != 100000 {
		t.Fatal("refunded ticket paid again")
	}
	if !f.rd.GetAgentReserved(7, "test-scratch_1").IsZero() {
		t.Fatal("refund left prize reserved")
	}
}

func TestScratchRequiresOwnershipButTemporarilyAllowsInsufficientPool(t *testing.T) {
	f := newScratchFixture(t)
	input, _ := f.purchase(true)
	mirror := f.svc.testScratchMirror
	f.svc.testScratchMirror = nil
	_, response := f.call("issue", input)
	if response.Success || f.balance(42) != 100000 {
		t.Fatal("purchase charged before ownership schema was ready")
	}
	f.svc.testScratchMirror = mirror
	config.CfgIns.Pool.Default["test-scratch"].Pool[1].Base = decimal.Zero
	// Purchase no longer reserves prize liability, so a tight pool must still sell tickets.
	f.svc.testCanAffordRoundNetPayout = func(_ uint32, _ uint32, _ *roundRuntime, bet, payout decimal.Decimal) bool {
		return !payout.Sub(bet).IsPositive()
	}
	_, response = f.call("issue", input)
	if !response.Success || f.balance(42) != 98000 {
		t.Fatalf("low pool must not block an atomic book purchase: response=%+v balance=%d", response, f.balance(42))
	}
	ids, _ := f.rd.ScratchPending(input.ScratchScope)
	if len(ids) != 20 {
		t.Fatal("successful purchase must preserve ticket ownership")
	}
	batchID, index, ok := scratchInventoryIdentity(ids[0])
	batch, err := f.rd.ReadScratchInventory(context.Background(), input.ScratchScope, batchID)
	if !ok || err != nil {
		t.Fatal("missing compact batch", err)
	}
	round, err := f.svc.scratchInventoryRound(input.ScratchScope, batch, index)
	if err != nil || round == nil || !round.Scratch.OutcomePending || f.client.HLen(context.Background(), financeRoundHash).Val() != 0 {
		t.Fatal("purchase must leave outcome pending")
	}
	if !f.rd.GetAgentReserved(7, "test-scratch_1").IsZero() {
		t.Fatal("purchase reserved prize liability")
	}
}

func TestScratchRevealForceLoseWhenPoolDecisionFails(t *testing.T) {
	f := newScratchFixture(t)
	input, serial := f.purchase(false)
	data, response := f.call("issue", input)
	if !response.Success || f.balance(42) != 99900 {
		t.Fatalf("purchase failed: %+v", response)
	}
	if len(data["newTickets"].([]any)) != 1 {
		t.Fatal("expected one pending ticket")
	}
	id, err := f.rd.ScratchSerialRound(input.ScratchScope, serial)
	if err != nil {
		t.Fatal(err)
	}
	if !f.svc.rounds[id].Scratch.OutcomePending {
		t.Fatal("purchase locked outcome early")
	}
	loseMask := scratchRevealMask(0)
	f.svc.testScratchPoolDecision = func(context.Context, *services.GetPoolControlDecisionRequest) (*services.GetPoolControlDecisionResponse, error) {
		return nil, errors.New("pool decision unavailable")
	}
	claim := f.revealInput(serial)
	revealed, response := f.call("reveal", claim)
	if !response.Success {
		t.Fatalf("reveal after force-lose failed: %+v", response)
	}
	rawMask, _ := json.Marshal(revealed["huMask"])
	wantMask, _ := json.Marshal(loseMask)
	if string(rawMask) != string(wantMask) {
		t.Fatalf("reveal mask: got %s want %s", rawMask, wantMask)
	}
	if revealed["winAmount"] != float64(0) || f.balance(42) != 99900 {
		t.Fatalf("force-lose should keep stake: %v balance=%d", revealed, f.balance(42))
	}
	round := f.svc.rounds[id]
	if round.Scratch.OutcomePending || !strings.Contains(round.Scratch.DecisionID, "force-lose") {
		t.Fatalf("expected force-lose decision, pending=%v id=%q", round.Scratch.OutcomePending, round.Scratch.DecisionID)
	}
}

func TestScratchRevealForceLoseWhenPoolDecisionReturnsUnknownCandidate(t *testing.T) {
	f := newScratchFixture(t)
	input, serial := f.purchase(false)
	if _, response := f.call("issue", input); !response.Success {
		t.Fatal(response)
	}
	f.svc.testScratchPoolDecision = func(context.Context, *services.GetPoolControlDecisionRequest) (*services.GetPoolControlDecisionResponse, error) {
		return &services.GetPoolControlDecisionResponse{
			Code:                services.ErrorCode_OK,
			SelectedCandidateId: "invented",
			Mode:                "NATURAL",
			DecisionId:          "bad-decision",
			MaxPayout:           "99.00",
		}, nil
	}
	claim := f.revealInput(serial)
	revealed, response := f.call("reveal", claim)
	if !response.Success {
		t.Fatalf("unknown candidate should force lose reveal: %+v", response)
	}
	if revealed["winAmount"] != float64(0) || f.balance(42) != 99900 {
		t.Fatalf("expected unpaid lose, got %v balance=%d", revealed, f.balance(42))
	}
	id, _ := f.rd.ScratchSerialRound(input.ScratchScope, serial)
	round := f.svc.rounds[id]
	if round.Scratch.Win != 0 || !strings.Contains(round.Scratch.DecisionID, "force-lose") {
		t.Fatalf("expected force-lose ticket, win=%d decisionId=%q", round.Scratch.Win, round.Scratch.DecisionID)
	}
}

func TestScratchRevealForceLoseWhenPoolDecisionCodeNotOK(t *testing.T) {
	f := newScratchFixture(t)
	input, serial := f.purchase(false)
	if _, response := f.call("issue", input); !response.Success {
		t.Fatal(response)
	}
	f.svc.testScratchPoolDecision = func(context.Context, *services.GetPoolControlDecisionRequest) (*services.GetPoolControlDecisionResponse, error) {
		return &services.GetPoolControlDecisionResponse{Code: services.ErrorCode_SYSTEM_ERROR, Reason: "INVALID_REQUEST"}, nil
	}
	claim := f.revealInput(serial)
	revealed, response := f.call("reveal", claim)
	if !response.Success {
		t.Fatalf("non-OK decision should force lose reveal: %+v", response)
	}
	if revealed["winAmount"] != float64(0) {
		t.Fatalf("expected lose, got %v", revealed)
	}
	id, _ := f.rd.ScratchSerialRound(input.ScratchScope, serial)
	round := f.svc.rounds[id]
	if round.Scratch.Win != 0 || !strings.Contains(round.Scratch.DecisionID, "force-lose") {
		t.Fatalf("expected force-lose ticket, win=%d decisionId=%q", round.Scratch.Win, round.Scratch.DecisionID)
	}
}

func TestScratchRevealAffordableNaturalPaysAndTightPoolForcesLose(t *testing.T) {
	f := newScratchFixture(t)
	input, serial := f.purchase(false)
	if _, response := f.call("issue", input); !response.Success {
		t.Fatal(response)
	}
	affordable := true
	f.svc.testScratchPoolDecision = nil
	f.svc.testCanAffordRoundNetPayout = func(_ uint32, _ uint32, _ *roundRuntime, bet, payout decimal.Decimal) bool {
		if !affordable {
			return !payout.Sub(bet).IsPositive()
		}
		return true
	}
	winReveal, response := f.call("reveal", f.revealInput(serial))
	if !response.Success || winReveal["winAmount"] != float64(200) || f.balance(42) != 100100 {
		t.Fatalf("affordable reveal should pay natural: %+v balance=%d", winReveal, f.balance(42))
	}

	second, serial2 := f.purchase(false)
	if _, response = f.call("issue", second); !response.Success {
		t.Fatal(response)
	}
	affordable = false
	loseReveal, response := f.call("reveal", f.revealInput(serial2))
	if !response.Success || loseReveal["winAmount"] != float64(0) || f.balance(42) != 100000 {
		t.Fatalf("tight pool reveal must lose without refund: %+v balance=%d", loseReveal, f.balance(42))
	}
}

func TestScratchBatchRevealJudgesEachTicketIndependently(t *testing.T) {
	f := newScratchFixture(t)
	firstInput, serial1 := f.purchase(false)
	if _, response := f.call("issue", firstInput); !response.Success {
		t.Fatal(response)
	}
	secondInput, serial2 := f.purchase(false)
	if _, response := f.call("issue", secondInput); !response.Success {
		t.Fatal(response)
	}
	if f.balance(42) != 99800 {
		t.Fatalf("expected two face debits, balance=%d", f.balance(42))
	}
	decisions := 0
	f.svc.testScratchPoolDecision = func(_ context.Context, req *services.GetPoolControlDecisionRequest) (*services.GetPoolControlDecisionResponse, error) {
		decisions++
		selected := "NATURAL"
		if decisions > 1 {
			selected = "PLAYER_LOSE"
		}
		var payout string
		for _, candidate := range req.Candidates {
			if candidate.Id == selected {
				payout = candidate.Payout
				break
			}
		}
		return &services.GetPoolControlDecisionResponse{
			Code: services.ErrorCode_OK, SelectedCandidateId: selected, Mode: selected,
			DecisionId: fmt.Sprintf("decision-%d", decisions), MaxPayout: payout,
		}, nil
	}
	one, response := f.call("reveal", f.revealInput(serial1))
	if !response.Success || one["winAmount"] != float64(200) {
		t.Fatalf("first reveal should win: %+v", one)
	}
	two, response := f.call("reveal", f.revealInput(serial2))
	if !response.Success || two["winAmount"] != float64(0) {
		t.Fatalf("second reveal should lose independently: %+v", two)
	}
	// 100000 - 100 - 100 + 200 + 0
	if f.balance(42) != 100000 {
		t.Fatalf("independent reveals balance=%d", f.balance(42))
	}
}

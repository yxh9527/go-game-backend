package unified

import (
	"app/config"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"github.com/redis/go-redis/v9"
	"github.com/shopspring/decimal"
	"go.uber.org/zap"
	"io"
	"lottery/dao"
	"micro_service/services"
	"strconv"
	"strings"
	"time"
)

var scratchOdds = []int64{50, 100, 200, 300, 500, 800, 1000, 1500, 2000, 3000, 5000, 10000, 15000, 20000, 30000, 50000, 100000, 200000, 500000, 1000000}
var scratchFaces = []int64{100, 200, 500, 1000, 2000, 3000, 5000, 10000}

type scratchTicket struct {
	Claimed         bool    `json:"claimed"`
	ClaimedAt       int64   `json:"claimedAt"`
	Refunded        bool    `json:"refunded"`
	Serial          string  `json:"serialFull"`
	RoundID         string  `json:"roundId"`
	UserID          uint32  `json:"userId"`
	Currency        string  `json:"currency"`
	Kind            string  `json:"kind"`
	Face            int64   `json:"faceValue"`
	Win             int64   `json:"winAmount"`
	Mask            []int   `json:"huMask"`
	Count           int     `json:"huCount"`
	Multiplier      float64 `json:"multiplier"`
	PrizeTier       string  `json:"prizeTier"`
	RoomID          int64   `json:"roomId"`
	GameRoomID      int64   `json:"gameRoomId"`
	RoomType        int     `json:"roomType"`
	ReelVersion     string  `json:"reelVersion"`
	DecisionID      string  `json:"decisionId"`
	ClaimID         string  `json:"claimId"`
	Digest          string  `json:"digest"`
	OutcomeHash     string  `json:"outcomeHash"`
	OutcomePending  bool    `json:"outcomePending"`
	Record          string  `json:"record"`
	Mirrored        bool    `json:"mirrored"`
	SoldMirrored    bool    `json:"soldMirrored"`
	HistoryRecorded bool    `json:"historyRecorded"`
	PurchaseBalance int64   `json:"purchaseBalance"`
	InventoryBatch  string  `json:"inventoryBatch,omitempty"`
	InventoryClosed bool    `json:"inventoryClosed,omitempty"`
}
type scratchPlan struct {
	RoundID     string `json:"roundId"`
	Serial      string `json:"serialFull"`
	Mask        []int  `json:"huMask"`
	ReelVersion string `json:"reelVersion"`
}
type scratchCandidate struct {
	ID      string        `json:"id"`
	Mode    string        `json:"mode"`
	Tickets []scratchPlan `json:"tickets"`
}
type scratchInput struct {
	dao.ScratchScope
	Level        uint32             `json:"level"`
	RoomID       int64              `json:"roomId"`
	GameRoomID   int64              `json:"gameRoomId"`
	RoomType     int                `json:"roomType"`
	Kind         string             `json:"kind"`
	RequestID    string             `json:"requestId"`
	Face         int64              `json:"faceValue"`
	Serial       string             `json:"serialFull"`
	Refs         []string           `json:"refs"`
	PurchaseMode string             `json:"purchaseMode"`
	SearchType   string             `json:"searchType"`
	BookTail     string             `json:"bookTail"`
	TicketTail   string             `json:"ticketTail"`
	Candidates   []scratchCandidate `json:"candidates"`
}

func scratchHash(value any) string {
	raw, _ := json.Marshal(value)
	sum := sha256.Sum256(raw)
	return fmt.Sprintf("%x", sum)
}
func scratchReply(value any, err error) (*services.ScratchActionResponse, error) {
	if err != nil {
		code := services.ErrorCode_SYSTEM_ERROR
		reason := "SCRATCH_UNAVAILABLE"
		if strings.Contains(err.Error(), "CASH_INSUFFICIENT") {
			code = services.ErrorCode_NO_ENOUGH_MONEY
			reason = "INSUFFICIENT_BALANCE"
		}
		if strings.Contains(err.Error(), "SCRATCH_POOL") {
			code = services.ErrorCode_NO_ENOUGH_POOL_MONEY
			reason = "INSUFFICIENT_POOL"
		}
		zap.L().Error("scratch operation failed", zap.Error(err))
		return &services.ScratchActionResponse{Code: code, Reason: reason}, nil
	}
	raw, e := json.Marshal(value)
	if e != nil {
		return nil, e
	}
	return &services.ScratchActionResponse{Code: services.ErrorCode_OK, Success: true, Payload: string(raw)}, nil
}

func (d *LotteryService) issueScratch(ctx context.Context, input scratchInput, runtime *roundRuntime) (any, error) {
	d.roundLock.Lock()
	defer d.roundLock.Unlock()
	// Purchase only debits face value and creates pending ownership.
	// Outcome / pool control happen per ticket at reveal.
	if input.RequestID == "" || len(input.Refs) == 0 || len(input.Refs) > 100 {
		return nil, fmt.Errorf("invalid scratch purchase")
	}
	normalized := input
	normalized.Candidates = nil
	fingerprint := scratchHash(normalized)
	if previous, err := d.rds.ScratchReceipt(input.ScratchScope, input.RequestID); err == nil {
		return d.finishScratchIssue(ctx, previous, fingerprint, false, runtime, input.ScratchScope, input.RequestID)
	} else if err != redis.Nil {
		return nil, err
	}
	if d.testScratchMirror == nil && d.testScratchIssueBatch == nil && d.testScratchStockIssue == nil {
		if err := d.db.ScratchStorageReady(ctx); err != nil {
			return nil, err
		}
	}
	faceValid := false
	for _, face := range scratchFaces {
		if face == input.Face {
			faceValid = true
		}
	}
	if !faceValid {
		return nil, fmt.Errorf("invalid denomination")
	}
	if input.PurchaseMode != "RANDOM_SINGLE" && input.PurchaseMode != "FULL_BOOK" {
		return nil, fmt.Errorf("invalid purchase mode")
	}
	offers, err := d.rds.ScratchOfferMap(input.ScratchScope)
	if err != nil {
		return nil, err
	}
	serials := []string{}
	seen := map[string]bool{}
	direct := false
	for _, ref := range input.Refs {
		offer, ok := offers[ref]
		if !ok || offer.Expires <= time.Now().Unix() || offer.Book != (input.PurchaseMode == "FULL_BOOK") {
			return nil, fmt.Errorf("ticket offer expired")
		}
		direct = direct || offer.Direct
		for _, serial := range offer.Serials {
			if seen[serial] {
				return nil, fmt.Errorf("overlapping ticket selection")
			}
			seen[serial] = true
			serials = append(serials, serial)
		}
	}
	if len(serials) == 0 || len(serials) > dao.MaxScratchInventoryTickets {
		return nil, fmt.Errorf("invalid ticket quantity")
	}
	sold, err := d.scratchSoldSerials(ctx, input.ScratchScope, serials)
	if err != nil {
		return nil, err
	}
	for _, serial := range serials {
		if sold[serial] {
			return nil, fmt.Errorf("SCRATCH_ALREADY_SOLD")
		}
	}
	cost := input.Face * int64(len(serials))
	exchange, ok := config.CfgIns.GetExchange(input.Currency)
	if !ok || !exchange.IsPositive() {
		return nil, fmt.Errorf("currency exchange missing")
	}
	balance, code := d.getPlayerCurrency(input.UserID)
	if code != services.ErrorCode_OK || balance < cost {
		return nil, fmt.Errorf("CASH_INSUFFICIENT")
	}
	revision, err := d.rds.ScratchRevision(input.UserID)
	if err != nil {
		return nil, err
	}
	cash := dao.SeatNetBatch{ID: input.RequestID, Accounts: []dao.SeatNetAccount{{UserID: input.UserID, AgentID: input.Agent, Currency: input.Currency, Revision: revision}}, Steps: []dao.SeatNetStep{{ID: input.RequestID, Account: 1, Kind: "debit", Amount: cost}}}
	item := config.CfgIns.GetPoolItem(int64(input.Agent), runtime.Symbol, input.Level)
	if item == nil {
		return nil, fmt.Errorf("pool level missing")
	}
	totalBetCny := decimalFromCent(cost).Mul(exchange).Truncate(4)
	revenue := totalBetCny.Mul(runtime.Revenue).Truncate(4)
	base := item.Base
	if !d.testSkipPoolSideEffects {
		base = dao.CacheIns().FinanceBasePool(int64(input.Agent), runtime.PoolSymbol, item.Base)
	}
	// Zero payout reservation: purchase must not fail on high-prize pool pressure.
	issue := dao.ScratchIssue{Fingerprint: fingerprint, BasePoolAfterBet: base.Add(totalBetCny).Sub(revenue).String(), PoolMember: fmt.Sprintf("%d_%s", input.Agent, runtime.PoolSymbol)}
	newTickets := []any{}
	var inventory dao.ScratchInventoryBatch
	if !direct || len(serials) != 1 {
		sum := sha256.Sum256([]byte(input.Key() + "\n" + input.RequestID + "\n" + serials[0]))
		inventory = dao.ScratchInventoryBatch{ID: fmt.Sprintf("%s%x", dao.ScratchSQLInventoryPrefix, sum[:16]), RequestID: input.RequestID, Serials: serials, FullBook: input.PurchaseMode == "FULL_BOOK"}
	}
	for index, serial := range serials {
		sum := sha256.Sum256([]byte(input.RequestID + "\n" + serial))
		roundID := fmt.Sprintf("ggl-%x", sum[:16])
		if inventory.ID != "" {
			roundID = scratchInventoryRoundID(inventory.ID, index)
			if index > 0 {
				issue.Rounds = append(issue.Rounds, dao.ScratchIssuedRound{RoundID: roundID, Serial: serial, PayoutCNY: "0"})
				newTickets = append(newTickets, scratchPublic(&scratchTicket{Serial: serial, Face: input.Face, Kind: input.Kind}))
				continue
			}
		}
		if !scratchSafeID(roundID, 100) {
			return nil, fmt.Errorf("invalid generated round id")
		}
		ticket := &scratchTicket{
			Serial: serial, RoundID: roundID, UserID: input.UserID, Currency: input.Currency, Kind: input.Kind,
			Face: input.Face, Win: 0, Mask: nil, Count: 0, Multiplier: 0, PrizeTier: "NONE",
			RoomID: input.RoomID, GameRoomID: input.GameRoomID, RoomType: input.RoomType,
			OutcomePending: true, ClaimID: "scratch:" + roundID + ":claim",
		}
		ticket.OutcomeHash = scratchHash(map[string]any{"serial": ticket.Serial, "face": ticket.Face, "pending": true})
		record := map[string]any{"roomId": ticket.RoomID, "gameRoomId": ticket.GameRoomID, "roomType": ticket.RoomType, "serialNo": ticket.Serial, "faceValue": ticket.Face, "huMask": []int{}, "huCount": 0, "multiplier": 0, "amount": -ticket.Face, "outcomePending": true}
		rawRecord, _ := json.Marshal(record)
		ticket.Record = string(rawRecord)
		betID := roundID + ":rev:0:buy"
		amount := decimalFromCent(input.Face)
		cny := amount.Mul(exchange).Truncate(4)
		round := &financeRound{RoundID: roundID, Agent: input.Agent, GameID: input.GameID, Level: input.Level, Symbol: runtime.Symbol, PoolSymbol: runtime.PoolSymbol, State: string(financeStateReserved), Bets: map[string]*financeBetSnapshot{betID: {BetID: betID, UserID: input.UserID, CurrencyType: input.Currency, Amount: amount.StringFixed(2), AmountCNY: cny.String(), AgentEffectAmountCNY: cny.String(), AgentRevenueAmountCNY: cny.Mul(runtime.Revenue).Truncate(4).String(), Accepted: true, Status: financeBetStatusActive, Code: 0}}, Scratch: ticket, UpdatedAt: time.Now().Unix()}
		ticket.Digest = d.roundBetDigest(round)
		resID := "scratch-res:" + roundID
		zeroPayout := decimal.Zero.String()
		round.Reservation = &financeReservation{RequestID: input.RequestID, ReservationID: resID, BetDigest: ticket.Digest, OutcomeHash: ticket.OutcomeHash, TotalPayoutCNY: zeroPayout, Status: string(financeStateReserved), ExpiresAt: 0}
		raw, _ := json.Marshal(round)
		issued := scratchIssuedRound(round, string(raw))
		if inventory.ID != "" {
			inventory.Template = raw
			issued.Raw = ""
			issued.Ledger = ""
		}
		issue.Rounds = append(issue.Rounds, issued)
		newTickets = append(newTickets, scratchPublic(ticket))
	}
	result, _ := json.Marshal(map[string]any{"code": 0, "purchaseMode": input.PurchaseMode, "newTickets": newTickets, "failedItems": []any{}})
	issue.Result = result
	if err = ctx.Err(); err != nil {
		return nil, err
	}
	var receipt json.RawMessage
	if inventory.ID != "" {
		receipt, err = d.rds.IssueScratchInventory(ctx, input.ScratchScope, inventory, issue, cash)
	} else {
		receipt, err = d.rds.IssueScratch(input.ScratchScope, input.RequestID, issue, cash)
	}
	if err != nil {
		return nil, err
	}
	return d.finishScratchIssue(ctx, string(receipt), fingerprint, true, runtime, input.ScratchScope, input.RequestID)
}
func (d *LotteryService) finishScratchIssue(ctx context.Context, raw, fingerprint string, fresh bool, runtime *roundRuntime, scope dao.ScratchScope, requestID string) (any, error) {
	var receipt struct {
		Fingerprint    string         `json:"fingerprint"`
		Result         map[string]any `json:"result"`
		Rounds         []string       `json:"rounds"`
		Confirmed      bool           `json:"deliveryConfirmed"`
		InventoryBatch string         `json:"inventoryBatch"`
	}
	if json.Unmarshal([]byte(raw), &receipt) != nil || receipt.Fingerprint != fingerprint || receipt.Result == nil {
		return nil, fmt.Errorf("purchase request changed")
	}
	// An acknowledged purchase retry returns only its original public receipt.
	// It cannot restore an already retired financial round from an old copy.
	if receipt.Confirmed {
		if err := d.rds.CompactDeliveredScratchReceipt(ctx, scope, requestID, raw); err != nil {
			zap.L().Error("delivered scratch receipt retention failed", zap.Uint32("agentId", scope.Agent), zap.Uint32("userId", scope.UserID), zap.Error(err))
		}
		return receipt.Result, nil
	}
	if receipt.InventoryBatch != "" {
		if err := d.finishScratchInventoryIssue(ctx, scope, receipt.InventoryBatch, requestID, fresh, runtime); err != nil {
			return nil, err
		}
		return receipt.Result, nil
	}
	// Old receipts may contain repeated full snapshots. Keep only their
	// identities before attempting delivery, including when SQL is still down.
	slim, err := d.rds.CompactPendingScratchReceipt(ctx, scope, requestID, raw)
	if err != nil {
		return nil, err
	}
	if slim != raw {
		raw = slim
		if err = json.Unmarshal([]byte(raw), &receipt); err != nil {
			return nil, err
		}
	}
	if len(receipt.Rounds) == 0 {
		return nil, fmt.Errorf("paid ticket batch missing from original receipt")
	}
	for _, encoded := range receipt.Rounds {
		round := &financeRound{}
		if json.Unmarshal([]byte(encoded), round) != nil || round.Scratch == nil {
			return nil, fmt.Errorf("invalid paid ticket snapshot")
		}
		expectedID, expectedSerial := round.RoundID, round.Scratch.Serial
		if existing, ok := d.loadRoundLocked(round.RoundID); ok {
			round = existing
		} else {
			return nil, fmt.Errorf("original paid ticket financial snapshot unavailable")
		}
		if round.RoundID != expectedID || round.Agent != scope.Agent || round.GameID != scope.GameID || round.Scratch == nil || round.Scratch.Serial != expectedSerial || round.Scratch.UserID != scope.UserID || round.Scratch.Currency != scope.Currency {
			return nil, fmt.Errorf("original paid ticket owner mismatch")
		}
		if fresh && !d.testSkipPoolSideEffects {
			d.accountScratchPurchase(round, runtime)
		}
	}
	if err := d.mirrorScratchIssueLocked(ctx, scope, receipt.Rounds); err != nil {
		return nil, err
	}
	if err := d.rds.CompactDeliveredScratchReceipt(ctx, scope, requestID, raw); err != nil {
		// The purchase and SQL ownership delivery already succeeded. A cache
		// compaction error must not turn that result into another debit attempt.
		zap.L().Error("delivered scratch receipt compaction pending", zap.Uint32("agentId", scope.Agent), zap.Uint32("userId", scope.UserID), zap.Error(err))
	}
	return receipt.Result, nil
}
func (d *LotteryService) revealScratch(ctx context.Context, input scratchInput) (*services.ScratchActionResponse, error) {
	if len(input.Serial) == 0 || len(input.Serial) > 80 {
		return scratchReply(nil, fmt.Errorf("invalid serial"))
	}
	d.roundLock.Lock()
	id, err := d.rds.ScratchSerialRound(input.ScratchScope, input.Serial)
	if err != nil {
		d.roundLock.Unlock()
		return scratchReply(nil, err)
	}
	round, ok := d.loadRoundLocked(id)
	if !ok {
		if err := d.openScratchInventoryLocked(ctx, input.ScratchScope, id, input.Serial); err != nil {
			d.roundLock.Unlock()
			return scratchReply(nil, err)
		}
		round, ok = d.loadRoundLocked(id)
	}
	if !ok || round.Scratch == nil || round.Agent != input.Agent || round.GameID != input.GameID || round.Scratch.UserID != input.UserID || round.Scratch.Currency != input.Currency {
		d.roundLock.Unlock()
		return scratchReply(nil, fmt.Errorf("ticket owner mismatch"))
	}
	ticket := round.Scratch
	if round.State == string(financeStateSettled) && dao.UsesScratchSQLInventory(ticket.InventoryBatch) {
		defer d.roundLock.Unlock()
		if err := d.finishScratchSQLStockLocked(ctx, round, true); err != nil {
			return scratchReply(nil, err)
		}
		return d.scratchRevealResultLocked(input, round)
	}
	if round.State == string(financeStateSettled) && ticket.Claimed {
		d.roundLock.Unlock()
		return d.scratchRevealResult(ctx, input, round)
	}
	if ticket.OutcomePending {
		if err := d.applyScratchRevealOutcomeLocked(ctx, round, input); err != nil {
			d.roundLock.Unlock()
			return scratchReply(nil, err)
		}
		// Persist face before pool adjust so a crash cannot re-roll the mask.
		if err := d.saveRoundLocked(round); err != nil {
			d.roundLock.Unlock()
			return scratchReply(nil, err)
		}
		ticket = round.Scratch
	}
	if ticket.OutcomePending || len(ticket.Mask) != 20 || round.Reservation == nil {
		d.roundLock.Unlock()
		return scratchReply(nil, fmt.Errorf("scratch outcome not ready"))
	}
	if err := d.syncScratchRevealReservationLocked(round, input); err != nil {
		d.roundLock.Unlock()
		return scratchReply(nil, err)
	}
	ticket = round.Scratch
	request := &services.SettlementRequest{SettlementId: ticket.ClaimID, RoundId: id, GameId: round.GameID, Agent: round.Agent, Level: round.Level, ReservationId: round.Reservation.ReservationID, BetDigest: ticket.Digest, OutcomeHash: ticket.OutcomeHash, Mode: financeModeNormal, Items: []*services.SettlementItem{{UserId: ticket.UserID, CurrencyType: ticket.Currency, BetAmount: decimalFromCent(ticket.Face).StringFixed(2), Payout: decimalFromCent(ticket.Win).StringFixed(2), Profit: decimalFromCent(ticket.Win - ticket.Face).StringFixed(2), Pump: "0.00", Record: ticket.Record}}}
	d.roundLock.Unlock()
	if err = ctx.Err(); err != nil {
		return nil, err
	}
	response, err := d.Settlement(ctx, request)
	if err != nil {
		return nil, err
	}
	if response.Code != services.ErrorCode_OK {
		return &services.ScratchActionResponse{Code: response.Code, Reason: "CLAIM_REJECTED"}, nil
	}
	d.roundLock.Lock()
	defer d.roundLock.Unlock()
	round = d.rounds[id]
	if round == nil || round.Scratch == nil {
		return scratchReply(nil, fmt.Errorf("settled scratch round missing"))
	}
	ticket = round.Scratch
	if dao.UsesScratchSQLInventory(ticket.InventoryBatch) {
		if err = d.finishScratchSQLStockLocked(ctx, round, true); err != nil {
			return scratchReply(nil, err)
		}
		return d.scratchRevealResultLocked(input, round)
	}
	if !ticket.Claimed {
		ticket.Claimed = true
		ticket.ClaimedAt = round.Settlement.CompletedAt * 1000
		ticket.Mirrored = false
	}
	if err = d.mirrorScratch(ctx, round); err != nil {
		return scratchReply(nil, err)
	}
	if err = d.rds.FinishScratch(input.ScratchScope, id, ticket.Serial, strings.ToUpper(ticket.Kind), ticket.Win); err != nil {
		return scratchReply(nil, err)
	}
	ticket.HistoryRecorded = true
	return d.scratchRevealResultLocked(input, round)
}

func (d *LotteryService) scratchRevealResult(ctx context.Context, input scratchInput, round *financeRound) (*services.ScratchActionResponse, error) {
	d.roundLock.Lock()
	defer d.roundLock.Unlock()
	if current, ok := d.loadRoundLocked(round.RoundID); ok {
		round = current
	}
	return d.scratchRevealResultLocked(input, round)
}

func (d *LotteryService) scratchRevealResultLocked(input scratchInput, round *financeRound) (*services.ScratchActionResponse, error) {
	ticket := round.Scratch
	balance, code := d.getPlayerCurrency(input.UserID)
	if code != services.ErrorCode_OK {
		return scratchReply(nil, fmt.Errorf("balance query failed"))
	}
	totals, err := d.rds.ScratchTotals(input.ScratchScope)
	if err != nil {
		return scratchReply(nil, err)
	}
	claimedAt := ticket.ClaimedAt
	if claimedAt == 0 && round.Settlement != nil {
		claimedAt = round.Settlement.CompletedAt * 1000
	}
	return scratchReply(map[string]any{"code": 0, "serialFull": ticket.Serial, "faceValue": ticket.Face, "huCount": ticket.Count, "multiplier": ticket.Multiplier, "winAmount": ticket.Win, "prizeTier": ticket.PrizeTier, "huMask": ticket.Mask, "gglKind": strings.ToUpper(ticket.Kind), "walletAmount": balance, "accumulatedWinByKind": totals, "accumulatedWin": totals["GGL1"] + totals["GGL2"], "claimedAt": claimedAt, "purchaseRoomId": ticket.RoomID, "purchaseGameRoomId": ticket.GameRoomID, "finalReportStored": scratchDisplaySnapshotStored(round)}, nil)
}

// applyScratchRevealOutcomeLocked selects one reveal candidate via pool control and
// locks mask/win on the round. Caller must hold roundLock, then saveRound before
// syncScratchRevealReservationLocked (face-first; reservation is idempotent).
func (d *LotteryService) applyScratchRevealOutcomeLocked(ctx context.Context, round *financeRound, input scratchInput) error {
	ticket := round.Scratch
	if ticket == nil || !ticket.OutcomePending {
		return nil
	}
	if len(input.Candidates) < 2 || len(input.Candidates) > 3 {
		return fmt.Errorf("reveal requires NATURAL and PLAYER_LOSE candidates")
	}
	modes := map[string]bool{}
	byID := map[string]scratchCandidate{}
	plans := map[string]scratchPlan{}
	control := &services.GetPoolControlDecisionRequest{
		RequestId: ticket.ClaimID + ":decision", RoundId: round.RoundID, GameId: round.GameID,
		Agent: round.Agent, Level: round.Level, CurrencyType: ticket.Currency, UserId: ticket.UserID,
	}
	for _, candidate := range input.Candidates {
		if candidate.ID == "" || modes[candidate.Mode] || len(candidate.Tickets) != 1 ||
			(candidate.Mode != "NATURAL" && candidate.Mode != "PLAYER_WIN" && candidate.Mode != "PLAYER_LOSE") {
			return fmt.Errorf("invalid reveal candidates")
		}
		modes[candidate.Mode] = true
		if _, ok := byID[candidate.ID]; ok {
			return fmt.Errorf("duplicate candidate")
		}
		plan := candidate.Tickets[0]
		if plan.Serial != ticket.Serial || !scratchVersion(plan.ReelVersion) {
			return fmt.Errorf("candidate ticket mismatch")
		}
		_, prize, _, err := scratchPrize(plan.Mask, ticket.Face)
		if err != nil {
			return err
		}
		if candidate.Mode == "PLAYER_WIN" && prize <= ticket.Face || candidate.Mode == "PLAYER_LOSE" && prize >= ticket.Face {
			return fmt.Errorf("candidate economic mode mismatch")
		}
		control.Candidates = append(control.Candidates, &services.PoolControlCandidate{
			Id: candidate.ID, Mode: candidate.Mode,
			BetAmount: decimalFromCent(ticket.Face).StringFixed(2),
			Payout:    decimalFromCent(prize).StringFixed(2),
		})
		byID[candidate.ID] = candidate
		plans[candidate.ID] = plan
	}
	if !modes["NATURAL"] || !modes["PLAYER_LOSE"] {
		return fmt.Errorf("reveal requires NATURAL and PLAYER_LOSE candidates")
	}
	decision, decisionErr := d.scratchPoolDecision(ctx, control)
	selected, decisionID, ok := scratchSelectOrForceLose(byID, input.Candidates, ticket.ClaimID, decision, decisionErr)
	if !ok {
		return fmt.Errorf("scratch force-lose candidate missing")
	}
	plan := plans[selected.ID]
	count, win, tier, err := scratchPrize(plan.Mask, ticket.Face)
	if err != nil {
		return err
	}
	applyScratchFace(ticket, plan, count, win, tier, decisionID)
	// Keep TotalPayoutCNY at the last ledger-synced value until sync succeeds.
	round.Reservation.OutcomeHash = ticket.OutcomeHash
	return nil
}

func applyScratchFace(ticket *scratchTicket, plan scratchPlan, count int, win int64, tier, decisionID string) {
	ticket.Mask = append([]int(nil), plan.Mask...)
	ticket.Count = count
	ticket.Win = win
	ticket.Multiplier = float64(win) / float64(ticket.Face)
	ticket.PrizeTier = tier
	ticket.ReelVersion = plan.ReelVersion
	ticket.DecisionID = decisionID
	ticket.OutcomePending = false
	ticket.OutcomeHash = scratchHash(map[string]any{"serial": ticket.Serial, "face": ticket.Face, "mask": ticket.Mask, "reelVersion": ticket.ReelVersion})
	record := map[string]any{"roomId": ticket.RoomID, "gameRoomId": ticket.GameRoomID, "roomType": ticket.RoomType, "serialNo": ticket.Serial, "faceValue": ticket.Face, "huMask": ticket.Mask, "huCount": ticket.Count, "multiplier": ticket.Multiplier, "amount": ticket.Win - ticket.Face, "reelVersion": ticket.ReelVersion, "decisionId": ticket.DecisionID}
	rawRecord, _ := json.Marshal(record)
	ticket.Record = string(rawRecord)
	ticket.Mirrored = false
}

// syncScratchRevealReservationLocked adjusts the ledger to the saved face payout.
// On insufficient pool for a win face, rewrite to PLAYER_LOSE and persist again.
// Unclear adjust receipts must not zero TotalPayoutCNY or leave an orphan ACTIVE ledger.
func (d *LotteryService) syncScratchRevealReservationLocked(round *financeRound, input scratchInput) error {
	ticket := round.Scratch
	if ticket == nil || round.Reservation == nil || ticket.OutcomePending {
		return fmt.Errorf("scratch outcome not ready")
	}
	exchange, ok := config.CfgIns.GetExchange(ticket.Currency)
	if !ok || !exchange.IsPositive() {
		return fmt.Errorf("currency exchange missing")
	}
	payoutCNY := decimalFromCent(ticket.Win).Mul(exchange).Truncate(4)
	reserveErr := d.reserveScratchRevealPayoutLocked(round, payoutCNY)
	if reserveErr == nil {
		round.Reservation.TotalPayoutCNY = payoutCNY.String()
		round.Reservation.OutcomeHash = ticket.OutcomeHash
		return d.saveRoundLocked(round)
	}
	// Receipt unclear: query ledger. ACTIVE with target amount → treat as success.
	if !scratchPoolInsufficient(reserveErr) {
		if adopted, adoptErr := d.adoptScratchReservationFromLedgerLocked(round, payoutCNY); adoptErr != nil {
			return adoptErr
		} else if adopted {
			return d.saveRoundLocked(round)
		}
		// Do not rewrite the face or zero TotalPayoutCNY on an unclear failure.
		return reserveErr
	}
	if ticket.Win <= 0 {
		return reserveErr
	}
	lose, loseOK := scratchForceLoseFromInput(input, ticket.Serial)
	if !loseOK {
		return reserveErr
	}
	count, win, tier, prizeErr := scratchPrize(lose.plan.Mask, ticket.Face)
	if prizeErr != nil {
		return prizeErr
	}
	applyScratchFace(ticket, lose.plan, count, win, tier, lose.decisionID)
	round.Reservation.OutcomeHash = ticket.OutcomeHash
	zap.L().Warn("scratch reveal reservation failed; forcing PLAYER_LOSE",
		zap.String("roundId", round.RoundID),
		zap.String("serial", ticket.Serial),
		zap.Error(reserveErr),
	)
	// Release/adjust to zero before persisting zero payout — never orphan ACTIVE>0.
	if syncErr := d.reserveScratchRevealPayoutLocked(round, decimal.Zero); syncErr != nil {
		if !scratchPoolInsufficient(syncErr) {
			if adopted, adoptErr := d.adoptScratchReservationFromLedgerLocked(round, decimal.Zero); adoptErr != nil {
				return adoptErr
			} else if adopted {
				return d.saveRoundLocked(round)
			}
		}
		return syncErr
	}
	round.Reservation.TotalPayoutCNY = decimal.Zero.String()
	return d.saveRoundLocked(round)
}

func scratchPoolInsufficient(err error) bool {
	return err != nil && strings.Contains(err.Error(), "SCRATCH_POOL_INSUFFICIENT")
}

// adoptScratchReservationFromLedgerLocked aligns local TotalPayoutCNY to an ACTIVE ledger
// when the adjust receipt was lost. Returns true when local state was reconciled.
func (d *LotteryService) adoptScratchReservationFromLedgerLocked(round *financeRound, want decimal.Decimal) (bool, error) {
	if round == nil || round.Reservation == nil {
		return false, fmt.Errorf("scratch reservation missing")
	}
	raw, err := d.rds.GetReservationLedgerRaw(round.Reservation.ReservationID)
	if err != nil {
		return false, err
	}
	if dao.ParseReservationLedgerStatus(raw) != dao.ReservationLedgerActive {
		return false, nil
	}
	ledgerAmount := dao.ParseReservationLedgerAmount(raw)
	if !ledgerAmount.Equal(want) && want.IsPositive() && ledgerAmount.IsPositive() {
		// Ledger already holds a positive prize: keep it and align the local amount.
		// Caller must not rewrite the ticket face to lose while ACTIVE>0 remains.
		round.Reservation.TotalPayoutCNY = ledgerAmount.String()
		round.Reservation.OutcomeHash = round.Scratch.OutcomeHash
		return true, nil
	}
	if ledgerAmount.Equal(want) {
		round.Reservation.TotalPayoutCNY = want.String()
		round.Reservation.OutcomeHash = round.Scratch.OutcomeHash
		return true, nil
	}
	return false, nil
}

func scratchForceLosePlan(byID map[string]scratchCandidate, candidates []scratchCandidate, plans map[string]scratchPlan) (struct {
	plan       scratchPlan
	decisionID string
}, bool) {
	for _, candidate := range candidates {
		if candidate.Mode != "PLAYER_LOSE" {
			continue
		}
		plan, ok := plans[candidate.ID]
		if !ok {
			if selected, exists := byID[candidate.ID]; exists && len(selected.Tickets) == 1 {
				plan = selected.Tickets[0]
				ok = true
			}
		}
		if !ok {
			continue
		}
		return struct {
			plan       scratchPlan
			decisionID string
		}{plan: plan, decisionID: "scratch:force-lose"}, true
	}
	return struct {
		plan       scratchPlan
		decisionID string
	}{}, false
}

func scratchForceLoseFromInput(input scratchInput, serial string) (struct {
	plan       scratchPlan
	decisionID string
}, bool) {
	byID := map[string]scratchCandidate{}
	plans := map[string]scratchPlan{}
	for _, candidate := range input.Candidates {
		byID[candidate.ID] = candidate
		if len(candidate.Tickets) == 1 && candidate.Tickets[0].Serial == serial {
			plans[candidate.ID] = candidate.Tickets[0]
		}
	}
	return scratchForceLosePlan(byID, input.Candidates, plans)
}

func (d *LotteryService) reserveScratchRevealPayoutLocked(round *financeRound, payoutCNY decimal.Decimal) error {
	if round.Reservation == nil {
		return fmt.Errorf("scratch reservation missing")
	}
	oldAmount, err := decimal.NewFromString(round.Reservation.TotalPayoutCNY)
	if err != nil {
		return err
	}
	// Before a zero-delta return, confirm ledger == local; orphan ACTIVE realigns oldAmount.
	if payoutCNY.Equal(oldAmount) {
		ledgerAmount, ledgerErr := d.scratchLedgerActiveAmountLocked(round)
		if ledgerErr != nil {
			return ledgerErr
		}
		if ledgerAmount == nil || ledgerAmount.Equal(payoutCNY) {
			return nil
		}
		round.Reservation.TotalPayoutCNY = ledgerAmount.String()
		oldAmount = *ledgerAmount
		if payoutCNY.Equal(oldAmount) {
			return nil
		}
	}
	itemBase := decimal.Zero
	if item := config.CfgIns.GetPoolItem(int64(round.Agent), round.Symbol, round.Level); item != nil {
		itemBase = item.Base
	}
	if d.testSkipPoolSideEffects {
		basePool := decimal.NewFromInt(1_000_000_000).Add(itemBase)
		ok, adjustErr := d.rds.AdjustAgentReservedWithLedger(
			int64(round.Agent), round.PoolSymbol, basePool,
			oldAmount, payoutCNY, round.Reservation.ReservationID, round.RoundID,
		)
		if adjustErr != nil {
			return adjustErr
		}
		if !ok {
			return fmt.Errorf("SCRATCH_POOL_INSUFFICIENT")
		}
		return nil
	}
	ok, adjustErr := dao.CacheIns().AdjustPoolReservationWithLedger(
		int64(round.Agent), round.PoolSymbol, oldAmount, payoutCNY,
		round.Reservation.ReservationID, round.RoundID, itemBase,
	)
	if adjustErr != nil {
		return adjustErr
	}
	if !ok {
		return fmt.Errorf("SCRATCH_POOL_INSUFFICIENT")
	}
	return nil
}

// scratchLedgerActiveAmountLocked returns the ACTIVE ledger amount, or nil when absent/released.
func (d *LotteryService) scratchLedgerActiveAmountLocked(round *financeRound) (*decimal.Decimal, error) {
	if round == nil || round.Reservation == nil || d.rds == nil {
		return nil, nil
	}
	raw, err := d.rds.GetReservationLedgerRaw(round.Reservation.ReservationID)
	if err != nil {
		return nil, err
	}
	if raw == "" || dao.ParseReservationLedgerStatus(raw) != dao.ReservationLedgerActive {
		return nil, nil
	}
	amount := dao.ParseReservationLedgerAmount(raw)
	return &amount, nil
}
func (d *LotteryService) ScratchAction(ctx context.Context, req *services.ScratchActionRequest) (response *services.ScratchActionResponse, transportErr error) {
	defer func() {
		if recovered := recover(); recovered != nil {
			zap.L().Error("scratch request panic", zap.Any("error", recovered))
			response = &services.ScratchActionResponse{Code: services.ErrorCode_SYSTEM_ERROR, Reason: "SCRATCH_UNAVAILABLE"}
			transportErr = nil
		}
	}()
	if d.rds == nil {
		return scratchReply(nil, fmt.Errorf("scratch storage unavailable"))
	}
	if req == nil || len(req.Payload) > 512*1024 {
		return &services.ScratchActionResponse{Code: services.ErrorCode_PARAMS_INVALID, Reason: "INVALID_REQUEST"}, nil
	}
	var input scratchInput
	dec := json.NewDecoder(strings.NewReader(req.Payload))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&input); err != nil {
		return &services.ScratchActionResponse{Code: services.ErrorCode_PARAMS_INVALID, Reason: "INVALID_PAYLOAD"}, nil
	}
	if err := dec.Decode(new(any)); err != io.EOF {
		return &services.ScratchActionResponse{Code: services.ErrorCode_PARAMS_INVALID, Reason: "TRAILING_PAYLOAD"}, nil
	}
	if input.UserID == 0 || !scratchCurrency(input.Currency) || input.RoomID <= 0 || input.GameRoomID <= 0 || len(input.RequestID) > 160 || (input.RequestID != "" && !scratchSafeID(input.RequestID, 160)) {
		return &services.ScratchActionResponse{Code: services.ErrorCode_PARAMS_INVALID, Reason: "INVALID_SCOPE"}, nil
	}
	runtime, code := d.resolveRuntime(input.Agent, input.GameID, input.Level)
	if code != services.ErrorCode_OK {
		return &services.ScratchActionResponse{Code: code, Reason: "INVALID_RUNTIME"}, nil
	}
	if int(runtime.RoomType) != input.RoomType || !((input.RoomType == 61 && input.Kind == "ggl1") || (input.RoomType == 63 && input.Kind == "ggl2")) {
		return &services.ScratchActionResponse{Code: services.ErrorCode_PARAMS_INVALID, Reason: "WRONG_GAME"}, nil
	}
	if req.Operation == "reveal" {
		return d.revealScratch(ctx, input)
	}
	if req.Operation == "issue" {
		value, err := d.issueScratch(ctx, input, runtime)
		return scratchReply(value, err)
	}
	d.roundLock.Lock()
	defer d.roundLock.Unlock()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	switch req.Operation {
	case "state":
		value, err := d.scratchState(ctx, input)
		return scratchReply(value, err)
	case "search", "allocate":
		value, err := d.searchScratch(ctx, input, req.Operation == "allocate")
		return scratchReply(value, err)
	}
	return &services.ScratchActionResponse{Code: services.ErrorCode_PARAMS_INVALID, Reason: "INVALID_OPERATION"}, nil
}
func (d *LotteryService) scratchState(ctx context.Context, input scratchInput) (any, error) {
	ids, err := d.rds.ScratchPending(input.ScratchScope)
	if err != nil {
		return nil, err
	}
	if len(ids) > 100 {
		return nil, fmt.Errorf("invalid pending ticket count")
	}
	pending := []any{}
	compactIDs := make([]string, 0, len(ids))
	for _, id := range ids {
		if _, _, ok := scratchInventoryIdentity(id); ok && d.rounds[id] == nil {
			compactIDs = append(compactIDs, id)
		}
	}
	materialized, err := d.rds.ScratchMaterializedBatch(ctx, compactIDs)
	if err != nil {
		return nil, err
	}
	batchIDs := make([]string, 0, len(compactIDs))
	seen := map[string]bool{}
	for _, id := range compactIDs {
		if materialized[id] {
			continue
		}
		batchID, _, _ := scratchInventoryIdentity(id)
		if !seen[batchID] {
			seen[batchID] = true
			batchIDs = append(batchIDs, batchID)
		}
	}
	inventories, err := d.rds.ReadScratchInventories(ctx, input.ScratchScope, batchIDs)
	if err != nil {
		return nil, err
	}
	recheck := false
	for _, id := range ids {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		batchID, index, compact := scratchInventoryIdentity(id)
		var round *financeRound
		var ok bool
		if !compact || d.rounds[id] != nil || materialized[id] || recheck {
			round, ok = d.loadRoundLocked(id)
		}
		if !ok {
			if !compact {
				return nil, fmt.Errorf("paid ticket snapshot missing")
			}
			batch, found := inventories[batchID]
			if !found {
				batch, err = d.rds.ReadScratchInventory(ctx, input.ScratchScope, batchID)
				if err == redis.Nil {
					present, checkErr := d.rds.ScratchInventoryPending(ctx, input.ScratchScope, id)
					if checkErr != nil {
						return nil, checkErr
					}
					if !present {
						continue
					}
				}
				if err != nil {
					return nil, err
				}
			}
			if !batch.Delivered {
				recheck = true
				if err := d.deliverScratchInventoryLocked(ctx, input.ScratchScope, batch); err != nil {
					return nil, err
				}
				batch.Delivered = true
			}
			inventories[batchID] = batch
			// Only an interrupted delivery releases the lock and needs rechecking.
			if recheck {
				round, ok = d.loadRoundLocked(id)
			}
			if !ok {
				if recheck {
					present, err := d.rds.ScratchInventoryPending(ctx, input.ScratchScope, id)
					if err != nil {
						return nil, err
					}
					if !present {
						continue
					}
				}
				round, err = d.scratchInventoryRound(input.ScratchScope, batch, index)
				if err != nil {
					return nil, err
				}
			}
		}
		if round.Scratch == nil {
			return nil, fmt.Errorf("paid ticket snapshot missing")
		}
		ticket := round.Scratch
		if ticket.UserID != input.UserID || ticket.Currency != input.Currency || round.Agent != input.Agent || round.GameID != input.GameID {
			return nil, fmt.Errorf("ticket owner mismatch")
		}
		if dao.UsesScratchSQLInventory(ticket.InventoryBatch) &&
			(round.State == string(financeStateSettled) || round.State == string(financeStateVoided)) {
			if err := d.finishScratchSQLStockLocked(ctx, round, true); err != nil {
				return nil, err
			}
			continue
		}
		if round.State == string(financeStateVoided) {
			if !ticket.Refunded {
				ticket.Refunded = true
				ticket.Mirrored = false
			}
			if err := d.mirrorScratch(ctx, round); err != nil {
				return nil, err
			}
			if err := d.rds.DropScratchPending(input.ScratchScope, id, ticket.Serial); err != nil {
				return nil, err
			}
			continue
		}
		if round.State == string(financeStateSettled) && ticket.Claimed && ticket.Mirrored {
			if err := d.mirrorScratch(ctx, round); err != nil {
				return nil, err
			}
			if err := d.rds.FinishScratch(input.ScratchScope, id, ticket.Serial, strings.ToUpper(ticket.Kind), ticket.Win); err != nil {
				return nil, err
			}
			ticket.HistoryRecorded = true
			continue
		}
		pending = append(pending, scratchPublic(ticket))
	}
	balance, code := d.getPlayerCurrency(input.UserID)
	if code != services.ErrorCode_OK {
		return nil, fmt.Errorf("authoritative balance unavailable")
	}
	totals, err := d.rds.ScratchTotals(input.ScratchScope)
	if err != nil {
		return nil, err
	}
	return map[string]any{"code": 0, "walletAmount": balance, "pendingTickets": pending, "denominations": scratchFaces, "winMultipliers": []float64{.5, 1, 2, 3, 5, 8, 10, 15, 20, 30, 50, 100, 150, 200, 300, 500, 1000, 2000, 5000, 10000}, "accumulatedWinByKind": totals, "accumulatedWin": totals["GGL1"] + totals["GGL2"]}, nil
}
func scratchPublic(ticket *scratchTicket) any {
	return map[string]any{"serialFull": ticket.Serial, "faceValue": ticket.Face, "gglKind": strings.ToUpper(ticket.Kind)}
}

func scratchSettlementMatches(round *financeRound, request *services.SettlementRequest) bool {
	t := round.Scratch
	mode := normalizeFinanceMode(request.Mode)
	claimID := t.ClaimID
	prizeAmount := t.Win
	profitAmount := t.Win - t.Face
	if mode == financeModeVoidRefund {
		claimID = "scratch:" + t.RoundID + ":void"
		prizeAmount = t.Face
		profitAmount = 0
	} else if mode != financeModeNormal {
		return false
	}
	if request.SettlementId != claimID || request.BetDigest != t.Digest || request.OutcomeHash != t.OutcomeHash || round.Reservation == nil || request.ReservationId != round.Reservation.ReservationID || len(request.Items) != 1 {
		return false
	}
	item := request.Items[0]
	if item == nil || item.UserId != t.UserID || item.CurrencyType != t.Currency || item.Carry != nil || item.NetScore != "" || item.Record != t.Record {
		return false
	}
	bet, e := parseMoney(item.BetAmount)
	if e != nil || !bet.Equal(decimalFromCent(t.Face)) {
		return false
	}
	prize, e := parseMoney(item.Payout)
	if e != nil || !prize.Equal(decimalFromCent(prizeAmount)) {
		return false
	}
	profit, e := parseSignedMoney(item.Profit)
	if e != nil || !profit.Equal(decimalFromCent(profitAmount)) {
		return false
	}
	pump, e := parseMoney(item.Pump)
	return e == nil && pump.IsZero()
}
func digits(value string, min, max int) bool {
	if len(value) < min || len(value) > max {
		return false
	}
	for _, c := range value {
		if c < '0' || c > '9' {
			return false
		}
	}
	return true
}
func scratchCurrency(value string) bool {
	if len(value) < 1 || len(value) > 12 {
		return false
	}
	for _, c := range value {
		if !(c >= 'A' && c <= 'Z' || c >= '0' && c <= '9') {
			return false
		}
	}
	return true
}
func scratchSafeID(value string, max int) bool {
	if len(value) < 1 || len(value) > max {
		return false
	}
	for _, c := range value {
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || strings.ContainsRune("_.:/-", c)) {
			return false
		}
	}
	return true
}
func scratchVersion(value string) bool {
	if len(value) != 64 {
		return false
	}
	for _, c := range value {
		if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f') {
			return false
		}
	}
	return true
}
func (d *LotteryService) searchScratch(ctx context.Context, input scratchInput, direct bool) (any, error) {
	if direct && input.BookTail != "" {
		return nil, fmt.Errorf("invalid allocation suffix")
	}
	if input.SearchType == "SINGLE_TICKET" {
		number, err := strconv.Atoi(input.TicketTail)
		if err != nil || number < 1 || number > 20 {
			return nil, fmt.Errorf("invalid ticket suffix")
		}
	}
	if !direct && (!digits(input.BookTail, 1, 7) || (input.SearchType != "BOOK_TAIL" && input.SearchType != "SINGLE_TICKET") || (input.SearchType == "SINGLE_TICKET" && (!digits(input.TicketTail, 1, 2)))) {
		return nil, fmt.Errorf("invalid ticket suffix")
	}
	offers, err := d.rds.ScratchOfferMap(input.ScratchScope)
	if err != nil {
		return nil, err
	}
	matched := []string{}
	seen := map[string]bool{}
	for attempt := 0; attempt < 10 && len(offers) < 100; attempt++ {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		book, err := d.rds.NextScratchBook(input.ScratchScope, input.Kind, input.BookTail)
		if err != nil {
			return nil, err
		}
		serials := make([]string, 20)
		available := true
		for i := 1; i <= 20; i++ {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			serials[i-1] = dao.ScratchSerial(book, i)
		}
		sold, err := d.scratchSoldSerials(ctx, input.ScratchScope, serials)
		if err != nil {
			return nil, err
		}
		for _, serial := range serials {
			if sold[serial] {
				available = false
			}
		}
		refs := map[string][]string{}
		if direct {
			if !sold[serials[0]] {
				refs[serials[0]] = []string{serials[0]}
			}
		} else if input.SearchType == "BOOK_TAIL" {
			if available {
				refs[book] = serials
			}
		} else {
			for i, serial := range serials {
				if strings.HasSuffix(fmt.Sprintf("%02d", i+1), input.TicketTail) {
					if !sold[serial] {
						refs[serial] = []string{serial}
					}
				}
			}
		}
		for ref, values := range refs {
			if !seen[ref] && len(offers) < 100 {
				seen[ref] = true
				matched = append(matched, ref)
				offers[ref] = dao.ScratchOffer{Serials: values, Book: !direct && input.SearchType == "BOOK_TAIL", Expires: time.Now().Unix() + 60, Direct: direct}
			}
		}
		if direct {
			break
		}
	}
	if err = d.rds.SaveScratchOffers(input.ScratchScope, offers); err != nil {
		return nil, err
	}
	return map[string]any{"code": 0, "searchType": input.SearchType, "matchedSerials": matched, "bookTail": input.BookTail, "ticketTail": input.TicketTail}, nil
}
func scratchPrize(mask []int, face int64) (int, int64, string, error) {
	if len(mask) != 20 {
		return 0, 0, "", fmt.Errorf("twenty symbols required")
	}
	count := 0
	for _, symbol := range mask {
		if symbol < 1 || symbol > 10 {
			return 0, 0, "", fmt.Errorf("invalid scratch symbol")
		}
		if symbol == 1 {
			count++
		}
	}
	if count == 0 {
		return 0, 0, "NONE", nil
	}
	prize := face * scratchOdds[count-1] / 100
	tier := "NORMAL"
	if scratchOdds[count-1] >= 5000 {
		tier = "SUPER"
	} else if scratchOdds[count-1] >= 3500 {
		tier = "HUGE"
	} else if scratchOdds[count-1] >= 2000 {
		tier = "BIG"
	}
	return count, prize, tier, nil
}
func (d *LotteryService) finishScratchSQLStockLocked(ctx context.Context, round *financeRound, canUnlock bool) error {
	ticket, settlement := round.Scratch, round.Settlement
	if ticket.InventoryClosed {
		return nil
	}
	revealed := round.State == string(financeStateSettled)
	if settlement == nil || settlement.Status != financeSettlementStatusCompleted || settlement.CompletedAt <= 0 ||
		(revealed && (settlement.Mode != financeModeNormal || ticket.OutcomePending)) ||
		(!revealed && (round.State != string(financeStateVoided) || settlement.Mode != financeModeVoidRefund)) {
		return fmt.Errorf("scratch inventory cannot close before a confirmed final payment")
	}
	id := round.RoundID
	scope := dao.ScratchScope{Agent: round.Agent, GameID: round.GameID, UserID: ticket.UserID, Currency: ticket.Currency}
	batch, index, ok := scratchInventoryIdentity(id)
	if !ok || batch != ticket.InventoryBatch {
		return fmt.Errorf("invalid terminal scratch inventory identity")
	}
	serial, at := ticket.Serial, settlement.CompletedAt
	if d.testScratchMirror != nil && d.testScratchStockClose == nil {
		copy, mirrored := *round, *ticket
		copy.Scratch = &mirrored
		mirrored.Claimed, mirrored.Refunded = revealed, !revealed
		if revealed {
			mirrored.ClaimedAt = at * 1000
		}
		if err := d.testScratchMirror(&copy); err != nil {
			return err
		}
	} else {
		write := d.db.ConsumeScratchInventoryTicket
		if d.testScratchStockClose != nil {
			write = d.testScratchStockClose
		}
		// Ordinary requests need not hold the global round lock through SQL.
		// Expiry/startup callers retain it while walking the round map.
		release := canUnlock && d.rounds[id] == round
		err := func() error {
			if release {
				d.roundLock.Unlock()
				defer d.roundLock.Lock()
			}
			return write(ctx, scope, batch, index, serial, at, revealed)
		}()
		if err != nil {
			return err
		}
		if release && (d.rounds[id] != round || round.Scratch != ticket || round.Settlement != settlement || settlement.CompletedAt != at) {
			return fmt.Errorf("scratch terminal snapshot changed during inventory update")
		}
	}
	if ticket.InventoryClosed {
		return nil
	}
	if err := d.rds.CompleteScratchSQLInventory(ctx, scope, id, serial, strings.ToUpper(ticket.Kind), ticket.Win, at, revealed); err != nil {
		return err
	}
	ticket.InventoryClosed, ticket.Mirrored, ticket.SoldMirrored = true, true, true
	ticket.Claimed, ticket.Refunded, ticket.HistoryRecorded = revealed, !revealed, revealed
	if revealed {
		ticket.ClaimedAt = at * 1000
	}
	return nil
}

func (d *LotteryService) mirrorScratch(ctx context.Context, round *financeRound) error {
	if round.Scratch.Mirrored && round.Scratch.SoldMirrored {
		return nil
	}
	if d.testScratchMirror != nil {
		if err := d.testScratchMirror(round); err != nil {
			return err
		}
	} else {
		raw, err := json.Marshal(round.Scratch)
		if err != nil {
			return err
		}
		if err = d.db.SaveScratchGameStorage(ctx, round.Agent, round.Scratch.UserID, round.GameID, round.Scratch.Currency, "scratch:"+round.Scratch.Serial, string(raw)); err != nil {
			return err
		}
	}
	wasMirrored, wasSoldMirrored := round.Scratch.Mirrored, round.Scratch.SoldMirrored
	round.Scratch.Mirrored = true
	round.Scratch.SoldMirrored = true
	if err := d.saveRoundLocked(round); err != nil {
		round.Scratch.Mirrored, round.Scratch.SoldMirrored = wasMirrored, wasSoldMirrored
		return err
	}
	return nil
}

func (d *LotteryService) scratchPoolDecision(ctx context.Context, req *services.GetPoolControlDecisionRequest) (*services.GetPoolControlDecisionResponse, error) {
	if d.testScratchPoolDecision != nil {
		return d.testScratchPoolDecision(ctx, req)
	}
	return d.GetPoolControlDecision(ctx, req)
}

// scratchSelectOrForceLose keeps reveal successful when pool decision fails:
// lock the PLAYER_LOSE candidate instead of rejecting the paid ticket.
func scratchSelectOrForceLose(
	byID map[string]scratchCandidate,
	candidates []scratchCandidate,
	requestID string,
	decision *services.GetPoolControlDecisionResponse,
	decisionErr error,
) (scratchCandidate, string, bool) {
	if decisionErr == nil && decision != nil && decision.Code == services.ErrorCode_OK {
		if selected, ok := byID[decision.SelectedCandidateId]; ok {
			return selected, decision.DecisionId, true
		}
	}
	for _, candidate := range candidates {
		if candidate.Mode != "PLAYER_LOSE" {
			continue
		}
		decisionID := strings.TrimSpace(requestID) + ":force-lose"
		if decisionID == ":force-lose" {
			decisionID = "scratch:force-lose"
		}
		zap.L().Warn("scratch pool decision unavailable; forcing PLAYER_LOSE",
			zap.Error(decisionErr),
			zap.String("requestId", requestID),
			zap.String("decisionId", decisionID),
		)
		return candidate, decisionID, true
	}
	return scratchCandidate{}, "", false
}

func (d *LotteryService) scratchSoldSerials(ctx context.Context, scope dao.ScratchScope, serials []string) (map[string]bool, error) {
	result := map[string]bool{}
	missing := []string{}
	for _, serial := range serials {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		_, err := d.rds.ScratchSerialRound(scope, serial)
		if err == nil {
			result[serial] = true
		} else if err == redis.Nil {
			missing = append(missing, serial)
		} else {
			return nil, err
		}
	}
	if len(missing) == 0 {
		return result, nil
	}
	var saved map[string]bool
	var err error
	if d.testScratchSold != nil {
		saved, err = d.testScratchSold(ctx, scope, missing)
	} else {
		saved, err = d.db.ScratchSoldSerials(ctx, scope, missing)
	}
	if err != nil {
		return nil, err
	}
	for _, serial := range missing {
		if saved[serial] {
			result[serial] = true
		}
	}
	return result, nil
}

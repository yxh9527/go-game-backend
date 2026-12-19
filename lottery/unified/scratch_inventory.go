package unified

import (
	"app/config"
	"context"
	"encoding/json"
	"fmt"
	"github.com/shopspring/decimal"
	"lottery/dao"
	"strings"
)

func scratchInventoryRoundID(batch string, index int) string {
	return fmt.Sprintf("%s-%02d", batch, index)
}

func scratchInventoryIdentity(id string) (string, int, bool) {
	limit := dao.MaxScratchInventoryTickets
	prefix := "ggl-stock-"
	if strings.HasPrefix(id, "ggl-book-") {
		prefix, limit = "ggl-book-", 20
	} else if strings.HasPrefix(id, dao.ScratchSQLInventoryPrefix) {
		prefix = dao.ScratchSQLInventoryPrefix
	}
	if len(id) != len(prefix)+32+3 || !strings.HasPrefix(id, prefix) {
		return "", 0, false
	}
	tens, ones := id[len(id)-2], id[len(id)-1]
	if id[len(id)-3] != '-' || tens < '0' || tens > '9' || ones < '0' || ones > '9' {
		return "", 0, false
	}
	index := int(tens-'0')*10 + int(ones-'0')
	if index >= limit {
		return "", 0, false
	}
	return id[:len(id)-3], index, true
}

func (d *LotteryService) scratchInventoryRound(scope dao.ScratchScope, batch dao.ScratchInventoryBatch, index int) (*financeRound, error) {
	var round financeRound
	if index < 0 || index >= len(batch.Serials) || json.Unmarshal(batch.Template, &round) != nil ||
		round.Scratch == nil || round.Reservation == nil || len(round.Bets) != 1 || round.State != string(financeStateReserved) ||
		!scratchIssueOwnerMatches(&round, scope, batch.Serials[0]) || round.Reservation.RequestID != batch.RequestID ||
		!round.Scratch.OutcomePending || round.Scratch.Claimed || round.Scratch.Refunded {
		return nil, fmt.Errorf("invalid original scratch inventory")
	}
	ticket := round.Scratch
	id, serial := scratchInventoryRoundID(batch.ID, index), batch.Serials[index]
	ticket.Serial, ticket.RoundID, ticket.ClaimID = serial, id, "scratch:"+id+":claim"
	ticket.InventoryBatch = batch.ID
	ticket.PurchaseBalance = batch.PurchaseBalance
	ticket.Mirrored, ticket.SoldMirrored = batch.Delivered, batch.Delivered
	ticket.OutcomeHash = scratchHash(map[string]any{"serial": serial, "face": ticket.Face, "pending": true})
	var record map[string]any
	if json.Unmarshal([]byte(ticket.Record), &record) != nil || record == nil {
		return nil, fmt.Errorf("invalid scratch inventory display record")
	}
	record["serialNo"] = serial
	b, _ := json.Marshal(record)
	ticket.Record = string(b)
	var bet *financeBetSnapshot
	for _, row := range round.Bets {
		bet = row
	}
	if bet == nil || bet.UserID != scope.UserID || bet.CurrencyType != scope.Currency {
		return nil, fmt.Errorf("invalid scratch inventory purchase")
	}
	bet.BetID = id + ":rev:0:buy"
	bet.Currency = decimalFromCent(batch.PurchaseBalance).StringFixed(2)
	round.RoundID = id
	round.Bets = map[string]*financeBetSnapshot{bet.BetID: bet}
	ticket.Digest = d.roundBetDigest(&round)
	round.Reservation.ReservationID = "scratch-res:" + id
	round.Reservation.BetDigest = ticket.Digest
	round.Reservation.OutcomeHash = ticket.OutcomeHash
	return &round, nil
}

// Caller holds roundLock; SQL only mirrors already purchased rights. Concurrent
// retries can insert the same owners, but cannot change their ticket payload.
func (d *LotteryService) deliverScratchInventoryLocked(ctx context.Context, scope dao.ScratchScope, batch dao.ScratchInventoryBatch) error {
	if batch.Delivered {
		return nil
	}
	if dao.UsesScratchSQLInventory(batch.ID) &&
		(d.testScratchStockIssue != nil || (d.testScratchMirror == nil && d.testScratchIssueBatch == nil)) {
		if _, err := d.scratchInventoryRound(scope, batch, 0); err != nil {
			return err
		}
		write := d.db.SaveScratchInventoryIssue
		if d.testScratchStockIssue != nil {
			write = d.testScratchStockIssue
		}
		err := func() error {
			d.roundLock.Unlock()
			defer d.roundLock.Lock()
			return write(ctx, scope, batch)
		}()
		if err != nil {
			return err
		}
		return d.rds.ConfirmScratchInventory(ctx, scope, batch)
	}
	rows := make([]*financeRound, 0, len(batch.Serials))
	payloads := make([]string, 0, len(batch.Serials))
	for index := range batch.Serials {
		r, err := d.scratchInventoryRound(scope, batch, index)
		if err != nil {
			return err
		}
		raw, err := json.Marshal(r.Scratch)
		if err != nil {
			return err
		}
		rows = append(rows, r)
		payloads = append(payloads, string(raw))
	}
	if d.testScratchMirror != nil && d.testScratchIssueBatch == nil {
		for _, r := range rows {
			if err := d.testScratchMirror(r); err != nil {
				return err
			}
		}
	} else {
		write := d.db.SaveScratchIssueBatch
		if d.testScratchIssueBatch != nil {
			write = d.testScratchIssueBatch
		}
		err := func() error {
			d.roundLock.Unlock()
			defer d.roundLock.Lock()
			return write(ctx, scope, payloads)
		}()
		if err != nil {
			return err
		}
	}
	return d.rds.ConfirmScratchInventory(ctx, scope, batch)
}

func (d *LotteryService) finishScratchInventoryIssue(ctx context.Context, scope dao.ScratchScope, batchID, requestID string, fresh bool, runtime *roundRuntime) error {
	batch, err := d.rds.ReadScratchInventory(ctx, scope, batchID)
	if err != nil {
		return err
	}
	if batch.RequestID != requestID {
		return fmt.Errorf("scratch inventory request changed")
	}
	if fresh && !d.testSkipPoolSideEffects {
		for index := range batch.Serials {
			round, err := d.scratchInventoryRound(scope, batch, index)
			if err != nil {
				return err
			}
			d.accountScratchPurchase(round, runtime)
		}
	}
	return d.deliverScratchInventoryLocked(ctx, scope, batch)
}

func (d *LotteryService) accountScratchPurchase(round *financeRound, runtime *roundRuntime) {
	ticket := round.Scratch
	exchange, _ := config.CfgIns.GetExchange(ticket.Currency)
	bet := decimalFromCent(ticket.Face).Mul(exchange).Truncate(4)
	dao.CacheIns().ApplyPoolChange(int64(round.Agent), ticket.UserID, round.PoolSymbol, ticket.Currency, round.RoundID, bet, decimal.Zero, bet.Mul(runtime.Revenue).Truncate(4))
	d.SaveBill(round.Agent, ticket.UserID, decimalFromCent(ticket.Face).Neg(), decimalFromCent(ticket.PurchaseBalance).InexactFloat64(), runtime.Symbol, "scratch_purchase", ticket.Currency, round.RoundID)
}

func (d *LotteryService) openScratchInventoryLocked(ctx context.Context, scope dao.ScratchScope, id, serial string) error {
	batchID, index, ok := scratchInventoryIdentity(id)
	if !ok {
		return fmt.Errorf("paid ticket snapshot missing")
	}
	batch, err := d.rds.ReadScratchInventory(ctx, scope, batchID)
	if err != nil {
		return err
	}
	if index >= len(batch.Serials) || batch.Serials[index] != serial {
		return fmt.Errorf("scratch inventory serial mismatch")
	}
	if !batch.Delivered {
		if err := d.deliverScratchInventoryLocked(ctx, scope, batch); err != nil {
			return err
		}
		batch.Delivered = true
	}
	round, err := d.scratchInventoryRound(scope, batch, index)
	if err != nil {
		return err
	}
	raw, err := json.Marshal(round)
	if err != nil {
		return err
	}
	r := scratchIssuedRound(round, string(raw))
	return d.rds.OpenScratchInventoryTicket(ctx, scope, batchID, index, r)
}

func scratchIssuedRound(round *financeRound, raw string) dao.ScratchIssuedRound {
	r := round.Reservation
	return dao.ScratchIssuedRound{RoundID: round.RoundID, Serial: round.Scratch.Serial, Raw: raw, ReservationID: r.ReservationID, PayoutCNY: r.TotalPayoutCNY,
		Ledger: dao.EncodeReservationLedger(dao.ReservationLedgerActive, r.TotalPayoutCNY, "", round.RoundID, int64(round.Agent), round.PoolSymbol, "", round.UpdatedAt)}
}

package unified

import (
	"context"
	"encoding/json"
	"errors"
	"lottery/dao"
	"testing"
	"time"
)

func TestScratchSQLInventoryPayoutAckFailureRepairsOnlyInventory(t *testing.T) {
	f := newScratchFixture(t)
	ctx := context.Background()
	input, serial := f.purchase(true)
	if _, rsp := f.call("issue", input); !rsp.Success {
		t.Fatal(rsp)
	}
	id, _ := f.rd.ScratchSerialRound(input.ScratchScope, serial)
	calls := 0
	f.svc.testScratchStockClose = func(_ context.Context, scope dao.ScratchScope, batch string, index int, ticket string, at int64, reveal bool) error {
		if scope != input.ScratchScope || !dao.UsesScratchSQLInventory(batch) || index != 0 || ticket != serial || at <= 0 || !reveal {
			t.Fatal("inventory SQL received the wrong settlement identity")
		}
		if !f.svc.roundLock.TryLock() {
			t.Error("player reveal is holding the global lock across SQL")
		} else {
			f.svc.roundLock.Unlock()
		}
		calls++
		if calls == 1 {
			return errors.New("test SQL acknowledgement lost")
		}
		return nil
	}
	if _, rsp := f.call("reveal", f.revealInput(serial)); rsp.Success || f.balance(42) != 98200 {
		t.Fatal("SQL failure did not preserve an already committed payout", rsp)
	}
	if ok, _ := f.rd.ScratchInventoryPending(ctx, input.ScratchScope, id); !ok {
		t.Fatal("pending ownership removed before SQL confirmation")
	}
	state, rsp := f.call("state", f.input)
	if !rsp.Success || len(state["pendingTickets"].([]any)) != 19 || f.balance(42) != 98200 {
		t.Fatal("state did not reconcile just the inventory", rsp)
	}
	if data, rsp := f.call("reveal", f.revealInput(serial)); !rsp.Success || data["winAmount"] != float64(200) ||
		f.balance(42) != 98200 || calls != 2 {
		t.Fatal("replay must return the original result without another SQL update or payout", rsp)
	}
}

func TestScratchSQLInventoryExpiryRetainsUnconfirmedTerminalProofAndNeverReplaysPayment(t *testing.T) {
	f := newScratchFixture(t)
	ctx := context.Background()
	input, serial := f.purchase(true)
	if _, rsp := f.call("issue", input); !rsp.Success {
		t.Fatal(rsp)
	}
	id, _ := f.rd.ScratchSerialRound(input.ScratchScope, serial)
	f.svc.testScratchStockClose = func(context.Context, dao.ScratchScope, string, int, string, int64, bool) error {
		return errors.New("test storage outage")
	}
	if _, rsp := f.call("reveal", f.revealInput(serial)); rsp.Success || f.balance(42) != 98200 {
		t.Fatal("expected a paid terminal ticket with unfinished inventory", rsp)
	}
	now := time.Now().Unix()
	round := f.svc.rounds[id]
	round.Settlement.CompletedAt = now - financeRoundRetainSeconds - 1
	raw, err := json.Marshal(round)
	if err != nil || f.client.HSet(ctx, financeRoundHash, id, raw).Err() != nil {
		t.Fatal("could not age test snapshot", err)
	}
	if ok, err := f.rd.DeleteExpiredFinanceRound(ctx, id, now, financeRoundRetainSeconds); err != nil || ok {
		t.Fatal("Redis evicted unconfirmed inventory terminal proof", err)
	}
	f.svc.roundLock.Lock()
	err = f.svc.purgeRoundLocked(round, now)
	f.svc.roundLock.Unlock()
	if err == nil || !f.client.HExists(ctx, financeRoundHash, id).Val() {
		t.Fatal("failed reconciliation did not keep the terminal proof", err)
	}
	f.svc.testScratchStockClose = func(context.Context, dao.ScratchScope, string, int, string, int64, bool) error {
		return nil
	}
	f.svc.roundLock.Lock()
	err = f.svc.purgeRoundLocked(round, now)
	f.svc.roundLock.Unlock()
	if err != nil || f.client.HExists(ctx, financeRoundHash, id).Val() || f.balance(42) != 98200 {
		t.Fatal("inventory reconciliation did not allow terminal eviction or changed balance", err)
	}
	if pending, err := f.rd.ScratchInventoryPending(ctx, input.ScratchScope, id); err != nil || pending {
		t.Fatal("pending cache still exists", err)
	}
}

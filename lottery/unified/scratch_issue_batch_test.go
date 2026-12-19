package unified

import (
	"context"
	"errors"
	"lottery/dao"
	"sync/atomic"
	"testing"
	"time"
)

func TestScratchBookBatchRetryKeepsDebitAndDoesNotHoldRoundLock(t *testing.T) {
	f := newScratchFixture(t)
	input, _ := f.purchase(true)
	var writes atomic.Int32
	started, release, done := make(chan int, 2), make(chan struct{}), make(chan bool, 1)
	f.svc.testScratchStockIssue = func(_ context.Context, scope dao.ScratchScope, batch dao.ScratchInventoryBatch) error {
		n := writes.Add(1)
		if scope != input.ScratchScope || !batch.FullBook || !dao.UsesScratchSQLInventory(batch.ID) {
			started <- -1
		} else {
			started <- len(batch.Serials)
		}
		if n == 1 {
			<-release
			return errors.New("injected SQL failure")
		}
		return nil
	}
	go func() { _, r := f.call("issue", input); done <- r.Success }()
	select {
	case n := <-started:
		if n != 20 {
			close(release)
			t.Fatalf("expected whole book, got %d", n)
		}
	case <-time.After(2 * time.Second):
		close(release)
		t.Fatal("batch did not start")
	}
	if !f.svc.roundLock.TryLock() {
		close(release)
		<-done
		t.Fatal("SQL mirror held global round lock")
	}
	f.svc.roundLock.Unlock()
	close(release)
	if <-done || f.balance(42) != 98_000 {
		t.Fatalf("fail must preserve one original debit: %d", f.balance(42))
	}
	result, retry := f.call("issue", input)
	if !retry.Success || len(result["newTickets"].([]any)) != 20 || f.balance(42) != 98_000 || writes.Load() != 2 {
		t.Fatalf("invalid retry: %+v writes=%d balance=%d", retry, writes.Load(), f.balance(42))
	}
	_, again := f.call("issue", input)
	if !again.Success || writes.Load() != 2 || f.balance(42) != 98_000 {
		t.Fatal("confirmed retry performed SQL or debited again")
	}
}

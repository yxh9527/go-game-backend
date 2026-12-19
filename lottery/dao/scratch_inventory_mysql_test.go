package dao

import (
	"context"
	"database/sql/driver"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"
)

func newScratchSQLBatchForTest(seed, serial string, count int, at int64) ScratchInventoryBatch {
	batch := ScratchInventoryBatch{ID: ScratchSQLInventoryPrefix + strings.Repeat(seed, 32), RequestID: "request-" + seed,
		Template: json.RawMessage(`{"purchase":{"face":100}}`), PurchasedAt: at, FullBook: count >= 20}
	for i := 0; i < count; i++ {
		batch.Serials = append(batch.Serials, fmt.Sprintf("%s-%02d", serial, i))
	}
	return batch
}

func stockTestLock(t *testing.T, stock scratchSQLStock) soldSQLStep {
	t.Helper()
	p, err := json.Marshal(stock)
	if err != nil {
		t.Fatal(err)
	}
	return soldSQLStep{contains: "FOR UPDATE", columns: []string{"id", "payload", "expire_at"},
		values: [][]driver.Value{{int64(12), string(p), int64(0)}},
		check: func(args []driver.NamedValue) {
			if args[0].Value != int64(42) || args[1].Value != int64(91061) ||
				args[2].Value != "CNY" || args[3].Value != "scratch-inventory:7" {
				t.Fatal("inventory lock is not scoped", args)
			}
		}}
}

func stockTestOwner(s ScratchScope, batch ScratchInventoryBatch, index int) []driver.Value {
	serial := batch.Serials[index]
	key, _ := scratchSoldKey(s, serial)
	p, _ := json.Marshal(scratchStockOwner(s, serial, fmt.Sprintf("%s-%02d", batch.ID, index)))
	return []driver.Value{key, string(p), int64(0)}
}

func stockTestOwners(rows ...[]driver.Value) soldSQLStep {
	return soldSQLStep{contains: "storage_key IN", columns: []string{"storage_key", "payload", "expire_at"}, values: rows}
}

func stockTestUpdate(t *testing.T, verify func(scratchSQLStock)) soldSQLStep {
	return soldSQLStep{contains: "UPDATE `fg_game_storage` SET `payload`=", check: func(args []driver.NamedValue) {
		var stock scratchSQLStock
		if err := json.Unmarshal([]byte(args[0].Value.(string)), &stock); err != nil {
			t.Fatal(err)
		}
		if args[len(args)-1].Value != int64(12) {
			t.Fatal("inventory update targets wrong row", args)
		}
		verify(stock)
	}}
}

func verifyStockSQL(t *testing.T, script *soldSQLScript, result string, err error) {
	t.Helper()
	if (err != nil) != (result == "rollback") || len(script.steps) != 0 ||
		script.log[0] != "begin" || script.log[len(script.log)-1] != result {
		t.Fatalf("unexpected durable inventory result: %v %v", err, script.log)
	}
}

func TestScratchSQLInventoryPurchaseUpdatesOneScopedRowAndKeepsOnlyMarketSerialRows(t *testing.T) {
	scope := ScratchScope{7, 91061, 42, "CNY"}
	now := time.Now().Unix()
	previous := newScratchSQLBatchForTest("a", "old", 2, now-600)
	newBook := newScratchSQLBatchForTest("b", "new", 40, now)
	stock := scratchSQLStock{Version: 1, Batches: map[string]*scratchSQLBatch{
		previous.ID: {Batch: previous, Pending: []byte{0, 1}, Remaining: 1, Revealed: 1, LastRevealedAt: now - 60},
	}}
	dd, script := soldTestDB(t,
		soldSQLStep{contains: "ON DUPLICATE KEY UPDATE"}, stockTestLock(t, stock), stockTestOwners(),
		soldSQLStep{contains: "INSERT INTO `fg_game_storage`", check: func(args []driver.NamedValue) {
			if len(args) != 40*7 {
				t.Fatal("serial owners should be one bounded insert")
			}
			for i := 0; i < 40; i++ {
				if args[i*7].Value != int64(0) || args[i*7+3].Value != stockTestOwner(scope, newBook, i)[0] {
					t.Fatal("pending detail was written in a market ownership row")
				}
			}
		}},
		stockTestUpdate(t, func(s scratchSQLStock) {
			stored := s.Batches[newBook.ID]
			if len(s.Batches) != 2 || stored == nil || stored.Remaining != 40 || !stored.Batch.FullBook ||
				s.Batches[previous.ID].Pending[0] != 0 {
				t.Fatal("purchase changed original inventory", s)
			}
		}),
	)
	verifyStockSQL(t, script, "commit", dd.SaveScratchInventoryIssue(context.Background(), scope, newBook))

	// A unique-market insert or stock update failure does not commit partial ownership.
	dd, script = soldTestDB(t, soldSQLStep{contains: "ON DUPLICATE KEY UPDATE"}, stockTestLock(t, stock),
		stockTestOwners(), soldSQLStep{contains: "INSERT INTO"}, soldSQLStep{contains: "UPDATE", err: errors.New("disk unavailable")})
	verifyStockSQL(t, script, "rollback", dd.SaveScratchInventoryIssue(context.Background(), scope, newBook))
}

func TestScratchSQLInventoryConsumptionAndPurchaseReplayDoNotResurrectOrDoubleCount(t *testing.T) {
	ctx, scope := context.Background(), ScratchScope{7, 91061, 42, "CNY"}
	now := time.Now().Unix()
	batch := newScratchSQLBatchForTest("a", "ticket", 2, now-60)
	entry := &scratchSQLBatch{Batch: batch, Pending: []byte{1, 1}, Remaining: 2}
	stock := scratchSQLStock{Version: 1, Batches: map[string]*scratchSQLBatch{batch.ID: entry}}
	consume := func(dd *DBDao, index int, revealed bool) error {
		return dd.ConsumeScratchInventoryTicket(ctx, scope, batch.ID, index, batch.Serials[index], now, revealed)
	}
	dd, script := soldTestDB(t, stockTestLock(t, stock), stockTestUpdate(t, func(s scratchSQLStock) {
		row := s.Batches[batch.ID]
		if row.Remaining != 1 || row.Revealed != 1 || row.Pending[1] != 0 || row.LastRevealedAt != now {
			t.Fatal("incorrect reveal progress", row)
		}
	}))
	verifyStockSQL(t, script, "commit", consume(dd, 1, true))
	entry.Pending[1], entry.Remaining, entry.Revealed, entry.LastRevealedAt = 0, 1, 1, now
	dd, script = soldTestDB(t, stockTestLock(t, stock))
	verifyStockSQL(t, script, "commit", consume(dd, 1, true))
	dd, script = soldTestDB(t, soldSQLStep{contains: "ON DUPLICATE KEY UPDATE"}, stockTestLock(t, stock))
	verifyStockSQL(t, script, "commit", dd.SaveScratchInventoryIssue(ctx, scope, batch))
	dd, script = soldTestDB(t, stockTestLock(t, stock), soldSQLStep{contains: "DELETE FROM `fg_game_storage`"})
	verifyStockSQL(t, script, "commit", consume(dd, 0, false))
	missing := stockTestLock(t, scratchSQLStock{Version: 1})
	missing.values = nil
	dd, script = soldTestDB(t, missing, stockTestOwners(stockTestOwner(scope, batch, 0)))
	verifyStockSQL(t, script, "commit", consume(dd, 0, false))
	dd, script = soldTestDB(t, soldSQLStep{contains: "ON DUPLICATE KEY UPDATE"}, stockTestLock(t, scratchSQLStock{Version: 1}),
		stockTestOwners(stockTestOwner(scope, batch, 0), stockTestOwner(scope, batch, 1)), soldSQLStep{contains: "DELETE FROM `fg_game_storage`"})
	verifyStockSQL(t, script, "commit", dd.SaveScratchInventoryIssue(ctx, scope, batch))
	// Without proof of ownership, neither a final retirement nor a partial
	// existing purchase is silently accepted.
	dd, script = soldTestDB(t, missing, stockTestOwners())
	verifyStockSQL(t, script, "rollback", consume(dd, 0, false))
	dd, script = soldTestDB(t, soldSQLStep{contains: "ON DUPLICATE KEY UPDATE"}, stockTestLock(t, scratchSQLStock{Version: 1}),
		stockTestOwners(stockTestOwner(scope, batch, 0)))
	verifyStockSQL(t, script, "rollback", dd.SaveScratchInventoryIssue(ctx, scope, batch))
}

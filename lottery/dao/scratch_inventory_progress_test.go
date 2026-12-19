package dao

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func TestScratchInventoryRetirementKeepsOldBooksAndRejectsCorruptNewCounters(t *testing.T) {
	for _, old := range []bool{true, false} {
		name, batch := "corrupt-stock", "ggl-stock-"+strings.Repeat("b", 32)
		if old {
			name, batch = "old-book", "ggl-book-"+strings.Repeat("a", 32)
		}
		t.Run(name, func(t *testing.T) {
			rd, client := retentionRedis(t)
			ctx := context.Background()
			scope := ScratchScope{7, 91061, 42, "CNY"}
			key := scratchInventoryKey(scope)
			pending := "gogame:scratch:pending:" + scope.Key()
			sold := "gogame:scratch:sold:" + scope.Market() + ":ticket"
			id := batch + "-19"
			at := time.Now().Unix()
			round := retiredScratchRound("VOIDED", at)
			ticket := round["scratch"].(map[string]any)
			ticket["inventoryBatch"], ticket["roundId"] = batch, id
			raw, _ := json.Marshal(round)
			client.HSet(ctx, key, batch, "original template")
			client.HSet(ctx, "lottery_finance_rounds", id, raw)
			client.SAdd(ctx, pending, id)
			client.Set(ctx, sold, id, 0)
			if old {
				client.SAdd(ctx, pending, batch+"-00")
				if err := rd.DropScratchPending(scope, id, "ticket"); err != nil || !client.HExists(ctx, key, batch).Val() ||
					client.SIsMember(ctx, pending, id).Val() || !client.SIsMember(ctx, pending, batch+"-00").Val() {
					t.Fatal("legacy retirement lost another paid ticket", err)
				}
				return
			}
			for _, value := range []string{"", "0:5:0", "100:1:0", "bad"} {
				if value != "" {
					client.HSet(ctx, key, batch+":progress", value)
				}
				if err := rd.DropScratchPending(scope, id, "ticket"); err == nil ||
					!client.SIsMember(ctx, pending, id).Val() || client.PTTL(ctx, sold).Val() != -1 {
					t.Fatal("damaged inventory must retain ownership and fail closed", value, err)
				}
			}
			client.HSet(ctx, key, batch+":progress", "2:0:0")
			if err := rd.DropScratchPending(scope, id, "ticket"); err != nil ||
				client.HGet(ctx, key, batch+":progress").Val() != "1:0:0" {
				t.Fatal("refund must not count as a reveal", err)
			}
			if err := rd.DropScratchPending(scope, id, "ticket"); err != nil ||
				client.HGet(ctx, key, batch+":progress").Val() != "1:0:0" {
				t.Fatal("refund replay changed progress", err)
			}
		})
	}
}

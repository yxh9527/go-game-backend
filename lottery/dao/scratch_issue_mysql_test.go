package dao

import (
	"context"
	"database/sql/driver"
	"encoding/json"
	"fmt"
	"testing"
)

func TestScratchBookOwnershipUsesOneSQLTransaction(t *testing.T) {
	scope := ScratchScope{Agent: 7, GameID: 91061, UserID: 42, Currency: "CNY"}
	payloads := make([]string, 20)
	saved := make([][]driver.Value, len(payloads))
	for i := range payloads {
		serial, round := fmt.Sprintf("ticket-%02d", i), fmt.Sprintf("round-%02d", i)
		payloads[i] = fmt.Sprintf("{\"serialFull\":%q,\"roundId\":%q,\"userId\":42,\"currency\":\"CNY\"}", serial, round)
		key, err := scratchSoldKey(scope, serial)
		if err != nil {
			t.Fatal(err)
		}
		raw, _ := json.Marshal(scratchSoldOwner{Version: 1, Agent: 7, GameID: 91061, UserID: 42, Currency: "CNY", Serial: serial, RoundID: round})
		saved[i] = []driver.Value{key, string(raw), int64(0)}
	}
	for _, conflict := range []bool{false, true} {
		name := "commit"
		if conflict {
			name = "rollback"
			saved[19][1] = "{}"
		}
		t.Run(name, func(t *testing.T) {
			steps := []soldSQLStep{
				{contains: "ON DUPLICATE KEY UPDATE " + "\x60id\x60=\x60id\x60", check: func(args []driver.NamedValue) {
					if len(args) != 20*7 || args[0].Value != int64(0) {
						t.Fatalf("expected twenty ownership rows, args=%d", len(args))
					}
				}},
				{contains: "ORDER BY storage_key FOR UPDATE", columns: []string{"storage_key", "payload", "expire_at"}, values: saved},
			}
			if !conflict {
				steps = append(steps, soldSQLStep{contains: "ON DUPLICATE KEY UPDATE " + "\x60id\x60=\x60id\x60", check: func(args []driver.NamedValue) {
					if len(args) != 20*7 || args[0].Value != int64(42) {
						t.Fatalf("expected twenty ticket rows, args=%d", len(args))
					}
				}})
			}
			dd, script := soldTestDB(t, steps...)
			err := dd.SaveScratchIssueBatch(context.Background(), scope, payloads)
			if (err != nil) != conflict || len(script.steps) != 0 || script.log[0] != "begin" || script.log[len(script.log)-1] != name {
				t.Fatalf("unexpected batch result: %v %v", err, script.log)
			}
		})
	}
}

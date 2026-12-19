package dao

import (
	"context"
	"database/sql/driver"
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func TestFairProofWriteBatchUsesOneTransaction(t *testing.T) {
	now := time.Now()
	newProof := func(id string, version int64) map[string]any {
		return map[string]any{"proofId": strings.Repeat(id, 64), "agentId": int64(1), "gameRoomId": int64(2), "currentInning": int64(3), "version": version, "createdAt": now.UnixMilli(), "pokerList": []any{map[string]any{"encryptedStr": "test"}}}
	}
	a, b, c := newProof("a", 1), newProof("b", 1), newProof("c", 2)
	ra, _ := fairProofRow(a, now)
	rb, _ := fairProofRow(b, now)
	prior := newProof("c", 1)
	prior["viewers"] = []any{}
	rc, _ := fairProofRow(prior, now)
	c["viewers"] = []any{int64(7)}
	db, script := gogameTestDB(t,
		gogameSQLStep{contains: "VALUES (?,?,?,?,?,?,?,?,?),(?,?,?,?,?,?,?,?,?),(?,?,?,?,?,?,?,?,?)", check: func(args []driver.NamedValue) {
			if len(args) != 27 || args[0].Value != ra.ID {
				t.Fatalf("bad insert batch: %d", len(args))
			}
		}},
		gogameSQLStep{contains: "WHERE id IN (?,?,?) ORDER BY id FOR UPDATE", columns: []string{"id", "commitment", "version", "payload"}, values: [][]driver.Value{{ra.ID, ra.Commitment, int64(1), ra.Payload}, {rb.ID, "existing-different-commitment", int64(1), rb.Payload}, {rc.ID, rc.Commitment, int64(1), rc.Payload}}},
		gogameSQLStep{contains: "SET version=CASE id WHEN ? THEN ?", check: func(args []driver.NamedValue) {
			if len(args) != 5 || args[0].Value != rc.ID || args[1].Value != int64(2) {
				t.Fatal("only the newer valid proof should update")
			}
		}},
	)
	payload, _ := json.Marshal(map[string]any{"records": []any{c, b, a, nil}})
	v, err := (&DBDao{manager: db}).GogameCall(context.Background(), "fairProofWriteBatch", string(payload))
	if err != nil {
		t.Fatal(err)
	}
	receipts := v.(map[string]any)["results"].([]fairProofReceipt)
	if !receipts[0].Stored || receipts[1].Stored || receipts[1].Code != 9 || !receipts[2].Stored || receipts[3].Code != 3 {
		t.Fatalf("bad receipts %+v", receipts)
	}
	if len(script.steps) != 0 || script.log[0] != "begin" || script.log[len(script.log)-1] != "commit" {
		t.Fatalf("expected one committed batch: %v", script.log)
	}
}

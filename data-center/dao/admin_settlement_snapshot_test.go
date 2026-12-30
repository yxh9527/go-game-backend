package dao

import (
	"app/entity"
	"app/esindex"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"
)

func TestAdminSettlementTableIsScopedAndDoesNotAlterViewerReplay(t *testing.T) {
	const hash = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	room := roomHistoryFixture()
	room.Players = json.RawMessage(`[{"uid":42,"handPais":[0,25],"score":80,"xiaZhuData":100},{"uid":43,"handPais":[4,9],"showCards":[],"score":-50,"xiaZhuData":50,"wallet":123456,"operateList":[{"cards":[4,9]}]},{"uid":90000001,"isBot":true,"handPais":[7,8],"score":-30,"xiaZhuData":30}]`)
	room.DetailsByUser["42"] = json.RawMessage(`{"commonCards":[1,2,3,10,11],"replay":{"pot":180,"roundEvents":[{"operationType":6,"uid":43}]}}`)
	room.DetailsByUser["43"] = json.RawMessage(`{"privateField":true}`)
	key := roomHistoryDocumentID(room)
	snapshot := func(uid uint32, instance string) entity.CacheRecordsReq {
		report := map[string]any{"id": fmt.Sprint(uid), "gameId": "holdem", "roomId": room.RoomID, "roomType": 19, "roomInstanceId": instance, "inningId": instance + ":7", "inning": 7, "endedAt": room.EndedAt, "detail": map[string]any{"personalPlayer": map[string]any{"uid": uid, "handPais": []int{4, 9}}}, "effectiveBet": 100}
		raw, _ := json.Marshal(map[string]any{"userCenter": report})
		return entity.CacheRecordsReq{AgentId: 7, UserId: uid, Currency: "CNY", GameId: 91019, Hash: hash, Log: string(raw), Complete: true, RoundID: "700000120", FinancialRoundID: "gg-orig", Bet: 1, Win: 0.5}
	}
	for _, mode := range []string{"table", "missing", "wrong-room", "wrong-agent", "unsettled", "absent-owner"} {
		t.Run(mode, func(t *testing.T) {
			order := snapshot(42, room.RoomInstanceID)
			if mode == "unsettled" {
				order.Complete = false
			}
			current := room
			if mode == "wrong-room" {
				current.RoomInstanceID = "42e215ef-0b78-4a36-9cdf-0f23b1427c87"
			}
			if mode == "absent-owner" {
				current.Players = json.RawMessage(`[{"uid":43,"handPais":[4,9]}]`)
			}
			_, es, _ := centerFixture(t, func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				switch r.URL.Path {
				case "/" + esindex.Settlement() + "/_doc/" + hash:
					json.NewEncoder(w).Encode(map[string]any{"found": true, "_id": hash, "_source": order})
				case "/" + roomHistoryIndex() + "/_doc/" + key:
					if mode == "missing" {
						json.NewEncoder(w).Encode(map[string]any{"found": false, "_id": key})
						return
					}
					json.NewEncoder(w).Encode(map[string]any{"found": true, "_id": key, "_source": current})
				case "/" + esindex.Settlement() + "/_search":
					other := snapshot(43, room.RoomInstanceID)
					unrelated := snapshot(99, "42e215ef-0b78-4a36-9cdf-0f23b1427c87")
					hits := []any{map[string]any{"_source": order}, map[string]any{"_source": other}, map[string]any{"_source": unrelated}}
					json.NewEncoder(w).Encode(map[string]any{"hits": map[string]any{"hits": hits}})
				default:
					t.Errorf("unexpected lookup %s", r.URL.Path)
				}
			})
			q := AdminSnapshotQuery{Hash: hash, AgentID: 7, UserID: 42}
			if mode == "wrong-agent" {
				q.AgentID = 8
			}
			got, err := es.AdminSettlementSnapshot(context.Background(), q)
			if mode != "table" && mode != "missing" {
				if err == nil || got != nil {
					t.Fatal("accepted mismatched or incomplete hand", mode)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			raw, _ := json.Marshal(got)
			text := string(raw)
			if strings.Contains(text, `"uid":99`) || strings.Contains(text, "wallet") || strings.Contains(text, "operateList") || strings.Contains(text, "roundEvents") || strings.Contains(text, "privateField") {
				t.Fatal(text)
			}
			if mode == "missing" {
				if !strings.Contains(text, `"partial":true`) || !strings.Contains(text, `"uid":43`) {
					t.Fatal(text)
				}
				return
			}
			for _, field := range []string{`"handPais":[4,9]`, `"handPais":[7,8]`, `"commonCards":[1,2,3,10,11]`, `"xiaZhuData":50`, `"score":-50`, `"isBot":true`, `"folded":true`} {
				if !strings.Contains(text, field) {
					t.Fatalf("missing %s in %s", field, text)
				}
			}
			masked, _, err := roomHistoryDetailForViewer(room, 42)
			if err != nil || strings.Contains(string(masked), "[4,9]") || strings.Contains(string(masked), "[7,8]") {
				t.Fatal("player masking changed", err)
			}
		})
	}
}

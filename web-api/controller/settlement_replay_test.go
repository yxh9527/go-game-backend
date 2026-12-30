package controller

import (
	"app/entity"
	"app/esindex"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
	"web-api/common"
	"web-api/dao"

	"github.com/alicebob/miniredis/v2"
	"github.com/gin-gonic/gin"
	"github.com/olivere/elastic/v7"
	"github.com/redis/go-redis/v9"
)

// Use the actual data-center projection against two ES documents. There is
// no RPC server, service registration, or storage credential in this test.
func TestSettlementReplayScopedSnapshot(t *testing.T) {
	const id = "42e215ef-0b78-4a36-9cdf-0f23b1427c86"
	const hash = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	const ended int64 = 1798603478000
	ref := gin.H{"id": "7:holdem:" + id + ":3:12", "gameId": "holdem", "roomId": 700000, "roomType": 19,
		"roomInstanceId": id, "inningId": id + ":3", "inning": 3, "endedAt": ended, "net": -20, "effectiveBet": 20}
	log, _ := json.Marshal(gin.H{"userCenter": ref})
	row := entity.CacheRecordsReq{AgentId: 7, UserId: 12, GameId: 91019, Currency: "CNY", Hash: hash, PlayedDate: ended + 6,
		RoundID: "700000126", FinancialRoundID: "gg-original", Complete: true, Bet: 0.20, Log: string(log)}
	roomKey := fmt.Sprintf("%x", sha256.Sum256([]byte("7:"+id+":3")))
	var reads atomic.Int32
	var mismatch atomic.Bool
	var incomplete atomic.Bool
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.Method != http.MethodGet {
			t.Errorf("unexpected write: %s", r.Method)
		}
		switch r.URL.Path {
		case "/" + esindex.Settlement() + "/_doc/" + hash:
			source := row
			source.Complete = !incomplete.Load()
			json.NewEncoder(w).Encode(gin.H{"_id": hash, "found": true, "_source": source})
		case "/" + esindex.GogameRoomRecords() + "/_doc/" + roomKey:
			reads.Add(1)
			instance := id
			if mismatch.Load() {
				instance = "42e215ef-0b78-4a36-9cdf-0f23b1427c87"
			}
			room := gin.H{"id": id + ":3", "gameId": "holdem", "agentId": 7, "currency": "CNY", "roomId": 700000, "roomType": 19,
				"roomInstanceId": instance, "inningId": id + ":3", "inning": 3, "endedAt": ended,
				"players": []gin.H{
					{"uid": 12, "handPais": []int{1, 18}, "score": -20, "xiaZhuData": 20},
					{"uid": 43, "handPais": []int{28, 29}, "hole": []int{28, 29}, "showCards": []int{-1, -1}, "wallet": 89599, "cardTypeId": 10, "score": 20, "xiaZhuData": 2936},
				},
				"detailsByUser": gin.H{"12": gin.H{"commonCards": []int{4, 31, 24, 17, 39}, "replay": gin.H{"pot": 2956, "roundEvents": []string{"private"}}}}}
			json.NewEncoder(w).Encode(gin.H{"_id": roomKey, "found": true, "_source": room})
		default:
			t.Errorf("unexpected lookup %s", r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer backend.Close()
	es, err := elastic.NewClient(elastic.SetURL(backend.URL), elastic.SetSniff(false), elastic.SetHealthcheck(false))
	if err != nil {
		t.Fatal(err)
	}
	defer es.Stop()
	mr := miniredis.RunT(t)
	rd := &dao.RedisDao{Client: redis.NewClient(&redis.Options{Addr: mr.Addr()})}
	defer rd.Client.Close()
	run := func(role common.ACCOUNT_TYPE, agent int64, cache *dao.RedisDao) string {
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Set("agentId", agent)
		c.Set("accountType", int(role))
		c.Request = httptest.NewRequest("GET", "/?hash="+hash+"&userId=43&agentId=7&inning=45&adminTable=true", nil)
		serveReplay(c, es, cache, role == common.S)
		if w.Header().Get("Cache-Control") != "no-store" {
			t.Fatal("cacheable response")
		}
		return w.Body.String()
	}
	if !strings.Contains(run(common.S, 8, rd), `"code":404`) || !strings.Contains(run(common.S, 0, rd), `"code":403`) {
		t.Fatal("wrong agent allowed")
	}
	for _, role := range []common.ACCOUNT_TYPE{common.M, common.S, common.A, common.S} {
		body := run(role, 7, rd)
		for _, want := range []string{`"scope":"table"`, `"pot":2956`, `"commonCards":[4,31,24,17,39]`, `"handPais":[1,18]`, `"xiaZhuData":2936`, `"score":-20`} {
			if !strings.Contains(body, want) {
				t.Fatalf("missing %s in %s", want, body)
			}
		}
		for _, hidden := range []string{"wallet", "roundEvents", "private"} {
			if strings.Contains(body, hidden) {
				t.Fatal("extraneous data returned", hidden)
			}
		}
		admin := role != common.S
		if strings.Contains(body, "28,29") != admin || strings.Contains(body, "cardTypeId") != admin || strings.Contains(body, `"adminTable":true`) != admin {
			t.Fatal("snapshot not scoped to role", role, body)
		}
	}
	if reads.Load() != 2 {
		t.Fatal("expected one cached lookup per view", reads.Load())
	}
	if !strings.Contains(run(common.M, 0, nil), "28,29") {
		t.Fatal("cache should be optional")
	}
	incomplete.Store(true)
	if !strings.Contains(run(common.M, 0, rd), `"scope":"personal"`) {
		t.Fatal("unfinished hand returned from cache")
	}
	incomplete.Store(false)
	mr.FastForward(181 * time.Second)
	mismatch.Store(true)
	if !strings.Contains(run(common.M, 0, rd), `"scope":"personal"`) {
		t.Fatal("wrong room instance returned")
	}
}

func TestTableSnapshotRolesAndMaskedView(t *testing.T) {
	for _, role := range []common.ACCOUNT_TYPE{common.M, common.A, common.S, 0} {
		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		c.Set("accountType", int(role))
		c.Request = httptest.NewRequest("GET", "/?adminTable=true&accountType=1", nil)
		if canReadTableSnapshot(c, true) || canReadTableSnapshot(c, false) != (role == common.M || role == common.A) {
			t.Fatalf("role %d", role)
		}
	}
	q := replayQuery{replayRef: replayRef{RoomType: 19, RoomID: 700000, Inning: 2, RoomInstanceID: "instance"}, UserID: 42, AgentID: 7, Currency: "CNY"}
	raw, _ := json.Marshal(map[string]any{"records": []any{struct {
		replayQuery
		Detail gin.H `json:"detail"`
	}{q, gin.H{"commonCards": []int{4, 5, 6}, "firstGameList": []gin.H{{"uid": 42, "handPais": []int{0, 12}}, {"uid": 43, "showCards": []int{}, "handPais": []int{7, 8}, "isBot": true, "folded": true, "score": -80, "xiaZhuData": 80, "balance": 1000}}}}}})
	for _, admin := range []bool{true, false} {
		result := replaySnapshot(raw, q, admin)
		if result == nil {
			t.Fatal("missing hand")
		}
		b, _ := json.Marshal(result)
		if strings.Contains(string(b), "balance") || strings.Contains(string(b), `"handPais":[7,8]`) != admin || strings.Contains(string(b), `"adminTable":true`) != admin {
			t.Fatal(string(b))
		}
	}
}

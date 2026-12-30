package controller

import (
	"app/entity/view"
	"app/esindex"
	"context"
	"encoding/json"
	"fmt"
	"micro_service/services"
	"net"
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
	"google.golang.org/grpc"
	"google.golang.org/grpc/metadata"
)

type testReplayServer struct {
	services.UnimplementedGogameStorageServiceServer
	t          *testing.T
	ref        replayQuery
	calls      atomic.Int32
	adminCalls atomic.Int32
}

func (s *testReplayServer) Call(ctx context.Context, req *services.GogameStorageRequest) (*services.GogameStorageResponse, error) {
	reply := s.ref
	admin := req.Operation == "adminSettlementSnapshot"
	if !admin && s.calls.Add(1) > 1 {
		reply.RoomInstanceID = "42e215ef-0b78-4a36-9cdf-0f23b1427c87"
		reply.InningID = reply.RoomInstanceID + ":2"
	}
	var q map[string]any
	if admin {
		s.adminCalls.Add(1)
		if json.Unmarshal([]byte(req.Payload), &q) != nil || q["hash"] != strings.Repeat("a", 32) || q["agentId"] != float64(7) || q["userId"] != float64(42) || len(q) != 3 {
			s.t.Error("admin query must bind to the original settlement")
		}
	} else if req.Operation != "userCenter" || json.Unmarshal([]byte(req.Payload), &q) != nil || q["kind"] != "round" ||
		q["roomInstanceId"] != s.ref.RoomInstanceID || q["userId"] != float64(42) || q["agentId"] != float64(7) ||
		q["inning"] != float64(2) || q["roomId"] != float64(700000) || q["currency"] != "CNY" ||
		q["startTime"] != float64(s.ref.EndedAt) || q["endTime"] != float64(s.ref.EndedAt+300) {
		s.t.Error("incorrect player or hand query")
	}
	if len(metadata.ValueFromIncomingContext(ctx, "x-gogame-storage-token")) != 1 {
		s.t.Error("missing service metadata")
	}
	raw, _ := json.Marshal(map[string]any{"records": []any{struct {
		replayQuery
		Detail gin.H `json:"detail"`
	}{reply, gin.H{
		"firstGameList": []gin.H{
			{"uid": 42, "handPais": []int{0, 25}, "score": 100, "xiaZhuData": 50},
			{"uid": 43, "handPais": []int{28, 29}, "hole": []int{28, 29}, "showCards": []int{-1, -1}, "wallet": 89599, "cardTypeId": 10, "score": -100},
		},
		"replay": gin.H{"pot": 150, "roundEvents": []string{"private"}},
	}}}})
	return &services.GogameStorageResponse{Phase: "result", Payload: string(raw)}, nil
}

func TestSettlementReplayScopedSnapshot(t *testing.T) {
	const id = "42e215ef-0b78-4a36-9cdf-0f23b1427c86"
	const hash = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	ref := replayRef{19, 700000, id, 2, id + ":2", 1798510453987, "holdem"}
	server := &testReplayServer{t: t, ref: replayQuery{ref, 42, 7, "CNY"}}
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	svc := grpc.NewServer()
	services.RegisterGogameStorageServiceServer(svc, server)
	go svc.Serve(listener)
	defer svc.Stop()
	mr := miniredis.RunT(t)
	rd := &dao.RedisDao{Client: redis.NewClient(&redis.Options{Addr: mr.Addr()})}
	defer rd.Client.Close()
	if err = mr.Set("/grpc/registry/go-datacenter/go-datacenter-1", fmt.Sprintf(`{"name":"go-datacenter","addr":"127.0.0.1","port":%d}`, listener.Addr().(*net.TCPAddr).Port)); err != nil {
		t.Fatal(err)
	}
	log, _ := json.Marshal(gin.H{"userCenter": ref})
	row := view.Settlement{AgentId: 7, UserId: 42, CurrencyType: "CNY", Hash: hash, BeginTime: ref.EndedAt + 300, Complete: true, Log: string(log)}
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/"+esindex.Settlement()+"/_doc/"+hash {
			t.Errorf("unexpected path %s", r.URL.Path)
		}
		json.NewEncoder(w).Encode(gin.H{"_id": hash, "found": true, "_source": row})
	}))
	defer backend.Close()
	es, err := elastic.NewClient(elastic.SetURL(backend.URL), elastic.SetSniff(false), elastic.SetHealthcheck(false))
	if err != nil {
		t.Fatal(err)
	}
	defer es.Stop()
	run := func(agent int64) string {
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Set("agentId", agent)
		c.Request = httptest.NewRequest("GET", "/?hash="+hash+"&userId=43&agentId=7&inning=45", nil)
		serveReplay(c, es, true, func(ctx context.Context, q replayQuery, at int64) (gin.H, error) {
			return readPlayerReplay(ctx, rd, "fixture", q, at)
		})
		return w.Body.String()
	}
	if !strings.Contains(run(8), `"code":404`) || !strings.Contains(run(0), `"code":403`) {
		t.Fatal("wrong agent allowed")
	}
	for i := 0; i < 2; i++ {
		body := run(7)
		for _, want := range []string{`"scope":"table"`, `"pot":150`, `"handPais":[0,25]`, `"handPais":[-1,-1]`} {
			if !strings.Contains(body, want) {
				t.Fatalf("missing %s in %s", want, body)
			}
		}
		for _, hidden := range []string{"28,29", "wallet", "roundEvents", "cardTypeId", "private"} {
			if strings.Contains(body, hidden) {
				t.Fatal("hidden data returned", hidden)
			}
		}
	}
	for i := 0; i < 2; i++ {
		snapshot, err := readSettlementSnapshot(context.Background(), rd, "fixture", server.ref, row.BeginTime, hash)
		b, _ := json.Marshal(snapshot)
		if err != nil || !strings.Contains(string(b), `"adminTable":true`) || !strings.Contains(string(b), `"handPais":[28,29]`) || strings.Contains(string(b), "wallet") {
			t.Fatal("missing admin-only cards", err, string(b))
		}
	}
	if server.adminCalls.Load() != 1 || strings.Contains(run(7), "28,29") {
		t.Fatal("admin and agent caches must be isolated")
	}
	if server.calls.Load() != 1 {
		t.Fatal("expected cached result")
	}
	mr.FastForward(181 * time.Second)
	if !strings.Contains(run(7), `"scope":"personal"`) {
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

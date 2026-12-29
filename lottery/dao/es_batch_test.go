package dao

import (
	"app/batchwriter"
	"app/entity"
	"bufio"
	"context"
	"crypto/md5"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/olivere/elastic/v7"
	"github.com/redis/go-redis/v9"
)

func TestBulkRetryWithStableRecordAndBillIDs(t *testing.T) {
	for _, kind := range []string{"record", "bill"} {
		t.Run(kind, func(t *testing.T) {
			var ids [][]string
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				scan := bufio.NewScanner(r.Body)
				var current []string
				for scan.Scan() {
					var head map[string]map[string]any
					if err := json.Unmarshal(scan.Bytes(), &head); err != nil {
						t.Error(err)
						return
					}
					current = append(current, head["index"]["_id"].(string))
					scan.Scan()
				}
				ids = append(ids, current)
				w.Header().Set("Content-Type", "application/json")
				if len(ids) == 1 {
					w.WriteHeader(503)
					fmt.Fprint(w, `{"error":"temporarily unavailable","status":503}`)
					return
				}
				fmt.Fprint(w, `{"errors":false,"items":[{"index":{"status":201}},{"index":{"status":200}}]}`)
			}))
			defer server.Close()
			client, err := elastic.NewClient(elastic.SetURL(server.URL), elastic.SetSniff(false), elastic.SetHealthcheck(false), elastic.SetMaxRetries(0))
			if err != nil {
				t.Fatal(err)
			}
			defer client.Stop()
			es := NewESDao(client)
			in := make(chan int, 2)
			in <- 1
			in <- 2
			close(in)
			ctx, cancel := context.WithTimeout(context.Background(), time.Second)
			defer cancel()
			left := batchwriter.Run(ctx, in, 2, time.Millisecond, func(batch []int) error {
				if kind == "record" {
					return es.BulkRecordsSave([]*entity.CacheRecordsReq{{AgentId: 1, UserId: 10, RoundID: "round-1"}, {AgentId: 1, UserId: 20, RoundID: "round-1"}})
				}
				return es.BulkBillsSave([]*entity.CacheBillsReq{{AgentId: 1, UserId: 10, FlowingWaterOn: "bill-1"}, {AgentId: 1, UserId: 10, FlowingWaterOn: "bill-2"}})
			}, nil)
			if len(left) != 0 || len(ids) != 2 || !reflect.DeepEqual(ids[0], ids[1]) || ids[0][0] == ids[0][1] || ids[0][0] == "" {
				t.Fatalf("left=%v ids=%v", left, ids)
			}
		})
	}
}

func TestBulkSettlementPublicRoundNumberDoesNotReplaceFinancialDocumentID(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		scan := bufio.NewScanner(r.Body)
		for _, financialID := range []string{"finance-a", "finance-b"} {
			var index map[string]map[string]string
			var row entity.CacheRecordsReq
			if !scan.Scan() || json.Unmarshal(scan.Bytes(), &index) != nil || !scan.Scan() || json.Unmarshal(scan.Bytes(), &row) != nil {
				t.Error("missing index operation or settlement document")
				return
			}
			wantID := fmt.Sprintf("%x", md5.Sum([]byte("7|42|"+financialID)))
			if row.RoundID != "1456" || row.FinancialRoundID != financialID || row.Hash != wantID || index["index"]["_id"] != wantID {
				t.Errorf("round %s: row=%+v index=%v", financialID, row, index)
			}
		}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"errors":false,"items":[{"index":{"status":201}},{"index":{"status":201}}]}`)
	}))
	defer server.Close()
	client, err := elastic.NewClient(elastic.SetURL(server.URL), elastic.SetSniff(false), elastic.SetHealthcheck(false))
	if err != nil {
		t.Fatal(err)
	}
	defer client.Stop()
	if err := NewESDao(client).BulkRecordsSave([]*entity.CacheRecordsReq{
		{AgentId: 7, UserId: 42, RoundID: "1456", FinancialRoundID: "finance-a"},
		{AgentId: 7, UserId: 42, RoundID: "1456", FinancialRoundID: "finance-b"},
	}); err != nil {
		t.Fatal(err)
	}
}

func TestBulkRejectsHTTP200WithFailedOrMissingItems(t *testing.T) {
	for _, response := range []string{
		`{"errors":true,"items":[{"index":{"status":201}},{"index":{"status":429,"error":{"type":"rejected","reason":"busy"}}}]}`,
		`{"errors":false,"items":[{"index":{"status":400}},{"index":{"status":201}}]}`,
		`{"errors":false,"items":[{"index":{"status":201}}]}`,
	} {
		t.Run(fmt.Sprint(len(response)), func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				fmt.Fprint(w, response)
			}))
			defer server.Close()
			client, err := elastic.NewClient(elastic.SetURL(server.URL), elastic.SetSniff(false), elastic.SetHealthcheck(false), elastic.SetMaxRetries(0))
			if err != nil {
				t.Fatal(err)
			}
			defer client.Stop()
			es := NewESDao(client)
			if err := es.BulkRecordsSave([]*entity.CacheRecordsReq{{RoundID: "a"}, {RoundID: "b"}}); err == nil {
				t.Fatal("record failure swallowed")
			}
			if err := es.BulkBillsSave([]*entity.CacheBillsReq{{FlowingWaterOn: "a"}, {FlowingWaterOn: "b"}}); err == nil {
				t.Fatal("bill failure swallowed")
			}
			if err := es.BulkBillsSave([]*entity.CacheBillsReq{{}}); err == nil || !strings.Contains(err.Error(), "identity") {
				t.Fatal("missing bill identity accepted")
			}
		})
	}
}

func TestPublicRoundRedisRolloverAndConcurrentRetries(t *testing.T) {
	mr := miniredis.RunT(t)
	client := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	defer client.Close()
	const prefix = entity.PublicRoundNamespace
	ctx := context.Background()
	eval := func(script string, keys []string) ([]string, error) {
		return client.Eval(ctx, script, keys).StringSlice()
	}
	batch := []*entity.CacheRecordsReq{
		{PublicRoundPrefix: 700000, PublicRoundKey: "hand:id:1", RoundID: "gg-one", UserId: 1},
		{PublicRoundPrefix: 700000, PublicRoundKey: "hand:id:1", RoundID: "gg-one", UserId: 2},
		{PublicRoundPrefix: 6100, PublicRoundKey: "ticket:1:ticket-123", RoundID: "ggl-ticket"},
		{GameId: 48, AgentId: 1, RoundID: "000012345678901234567890"},
	}
	if err := mr.Set(prefix+"counter", "99999998"); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		rows, err := entity.PublicRoundRows(batch, eval)
		if err != nil {
			t.Fatal(err)
		}
		for j, want := range []string{"70000099999999", "70000099999999", "61000", "481"} {
			if rows[j].RoundID != want || rows[j].FinancialRoundID != batch[j].RoundID || batch[j].FinancialRoundID != "" {
				t.Fatalf("unexpected round %d: %+v", j, rows[j])
			}
		}
	}
	type result struct {
		id  string
		err error
	}
	results := make(chan result, 48)
	for i := 0; i < cap(results); i++ {
		go func(i int) {
			// Two writers for each of 24 distinct hands.
			key := fmt.Sprintf("hand:id:%d", i%24+2)
			values, err := eval(entity.PublicRoundScript, []string{prefix + "counter", prefix + key})
			if err != nil {
				results <- result{err: err}
				return
			}
			results <- result{id: values[0]}
		}(i)
	}
	counts := map[string]int{}
	for i := 0; i < cap(results); i++ {
		got := <-results
		if got.err != nil {
			t.Fatal(got.err)
		}
		counts[got.id]++
	}
	for n := 2; n <= 25; n++ {
		if counts[fmt.Sprint(n)] != 2 {
			t.Fatal(counts)
		}
	}
	if value, _ := mr.Get(prefix + "counter"); value != "25" || mr.TTL(prefix+"counter") != 0 || mr.TTL(prefix+"hand:id:1") != 24*time.Hour {
		t.Fatal("wrong counter or expiry", value)
	}
}

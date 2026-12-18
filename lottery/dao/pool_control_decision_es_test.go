package dao

import (
	"app/esindex"
	"bufio"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/olivere/elastic/v7"
)

func TestAddPoolControlDecisionUsesPoolRecordLogIndex(t *testing.T) {
	var index string
	var body map[string]any
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		scanner := bufio.NewScanner(r.Body)
		if !scanner.Scan() {
			t.Error("missing body")
			return
		}
		if err := json.Unmarshal(scanner.Bytes(), &body); err != nil {
			t.Error(err)
			return
		}
		// olivere Index path is /<index>/_doc
		index = r.URL.Path
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"result":"created","_index":"go_pool_record_log","_id":"1","_version":1}`)
	}))
	defer server.Close()
	client, err := elastic.NewClient(elastic.SetURL(server.URL), elastic.SetSniff(false), elastic.SetHealthcheck(false))
	if err != nil {
		t.Fatal(err)
	}
	defer client.Stop()

	NewESDao(client).AddPoolControlDecision(&PoolControlDecisionLog{
		DecisionId:          "dec-1",
		Reason:              "PREFERRED",
		RequestId:           "req-1",
		RoundId:             "r-1",
		GameId:              100,
		Agent:               1,
		Level:               1,
		Mode:                "PLAYER_WIN",
		SelectedCandidateId: "win",
		CandidateCount:      3,
		Ts:                  1700000000,
	})
	if body["kind"] != PoolControlDecisionKind {
		t.Fatalf("kind=%v", body["kind"])
	}
	if body["decisionId"] != "dec-1" || body["requestId"] != "req-1" {
		t.Fatalf("body=%v", body)
	}
	want := "/" + esindex.PoolRecordLog() + "/_doc"
	if index != want && index != want+"/" {
		t.Fatalf("index path=%q want prefix %q", index, want)
	}
}

func TestAddPoolControlDecisionESFailureOnlyLogs(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(503)
		fmt.Fprint(w, `{"error":"unavailable"}`)
	}))
	defer server.Close()
	client, err := elastic.NewClient(elastic.SetURL(server.URL), elastic.SetSniff(false), elastic.SetHealthcheck(false), elastic.SetMaxRetries(0))
	if err != nil {
		t.Fatal(err)
	}
	defer client.Stop()

	// Must not panic; failure is swallowed after error log.
	NewESDao(client).AddPoolControlDecision(&PoolControlDecisionLog{DecisionId: "x", RequestId: "y"})
	NewESDao(nil).AddPoolControlDecision(&PoolControlDecisionLog{DecisionId: "x"})
	(*ESDao)(nil).AddPoolControlDecision(&PoolControlDecisionLog{DecisionId: "x"})
}

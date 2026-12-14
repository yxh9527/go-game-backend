package controller

import (
	"app/entity"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	. "web-api/common"
)

func TestMatchManagementUsesPlatformPermissionAndInternalCredential(t *testing.T) {
	NewUrlPloy()
	server := gin.New()
	calls := make(chan struct{ path, token, agent, query string }, 4)
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls <- struct{ path, token, agent, query string }{
			r.URL.Path, r.Header.Get("X-Admin-Token"), r.Header.Get("X-Agent-Id"), r.URL.RawQuery,
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusConflict)
		w.Write([]byte(`{"code":409,"msg":"state changed"}`))
	}))
	defer upstream.Close()
	registerMatchManagement(server, "fixture-service-token", func(context.Context) (string, error) { return upstream.URL, nil })
	login := func(role ACCOUNT_TYPE) string {
		raw, err := json.Marshal(entity.LoginInfo{Id: 17, UserType: int32(role)})
		if err != nil {
			t.Fatal(err)
		}
		token, err := AesEncrypt(entity.AesKey, entity.AesIV, raw)
		if err != nil {
			t.Fatal(err)
		}
		return token
	}
	call := func(method, operation, token, agent string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, matchManagementPath+operation+"?token="+url.QueryEscape(token), strings.NewReader("{}"))
		req.Header.Set("X-Admin-Token", "untrusted-browser-header")
		req.Header.Set("X-Agent-Id", agent)
		recorder := httptest.NewRecorder()
		server.ServeHTTP(recorder, req)
		return recorder
	}
	platform := login(M)
	for _, test := range []struct {
		method, operation, token, agent string
		want                            int
	}{
		{"GET", "/matches", "", "7", http.StatusForbidden},
		{"GET", "/matches", login(A), "7", http.StatusForbidden},
		{"GET", "/matches", login(S), "7", http.StatusForbidden},
		{"POST", "/publications/all-agents", login(A), "7", http.StatusForbidden},
		{"POST", "/publications/all-agents", "", "7", http.StatusForbidden},
		{"POST", "/internal/v1/tournament", platform, "7", http.StatusNotFound},
		{"GET", "/matches", platform, "", http.StatusBadRequest},
		{"GET", "/matches", platform, "-7", http.StatusBadRequest},
	} {
		if got := call(test.method, test.operation, test.token, test.agent); got.Code != test.want {
			t.Fatalf("%s %s: got %d, want %d", test.method, test.operation, got.Code, test.want)
		}
	}
	if len(calls) != 0 {
		t.Fatal("unauthorized or invalid operation reached match")
	}
	response := call("PUT", "/matches/12/pause", platform, "7")
	if response.Code != http.StatusConflict {
		t.Fatalf("got %d, want upstream 409", response.Code)
	}
	select {
	case forwarded := <-calls:
		if forwarded.path != "/internal/v1/management/matches/12/pause" || forwarded.token != "fixture-service-token" || forwarded.agent != "7" || forwarded.query != "" {
			t.Fatal("wrong upstream route, scope or credential")
		}
	default:
		t.Fatal("match request was not forwarded")
	}
}

func TestMatchPublicationIgnoresBrowserTargets(t *testing.T) {
	body, err := matchPublicationBody(context.Background(), []byte(`{"requestId":"publication-test-001","agents":[999],"match":{"championship_name":"all"}}`), func(context.Context) ([]int64, error) { return []int64{11, 22}, nil })
	if err != nil {
		t.Fatal(err)
	}
	var out struct {
		Agents    []int64 `json:"agents"`
		RequestId string  `json:"requestId"`
	}
	if json.Unmarshal(body, &out) != nil || len(out.Agents) != 2 || out.Agents[0] != 11 || out.Agents[1] != 22 {
		t.Fatalf("invalid targets %s", body)
	}
}

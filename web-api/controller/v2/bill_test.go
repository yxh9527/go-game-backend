package v2

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"app/esindex"
	"github.com/gin-gonic/gin"
	"github.com/olivere/elastic/v7"
)

func TestBillListResolvesPublicRoundForTheRequestedAccount(t *testing.T) {
	var lookups, bills int
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		query := string(raw)
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/" + esindex.Settlement() + "/_search":
			lookups++
			for _, field := range []string{`"userId":12`, `"agentId":1`, `"roundID":{"query":"25011152-1"}`} {
				if !strings.Contains(query, field) {
					t.Errorf("settlement scope missing %s: %s", field, query)
				}
			}
			io.WriteString(w, `{"hits":{"total":{"value":2,"relation":"eq"},"hits":[{"_source":{"roundID":"25011152-1","financialRoundID":"gg-original"}},{"_source":{"roundID":"25011152-10","financialRoundID":"gg-wrong"}}]}}`)
		case "/" + esindex.FlowingWater() + "/_search":
			bills++
			for _, field := range []string{`"userId":12`, `"agentId":1`, `"roundId":{"query":"gg-original"}`, `"createTime"`, `"symbol":"test"`} {
				if !strings.Contains(query, field) {
					t.Errorf("bill filter missing %s: %s", field, query)
				}
			}
			if strings.Contains(query, "gg-wrong") || strings.Contains(query, `"agentId":99`) {
				t.Errorf("wrong scope: %s", query)
			}
			io.WriteString(w, `{"hits":{"total":{"value":1,"relation":"eq"},"hits":[{"_source":{"userId":12,"agentId":1,"roundId":"gg-original","flowingWaterOn":"bill-1","bet":-10}}]}}`)
		default:
			t.Errorf("unexpected request: %s", r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer backend.Close()
	es, err := elastic.NewClient(elastic.SetURL(backend.URL), elastic.SetSniff(false), elastic.SetHealthcheck(false))
	if err != nil {
		t.Fatal(err)
	}
	defer es.Stop()
	router := gin.New()
	router.GET("/bills", func(c *gin.Context) { c.Set("agentId", int64(1)); billList(c, es) })
	for _, id := range []string{"25011152-1", "gg-original"} {
		req := httptest.NewRequest(http.MethodGet, "/bills?userId=12&agentId=99&startTime=1&endTime=2&symbol=test&officeNumber="+id, nil)
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		if rec.Code != 200 || !strings.Contains(rec.Body.String(), `"flowingWaterOn":"bill-1"`) {
			t.Fatalf("%s: %d %s", id, rec.Code, rec.Body.String())
		}
	}
	if lookups != 1 || bills != 2 {
		t.Fatalf("settlement lookups=%d bill queries=%d", lookups, bills)
	}
}

package v2

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestSettlementLookupUsesStoredPublicOrFinancialID(t *testing.T) {
	for _, number := range []string{"7000000", "7000001", "70000099999999", "70000017984539932", "ggl1-261228-0023681-01-8", "48179845399300123456789912345678"} {
		source, err := settlementRoundQuery(number).Source()
		if err != nil {
			t.Fatal(err)
		}
		raw, err := json.Marshal(source)
		if err != nil || strings.Contains(string(raw), "playedDate") {
			t.Fatal("lookup must not infer the timestamp", err)
		}
		for _, field := range []string{"roundID.keyword", "financialRoundID.keyword"} {
			if !strings.Contains(string(raw), "\""+field+"\":\""+number+"\"") {
				t.Fatalf("missing %s: %s", field, raw)
			}
		}
	}
}

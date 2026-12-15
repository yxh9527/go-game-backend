package view

import (
	"encoding/json"
	"testing"

	"github.com/shopspring/decimal"
)

func TestBillNormalizeAwardAndZeroBetOnRebate(t *testing.T) {
	raw := []byte(`{"desc":"返奖","bet":-2.5,"award":1.5,"currentScore":99952.95}`)
	bill := &Bill{}
	if err := json.Unmarshal(raw, bill); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	bill.Normalize()
	if !bill.Bets.IsZero() {
		t.Fatalf("bet want 0, got %s", bill.Bets)
	}
	wantAward := decimal.RequireFromString("1.5")
	if !bill.Award.Equal(wantAward) {
		t.Fatalf("award want 1.5, got %s", bill.Award)
	}

	out, err := json.Marshal(bill)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	var probe map[string]json.RawMessage
	if err := json.Unmarshal(out, &probe); err != nil {
		t.Fatalf("probe: %v", err)
	}
	if _, ok := probe["award"]; !ok {
		t.Fatal("award missing from json")
	}
}

func TestBillNormalizeKeepsBetOnWager(t *testing.T) {
	bill := &Bill{Msg: "下注", Bets: decimal.RequireFromString("-2.5")}
	bill.Normalize()
	if !bill.Bets.Equal(decimal.RequireFromString("-2.5")) {
		t.Fatalf("bet want -2.5, got %s", bill.Bets)
	}
	if !bill.Award.IsZero() {
		t.Fatalf("award want 0, got %s", bill.Award)
	}
}

func TestBillNormalizeSettlementCredit(t *testing.T) {
	for _, fixture := range []struct{ bet, award int64 }{{10, 0}, {0, 10}, {10, 10}} {
		bill := &Bill{Msg: "settlement", Bets: decimal.NewFromInt(fixture.bet), Award: decimal.NewFromInt(fixture.award), UserScore: decimal.RequireFromString("99953.02")}
		bill.Normalize()
		if !bill.Bets.IsZero() || !bill.Award.Equal(decimal.NewFromInt(10)) || !bill.UserScore.Sub(bill.Bets.Add(bill.Award)).Equal(decimal.RequireFromString("99943.02")) {
			t.Fatalf("settlement %v: bet=%s award=%s balance=%s", fixture, bill.Bets, bill.Award, bill.UserScore)
		}
	}
}

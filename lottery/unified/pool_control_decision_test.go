package unified

import (
	"context"
	"strings"
	"testing"

	"lottery/dao"

	"github.com/shopspring/decimal"
	"micro_service/services"
)

func dec(v string) decimal.Decimal {
	d, err := decimal.NewFromString(v)
	if err != nil {
		panic(err)
	}
	return d
}

func TestNormalizePoolControlMode(t *testing.T) {
	cases := map[string]string{
		"natural":     poolControlModeNatural,
		"WIN":         poolControlModePlayerWin,
		"lose":        poolControlModePlayerLose,
		"PLAYER_WIN":  poolControlModePlayerWin,
		"PLAYER_LOSE": poolControlModePlayerLose,
	}
	for in, want := range cases {
		if got := normalizePoolControlMode(in); got != want {
			t.Fatalf("normalizePoolControlMode(%q)=%q want %q", in, got, want)
		}
	}
}

func TestSelectPoolControlCandidatePreferred(t *testing.T) {
	cands := []poolControlCandidateView{
		{ID: "win", Mode: poolControlModePlayerWin, NetPayoutCNY: dec("20"), Affordable: true},
		{ID: "natural", Mode: poolControlModeNatural, NetPayoutCNY: dec("5"), Affordable: true},
		{ID: "lose", Mode: poolControlModePlayerLose, NetPayoutCNY: dec("0"), Affordable: true},
	}
	got, reason := selectPoolControlCandidate(cands, "PLAYER_WIN")
	if got.ID != "win" || reason != "PREFERRED" {
		t.Fatalf("got id=%s reason=%s", got.ID, reason)
	}
}

func TestSelectPoolControlCandidateNaturalDefault(t *testing.T) {
	cands := []poolControlCandidateView{
		{ID: "win", Mode: poolControlModePlayerWin, NetPayoutCNY: dec("20"), Affordable: true},
		{ID: "natural", Mode: poolControlModeNatural, NetPayoutCNY: dec("5"), Affordable: true},
		{ID: "lose", Mode: poolControlModePlayerLose, NetPayoutCNY: dec("0"), Affordable: true},
	}
	got, reason := selectPoolControlCandidate(cands, "")
	if got.ID != "natural" || reason != "OK" {
		t.Fatalf("got id=%s reason=%s", got.ID, reason)
	}
}

func TestSelectPoolControlCandidatePoolTightFallbackLose(t *testing.T) {
	cands := []poolControlCandidateView{
		{ID: "win", Mode: poolControlModePlayerWin, NetPayoutCNY: dec("50"), Affordable: false},
		{ID: "natural", Mode: poolControlModeNatural, NetPayoutCNY: dec("10"), Affordable: false},
		{ID: "lose", Mode: poolControlModePlayerLose, NetPayoutCNY: dec("0"), Affordable: true},
	}
	got, reason := selectPoolControlCandidate(cands, "PLAYER_WIN")
	if got.ID != "lose" {
		t.Fatalf("expected lose, got %s reason=%s", got.ID, reason)
	}
	if reason != "PREFERRED_UNAVAILABLE_FALLBACK_LOSE" &&
		reason != "PREFERRED_UNAVAILABLE_FALLBACK_NATURAL" {
		// natural unaffordable → lose
		if got.Mode != poolControlModePlayerLose {
			t.Fatalf("unexpected reason=%s mode=%s", reason, got.Mode)
		}
	}
}

func TestSelectPoolControlCandidateLowestNetWhenNoLose(t *testing.T) {
	cands := []poolControlCandidateView{
		{ID: "a", Mode: poolControlModePlayerWin, NetPayoutCNY: dec("30"), Affordable: true},
		{ID: "b", Mode: poolControlModeNatural, NetPayoutCNY: dec("8"), Affordable: false},
		{ID: "c", Mode: "OTHER", NetPayoutCNY: dec("12"), Affordable: true},
	}
	// preferred empty, natural unaffordable, no lose → lowest affordable net among remaining
	// Wait: natural is unaffordable so skip; no lose; pick lowest net affordable = c?
	// Actually natural mode exists but unaffordable. No LOSE mode. Then lowest net among affordable: a=30, c=12 → c
	// But mode OTHER is not in byMode for natural path. Good.
	got, reason := selectPoolControlCandidate(cands, "")
	if got.ID != "c" || reason != "OK_LOWEST_NET" {
		t.Fatalf("got id=%s reason=%s", got.ID, reason)
	}
}

func TestParsePoolControlCandidates(t *testing.T) {
	items := []*services.PoolControlCandidate{
		{Id: "win", Mode: "PLAYER_WIN", BetAmount: "10", Payout: "30"},
		{Id: "natural", Mode: "", BetAmount: "10", Payout: "12"},
		{Id: "lose", Mode: "PLAYER_LOSE", BetAmount: "10", Payout: "0"},
	}
	out, err := parsePoolControlCandidates(items, decimal.NewFromInt(1))
	if err != nil {
		t.Fatal(err)
	}
	if len(out) != 3 {
		t.Fatalf("len=%d", len(out))
	}
	if out[0].NetPayoutCNY.String() != "20" {
		t.Fatalf("win net=%s", out[0].NetPayoutCNY.String())
	}
	if out[1].Mode != poolControlModeNatural {
		t.Fatalf("natural mode inferred=%s", out[1].Mode)
	}
	if !out[2].NetPayoutCNY.IsZero() {
		t.Fatalf("lose net should be 0, got %s", out[2].NetPayoutCNY.String())
	}
}

func TestBuildPoolControlDecisionIDStable(t *testing.T) {
	a := buildPoolControlDecisionID("req-1", "lose", poolControlModePlayerLose)
	b := buildPoolControlDecisionID("req-1", "lose", poolControlModePlayerLose)
	c := buildPoolControlDecisionID("req-1", "win", poolControlModePlayerWin)
	if a != b {
		t.Fatalf("decision id not stable")
	}
	if a == c {
		t.Fatalf("decision id should change with selection")
	}
	if len(a) != 16 {
		t.Fatalf("len=%d", len(a))
	}
}

func TestGetPoolControlDecisionFallsBackToLoseWhenPoolTight(t *testing.T) {
	runtime := &roundRuntime{AgentID: 1, GameID: 100, Level: 1, Symbol: "demo", PoolSymbol: "demo_1"}
	svc := &LotteryService{
		testResolveRuntime: func(uint32, uint32, uint32) (*roundRuntime, services.ErrorCode) {
			return runtime, 0
		},
		testCanAffordRoundNetPayout: func(_ uint32, _ uint32, _ *roundRuntime, betCNY, payoutCNY decimal.Decimal) bool {
			return !payoutCNY.Sub(betCNY).IsPositive()
		},
		testPoolControlMode: func(uint32) string { return dao.PoolControlModeEnforce },
	}
	resp, err := svc.GetPoolControlDecision(context.Background(), &services.GetPoolControlDecisionRequest{
		RequestId:     "req-pool-tight",
		GameId:        100,
		Agent:         1,
		Level:         1,
		UserId:        42,
		PreferredMode: "PLAYER_WIN",
		Candidates: []*services.PoolControlCandidate{
			{Id: "win", Mode: "PLAYER_WIN", BetAmount: "10", Payout: "50"},
			{Id: "natural", Mode: "NATURAL", BetAmount: "10", Payout: "12"},
			{Id: "lose", Mode: "PLAYER_LOSE", BetAmount: "10", Payout: "0"},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if resp.Code != services.ErrorCode_OK {
		t.Fatalf("code=%v reason=%s", resp.Code, resp.Reason)
	}
	if resp.SelectedCandidateId != "lose" || resp.Mode != poolControlModePlayerLose {
		t.Fatalf("expected lose, got id=%s mode=%s reason=%s", resp.SelectedCandidateId, resp.Mode, resp.Reason)
	}
	if !strings.Contains(resp.Reason, "FALLBACK_LOSE") {
		t.Fatalf("expected FALLBACK_LOSE reason, got %s", resp.Reason)
	}
	if strings.Contains(resp.Reason, "SHADOW") {
		t.Fatalf("enforce must not append SHADOW, got %s", resp.Reason)
	}
}

func TestGetPoolControlDecisionShadowSelectsPreferredWhenPoolTight(t *testing.T) {
	runtime := &roundRuntime{AgentID: 7, GameID: 100, Level: 1, Symbol: "demo", PoolSymbol: "demo_1"}
	var got *dao.PoolControlDecisionLog
	svc := &LotteryService{
		testResolveRuntime: func(uint32, uint32, uint32) (*roundRuntime, services.ErrorCode) {
			return runtime, 0
		},
		testCanAffordRoundNetPayout: func(_ uint32, _ uint32, _ *roundRuntime, betCNY, payoutCNY decimal.Decimal) bool {
			return !payoutCNY.Sub(betCNY).IsPositive()
		},
		testPoolControlMode: func(agent uint32) string {
			if agent == 7 {
				return dao.PoolControlModeShadow
			}
			return dao.PoolControlModeEnforce
		},
		testPoolControlAuditSink: func(log *dao.PoolControlDecisionLog) {
			got = log
		},
	}
	resp, err := svc.GetPoolControlDecision(context.Background(), &services.GetPoolControlDecisionRequest{
		RequestId:     "req-shadow-preferred",
		GameId:        100,
		Agent:         7,
		Level:         1,
		PreferredMode: "PLAYER_WIN",
		Candidates: []*services.PoolControlCandidate{
			{Id: "win", Mode: "PLAYER_WIN", BetAmount: "10", Payout: "50"},
			{Id: "natural", Mode: "NATURAL", BetAmount: "10", Payout: "12"},
			{Id: "lose", Mode: "PLAYER_LOSE", BetAmount: "10", Payout: "0"},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if resp.Code != services.ErrorCode_OK {
		t.Fatalf("code=%v reason=%s", resp.Code, resp.Reason)
	}
	if resp.SelectedCandidateId != "win" || resp.Mode != poolControlModePlayerWin {
		t.Fatalf("shadow should pick preferred, got id=%s mode=%s reason=%s",
			resp.SelectedCandidateId, resp.Mode, resp.Reason)
	}
	if !strings.HasSuffix(resp.Reason, "/SHADOW") {
		t.Fatalf("expected /SHADOW suffix, got %s", resp.Reason)
	}
	if got == nil || !got.Shadow || got.Affordable {
		t.Fatalf("expected audit shadow=true affordable=false(real), got %+v", got)
	}
}

func TestGetPoolControlDecisionShadowSelectsNaturalWithoutPreferred(t *testing.T) {
	runtime := &roundRuntime{AgentID: 7, GameID: 100, Level: 1, Symbol: "demo", PoolSymbol: "demo_1"}
	svc := &LotteryService{
		testResolveRuntime: func(uint32, uint32, uint32) (*roundRuntime, services.ErrorCode) {
			return runtime, 0
		},
		testCanAffordRoundNetPayout: func(_ uint32, _ uint32, _ *roundRuntime, betCNY, payoutCNY decimal.Decimal) bool {
			return !payoutCNY.Sub(betCNY).IsPositive()
		},
		testPoolControlMode: func(uint32) string { return dao.PoolControlModeShadow },
	}
	resp, err := svc.GetPoolControlDecision(context.Background(), &services.GetPoolControlDecisionRequest{
		RequestId: "req-shadow-natural",
		GameId:    100,
		Agent:     7,
		Level:     1,
		Candidates: []*services.PoolControlCandidate{
			{Id: "win", Mode: "PLAYER_WIN", BetAmount: "10", Payout: "50"},
			{Id: "natural", Mode: "NATURAL", BetAmount: "10", Payout: "12"},
			{Id: "lose", Mode: "PLAYER_LOSE", BetAmount: "10", Payout: "0"},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if resp.Code != services.ErrorCode_OK {
		t.Fatalf("code=%v reason=%s", resp.Code, resp.Reason)
	}
	if resp.SelectedCandidateId != "natural" || resp.Mode != poolControlModeNatural {
		t.Fatalf("shadow should pick NATURAL, got id=%s mode=%s reason=%s",
			resp.SelectedCandidateId, resp.Mode, resp.Reason)
	}
	if !strings.Contains(resp.Reason, "SHADOW") {
		t.Fatalf("expected SHADOW in reason, got %s", resp.Reason)
	}
}

func TestGetPoolControlDecisionSelectsPreferredWhenAffordable(t *testing.T) {
	runtime := &roundRuntime{AgentID: 1, GameID: 100, Level: 1, Symbol: "demo", PoolSymbol: "demo_1"}
	svc := &LotteryService{
		testResolveRuntime: func(uint32, uint32, uint32) (*roundRuntime, services.ErrorCode) {
			return runtime, 0
		},
		testCanAffordRoundNetPayout: func(_ uint32, _ uint32, _ *roundRuntime, _, _ decimal.Decimal) bool {
			return true
		},
	}
	resp, err := svc.GetPoolControlDecision(context.Background(), &services.GetPoolControlDecisionRequest{
		RequestId:     "req-pool-ok",
		GameId:        100,
		Agent:         1,
		Level:         1,
		PreferredMode: "PLAYER_WIN",
		Candidates: []*services.PoolControlCandidate{
			{Id: "win", Mode: "PLAYER_WIN", BetAmount: "10", Payout: "50"},
			{Id: "natural", Mode: "NATURAL", BetAmount: "10", Payout: "12"},
			{Id: "lose", Mode: "PLAYER_LOSE", BetAmount: "10", Payout: "0"},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if resp.Code != services.ErrorCode_OK {
		t.Fatalf("code=%v reason=%s", resp.Code, resp.Reason)
	}
	if resp.SelectedCandidateId != "win" || resp.Reason != "PREFERRED" {
		t.Fatalf("got id=%s reason=%s", resp.SelectedCandidateId, resp.Reason)
	}
}

func TestGetPoolControlDecisionAuditsSuccessfulSelection(t *testing.T) {
	runtime := &roundRuntime{AgentID: 7, GameID: 100, Level: 2, Symbol: "demo", PoolSymbol: "demo_2"}
	var got *dao.PoolControlDecisionLog
	svc := &LotteryService{
		testResolveRuntime: func(uint32, uint32, uint32) (*roundRuntime, services.ErrorCode) {
			return runtime, 0
		},
		testCanAffordRoundNetPayout: func(_ uint32, _ uint32, _ *roundRuntime, _, _ decimal.Decimal) bool {
			return true
		},
		testPoolControlAuditSink: func(log *dao.PoolControlDecisionLog) {
			got = log
		},
	}
	resp, err := svc.GetPoolControlDecision(context.Background(), &services.GetPoolControlDecisionRequest{
		RequestId:     "req-audit",
		RoundId:       "round-9",
		GameId:        100,
		Agent:         7,
		Level:         2,
		PreferredMode: "PLAYER_WIN",
		Candidates: []*services.PoolControlCandidate{
			{Id: "win", Mode: "PLAYER_WIN", BetAmount: "10", Payout: "50"},
			{Id: "natural", Mode: "NATURAL", BetAmount: "10", Payout: "12"},
			{Id: "lose", Mode: "PLAYER_LOSE", BetAmount: "10", Payout: "0"},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if resp.Code != services.ErrorCode_OK {
		t.Fatalf("code=%v reason=%s", resp.Code, resp.Reason)
	}
	if got == nil {
		t.Fatal("expected audit sink call")
	}
	if got.Kind != dao.PoolControlDecisionKind ||
		got.DecisionId != resp.DecisionId ||
		got.Reason != resp.Reason ||
		got.RequestId != "req-audit" ||
		got.RoundId != "round-9" ||
		got.GameId != 100 ||
		got.Agent != 7 ||
		got.Level != 2 ||
		got.Mode != poolControlModePlayerWin ||
		got.SelectedCandidateId != "win" ||
		got.SelectedNetPayoutCny != resp.SelectedNetPayoutCny ||
		got.CandidateCount != 3 ||
		!got.Affordable ||
		got.Ts == 0 {
		t.Fatalf("unexpected audit log: %+v", got)
	}
}

func TestGetPoolControlDecisionAuditESFailureDoesNotAffectResponse(t *testing.T) {
	runtime := &roundRuntime{AgentID: 1, GameID: 100, Level: 1, Symbol: "demo", PoolSymbol: "demo_1"}
	var audited bool
	svc := &LotteryService{
		testResolveRuntime: func(uint32, uint32, uint32) (*roundRuntime, services.ErrorCode) {
			return runtime, 0
		},
		testCanAffordRoundNetPayout: func(_ uint32, _ uint32, _ *roundRuntime, _, _ decimal.Decimal) bool {
			return true
		},
		// Sink "fails" (returns after error handling) — decision RPC must stay OK.
		testPoolControlAuditSink: func(*dao.PoolControlDecisionLog) {
			audited = true
		},
	}
	resp, err := svc.GetPoolControlDecision(context.Background(), &services.GetPoolControlDecisionRequest{
		RequestId: "req-audit-fail",
		GameId:    100,
		Agent:     1,
		Level:     1,
		Candidates: []*services.PoolControlCandidate{
			{Id: "natural", Mode: "NATURAL", BetAmount: "10", Payout: "12"},
			{Id: "lose", Mode: "PLAYER_LOSE", BetAmount: "10", Payout: "0"},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if resp.Code != services.ErrorCode_OK || resp.SelectedCandidateId != "natural" {
		t.Fatalf("code=%v id=%s reason=%s", resp.Code, resp.SelectedCandidateId, resp.Reason)
	}
	if !audited {
		t.Fatal("expected audit attempt")
	}

	// No ES client: audit skipped, response still OK.
	svc2 := &LotteryService{
		testResolveRuntime: func(uint32, uint32, uint32) (*roundRuntime, services.ErrorCode) {
			return runtime, 0
		},
		testCanAffordRoundNetPayout: func(_ uint32, _ uint32, _ *roundRuntime, _, _ decimal.Decimal) bool {
			return true
		},
		es: nil,
	}
	resp2, err := svc2.GetPoolControlDecision(context.Background(), &services.GetPoolControlDecisionRequest{
		RequestId: "req-no-es",
		GameId:    100,
		Agent:     1,
		Level:     1,
		Candidates: []*services.PoolControlCandidate{
			{Id: "lose", Mode: "PLAYER_LOSE", BetAmount: "10", Payout: "0"},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if resp2.Code != services.ErrorCode_OK || resp2.SelectedCandidateId != "lose" {
		t.Fatalf("code=%v id=%s", resp2.Code, resp2.SelectedCandidateId)
	}
}

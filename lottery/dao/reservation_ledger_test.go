package dao

import (
	"context"
	"testing"

	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"
	"github.com/shopspring/decimal"
)

func TestEncodeParseReservationLedger(t *testing.T) {
	raw := EncodeReservationLedger(
		ReservationLedgerActive, "12.5", "", "r1", 9, "sym_1", "", 100,
	)
	if ParseReservationLedgerStatus(raw) != ReservationLedgerActive {
		t.Fatalf("status=%q raw=%q", ParseReservationLedgerStatus(raw), raw)
	}
	released := EncodeReservationLedger(
		ReservationLedgerReleased, "12.5", "settle:s1", "r1", 9, "sym_1", "SETTLE", 200,
	)
	if ParseReservationLedgerStatus(released) != ReservationLedgerReleased {
		t.Fatalf("released status=%q", ParseReservationLedgerStatus(released))
	}
}

func newTestRedis(t *testing.T) (*miniredis.Miniredis, *RedisDao) {
	t.Helper()
	mr, err := miniredis.Run()
	if err != nil {
		t.Fatalf("miniredis: %v", err)
	}
	t.Cleanup(mr.Close)
	cli := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	t.Cleanup(func() { _ = cli.Close() })
	rd := NewRedisDaoWithClient(cli)
	SetRedisDaoForTest(rd)
	return mr, rd
}

func TestReservationLedgerReleaseIdempotentAndIsolated(t *testing.T) {
	_, rd := newTestRedis(t)
	base := decimal.RequireFromString("1000")
	amt := decimal.RequireFromString("100")

	a, err := rd.TryReserveAgentPoolWithLedger(1, "game_1", base, amt, "res-A", "round-A")
	if err != nil || !a.Ok {
		t.Fatalf("reserve A: ok=%v err=%v", a, err)
	}
	b, err := rd.TryReserveAgentPoolWithLedger(1, "game_1", base, amt, "res-B", "round-B")
	if err != nil || !b.Ok {
		t.Fatalf("reserve B: ok=%v err=%v", b, err)
	}
	q := rd.GetAgentReserved(1, "game_1")
	if !q.Equal(decimal.RequireFromString("200")) {
		t.Fatalf("Q after two reserves=%s", q)
	}

	r1, err := rd.ReleaseAgentReservedWithLedger(
		1, "game_1", amt, "res-A", "round-A", "settle:sA", "SETTLE", false,
	)
	if err != nil || !r1.Ok || r1.AlreadyReleased {
		t.Fatalf("first release A: %+v err=%v", r1, err)
	}
	r2, err := rd.ReleaseAgentReservedWithLedger(
		1, "game_1", amt, "res-A", "round-A", "settle:sA", "SETTLE", false,
	)
	if err != nil || !r2.Ok || !r2.AlreadyReleased {
		t.Fatalf("second release A must be idempotent: %+v err=%v", r2, err)
	}
	q = rd.GetAgentReserved(1, "game_1")
	if !q.Equal(decimal.RequireFromString("100")) {
		t.Fatalf("Q after double-release A should keep B: %s", q)
	}

	// 旧路径无 ledger 的双释会吞 B；ledger 下第二次不得再扣。
	raw, _ := rd.GetReservationLedgerRaw("res-A")
	if ParseReservationLedgerStatus(raw) != ReservationLedgerReleased {
		t.Fatalf("ledger A status=%q", ParseReservationLedgerStatus(raw))
	}
}

func TestPoolReserveRejectsWhenBasePoolInsufficient(t *testing.T) {
	_, rd := newTestRedis(t)
	base := decimal.RequireFromString("0.01")
	amount := decimal.RequireFromString("500.00")
	first, err := rd.TryReserveAgentPoolWithLedger(1, "game_1", base, amount, "res-large", "round-large")
	if err != nil || first.Ok {
		t.Fatalf("low pool must reject oversize reserve: %+v err=%v", first, err)
	}
	if got := rd.GetAgentReserved(1, "game_1"); !got.IsZero() {
		t.Fatalf("rejected reserve must not increase Q: %s", got)
	}
}

func TestPoolReserveZeroAmountSucceedsWhenQuotaExhausted(t *testing.T) {
	_, rd := newTestRedis(t)
	base := decimal.RequireFromString("100")
	full, err := rd.TryReserveAgentPoolWithLedger(1, "game_1", base, base, "res-full", "round-full")
	if err != nil || !full.Ok {
		t.Fatalf("fill pool: %+v err=%v", full, err)
	}
	if got := rd.GetAgentReserved(1, "game_1"); !got.Equal(base) {
		t.Fatalf("Q after fill=%s", got)
	}
	// Other in-flight reservations already consume the whole basePool; amount=0
	// must still create ledger without requiring remaining quota.
	zero, err := rd.TryReserveAgentPoolWithLedger(
		1, "game_1", base, decimal.Zero, "res-zero", "round-zero",
	)
	if err != nil || !zero.Ok {
		t.Fatalf("zero-amount reserve when pool full: %+v err=%v", zero, err)
	}
	if got := rd.GetAgentReserved(1, "game_1"); !got.Equal(base) {
		t.Fatalf("zero reserve must not change Q: %s", got)
	}
	raw, err := rd.GetReservationLedgerRaw("res-zero")
	if err != nil || ParseReservationLedgerStatus(raw) != ReservationLedgerActive {
		t.Fatalf("zero reserve must write ACTIVE ledger: raw=%q err=%v", raw, err)
	}
	ok, err := rd.TryReserveAgentPool(1, "game_1", base, decimal.Zero)
	if err != nil || !ok {
		t.Fatalf("legacy zero-amount TryReserveAgentPool when full: ok=%v err=%v", ok, err)
	}
}

func TestPoolReserveAndAdjustHonorRemainingQuota(t *testing.T) {
	_, rd := newTestRedis(t)
	base := decimal.RequireFromString("100")
	okAmt := decimal.RequireFromString("40")
	first, err := rd.TryReserveAgentPoolWithLedger(1, "game_1", base, okAmt, "res-ok", "round-ok")
	if err != nil || !first.Ok {
		t.Fatalf("affordable reserve: %+v err=%v", first, err)
	}
	duplicate, err := rd.TryReserveAgentPoolWithLedger(1, "game_1", base, okAmt, "res-ok", "round-ok")
	if err != nil || !duplicate.Ok || !duplicate.AlreadyActive {
		t.Fatalf("same reservation must be idempotent: %+v err=%v", duplicate, err)
	}
	// Remaining 60; asking +70 must fail and leave Q unchanged.
	raised, err := rd.AdjustAgentReservedWithLedger(
		1, "game_1", base, okAmt, decimal.RequireFromString("110"), "res-ok", "round-ok",
	)
	if err != nil || raised {
		t.Fatalf("over-quota adjust must fail: ok=%v err=%v", raised, err)
	}
	if got := rd.GetAgentReserved(1, "game_1"); !got.Equal(okAmt) {
		t.Fatalf("Q after rejected adjust=%s", got)
	}
	// Affordable raise + idempotent retry at same target.
	if ok, err := rd.AdjustAgentReservedWithLedger(
		1, "game_1", base, okAmt, decimal.RequireFromString("90"), "res-ok", "round-ok",
	); err != nil || !ok {
		t.Fatalf("affordable adjust: ok=%v err=%v", ok, err)
	}
	if ok, err := rd.AdjustAgentReservedWithLedger(
		1, "game_1", base, okAmt, decimal.RequireFromString("90"), "res-ok", "round-ok",
	); err != nil || !ok {
		t.Fatalf("idempotent adjust at target: ok=%v err=%v", ok, err)
	}
	if got := rd.GetAgentReserved(1, "game_1"); !got.Equal(decimal.RequireFromString("90")) {
		t.Fatalf("Q after adjust=%s", got)
	}
}

func TestSettleWalletMarkerIdempotent(t *testing.T) {
	mr, rd := newTestRedis(t)
	mr.HSet("player_7", "id", "7")
	mr.HSet("player_7", "currency", "10000") // 100.00 元 = 10000 分

	first, err := rd.CreditPlayerCurrencyWithSettleMarker(7, 500, "settle-1")
	if err != nil || first.AlreadyDone {
		t.Fatalf("first credit: %+v err=%v", first, err)
	}
	if first.NewCurrency != 10500 {
		t.Fatalf("balance=%d", first.NewCurrency)
	}
	second, err := rd.CreditPlayerCurrencyWithSettleMarker(7, 500, "settle-1")
	if err != nil || !second.AlreadyDone {
		t.Fatalf("second credit must skip: %+v err=%v", second, err)
	}
	cur, err := rd.GetPlayerCurrency(7)
	if err != nil || cur != 10500 {
		t.Fatalf("final balance=%d err=%v", cur, err)
	}
	_ = context.Background()
}

func TestReplaceReserveAtomicKeepsOldActiveWhenInsufficient(t *testing.T) {
	_, rd := newTestRedis(t)
	base := decimal.RequireFromString("100")
	oldAmt := decimal.RequireFromString("80")
	newAmt := decimal.RequireFromString("150") // even after releasing old, 150 > 100

	first, err := rd.TryReserveAgentPoolWithLedger(1, "game_1", base, oldAmt, "res-old", "round-R")
	if err != nil || !first.Ok {
		t.Fatalf("seed old reserve: %+v err=%v", first, err)
	}
	qBefore := rd.GetAgentReserved(1, "game_1")
	if !qBefore.Equal(oldAmt) {
		t.Fatalf("Q before replace=%s", qBefore)
	}

	replaced, err := rd.ReplaceAgentReservedWithLedger(
		1, "game_1", base, oldAmt, newAmt, "res-old", "res-new", "round-R",
	)
	if err != nil {
		t.Fatalf("replace err=%v", err)
	}
	if replaced.Ok || replaced.OldNotActive || replaced.NewConflict {
		t.Fatalf("oversize replace must be insufficient: %+v", replaced)
	}
	if !rd.GetAgentReserved(1, "game_1").Equal(oldAmt) {
		t.Fatalf("Q must stay old amount, got %s", rd.GetAgentReserved(1, "game_1"))
	}
	oldRaw, _ := rd.GetReservationLedgerRaw("res-old")
	if ParseReservationLedgerStatus(oldRaw) != ReservationLedgerActive {
		t.Fatalf("old ledger must stay ACTIVE: %q", oldRaw)
	}
	newRaw, _ := rd.GetReservationLedgerRaw("res-new")
	if newRaw != "" {
		t.Fatalf("new ledger must not exist after failed replace: %q", newRaw)
	}

	// Smaller replacement within budget succeeds and swaps ledgers.
	okNew := decimal.RequireFromString("90")
	ok, err := rd.ReplaceAgentReservedWithLedger(
		1, "game_1", base, oldAmt, okNew, "res-old", "res-new", "round-R",
	)
	if err != nil || !ok.Ok {
		t.Fatalf("in-budget replace: %+v err=%v", ok, err)
	}
	if !rd.GetAgentReserved(1, "game_1").Equal(okNew) {
		t.Fatalf("Q after ok replace=%s want %s", rd.GetAgentReserved(1, "game_1"), okNew)
	}
	oldRaw, _ = rd.GetReservationLedgerRaw("res-old")
	newRaw, _ = rd.GetReservationLedgerRaw("res-new")
	if ParseReservationLedgerStatus(oldRaw) != ReservationLedgerReleased {
		t.Fatalf("old must be RELEASED: %q", oldRaw)
	}
	if ParseReservationLedgerStatus(newRaw) != ReservationLedgerActive {
		t.Fatalf("new must be ACTIVE: %q", newRaw)
	}
	if !ParseReservationLedgerAmount(newRaw).Equal(okNew) {
		t.Fatalf("new amount=%s want %s", ParseReservationLedgerAmount(newRaw), okNew)
	}
}

func TestRestoreReleasedReservationIdempotent(t *testing.T) {
	_, rd := newTestRedis(t)
	base := decimal.RequireFromString("1000")
	oldAmt := decimal.RequireFromString("40")
	newAmt := decimal.RequireFromString("55")

	if first, err := rd.TryReserveAgentPoolWithLedger(1, "game_1", base, oldAmt, "res-old", "round-R"); err != nil || !first.Ok {
		t.Fatalf("seed old: %+v err=%v", first, err)
	}
	if ok, err := rd.ReplaceAgentReservedWithLedger(
		1, "game_1", base, oldAmt, newAmt, "res-old", "res-new", "round-R",
	); err != nil || !ok.Ok {
		t.Fatalf("replace: %+v err=%v", ok, err)
	}
	if st, _ := rd.GetReservationLedgerRaw("res-old"); ParseReservationLedgerStatus(st) != ReservationLedgerReleased {
		t.Fatalf("old should be RELEASED: %q", st)
	}

	// 先释放新，再恢复旧（与补偿顺序一致）。
	if rel, err := rd.ReleaseAgentReservedWithLedger(
		1, "game_1", newAmt, "res-new", "round-R", "persist-fail:new", "PERSIST_FAILED", false,
	); err != nil || !rel.Ok {
		t.Fatalf("release new: %+v err=%v", rel, err)
	}
	restored, err := rd.RestoreReleasedReservationWithLedger(1, "game_1", oldAmt, "res-old", "round-R")
	if err != nil || !restored.Ok || restored.AlreadyActive {
		t.Fatalf("restore: %+v err=%v", restored, err)
	}
	if !rd.GetAgentReserved(1, "game_1").Equal(oldAmt) {
		t.Fatalf("Q after restore=%s", rd.GetAgentReserved(1, "game_1"))
	}
	again, err := rd.RestoreReleasedReservationWithLedger(1, "game_1", oldAmt, "res-old", "round-R")
	if err != nil || !again.Ok || !again.AlreadyActive {
		t.Fatalf("second restore must be idempotent: %+v err=%v", again, err)
	}
	if !rd.GetAgentReserved(1, "game_1").Equal(oldAmt) {
		t.Fatalf("Q must not double after idempotent restore: %s", rd.GetAgentReserved(1, "game_1"))
	}
}

func TestReleaseMigrateLegacyWithoutLedger(t *testing.T) {
	_, rd := newTestRedis(t)
	base := decimal.RequireFromString("1000")
	amt := decimal.RequireFromString("50")
	// 旧路径只占 Q、无 ledger。
	ok, err := rd.TryReserveAgentPool(1, "g_1", base, amt)
	if err != nil || !ok {
		t.Fatalf("legacy reserve: %v %v", ok, err)
	}
	if err := rd.HSet("lottery_finance_rounds", `{"state":"RESERVED","agent":1,"poolSymbol":"g_1","reservation":{"reservationId":"legacy-res","status":"RESERVED","totalPayoutCny":"50"}}`, "round-L"); err != nil {
		t.Fatal(err)
	}
	rel, err := rd.ReleaseAgentReservedWithLedger(
		1, "g_1", amt, "legacy-res", "round-L", "expire:x", "EXPIRE", true,
	)
	if err != nil || !rel.Ok {
		t.Fatalf("migrate release: %+v err=%v", rel, err)
	}
	rel2, err := rd.ReleaseAgentReservedWithLedger(
		1, "g_1", amt, "legacy-res", "round-L", "expire:x", "EXPIRE", true,
	)
	if err != nil || !rel2.Ok || !rel2.AlreadyReleased {
		t.Fatalf("second migrate release: %+v err=%v", rel2, err)
	}
	if !rd.GetAgentReserved(1, "g_1").IsZero() {
		t.Fatalf("Q should be zero, got %s", rd.GetAgentReserved(1, "g_1"))
	}
}

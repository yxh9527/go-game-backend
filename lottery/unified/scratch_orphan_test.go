package unified

import (
	"testing"

	"lottery/dao"

	"github.com/shopspring/decimal"
)

func TestScratchRevealAdoptsLedgerWhenAdjustReceiptLost(t *testing.T) {
	f := newScratchFixture(t)
	input, serial := f.purchase(false)
	if _, response := f.call("issue", input); !response.Success {
		t.Fatal(response)
	}
	id, err := f.rd.ScratchSerialRound(input.ScratchScope, serial)
	if err != nil {
		t.Fatal(err)
	}
	round := f.svc.rounds[id]
	if round == nil || round.Reservation == nil {
		t.Fatal("missing reservation")
	}
	// Face already chosen (win), local still shows purchase zero payout.
	applyScratchFace(round.Scratch, scratchPlan{
		Serial: serial, Mask: scratchRevealMask(3), ReelVersion: scratchTestReelVersion,
	}, 3, 200, "MID", "decision-natural")
	round.Reservation.OutcomeHash = round.Scratch.OutcomeHash
	round.Reservation.TotalPayoutCNY = "0"
	if err := f.svc.saveRoundLocked(round); err != nil {
		t.Fatal(err)
	}
	// Redis adjust already succeeded (receipt lost): ACTIVE|2.00 while local is 0.
	want := decimal.RequireFromString("2")
	base := decimal.NewFromInt(1_000_000_000)
	ok, err := f.rd.AdjustAgentReservedWithLedger(
		7, "test-scratch_1", base,
		decimal.Zero, want,
		round.Reservation.ReservationID, round.RoundID,
	)
	if err != nil || !ok {
		t.Fatalf("seed ACTIVE ledger: ok=%v err=%v", ok, err)
	}
	raw, _ := f.rd.GetReservationLedgerRaw(round.Reservation.ReservationID)
	if dao.ParseReservationLedgerStatus(raw) != dao.ReservationLedgerActive {
		t.Fatalf("ledger status=%q raw=%q", dao.ParseReservationLedgerStatus(raw), raw)
	}
	if !dao.ParseReservationLedgerAmount(raw).Equal(want) {
		t.Fatalf("ledger amount=%s", dao.ParseReservationLedgerAmount(raw))
	}

	// Sync with an "unclear" adjust path: force adopt by making adjust see equal local
	// after we temporarily lie, then call adopt helper directly through sync.
	// First call reserve with old=0 want=2 — Redis already at 2, so Adjust with old=0 fails
	// (savedAmount != oldAmount). That is not SCRATCH_POOL_INSUFFICIENT → adopt path.
	claim := f.revealInput(serial)
	if err := f.svc.syncScratchRevealReservationLocked(round, claim); err != nil {
		t.Fatalf("sync after lost receipt: %v", err)
	}
	if round.Reservation.TotalPayoutCNY != "2" {
		t.Fatalf("local payout not adopted from ledger: %s", round.Reservation.TotalPayoutCNY)
	}
	if round.Scratch.Win != 200 {
		t.Fatalf("must not rewrite winning face on unclear receipt: win=%d", round.Scratch.Win)
	}
	// Retry reveal should settle using the adopted reservation.
	revealed, response := f.call("reveal", claim)
	if !response.Success {
		t.Fatalf("retry reveal: %+v", response)
	}
	if revealed["winAmount"] != float64(200) {
		t.Fatalf("expected win payout kept: %v", revealed["winAmount"])
	}
}

func TestScratchZeroDeltaRealignsOrphanLedgerBeforeReturn(t *testing.T) {
	f := newScratchFixture(t)
	input, serial := f.purchase(false)
	if _, response := f.call("issue", input); !response.Success {
		t.Fatal(response)
	}
	id, _ := f.rd.ScratchSerialRound(input.ScratchScope, serial)
	round := f.svc.rounds[id]
	applyScratchFace(round.Scratch, scratchPlan{
		Serial: serial, Mask: scratchRevealMask(0), ReelVersion: scratchTestReelVersion,
	}, 0, 0, "NONE", "scratch:force-lose")
	round.Reservation.OutcomeHash = round.Scratch.OutcomeHash
	// Local claims zero, but orphan ACTIVE|2 remains from a prior lost adjust.
	round.Reservation.TotalPayoutCNY = "0"
	_ = f.svc.saveRoundLocked(round)
	ok, err := f.rd.AdjustAgentReservedWithLedger(
		7, "test-scratch_1", decimal.NewFromInt(1_000_000_000),
		decimal.Zero, decimal.RequireFromString("2"),
		round.Reservation.ReservationID, round.RoundID,
	)
	if err != nil || !ok {
		t.Fatalf("seed orphan: ok=%v err=%v", ok, err)
	}
	// Want zero: zero-delta path must realign oldAmount from ledger then adjust down.
	if err := f.svc.reserveScratchRevealPayoutLocked(round, decimal.Zero); err != nil {
		t.Fatalf("release orphan: %v", err)
	}
	raw, _ := f.rd.GetReservationLedgerRaw(round.Reservation.ReservationID)
	if dao.ParseReservationLedgerStatus(raw) != dao.ReservationLedgerActive {
		t.Fatalf("adjust keeps ACTIVE status, got %q", dao.ParseReservationLedgerStatus(raw))
	}
	if !dao.ParseReservationLedgerAmount(raw).IsZero() {
		t.Fatalf("orphan not released: %s", dao.ParseReservationLedgerAmount(raw))
	}
	if !f.rd.GetAgentReserved(7, "test-scratch_1").IsZero() {
		t.Fatalf("Q not cleared: %s", f.rd.GetAgentReserved(7, "test-scratch_1"))
	}
}

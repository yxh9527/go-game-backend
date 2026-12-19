package unified

import (
	"context"
	"encoding/json"
	"fmt"
	"lottery/dao"
)

// The caller owns roundLock. Snapshot the already-debited purchase before
// releasing the lock for SQL; never persist a stale round copied before IO.
func (d *LotteryService) mirrorScratchIssueLocked(ctx context.Context, scope dao.ScratchScope, refs []string) error {
	type pendingTicket struct{ id, serial string }
	pending := make([]pendingTicket, 0, len(refs))
	payloads := make([]string, 0, len(refs))
	for _, ref := range refs {
		var expected financeRound
		if err := json.Unmarshal([]byte(ref), &expected); err != nil || expected.Scratch == nil {
			return fmt.Errorf("invalid paid ticket reference")
		}
		round := d.rounds[expected.RoundID]
		if !scratchIssueOwnerMatches(round, scope, expected.Scratch.Serial) {
			return fmt.Errorf("original paid ticket owner mismatch")
		}
		if d.testScratchMirror != nil && d.testScratchIssueBatch == nil {
			// Existing synthetic fixtures exercise the single-ticket mirror hook.
			if err := d.mirrorScratch(ctx, round); err != nil {
				return err
			}
			continue
		}
		if round.Scratch.Mirrored && round.Scratch.SoldMirrored {
			continue
		}
		raw, err := json.Marshal(round.Scratch)
		if err != nil {
			return err
		}
		pending = append(pending, pendingTicket{round.RoundID, round.Scratch.Serial})
		payloads = append(payloads, string(raw))
	}
	if len(pending) == 0 {
		return nil
	}
	write := d.db.SaveScratchIssueBatch
	if d.testScratchIssueBatch != nil {
		write = d.testScratchIssueBatch
	}
	err := func() error {
		d.roundLock.Unlock()
		defer d.roundLock.Lock()
		return write(ctx, scope, payloads)
	}()
	if err != nil {
		return err
	}
	for _, ref := range pending {
		round, ok := d.loadRoundLocked(ref.id)
		if !ok || !scratchIssueOwnerMatches(round, scope, ref.serial) {
			return fmt.Errorf("original paid ticket changed during delivery")
		}
		// A concurrent settlement is responsible for writing the terminal SQL
		// payload. The purchase write is insert-only and must not certify it.
		if round.State != string(financeStateReserved) || round.Scratch.Claimed || round.Scratch.Refunded ||
			(round.Scratch.Mirrored && round.Scratch.SoldMirrored) {
			continue
		}
		oldMirror, oldSold := round.Scratch.Mirrored, round.Scratch.SoldMirrored
		round.Scratch.Mirrored = true
		round.Scratch.SoldMirrored = true
		if err := d.saveRoundLocked(round); err != nil {
			round.Scratch.Mirrored, round.Scratch.SoldMirrored = oldMirror, oldSold
			return err
		}
	}
	return nil
}

func scratchIssueOwnerMatches(round *financeRound, scope dao.ScratchScope, serial string) bool {
	return round != nil && round.Scratch != nil && round.Agent == scope.Agent && round.GameID == scope.GameID &&
		round.Scratch.UserID == scope.UserID && round.Scratch.Currency == scope.Currency && round.Scratch.Serial == serial
}

package unified

import (
	"context"
	"strings"
	"sync"
	"testing"
)

func TestScratchInventoryBookSurvivesRestartAndConsumesEachSerialOnce(t *testing.T) {
	f := newScratchFixture(t)
	ctx := context.Background()
	book, first := f.purchase(true)
	result, issued := f.call("issue", book)
	if !issued.Success || f.balance(42) != 98000 {
		t.Fatal(issued)
	}
	key := "gogame:scratch:inventory:" + book.Key()
	if f.client.HLen(ctx, key).Val() != 2 || f.client.HLen(ctx, financeRoundHash).Val() != 0 ||
		f.client.HLen(ctx, "lottery:reservation_ledger").Val() != 0 {
		t.Fatal("purchase must store one batch and no unplayed finance rounds")
	}

	// Read an old-style single alongside the compact book after dropping all
	// process-local state; both must keep their original face and serial.
	single, _ := f.purchase(false)
	if _, rsp := f.call("issue", single); !rsp.Success {
		t.Fatal(rsp)
	}
	old := f.svc
	f.svc = &LotteryService{rds: f.rd, roundLock: &sync.RWMutex{}, rounds: map[string]*financeRound{},
		testResolveRuntime: old.testResolveRuntime, testSkipPoolSideEffects: true, testScratchMirror: old.testScratchMirror,
		testScratchSold: old.testScratchSold, testCanAffordRoundNetPayout: old.testCanAffordRoundNetPayout}
	f.svc.loadRoundStates()
	state, rsp := f.call("state", f.input)
	if !rsp.Success || len(state["pendingTickets"].([]any)) != 21 || f.client.HLen(ctx, financeRoundHash).Val() != 1 {
		t.Fatalf("bad restore %+v", rsp)
	}

	foreign := f.revealInput(first)
	foreign.UserID = 43
	if _, r := f.call("reveal", foreign); r.Success || f.balance(43) != 100000 || f.client.HLen(ctx, financeRoundHash).Val() != 1 {
		t.Fatal("foreign claim mutated paid inventory")
	}
	for i, item := range result["newTickets"].([]any) {
		serial := item.(map[string]any)["serialFull"].(string)
		claim := f.revealInput(serial)
		claim.Face = 800 // The paid face still controls the payout.
		before := f.balance(42)
		data, r := f.call("reveal", claim)
		if !r.Success || data["faceValue"] != float64(100) || f.balance(42) != before+200 {
			t.Fatalf("bad original claim %d %+v", i, r)
		}
		repeat, r := f.call("reveal", claim)
		if !r.Success || repeat["winAmount"] != data["winAmount"] || f.balance(42) != before+200 {
			t.Fatal("duplicate claim changed money")
		}
		ids, err := f.rd.ScratchPending(book.ScratchScope)
		if err != nil || len(ids) != 20-i {
			t.Fatalf("pending count after card %d: %d %v", i, len(ids), err)
		}
		if i == 0 && f.client.HLen(ctx, financeRoundHash).Val() != 2 {
			t.Fatal("reveal created rounds for unrelated tickets")
		}
	}
	if f.client.Exists(ctx, key).Val() != 0 || f.balance(42) != 101900 {
		t.Fatal("fully consumed book not removed or balance changed")
	}
	_, retry := f.call("issue", book)
	if !retry.Success || f.balance(42) != 101900 {
		t.Fatal("purchase replay after the entire book was opened")
	}
}

func TestScratchInventorySearchedSingleAndMultipleBooksShareOneScope(t *testing.T) {
	f := newScratchFixture(t)
	ctx := context.Background()
	issue := func(searchType, suffix string, count int, request string) (scratchInput, map[string]any) {
		t.Helper()
		query := f.input
		query.SearchType, query.BookTail, query.TicketTail = searchType, suffix, "07"
		data, rsp := f.call("search", query)
		if !rsp.Success {
			t.Fatal(rsp)
		}
		input := f.input
		input.RequestID, input.Face, input.PurchaseMode = request, 100, "RANDOM_SINGLE"
		if searchType == "BOOK_TAIL" {
			input.PurchaseMode = "FULL_BOOK"
		}
		for _, ref := range data["matchedSerials"].([]any)[:count] {
			input.Refs = append(input.Refs, ref.(string))
		}
		purchase, rsp := f.call("issue", input)
		if !rsp.Success {
			t.Fatal(rsp)
		}
		return input, purchase
	}
	single, order := issue("SINGLE_TICKET", "457", 1, "stock-single")
	book, books := issue("BOOK_TAIL", "142", 2, "stock-two-books")
	entry := func(result map[string]any, offset int) (serial, batch string, index int) {
		t.Helper()
		serial = result["newTickets"].([]any)[offset].(map[string]any)["serialFull"].(string)
		id, err := f.rd.ScratchSerialRound(f.input.ScratchScope, serial)
		batch, index, ok := scratchInventoryIdentity(id)
		if err != nil || !ok || index != offset {
			t.Fatalf("invalid stock identity %q: %v", id, err)
		}
		return
	}
	singleSerial, singleID, _ := entry(order, 0)
	lastSerial, bookID, _ := entry(books, 39)
	key := "gogame:scratch:inventory:" + single.Key()
	if len(books["newTickets"].([]any)) != 40 || f.balance(42) != 95900 ||
		f.client.HLen(ctx, key).Val() != 4 || f.client.HLen(ctx, financeRoundHash).Val() != 0 ||
		f.client.HLen(ctx, "lottery:reservation_ledger").Val() != 0 {
		t.Fatal("prepaid purchases must share an inventory key without creating per-ticket finance")
	}
	stored, err := f.rd.ReadScratchInventory(ctx, book.ScratchScope, bookID)
	if err != nil || !stored.FullBook || stored.PurchasedAt <= 0 || len(stored.Serials) != 40 {
		t.Fatalf("book metadata: %+v %v", stored, err)
	}
	state, rsp := f.call("state", f.input)
	if !rsp.Success || len(state["pendingTickets"].([]any)) != 41 {
		t.Fatal(rsp)
	}
	for _, serial := range []string{lastSerial, lastSerial, singleSerial} {
		if _, rsp = f.call("reveal", f.revealInput(serial)); !rsp.Success {
			t.Fatal(rsp)
		}
	}
	if got := f.client.HGet(ctx, key, bookID+":progress").Val(); !strings.HasPrefix(got, "39:1:") || got == "39:1:0" {
		t.Fatalf("incorrect progress after duplicate claim %q", got)
	}
	if f.client.HExists(ctx, key, singleID).Val() || f.client.HExists(ctx, key, singleID+":progress").Val() ||
		f.client.HLen(ctx, financeRoundHash).Val() != 2 || f.balance(42) != 96300 {
		t.Fatal("fully revealed single must be removed; duplicate cannot settle again")
	}
	if _, rsp = f.call("issue", book); !rsp.Success || f.balance(42) != 96300 {
		t.Fatal("original multi-book purchase retry charged again")
	}
}

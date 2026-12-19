package dao

import (
	"sync"
	"testing"

	"github.com/shopspring/decimal"
)

// CanAffordAward uses poolValue+item.Base; TryReservePool* must use the same basePool.
func TestTryReservePoolWithBaseAllowsAwardWhenPoolValueZero(t *testing.T) {
	_, rd := newTestRedis(t)

	gcm := &GameCacheMgr{lock: &sync.RWMutex{}, agents: map[int64]*AgentData{}}
	agent := gcm.GetAgent(7)
	game := agent.GetGame("pool_1")
	// poolValue = TotalEffectBet - TotalProfLoss - TotalRevenue = 0
	game.TotalEffectBet = decimal.Zero
	game.TotalProfLoss = decimal.Zero
	game.TotalRevenue = decimal.Zero

	itemBase := decimal.NewFromInt(100)
	amount := decimal.NewFromInt(40)

	// Without Base (legacy bug): basePool=0 cannot reserve 40.
	legacy, err := rd.TryReserveAgentPoolWithLedger(7, "pool_1", decimal.Zero, amount, "res-legacy", "round-legacy")
	if err != nil || legacy.Ok {
		t.Fatalf("zero basePool must reject: %+v err=%v", legacy, err)
	}

	// With Base aligned to CanAfford: basePool=0+100 can reserve 40.
	got, err := gcm.TryReservePoolWithLedger(7, "pool_1", amount, "res-base", "round-base", itemBase)
	if err != nil || !got.Ok {
		t.Fatalf("poolValue+Base must allow reserve: %+v err=%v", got, err)
	}
	if reserved := rd.GetAgentReserved(7, "pool_1"); !reserved.Equal(amount) {
		t.Fatalf("Q=%s want %s", reserved, amount)
	}

	// Adjust up within Base budget also succeeds.
	ok, err := gcm.AdjustPoolReservationWithLedger(
		7, "pool_1", amount, decimal.NewFromInt(90), "res-base", "round-base", itemBase,
	)
	if err != nil || !ok {
		t.Fatalf("adjust within Base: ok=%v err=%v", ok, err)
	}
	if reserved := rd.GetAgentReserved(7, "pool_1"); !reserved.Equal(decimal.NewFromInt(90)) {
		t.Fatalf("Q after adjust=%s", reserved)
	}
}

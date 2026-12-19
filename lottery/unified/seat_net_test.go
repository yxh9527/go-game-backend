package unified

import (
	"app/config"
	"context"
	"fmt"
	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"
	"github.com/shopspring/decimal"
	"google.golang.org/protobuf/proto"
	"lottery/dao"
	"micro_service/services"
	"sync"
	"testing"
	"time"
)

func TestSeatNetServiceUsesAbsoluteProfitForStatisticsWithoutDebitingItAgain(t *testing.T) {
	savedCfg := config.CfgIns
	defer func() { config.CfgIns = savedCfg }()
	config.CfgIns = &config.Configs{Lock: &sync.RWMutex{}, Currency: &config.CurrencyMgr{Data: map[string]decimal.Decimal{"CNY": decimal.NewFromInt(1)}},
		Pool: &config.PoolMgr{Default: map[string]*config.Pool{"test-net": {Symbol: "test-net", GameId: 92024, Pool: map[int32]*config.PoolItem{1: {}}}}, Agent: map[string]*config.Pool{}}}
	runtime := &roundRuntime{AgentID: 7, GameID: 92024, Level: 1, Symbol: "test-net", PoolSymbol: "test-net_1"}
	for _, testCase := range []struct {
		name string
		nets []int64
		bad  bool
	}{
		{"simple", []int64{-123, 123}, false}, {"winner profit exceeds own opening carry", []int64{20000, -10000, -10000}, false},
		{"last loser insufficient", []int64{15000, -15000}, true}, {"zero draw", []int64{0, 0}, false},
	} {
		t.Run(testCase.name, func(t *testing.T) {
			mr := miniredis.RunT(t)
			client := redis.NewClient(&redis.Options{Addr: mr.Addr()})
			t.Cleanup(func() { _ = client.Close() })
			rd := dao.NewFinanceRedis(client)
			roundID := "net-" + testCase.name
			round := &financeRound{RoundID: roundID, Agent: 7, GameID: 92024, Level: 1, Symbol: "test-net", PoolSymbol: "test-net_1", State: "BETTING", Bets: map[string]*financeBetSnapshot{}}
			req := &services.SettlementRequest{RoundId: roundID, SettlementId: roundID + "-settled", GameId: 92024, Agent: 7, Level: 1, Mode: financeModeSeatNet, OutcomeHash: "actual-complete-result"}
			for i, net := range testCase.nets {
				uid := uint32(42 + i)
				key := fmt.Sprintf("player_%d", uid)
				if err := client.HSet(context.Background(), key, "id", uid, "agent_id", 7, "currency_type", "CNY", "currency", 100000, "cash_revision", 3).Err(); err != nil {
					t.Fatal(err)
				}
				token := fmt.Sprintf("seat-%d", uid)
				carryKey := fmt.Sprintf("gogame:cash-carry:7:%d:CNY", uid)
				client.Set(context.Background(), carryKey, fmt.Sprintf(`{"token":"%s","tableKey":"7:niuniu:1","amount":10000,"revision":5}`, token), 0)
				carry := &services.FinanceCarryBinding{Token: token, TableKey: "7:niuniu:1", Revision: 5}
				betID := fmt.Sprintf("%s:rev:0:%d", roundID, uid)
				round.Bets[betID] = &financeBetSnapshot{BetID: betID, UserID: uid, CurrencyType: "CNY", Amount: "0", Accepted: true, Status: "ACTIVE", Carry: carry}
				value := decimalFromCent(net)
				effective := value.Abs()
				req.Items = append(req.Items, &services.SettlementItem{UserId: uid, CurrencyType: "CNY", BetAmount: effective.StringFixed(2), Profit: value.StringFixed(2), Payout: effective.Add(value).StringFixed(2), NetScore: value.StringFixed(2), Pump: "0.00", Record: `{"actual":true}`, Carry: carry})
			}
			svc := &LotteryService{rds: rd, roundLock: &sync.RWMutex{}, rounds: map[string]*financeRound{roundID: round}, testSkipPoolSideEffects: true}
			if err := svc.saveRoundLocked(round); err != nil {
				t.Fatal(err)
			}
			req.BetDigest = svc.roundBetDigest(round)
			resp := svc.settleSeatNetLocked(round, runtime, req)
			if testCase.bad {
				if resp.Code == services.ErrorCode_OK {
					t.Fatal("insufficient last payer accepted")
				}
				for i := range testCase.nets {
					balance, _ := client.HGet(context.Background(), fmt.Sprintf("player_%d", 42+i), "currency").Int64()
					if balance != 100000 {
						t.Fatal("a preceding player was mutated")
					}
				}
				return
			}
			if resp.Code != services.ErrorCode_OK || resp.State != "SETTLED" {
				t.Fatalf("settlement=%+v", resp)
			}
			repeat := svc.settleSeatNetLocked(svc.rounds[roundID], runtime, req)
			if repeat.Code != services.ErrorCode_OK {
				t.Fatal("exact retry failed")
			}
			for i, net := range testCase.nets {
				balance, _ := client.HGet(context.Background(), fmt.Sprintf("player_%d", 42+i), "currency").Int64()
				if balance != 100000+net {
					t.Fatalf("user %d balance=%d expected=%d", 42+i, balance, 100000+net)
				}
				revision, _ := client.HGet(context.Background(), fmt.Sprintf("player_%d", 42+i), "cash_revision").Int64()
				if revision != 4 {
					t.Fatal("net transfer was repeated")
				}
			}
			changed := proto.Clone(req).(*services.SettlementRequest)
			changed.Items[0].Record = `{"changed":true}`
			if svc.settleSeatNetLocked(svc.rounds[roundID], runtime, changed).Code == services.ErrorCode_OK {
				t.Fatal("same settlement ID accepted changed content")
			}
		})
	}
}

func TestSeatNetLiabilityCapReservationPaths(t *testing.T) {
	savedCfg := config.CfgIns
	defer func() { config.CfgIns = savedCfg }()
	config.CfgIns = &config.Configs{Lock: &sync.RWMutex{}, Currency: &config.CurrencyMgr{Data: map[string]decimal.Decimal{"CNY": decimal.NewFromInt(1)}},
		Pool: &config.PoolMgr{Default: map[string]*config.Pool{"test-net": {Symbol: "test-net", GameId: 92024, Pool: map[int32]*config.PoolItem{1: {}}}}, Agent: map[string]*config.Pool{}}}
	runtime := &roundRuntime{AgentID: 7, GameID: 92024, Level: 1, Symbol: "test-net", PoolSymbol: "test-net_1"}

	setup := func(t *testing.T, roundID string, nets []int64, reservation *financeReservation) (*LotteryService, *redis.Client, *financeRound, *services.SettlementRequest) {
		t.Helper()
		mr := miniredis.RunT(t)
		client := redis.NewClient(&redis.Options{Addr: mr.Addr()})
		t.Cleanup(func() { _ = client.Close() })
		rd := dao.NewFinanceRedis(client)
		round := &financeRound{
			RoundID: roundID, Agent: 7, GameID: 92024, Level: 1, Symbol: "test-net", PoolSymbol: "test-net_1",
			State: string(financeStateBetting), Bets: map[string]*financeBetSnapshot{},
		}
		if reservation != nil {
			round.Reservation = reservation
			round.State = string(financeStateReserved)
		}
		req := &services.SettlementRequest{
			RoundId: roundID, SettlementId: roundID + "-settled", GameId: 92024, Agent: 7, Level: 1,
			Mode: financeModeSeatNet, OutcomeHash: "actual-complete-result",
		}
		if reservation != nil {
			req.ReservationId = reservation.ReservationID
		}
		for i, net := range nets {
			uid := uint32(42 + i)
			if err := client.HSet(context.Background(), fmt.Sprintf("player_%d", uid), "id", uid, "agent_id", 7, "currency_type", "CNY", "currency", 100000, "cash_revision", 3).Err(); err != nil {
				t.Fatal(err)
			}
			token := fmt.Sprintf("seat-%d", uid)
			client.Set(context.Background(), fmt.Sprintf("gogame:cash-carry:7:%d:CNY", uid), fmt.Sprintf(`{"token":"%s","tableKey":"7:niuniu:1","amount":10000,"revision":5}`, token), 0)
			carry := &services.FinanceCarryBinding{Token: token, TableKey: "7:niuniu:1", Revision: 5}
			betID := fmt.Sprintf("%s:rev:0:%d", roundID, uid)
			round.Bets[betID] = &financeBetSnapshot{BetID: betID, UserID: uid, CurrencyType: "CNY", Amount: "0", Accepted: true, Status: "ACTIVE", Carry: carry}
			value := decimalFromCent(net)
			effective := value.Abs()
			req.Items = append(req.Items, &services.SettlementItem{
				UserId: uid, CurrencyType: "CNY", BetAmount: effective.StringFixed(2), Profit: value.StringFixed(2),
				Payout: effective.Add(value).StringFixed(2), NetScore: value.StringFixed(2), Pump: "0.00",
				Record: `{"actual":true}`, Carry: carry,
			})
		}
		svc := &LotteryService{rds: rd, roundLock: &sync.RWMutex{}, rounds: map[string]*financeRound{roundID: round}, testSkipPoolSideEffects: true}
		if err := svc.saveRoundLocked(round); err != nil {
			t.Fatal(err)
		}
		req.BetDigest = svc.roundBetDigest(round)
		if round.Reservation != nil {
			round.Reservation.BetDigest = req.BetDigest
		}
		return svc, client, round, req
	}

	t.Run("within liability cap", func(t *testing.T) {
		svc, _, round, req := setup(t, "net-liability-ok", []int64{8000, -3000}, &financeReservation{
			ReservationID: "cap-1", OutcomeHash: "opening-estimate", TotalPayoutCNY: "100.00",
			ExpiresAt: time.Now().Add(time.Minute).Unix(), Status: string(financeStateReserved), Mode: reservationModeLiabilityCap,
		})
		resp := svc.settleSeatNetLocked(round, runtime, req)
		if resp.Code != services.ErrorCode_OK || resp.State != "SETTLED" {
			t.Fatalf("settlement=%+v", resp)
		}
		settled := svc.rounds[round.RoundID]
		if settled.Reservation == nil || settled.Reservation.Status != string(financeStateSettled) || !settled.Settlement.ReleaseDone {
			t.Fatalf("reservation not consumed: %+v", settled.Reservation)
		}
	})

	t.Run("above liability cap", func(t *testing.T) {
		svc, client, round, req := setup(t, "net-liability-over", []int64{20000, -5000}, &financeReservation{
			ReservationID: "cap-2", OutcomeHash: "opening-estimate", TotalPayoutCNY: "100.00",
			ExpiresAt: time.Now().Add(time.Minute).Unix(), Status: string(financeStateReserved), Mode: reservationModeLiabilityCap,
		})
		resp := svc.settleSeatNetLocked(round, runtime, req)
		if resp.Code != services.ErrorCode_NO_ENOUGH_POOL_MONEY {
			t.Fatalf("expected pool rejection, got %+v", resp)
		}
		for i := 0; i < 2; i++ {
			balance, _ := client.HGet(context.Background(), fmt.Sprintf("player_%d", 42+i), "currency").Int64()
			if balance != 100000 {
				t.Fatal("over-cap settlement mutated balances")
			}
		}
	})

	t.Run("no reservation still betting path", func(t *testing.T) {
		svc, _, round, req := setup(t, "net-no-cap", []int64{-50, 50}, nil)
		resp := svc.settleSeatNetLocked(round, runtime, req)
		if resp.Code != services.ErrorCode_OK {
			t.Fatalf("settlement=%+v", resp)
		}
	})

	t.Run("exact prepay reservation skips CanFund", func(t *testing.T) {
		svc, _, round, req := setup(t, "net-exact-prepay", []int64{8000, -3000}, &financeReservation{
			ReservationID: "exact-1", OutcomeHash: "prepay-scores", TotalPayoutCNY: "100.00",
			ExpiresAt: time.Now().Add(time.Minute).Unix(), Status: string(financeStateReserved), Mode: "",
		})
		req.OutcomeHash = "prepay-scores"
		resp := svc.settleSeatNetLocked(round, runtime, req)
		if resp.Code != services.ErrorCode_OK || resp.State != "SETTLED" {
			t.Fatalf("settlement=%+v", resp)
		}
		settled := svc.rounds[round.RoundID]
		if settled.Reservation == nil || settled.Reservation.Status != string(financeStateSettled) || !settled.Settlement.ReleaseDone {
			t.Fatalf("exact reservation not consumed: %+v", settled.Reservation)
		}
	})

	t.Run("exact prepay rejects different outcomeHash", func(t *testing.T) {
		svc, _, round, req := setup(t, "net-exact-hash-mismatch", []int64{8000, -3000}, &financeReservation{
			ReservationID: "exact-hash-1", OutcomeHash: "prepay-scores", TotalPayoutCNY: "100.00",
			ExpiresAt: time.Now().Add(time.Minute).Unix(), Status: string(financeStateReserved), Mode: "",
		})
		req.OutcomeHash = "actual-settle-result"
		resp := svc.settleSeatNetLocked(round, runtime, req)
		if resp.Code == services.ErrorCode_OK {
			t.Fatalf("exact reservation must reject different outcomeHash: %+v", resp)
		}
	})

	t.Run("missing reservationId still settles unique RESERVED round", func(t *testing.T) {
		svc, _, round, req := setup(t, "net-lost-receipt", []int64{-5000, 5000}, &financeReservation{
			ReservationID: "lost-1", OutcomeHash: "final-negative-net", TotalPayoutCNY: "100.00",
			ExpiresAt: time.Now().Add(time.Minute).Unix(), Status: string(financeStateReserved), Mode: "",
		})
		req.ReservationId = ""
		req.OutcomeHash = "final-negative-net"
		resp := svc.settleSeatNetLocked(round, runtime, req)
		if resp.Code != services.ErrorCode_OK || resp.State != "SETTLED" {
			t.Fatalf("lost-receipt settlement=%+v", resp)
		}
		settled := svc.rounds[round.RoundID]
		if settled.Settlement == nil || settled.Settlement.Reservation != "lost-1" {
			t.Fatalf("expected adopted reservation id, got %+v", settled.Settlement)
		}
		if settled.Reservation == nil || settled.Reservation.Status != string(financeStateSettled) || !settled.Settlement.ReleaseDone {
			t.Fatalf("lost-receipt reservation not consumed: %+v", settled.Reservation)
		}
	})

	t.Run("missing reservationId different outcomeHash defers when no pool funding", func(t *testing.T) {
		svc, _, round, req := setup(t, "net-lost-hash-mismatch", []int64{-5000, 5000}, &financeReservation{
			ReservationID: "lost-hash-1", OutcomeHash: "stale-win", TotalPayoutCNY: "100.00",
			ExpiresAt: time.Now().Add(time.Minute).Unix(), Status: string(financeStateReserved), Mode: "",
		})
		req.ReservationId = ""
		req.OutcomeHash = "final-negative-net"
		resp := svc.settleSeatNetLocked(round, runtime, req)
		if resp.Code != services.ErrorCode_OK || resp.State != "SETTLED" {
			t.Fatalf("zero-pool seat-net must settle with deferred reservation: %+v", resp)
		}
		settled := svc.rounds[round.RoundID]
		if settled.Reservation == nil || settled.Reservation.Status != string(financeStateReserved) || settled.Settlement.ReleaseDone {
			t.Fatalf("old reservation must stay RESERVED for expire: %+v releaseDone=%v", settled.Reservation, settled.Settlement.ReleaseDone)
		}
		if settled.Settlement.Reservation != "" {
			t.Fatalf("deferred path must not bind settlement to old reservation id: %q", settled.Settlement.Reservation)
		}
	})

	t.Run("missing reservationId different outcomeHash rejects when pool funding needed", func(t *testing.T) {
		svc, _, round, req := setup(t, "net-lost-hash-pool", []int64{8000, -3000}, &financeReservation{
			ReservationID: "lost-hash-pool-1", OutcomeHash: "stale-win", TotalPayoutCNY: "100.00",
			ExpiresAt: time.Now().Add(time.Minute).Unix(), Status: string(financeStateReserved), Mode: "",
		})
		req.ReservationId = ""
		req.OutcomeHash = "final-positive-net"
		resp := svc.settleSeatNetLocked(round, runtime, req)
		if resp.Code == services.ErrorCode_OK {
			t.Fatalf("positive pool seat-net must reject mismatched outcomeHash: %+v", resp)
		}
		if round.Reservation == nil || round.Reservation.Status != string(financeStateReserved) {
			t.Fatalf("rejected settle must leave reservation ACTIVE/RESERVED: %+v", round.Reservation)
		}
	})

	t.Run("missing reservationId liability cap allows different outcomeHash", func(t *testing.T) {
		svc, _, round, req := setup(t, "net-lost-cap-hash", []int64{8000, -3000}, &financeReservation{
			ReservationID: "lost-cap-1", OutcomeHash: "opening-estimate", TotalPayoutCNY: "100.00",
			ExpiresAt: time.Now().Add(time.Minute).Unix(), Status: string(financeStateReserved), Mode: reservationModeLiabilityCap,
		})
		req.ReservationId = ""
		req.OutcomeHash = "actual-complete-result"
		resp := svc.settleSeatNetLocked(round, runtime, req)
		if resp.Code != services.ErrorCode_OK || resp.State != "SETTLED" {
			t.Fatalf("cap lost-receipt settlement=%+v", resp)
		}
	})

	t.Run("mismatched reservationId defers when no pool funding", func(t *testing.T) {
		svc, _, round, req := setup(t, "net-bad-res-id", []int64{-100, 100}, &financeReservation{
			ReservationID: "real-1", OutcomeHash: "prepay", TotalPayoutCNY: "100.00",
			ExpiresAt: time.Now().Add(time.Minute).Unix(), Status: string(financeStateReserved), Mode: "",
		})
		req.ReservationId = "other-id"
		resp := svc.settleSeatNetLocked(round, runtime, req)
		if resp.Code != services.ErrorCode_OK || resp.State != "SETTLED" {
			t.Fatalf("zero-pool seat-net must accept mismatched id with defer: %+v", resp)
		}
		settled := svc.rounds[round.RoundID]
		if settled.Reservation == nil || settled.Reservation.Status != string(financeStateReserved) {
			t.Fatalf("old reservation must remain for expire: %+v", settled.Reservation)
		}
	})

	t.Run("mismatched reservationId rejects when pool funding needed", func(t *testing.T) {
		svc, _, round, req := setup(t, "net-bad-res-id-pool", []int64{8000, -3000}, &financeReservation{
			ReservationID: "real-pool-1", OutcomeHash: "prepay", TotalPayoutCNY: "100.00",
			ExpiresAt: time.Now().Add(time.Minute).Unix(), Status: string(financeStateReserved), Mode: "",
		})
		req.ReservationId = "other-id"
		resp := svc.settleSeatNetLocked(round, runtime, req)
		if resp.Code == services.ErrorCode_OK {
			t.Fatalf("positive pool seat-net must reject mismatched reservationId: %+v", resp)
		}
	})

	t.Run("settled replay completes pending reservation release", func(t *testing.T) {
		svc, _, round, req := setup(t, "net-replay-release", []int64{-1000, 1000}, &financeReservation{
			ReservationID: "replay-1", OutcomeHash: "actual-complete-result", TotalPayoutCNY: "100.00",
			ExpiresAt: time.Now().Add(time.Minute).Unix(), Status: string(financeStateReserved), Mode: "",
		})
		first := svc.settleSeatNetLocked(round, runtime, req)
		if first.Code != services.ErrorCode_OK {
			t.Fatalf("first settle=%+v", first)
		}
		settled := svc.rounds[round.RoundID]
		// Simulate: wallet settle committed but release did not persist.
		settled.Settlement.ReleaseDone = false
		settled.Reservation.Status = string(financeStateReserved)
		settled.Reservation.ReleaseID = ""
		settled.Reservation.ReleaseReason = ""
		if err := svc.saveRoundLocked(settled); err != nil {
			t.Fatal(err)
		}
		replay := svc.settleSeatNetLocked(settled, runtime, req)
		if replay.Code != services.ErrorCode_OK {
			t.Fatalf("replay settle=%+v", replay)
		}
		after := svc.rounds[round.RoundID]
		if after.Settlement == nil || !after.Settlement.ReleaseDone {
			t.Fatalf("replay must complete release: %+v", after.Settlement)
		}
		if after.Reservation == nil || after.Reservation.Status != string(financeStateSettled) {
			t.Fatalf("replay must mark reservation settled: %+v", after.Reservation)
		}
	})
}

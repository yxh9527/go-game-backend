package unified

import (
	"bufio"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	appconfig "app/config"
	"app/entity"

	"github.com/olivere/elastic/v7"
	"github.com/shopspring/decimal"
	"lottery/dao"
)

func configureSettlementReportProjection(t *testing.T) {
	t.Helper()
	previous := appconfig.CfgIns
	appconfig.CfgIns = &appconfig.Configs{
		Lock: &sync.RWMutex{},
		Currency: &appconfig.CurrencyMgr{Data: map[string]decimal.Decimal{
			"CNY": decimal.NewFromInt(1),
			"USD": decimal.NewFromFloat(7.2),
		}},
		Pool: &appconfig.PoolMgr{Default: map[string]*appconfig.Pool{
			"test": {Pool: map[int32]*appconfig.PoolItem{1: {Revenue: decimal.NewFromFloat(0.03)}}},
		}, Agent: map[string]*appconfig.Pool{}},
	}
	t.Cleanup(func() { appconfig.CfgIns = previous })
}

func TestSettlementReportAmountsUsePerRoomTypeScoreAndReserveUnits(t *testing.T) {
	configureSettlementReportProjection(t)
	type reportCase struct {
		roomType int
		betScore int64
		netScore int64
	}
	cases := []reportCase{}
	for _, roomType := range []int{19, 25, 31, 32, 50, 51, 53, 54, 55, 56, 57, 58, 59, 60, 62} {
		cases = append(cases, reportCase{roomType: roomType, betScore: 40000, netScore: -10000})
	}
	for _, roomType := range []int{24, 26, 27, 28, 30} {
		cases = append(cases, reportCase{roomType: roomType, betScore: 10000, netScore: -10000})
	}
	cases = append(cases,
		reportCase{roomType: 52, betScore: 40000, netScore: -40000},
		reportCase{roomType: 61, betScore: 10000, netScore: -5000},
		reportCase{roomType: 63, betScore: 10000, netScore: -5000},
	)
	for _, testCase := range cases {
		t.Run(fmt.Sprint(testCase.roomType), func(t *testing.T) {
			factor := int64(1)
			if testCase.roomType == 52 {
				factor = 10
			}
			bet := decimalFromCent(testCase.betScore)
			net := decimalFromCent(testCase.netScore)
			reservedBet := bet.Mul(decimal.NewFromInt(factor))
			payout := reservedBet.Add(net)
			row := &entity.CacheRecordsReq{
				AgentId: 7, UserId: 42, Currency: "CNY", Symbol: "test", Level: 1,
				Bet: reservedBet.InexactFloat64(), Win: payout.InexactFloat64(),
				ExBet: reservedBet.InexactFloat64(), ExWin: payout.InexactFloat64(),
				Revenue:   reservedBet.Mul(decimal.NewFromFloat(0.03)).InexactFloat64(),
				ExRevenue: reservedBet.Mul(decimal.NewFromFloat(0.03)).InexactFloat64(),
				Chips:     reservedBet.InexactFloat64(), Balance: 900.25,
			}
			report, err := json.Marshal(map[string]any{
				"agentId": 7, "userId": 42, "currency": "CNY", "roomType": testCase.roomType,
				"effectiveBet": testCase.betScore, "net": testCase.netScore,
			})
			if err != nil {
				t.Fatal(err)
			}
			row.Log = `{"completedDisplayReport":` + string(report) + `}`
			round := &financeRound{Agent: 7, Symbol: "test", Level: 1}
			if err := projectGameSettlementAmounts(row, round); err != nil {
				t.Fatal(err)
			}
			chips := bet.Add(net)
			if chips.LessThan(bet) {
				chips = bet
			}
			if row.Bet != bet.InexactFloat64() || row.Win != bet.Add(net).InexactFloat64() ||
				row.Revenue != expectedSettlementRevenue(testCase.roomType, bet).InexactFloat64() ||
				row.Chips != chips.InexactFloat64() || row.BaseBet != row.Bet || row.Balance != 900.25 {
				t.Fatalf("incorrect amount projection: %+v", row)
			}
			var document map[string]json.RawMessage
			if err := json.Unmarshal(mustJSON(t, row), &document); err != nil {
				t.Fatal(err)
			}
			if _, exists := document["effectiveBet"]; exists {
				t.Fatal("projection added a settlement field")
			}
		})
	}
}

func expectedSettlementRevenue(roomType int, bet decimal.Decimal) decimal.Decimal {
	if roomType == 24 || roomType == 26 || roomType == 27 || roomType == 28 || roomType == 30 {
		return decimal.Zero
	}
	return bet.Mul(decimal.NewFromFloat(0.03))
}

func TestSettlementReportAmountProjectionUsesConfiguredExchangeAndRejectsMismatch(t *testing.T) {
	configureSettlementReportProjection(t)
	row := &entity.CacheRecordsReq{
		AgentId: 7, UserId: 42, Currency: "USD", Symbol: "test", Level: 1,
		Bet: 400, Win: 300, ExBet: 2880, ExWin: 2160,
		Revenue: 12, ExRevenue: 86.4, Chips: 2880,
	}
	row.Log = `{"completedDisplayReport":{"agentId":7,"userId":42,"currency":"USD","roomType":19,"effectiveBet":40000,"net":-10000}}`
	round := &financeRound{Agent: 7, Symbol: "test", Level: 1}
	if err := projectGameSettlementAmounts(row, round); err != nil {
		t.Fatal(err)
	}
	if row.Bet != 400 || row.Win != 300 || row.ExBet != 2880 || row.ExWin != 2160 ||
		row.Revenue != 12 || row.ExRevenue != 86.4 || row.Chips != 2880 {
		t.Fatalf("exchange projection mismatch: %+v", row)
	}

	bad := *row
	bad.Bet = 401
	if err := projectGameSettlementAmounts(&bad, round); err == nil {
		t.Fatal("mismatched reserve accepted")
	}
	if bad.Bet != 401 || bad.Win != row.Win {
		t.Fatal("failed validation mutated the record")
	}
}

func TestTenfoldReserveProjectionKeepsConfirmedPayoutBillReconciliation(t *testing.T) {
	configureSettlementReportProjection(t)
	round := reportRound(1)
	round.State = string(financeStateSettled)
	round.Symbol = "test"
	round.Level = 1
	financial := round.Settlement.Reports[0]
	financial.Bet = 4000
	financial.Win = 3600
	financial.ExBet = 4000
	financial.ExWin = 3600
	financial.Log = `{"completedDisplayReport":{"agentId":7,"userId":42,"currency":"CNY","roomType":52,"effectiveBet":40000,"net":-40000}}`
	round.Settlement.Bills = []*entity.CacheBillsReq{{
		AgentId: 7, UserId: 42, GameId: round.GameID, Symbol: "test", Currency: "CNY",
		Bet: 3600, CreateTime: round.Settlement.CompletedAt, RoundID: round.RoundID,
		FlowingWaterOn: "settlement-credit-42", Desc: "settlement",
	}}

	bills, err := settlementBillBatch(round)
	if err != nil || len(bills) != 1 {
		t.Fatalf("expected finance bill to reconcile after game amount projection, bills=%+v err=%v", bills, err)
	}
	if bills[0].Bet != 0 || bills[0].Award != 3600 || bills[0].CurrentScore != 12.34 {
		t.Fatalf("projected game payout replaced the original finance bill: %+v", bills[0])
	}
	if financial.Bet != 4000 || financial.Win != 3600 {
		t.Fatalf("financial snapshot was changed by game record projection: %+v", financial)
	}
}

func mustJSON(t *testing.T, value any) []byte {
	t.Helper()
	encoded, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	return encoded
}

func reportRound(count int) *financeRound {
	round := &financeRound{RoundID: "final-report-round", Agent: 7, GameID: 92019, State: string(financeStateSettled), UpdatedAt: time.Now().Unix(), Settlement: &financeSettlement{SettlementID: "final-settlement", Status: financeSettlementStatusCompleted, CompletedAt: time.Now().Unix(), Mode: financeModeNormal}}
	for i := 0; i < count; i++ {
		uid := uint32(42 + i)
		round.Settlement.Reports = append(round.Settlement.Reports, &entity.CacheRecordsReq{AgentId: 7, UserId: uid, GameId: 92019, RoundID: round.RoundID, Complete: true, Currency: "CNY", Symbol: "test", Bet: 1, Win: 2, PlayedDate: 123456789, Log: `{"result":"actual"}`})
		round.Settlement.Results = append(round.Settlement.Results, &financeSettlementResult{UserID: uid, Currency: "12.34", Code: 0})
	}
	return round
}

func TestOpeningRoundNumberIsFrozenAcrossSettlementAndIndexing(t *testing.T) {
	round := reportRound(2)
	for i, row := range round.Settlement.Reports {
		row.Log = fmt.Sprintf(`{"completedDisplayReport":{"agentId":7,"userId":%d,"currency":"CNY","roomId":700000,"roomInstanceId":"fc7f8875-cc24-46c9-b4ba-e1f55bd3eb3a","inning":2,"inningId":"fc7f8875-cc24-46c9-b4ba-e1f55bd3eb3a:2","detail":{"publicRoundId":"700000120"}}}`, 42+i)
	}
	rows, err := settlementReportBatch(round)
	if err != nil {
		t.Fatal(err)
	}
	rows, err = entity.PublicRoundRows(rows, func(string, []string) ([]string, error) {
		t.Fatal("already numbered hand allocated again at settlement")
		return nil, nil
	})
	if err != nil || len(rows) != 2 {
		t.Fatal(err)
	}
	for _, row := range rows {
		if row.RoundID != "700000120" || row.SettlementRoundKey() != round.RoundID {
			t.Fatal(row)
		}
	}
	for _, bad := range []string{"700000", "70000001", "700000-1", "700000100000000", "800000120"} {
		if entity.ValidTableRoundNumber(700000, bad) {
			t.Fatal(bad)
		}
	}
}

func TestFinalReportsUseTheGameRoundNumberAndPreserveFinancialIdentity(t *testing.T) {
	round := reportRound(2)
	for i, row := range round.Settlement.Reports {
		row.Log = fmt.Sprintf(`{"completedDisplayReport":{"agentId":7,"userId":%d,"currency":"CNY","roomId":1400001,"roomInstanceId":"42e215ef-0b78-4a36-9cdf-0f23b1427c86","inning":1456,"endedAt":%d}}`, row.UserId, 1798453993999+i)
	}
	rows, err := settlementReportBatch(round)
	if err != nil || len(rows) != 2 {
		t.Fatalf("expected two reports, got %v, %v", rows, err)
	}
	rows, err = entity.PublicRoundRows(rows, func(_ string, keys []string) ([]string, error) {
		if len(keys) != 2 || keys[1] != entity.PublicRoundNamespace+"hand:42e215ef-0b78-4a36-9cdf-0f23b1427c86:1456" {
			t.Fatalf("expected a shared identity, got %v", keys)
		}
		return []string{"0"}, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	for i, row := range rows {
		if row.RoundID != "14000010" || row.FinancialRoundID != round.RoundID || row.UserId != uint32(42+i) {
			t.Fatalf("unexpected projection: %+v", row)
		}
		source := round.Settlement.Reports[i]
		if source.RoundID != round.RoundID || source.FinancialRoundID != "" {
			t.Fatalf("financial snapshot changed: %+v", source)
		}
	}
}

func TestEveryTableGameUsesRedisNumberWithoutTime(t *testing.T) {
	for roomType := range settlementReportReserveFactors {
		if roomType == 61 || roomType == 63 {
			continue
		}
		round := reportRound(1)
		round.Settlement.CompletedAt = 1798453993
		round.Settlement.Reports[0].Log = fmt.Sprintf(`{"completedDisplayReport":{"agentId":7,"userId":42,"currency":"CNY","roomType":%d,"roomId":700000,"inning":2}}`, roomType)
		for _, second := range []int64{1798453993, 1798453993, 1798453994} {
			round.Settlement.CompletedAt = second
			rows, err := settlementReportBatch(round)
			if err != nil {
				t.Fatal(err)
			}
			rows, err = entity.PublicRoundRows(rows, func(string, []string) ([]string, error) { return []string{"123"}, nil })
			if err != nil || len(rows) != 1 || rows[0].RoundID != "700000123" || rows[0].SettlementRoundKey() != round.RoundID {
				t.Fatalf("roomType=%d unexpected round projection: %v %v", roomType, rows, err)
			}
		}
	}
}

func TestFinalESSettlementLogKeepsPersonalDisplayDetailForEveryHundredRoom(t *testing.T) {
	instance := "42e215ef-0b78-4a36-9cdf-0f23b1427c86"
	for _, roomType := range []int{50, 51, 52, 53, 54, 55, 56, 57, 58, 59, 60, 62} {
		t.Run(fmt.Sprint(roomType), func(t *testing.T) {
			display, err := json.Marshal(map[string]any{
				"id":             "hand-1",
				"gameId":         "hundred-game",
				"roomType":       roomType,
				"roomId":         700000,
				"roomInstanceId": instance,
				"inningId":       instance + ":1",
				"inning":         1,
				"endedAt":        1800000000000,
				"playMode":       1,
				"privateRoom":    false,
				"effectiveBet":   500,
				"net":            200,
				"detail": map[string]any{
					"areaWinningScores": map[string]int64{"2": 700},
					"betDetailTableMap": map[string]any{
						"2": map[string]int64{"areaId": 2, "betScore": 500, "realScore": 700},
					},
				},
			})
			if err != nil {
				t.Fatal(err)
			}
			original, err := json.Marshal(map[string]any{
				"bets":                   []map[string]int64{{"areaId": 2, "total": 500}},
				"scores":                 map[string]int64{"2": 700},
				"net":                    200,
				"completedDisplayReport": json.RawMessage(display),
			})
			if err != nil {
				t.Fatal(err)
			}
			log, err := settlementLogWithoutDisplayReport(string(original))
			if err != nil {
				t.Fatal(err)
			}
			var payload struct {
				Bets       []map[string]int64 `json:"bets"`
				Scores     map[string]int64   `json:"scores"`
				UserCenter struct {
					Detail struct {
						BetDetailTableMap map[string]struct {
							AreaID    int64 `json:"areaId"`
							BetScore  int64 `json:"betScore"`
							RealScore int64 `json:"realScore"`
						} `json:"betDetailTableMap"`
					} `json:"detail"`
					RoomInstanceID string `json:"roomInstanceId"`
				} `json:"userCenter"`
				CompletedDisplayReport json.RawMessage `json:"completedDisplayReport"`
			}
			if err = json.Unmarshal([]byte(log), &payload); err != nil {
				t.Fatal(err)
			}
			bet := payload.UserCenter.Detail.BetDetailTableMap["2"]
			if len(payload.CompletedDisplayReport) > 0 || len(payload.Bets) != 1 || payload.Bets[0]["total"] != 500 || payload.Scores["2"] != 700 || payload.UserCenter.RoomInstanceID != instance || bet.AreaID != 2 || bet.BetScore != 500 || bet.RealScore != 700 {
				t.Fatal(log)
			}
		})
	}
}

func TestPendingReportsDoNotExtendOneHourRetentionAndIncompleteResultsCannotBeProjected(t *testing.T) {
	service := &LotteryService{}
	round := reportRound(1)
	now := time.Now().Unix() + financeRoundRetainSeconds + 100
	if !service.isRoundExpired(round, now) {
		t.Fatal("pending report extended the one-hour retention")
	}
	round.Settlement.ReportsIndexed = true
	if !service.isRoundExpired(round, now) {
		t.Fatal("indexed final round retained forever")
	}
	round.Settlement.ReportsIndexed = false
	round.Settlement.Status = financeSettlementStatusClaimed
	if rows, err := settlementReportBatch(round); err != nil || len(rows) != 0 {
		t.Fatal("unconfirmed settlement projected", rows, err)
	}
	round.Settlement.Status = financeSettlementStatusCompleted
	round.Settlement.Results[0].Currency = ""
	if _, err := settlementReportBatch(round); err == nil {
		t.Fatal("missing authoritative final balance accepted")
	}
	round.Settlement.Results[0].Currency = "1.00"
	round.Settlement.Reports[0].AgentId = 8
	if _, err := settlementReportBatch(round); err == nil {
		t.Fatal("cross-agent report accepted")
	}
}

func TestReportProjectionBoundsEachPassAndPersistsProgress(t *testing.T) {
	batchSizes := []int{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		count := 0
		scanner := bufio.NewScanner(r.Body)
		for scanner.Scan() {
			if !scanner.Scan() {
				t.Error("missing document")
				break
			}
			count++
		}
		batchSizes = append(batchSizes, count)
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"errors":false,"items":[`)
		for i := 0; i < count; i++ {
			if i > 0 {
				fmt.Fprint(w, ",")
			}
			fmt.Fprint(w, `{"index":{"status":200}}`)
		}
		fmt.Fprint(w, `]}`)
	}))
	defer server.Close()
	es, err := elastic.NewClient(elastic.SetURL(server.URL), elastic.SetSniff(false), elastic.SetHealthcheck(false))
	if err != nil {
		t.Fatal(err)
	}
	defer es.Stop()
	round := reportRound(145)
	service := &LotteryService{es: dao.NewESDao(es), roundLock: &sync.RWMutex{}, rounds: map[string]*financeRound{round.RoundID: round}}
	if _, err = service.projectSettlementReports(1); err != nil {
		t.Fatal(err)
	}
	if round.Settlement.ReportOffset != 100 || round.Settlement.ReportsIndexed {
		t.Fatal("pass was not bounded", round.Settlement.ReportOffset)
	}
	if _, err = service.projectSettlementReports(1); err != nil {
		t.Fatal(err)
	}
	if round.Settlement.ReportOffset != 145 || !round.Settlement.ReportsIndexed {
		t.Fatal(round.Settlement)
	}
	if fmt.Sprint(batchSizes) != "[40 40 20 40 5]" {
		t.Fatal(batchSizes)
	}
}

func TestESOutageBackpressureRetainsOriginalReportsAndClearsAfterProjection(t *testing.T) {
	round := reportRound(1)
	round.Settlement.Reports = make([]*entity.CacheRecordsReq, 50000)
	for i := range round.Settlement.Reports {
		round.Settlement.Reports[i] = &entity.CacheRecordsReq{Log: "original"}
	}
	service := &LotteryService{rounds: map[string]*financeRound{"one": round}}
	if !service.reportBacklogFullLocked(100) {
		t.Fatal("new rounds not blocked on full final report backlog")
	}
	if len(round.Settlement.Reports) != 50000 || round.Settlement.Reports[0].Log != "original" {
		t.Fatal("reports discarded by backpressure")
	}
	round.Settlement.ReportsIndexed = true
	if service.reportBacklogFullLocked(101) {
		t.Fatal("backpressure did not clear after confirmation")
	}
}

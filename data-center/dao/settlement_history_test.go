package dao

import (
	"app/entity"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"
)

func financialHistoryHit(inning int64, ended, net, bet int64) map[string]any {
	report := UserCenterRecord{ID: fmt.Sprintf("7:holdem:700000:%d:42", inning), UserID: 42, AgentID: 7, Currency: "CNY", GameID: "holdem", RoomType: 19, RoomID: 700000, Inning: inning, EndedAt: ended, Net: net, EffectiveBet: bet, Detail: json.RawMessage(`{"replay":{"firstGameList":[]}}`), Players: json.RawMessage(`[]`)}
	log, _ := json.Marshal(map[string]any{"completedDisplayReport": report})
	return map[string]any{"_source": entity.CacheRecordsReq{UserId: 42, AgentId: 7, Currency: "CNY", GameId: 91019, RoundID: fmt.Sprint(inning), Complete: true, Bet: float64(bet) / 100, Win: float64(bet+net) / 100, Balance: 10.50, Log: string(log), PlayedDate: ended}}
}

func TestCashHistoryUsesOriginalLogAndRejectsAlteredOwnershipAmountsOrInit(t *testing.T) {
	hit := financialHistoryHit(1, time.Now().UnixMilli(), 50, 100)
	source := hit["_source"].(entity.CacheRecordsReq)
	source.RoundID, source.FinancialRoundID = "7000000", "gg-original"
	row, err := settlementHistoryRecord(&source)
	if err != nil || row == nil || row.PublicRoundID != "7000000" || row.FinancialRoundID != "gg-original" || row.Inning != 1 {
		t.Fatal("public ID confused with original inning or wallet key", row, err)
	}
	if err != nil || row == nil || row.Net != 50 || row.Balance == nil || *row.Balance != 1050 {
		t.Fatal(row, err)
	}
	for _, change := range []func(*entity.CacheRecordsReq){func(r *entity.CacheRecordsReq) { r.AgentId++ }, func(r *entity.CacheRecordsReq) { r.UserId++ }, func(r *entity.CacheRecordsReq) { r.Currency = "USD" }} {
		copy := source
		change(&copy)
		if _, err := settlementHistoryRecord(&copy); err == nil {
			t.Fatal("modified financial history accepted", copy)
		}
	}
	amounts := source
	amounts.Win = 9
	if row, err := settlementHistoryRecord(&amounts); err != nil || row == nil {
		t.Fatal("amount-only mismatch rejected during history query", row, err)
	}
	source.Init = source.Log
	source.Log = "{}"
	if row, err := settlementHistoryRecord(&source); err != nil || row != nil {
		t.Fatal("init used as substitute for missing original log", row, err)
	}
}

func TestCashHistoryReadsPersonalBetDetailsFromUserCenterMetadata(t *testing.T) {
	instance := "42e215ef-0b78-4a36-9cdf-0f23b1427c86"
	report := UserCenterRecord{
		ID:             "7:hundred-holdem:" + instance + ":1:42",
		UserID:         42,
		AgentID:        7,
		Currency:       "CNY",
		GameID:         "hundred-holdem",
		RoomType:       50,
		RoomID:         700000,
		RoomInstanceID: instance,
		InningID:       instance + ":1",
		Inning:         1,
		EndedAt:        time.Now().UnixMilli(),
		EffectiveBet:   500,
		Net:            200,
		Detail:         json.RawMessage(`{"betDetailTableMap":{"2":{"areaId":2,"betScore":500,"realScore":700,"score":1200,"odds":2}}}`),
	}
	log, err := json.Marshal(map[string]any{"userCenter": report})
	if err != nil {
		t.Fatal(err)
	}
	financial := entity.CacheRecordsReq{
		UserId:     42,
		AgentId:    7,
		Currency:   "CNY",
		GameId:     91050,
		RoundID:    instance + ":1",
		Complete:   true,
		Bet:        5,
		Win:        7,
		Balance:    10.5,
		Log:        string(log),
		PlayedDate: report.EndedAt,
	}
	row, err := settlementHistoryRecord(&financial)
	if err != nil || row == nil {
		t.Fatal(row, err)
	}
	var detail map[string]map[string]map[string]int64
	if err := json.Unmarshal(row.Detail, &detail); err != nil {
		t.Fatal(err)
	}
	if detail["betDetailTableMap"]["2"]["betScore"] != 500 {
		t.Fatal(string(row.Detail))
	}
}

func TestOriginalCashHistoryPaginationGroupingAndRoomScopes(t *testing.T) {
	now := time.Now().UnixMilli()
	dd, es, q := centerFixture(t, func(w http.ResponseWriter, r *http.Request) {
		if !strings.Contains(r.URL.Path, "go_gp_settlement") {
			t.Error("cash history read display index", r.URL.Path)
		}
		hits := []any{financialHistoryHit(1, now-100, 10, 100), financialHistoryHit(2, now-50, -20, 200), financialHistoryHit(3, now, 40, 300)}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(map[string]any{"hits": map[string]any{"hits": hits}})
	})
	q.EndTime = now
	q.Kind = "hands"
	q.Size = 1
	q.Page = 2
	q.SortDesc = true
	value, err := dd.UserCenter(context.Background(), es, q)
	if err != nil {
		t.Fatal(err)
	}
	out := value.(map[string]any)
	rows := out["records"].([]UserCenterRecord)
	if out["total"].(int64) != 3 || out["totalScore"].(float64) != 30 || len(rows) != 1 || rows[0].Inning != 2 {
		t.Fatal(out)
	}
	q.Kind = "round"
	q.Page = 1
	q.Inning = 1
	q.RoomID = 700000
	value, err = dd.UserCenter(context.Background(), es, q)
	if err != nil || len(value.(map[string]any)["records"].([]UserCenterRecord)) != 1 {
		t.Fatal(value, err)
	}
	q.RoomID = 700001
	value, err = dd.UserCenter(context.Background(), es, q)
	if err != nil || value.(map[string]any)["total"].(int64) != 0 {
		t.Fatal("other room returned", value, err)
	}
}

func TestCompetitionReplayKeepsNonCashIndexAndNeverReadsFinancialSnapshots(t *testing.T) {
	dd, es, q := centerFixture(t, func(w http.ResponseWriter, r *http.Request) {
		if !strings.Contains(r.URL.Path, "go_gogame_replays") || strings.Contains(r.URL.Path, "gp_settlement") {
			t.Error("competition queried cash finance", r.URL.Path)
		}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprintf(w, `{"hits":{"total":{"value":1},"hits":[{"_source":{"id":"match","userId":42,"agentId":7,"currency":"CNY","roomType":101,"roomId":81000001,"inning":3,"endedAt":%d,"detail":{"replay":{}}}}]}}`, time.Now().UnixMilli()-1000)
	})
	q.Kind = "replay"
	q.RoomType = 101
	q.RoomID = 81000001
	value, err := dd.UserCenter(context.Background(), es, q)
	if err != nil {
		t.Fatal(err)
	}
	rows := value.(map[string]any)["records"].([]UserCenterRecord)
	if len(rows) != 1 || rows[0].RoomType != 101 || rows[0].Balance != nil {
		t.Fatal("competition became cash history", value)
	}
}

func TestOriginalCashHistoryCountsBeyondESOffsetWindowWithoutTruncatingTotals(t *testing.T) {
	now := time.Now().UnixMilli()
	calls := 0
	dd, es, q := centerFixture(t, func(w http.ResponseWriter, r *http.Request) {
		var query map[string]any
		json.NewDecoder(r.Body).Decode(&query)
		if query["from"] != nil {
			t.Error("cash history used a deep offset")
		}
		start := calls * 100
		calls++
		end := start + 100
		if end > 10001 {
			end = 10001
		}
		hits := []any{}
		for i := start; i < end; i++ {
			hit := financialHistoryHit(int64(i+1), now-int64(i), 1, 100)
			hit["sort"] = []any{now - int64(i), fmt.Sprintf("h-%05d", i)}
			hits = append(hits, hit)
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(map[string]any{"hits": map[string]any{"hits": hits}})
	})
	q.Kind = "hands"
	q.SortDesc = true
	q.Page = 2
	q.Size = 10
	value, err := dd.UserCenter(context.Background(), es, q)
	if err != nil {
		t.Fatal(err)
	}
	out := value.(map[string]any)
	rows := out["records"].([]UserCenterRecord)
	if calls != 101 || out["total"].(int64) != 10001 || out["totalScore"].(float64) != 10001 || len(rows) != 10 || rows[0].Inning != 11 {
		t.Fatal("large financial history lost totals or paging", calls, out)
	}
}

func TestHandListUsesSettlementNumberAfterSharedRoomJoin(t *testing.T) {
	const instance = "0ee4a8fd-2098-4c56-8612-7f6da6a994e6"
	const ended int64 = 1798600978318
	const number = "700000123"
	room := roomHistoryFixture()
	room.Inning, room.InningID, room.RoomInstanceID = 1, instance+":1", instance
	room.ID, room.CreatedAt, room.EndedAt = room.InningID, ended-60000, ended
	room.RoundID = ""
	room.DetailsByUser["42"] = json.RawMessage(`{"currInning":1,"publicRoundId":"7000001","replay":{"pot":1278}}`)
	raw, _ := json.Marshal(map[string]any{"userCenter": map[string]any{
		"id": "1:holdem:" + room.InningID + ":42", "gameId": "holdem", "roomId": 700000, "roomType": 19,
		"roomInstanceId": instance, "inning": 1, "inningId": room.InningID, "endedAt": ended,
		"detail": map[string]any{"currInning": 1, "gameRoomId": 700000},
	}})
	order := entity.CacheRecordsReq{UserId: 42, AgentId: 7, Currency: "CNY", GameId: 91019, Complete: true,
		RoundID: number, FinancialRoundID: "gg-original", PlayedDate: ended + 6, Bet: 6.39, Win: 0, Log: string(raw)}
	dd, es, q := centerFixture(t, func(w http.ResponseWriter, r *http.Request) {
		var source any = order
		if strings.Contains(r.URL.Path, "gogame_room_records") {
			source = room
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(map[string]any{"hits": map[string]any{"hits": []any{map[string]any{"_source": source}}}})
	})
	q.StartTime, q.EndTime, q.RoomID, q.RoomInstanceID = ended-1000, ended+1000, 700000, instance
	for _, kind := range []string{"hands", "round"} {
		q.Kind = kind
		result, err := dd.UserCenter(context.Background(), es, q)
		if err != nil {
			t.Fatal(err)
		}
		rows := result.(map[string]any)["records"].([]UserCenterRecord)
		if len(rows) != 1 || rows[0].PublicRoundID != number || rows[0].Inning != 1 || rows[0].FinancialRoundID != "gg-original" {
			t.Fatal(rows)
		}
		var detail map[string]any
		if json.Unmarshal(rows[0].Detail, &detail) != nil || detail["publicRoundId"] != number || detail["currInning"] != float64(1) || detail["replay"] == nil {
			t.Fatal(string(rows[0].Detail))
		}
	}
}

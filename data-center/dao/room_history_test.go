package dao

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

func roomHistoryFixture() RoomHandHistoryRecord {
	now := time.Now().UnixMilli()
	instance := "42e215ef-0b78-4a36-9cdf-0f23b1427c86"
	return RoomHandHistoryRecord{
		ID:             instance + ":7",
		AgentID:        7,
		GameID:         "holdem",
		RoomType:       19,
		RoomID:         700000,
		RoomInstanceID: instance,
		InningID:       instance + ":7",
		Inning:         7,
		CreatedAt:      now - 1000,
		EndedAt:        now,
		Currency:       "CNY",
		Room:           map[string]any{"smallBlind": 10},
		Players:        json.RawMessage(`[{"uid":42,"handPais":[1,2],"showCards":[1,2]},{"uid":90000001,"isBot":true,"handPais":[7,8],"showCards":[]}]`),
		PublicResult:   map[string]any{"commonCards": []any{3, 4, 5}},
		DetailsByUser: map[string]json.RawMessage{
			"42": json.RawMessage(`{"replay":{"roundEvents":[]}}`),
		},
	}
}

func TestRoomHistoryWritesOneValidatedDocumentAndConfirmsIndex(t *testing.T) {
	calls := 0
	dd, es, _ := centerFixture(t, func(w http.ResponseWriter, r *http.Request) {
		calls++
		body, _ := io.ReadAll(r.Body)
		if !strings.Contains(string(body), `"roundID":"700000120"`) || !strings.Contains(string(body), `"_index":"go_gogame_room_records"`) || !strings.Contains(string(body), `"create"`) || !strings.Contains(string(body), `"roomInstanceId"`) {
			t.Error("room history write missing deterministic source", string(body))
		}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"errors":false,"items":[{"create":{"status":201}}]}`)
	})
	record := roomHistoryFixture()
	record.Room["publicRoundId"] = "700000120"
	value, err := dd.WriteRoomHandHistory(context.Background(), es, []RoomHandHistoryRecord{record})
	if err != nil {
		t.Fatal(err)
	}
	if value.(map[string]any)["indexed"] != true || calls != 1 {
		t.Fatal(value, calls)
	}
	record.EndedAt = 0
	if _, err = dd.WriteRoomHandHistory(context.Background(), es, []RoomHandHistoryRecord{record}); status.Code(err) != codes.InvalidArgument {
		t.Fatal("missing history timestamp was accepted", err)
	}
}

func TestRoomHistoryViewerGetsOwnCardsAndMaskedOpponentCards(t *testing.T) {
	players, detail, err := roomHistoryDetailForViewer(roomHistoryFixture(), 42)
	if err != nil {
		t.Fatal(err)
	}
	var rows []map[string]any
	if err = json.Unmarshal(players, &rows); err != nil {
		t.Fatal(err)
	}
	if fmt.Sprint(rows[0]["handPais"]) != "[1 2]" || fmt.Sprint(rows[1]["handPais"]) != "[-1 -1]" {
		t.Fatal(rows)
	}
	var view map[string]any
	if err = json.Unmarshal(detail, &view); err != nil {
		t.Fatal(err)
	}
	if view["roomInstanceId"] != roomHistoryFixture().RoomInstanceID || view["replay"].(map[string]any)["firstGameList"] == nil {
		t.Fatal(view)
	}
	if _, _, err = roomHistoryDetailForViewer(roomHistoryFixture(), 43); status.Code(err) != codes.PermissionDenied {
		t.Fatal("nonparticipant was authorized", err)
	}
}

func TestHoldemRoomInsuranceIncludesSatOutHandsButOnlyViewerProfit(t *testing.T) {
	first := roomHistoryFixture()
	first.Players = json.RawMessage(`[{"uid":42,"insuranceBet":18,"insuranceProfit":108},{"uid":13,"insuranceBet":27,"insuranceProfit":-27}]`)
	satOut, last := first, first
	satOut.Inning, satOut.InningID, satOut.EndedAt = 8, first.RoomInstanceID+":8", first.EndedAt+1
	satOut.Players = json.RawMessage(`[{"uid":13,"insuranceBet":9,"insuranceProfit":-9}]`)
	last.Inning, last.InningID, last.EndedAt = 9, first.RoomInstanceID+":9", first.EndedAt+2
	last.Players = json.RawMessage(`[{"uid":42,"insuranceBet":0,"insuranceProfit":0}]`)
	_, es, q := centerFixture(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		hits := []any{}
		for _, room := range []RoomHandHistoryRecord{first, satOut, last} {
			hits = append(hits, map[string]any{"_source": room})
		}
		json.NewEncoder(w).Encode(map[string]any{"hits": map[string]any{"hits": hits}})
	})
	// Keep the complete fixture inside the requested window, even on fast hosts.
	q.EndTime = last.EndedAt + 1
	var rows []UserCenterRecord
	for _, hand := range []RoomHandHistoryRecord{first, last} {
		rows = append(rows, UserCenterRecord{
			RoomType: 19, AgentID: 7, UserID: 42, RoomID: hand.RoomID, RoomInstanceID: hand.RoomInstanceID,
			InningID: hand.InningID, Inning: hand.Inning, EndedAt: hand.EndedAt, Currency: hand.Currency,
		})
	}
	joined, err := es.attachRoomHistory(context.Background(), q, rows)
	if err != nil || len(joined) != 2 {
		t.Fatal(joined, err)
	}
	summary, total, _, err := pageSettlementHistory(joined, q)
	if err != nil || total != 1 || len(summary) != 1 {
		t.Fatal(summary, err)
	}
	values := summary[0].Aggregate
	if values["ownInsuranceProfit"] != int64(108) || values["totalInsurance"] != int64(54) || values["totalHands"] != int64(2) {
		t.Fatal(values)
	}
}

func TestHoldemInsurancePreservesSignedNetAndSeparatesRoomInstances(t *testing.T) {
	q := UserCenterQuery{UserID: 42, Kind: "battles", RoomType: 19, Page: 1, Size: 10}
	rows := []UserCenterRecord{
		{RoomType: 19, RoomID: 700000, UserID: 42, RoomInstanceID: "one", EndedAt: 1, Detail: json.RawMessage(`{"firstGameList":[{"uid":42,"totalInsuranceAmount":27,"winInsuranceScore":-27}]}`)},
		{RoomType: 19, RoomID: 700000, UserID: 42, RoomInstanceID: "one", EndedAt: 2, Room: map[string]any{"totalInsurance": int64(36)}, Detail: json.RawMessage(`{"totalInsurance":9,"insuranceProfit":0}`)},
		{RoomType: 19, RoomID: 700000, UserID: 42, RoomInstanceID: "two", EndedAt: 3, Detail: json.RawMessage(`{"totalInsurance":18,"insuranceProfit":108}`)},
	}
	summary, total, _, err := pageSettlementHistory(rows, q)
	if err != nil || total != 2 || len(summary) != 2 {
		t.Fatal(summary, err)
	}
	if summary[1].Aggregate["ownInsuranceProfit"] != int64(-27) || summary[1].Aggregate["totalInsurance"] != int64(36) ||
		summary[0].Aggregate["ownInsuranceProfit"] != int64(108) || summary[0].Aggregate["totalInsurance"] != int64(18) {
		t.Fatal(summary)
	}
}

func TestBattleRoomSnapshotByDocumentIDBeforeRefresh(t *testing.T) {
	room := roomHistoryFixture()
	room.RoomInstanceID = "fc7f8875-cc24-46c9-b4ba-e1f55bd3eb3a"
	room.InningID = room.RoomInstanceID + ":7"
	room.ID = room.InningID
	room.Room = map[string]any{
		"smallBlind": 10, "bigBlind": 20, "maxBottomPool": 2032, "totalTakeIn": 14500,
		"createdAt": room.CreatedAt, "roomResults": []any{map[string]any{"uid": 42}, map[string]any{"uid": 90000001}},
	}
	room.Players = json.RawMessage(`[{"uid":42,"insuranceBet":111,"insuranceProfit":-111},{"uid":90000001,"handPais":[7,8],"showCards":[]}]`)
	docID := roomHistoryDocumentID(room)
	_, es, q := centerFixture(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		body, _ := io.ReadAll(r.Body)
		if strings.HasSuffix(r.URL.Path, "/_search") {
			for _, field := range []string{`"roomInstanceId"`, `"roomInstanceId.keyword"`, room.RoomInstanceID} {
				if !strings.Contains(string(body), field) {
					t.Errorf("missing scope %s", field)
				}
			}
			fmt.Fprint(w, `{"hits":{"hits":[]}}`)
			return
		}
		if r.URL.Path != "/_mget" || r.URL.Query().Get("realtime") != "true" || !strings.Contains(string(body), docID) {
			t.Errorf("invalid lookup %s", r.URL)
		}
		json.NewEncoder(w).Encode(map[string]any{"docs": []any{map[string]any{"found": true, "_id": docID, "_source": room}}})
	})
	q.EndTime = room.EndedAt + 1
	row := UserCenterRecord{AgentID: 7, UserID: 42, Currency: "CNY", RoomID: room.RoomID, RoomType: 19, RoomInstanceID: room.RoomInstanceID,
		Inning: 7, InningID: room.InningID, EndedAt: room.EndedAt, Net: -901, EffectiveBet: 901}
	joined, err := es.attachRoomHistory(context.Background(), q, []UserCenterRecord{row})
	if err != nil || len(joined) != 1 {
		t.Fatal(err)
	}
	summary, _, _, err := pageSettlementHistory(joined, q)
	if err != nil || len(summary) != 1 {
		t.Fatal(err)
	}
	got := summary[0]
	if gogameNumber(got.Room["smallBlind"]) != 10 || gogameNumber(got.Room["maxBottomPool"]) != 2032 ||
		gogameNumber(got.Room["totalTakeIn"]) != 14500 || len(got.Room["roomResults"].([]any)) != 2 ||
		got.Aggregate["ownInsuranceProfit"] != int64(-111) || got.Aggregate["totalInsurance"] != int64(111) || got.Aggregate["net"] != int64(-901) {
		t.Fatal("incomplete summary", got.Room, got.Aggregate)
	}
	if strings.Contains(string(got.Players), "[7,8]") {
		t.Fatal("opponent cards leaked")
	}
	q.UserID = 999
	joined, err = es.attachRoomHistory(context.Background(), q, []UserCenterRecord{row})
	if err != nil || len(joined) != 0 {
		t.Fatal("non-participant saw the shared room", err)
	}
}

func TestPendingHandRetainsOnlySameInstanceScoreboard(t *testing.T) {
	prev := UserCenterRecord{RoomType: 19, RoomID: 700000, RoomInstanceID: "first", Inning: 1, EndedAt: 100, Net: 10, Room: map[string]any{"smallBlind": int64(10)}}
	last := prev
	last.Room = nil
	last.Inning = 2
	last.EndedAt = 200
	last.Net = -901
	other := last
	other.RoomInstanceID = "second"
	other.EndedAt = 300
	result, _, _, err := pageSettlementHistory([]UserCenterRecord{prev, last, other}, UserCenterQuery{Kind: "battles", RoomType: 19, Page: 1, Size: 10})
	if err != nil || len(result) != 2 || result[0].Room != nil || result[1].Room["smallBlind"] != int64(10) ||
		result[1].Aggregate["net"] != int64(-891) || result[1].Aggregate["roomSummaryPending"] != true {
		t.Fatal(result, err)
	}
}

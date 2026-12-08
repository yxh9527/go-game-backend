package gogame

import (
	"encoding/json"
	"fmt"
	"testing"
)

func TestDevelopmentRoomCatalogMatchesTestLobby(t *testing.T) {
	rows, err := developmentRoomCatalog()
	if err != nil {
		t.Fatal(err)
	}
	want := map[int32]int{
		19: 19, 20: 14, 21: 9, 26: 6, 27: 8, 28: 6, 30: 6,
		31: 5, 32: 4, 1000: 17, 1001: 5, 1002: 41, 1003: 5, 1004: 2,
	}
	got := make(map[int32]int)
	seen := make(map[string]bool)
	financialKeys := make(map[string]bool)
	for _, row := range rows {
		if row == nil || row.State != 1 || row.GameRoomConfigId <= 0 || row.GameNumber == nil || row.FinanceLevel == nil || row.Payload == "" {
			t.Fatalf("invalid enabled room in development catalog: %+v", row)
		}
		key := roomCatalogIdentity(row)
		if seen[key] {
			t.Fatalf("duplicate development room identity %s", key)
		}
		financialKey := fmt.Sprintf("%d:%d", *row.GameNumber, *row.FinanceLevel)
		if financialKeys[financialKey] {
			t.Fatalf("duplicate game_number/finance_level %s", financialKey)
		}
		financialKeys[financialKey] = true
		seen[key] = true
		got[row.GameType]++
		var payload map[string]any
		if err := json.Unmarshal([]byte(row.Payload), &payload); err != nil {
			t.Fatalf("invalid payload for %s: %v", key, err)
		}
		if int(payload["gameRoomConfigId"].(float64)) != int(row.GameRoomConfigId) ||
			int(payload["roomType"].(float64)) != int(row.RoomType) {
			t.Fatalf("payload identity differs from database columns for %s", key)
		}
	}
	if len(got) != len(want) {
		t.Fatalf("game types=%v, want %v", got, want)
	}
	for gameType, count := range want {
		if got[gameType] != count {
			t.Errorf("gameType %d has %d rooms, want test lobby's %d", gameType, got[gameType], count)
		}
	}
}

func TestMissingDevelopmentRoomsPreservesExistingConfigurations(t *testing.T) {
	catalog, err := developmentRoomCatalog()
	if err != nil {
		t.Fatal(err)
	}
	existing := []*RoomConfig{{
		GameType: 20, RoomType: 24, GameRoomConfigId: 71, RoomIndex: 0,
		Name: "operator configured", State: 0, Payload: "operator payload",
	}}
	missing := missingDevelopmentRooms(catalog, existing)
	if len(missing) != len(catalog)-1 {
		t.Fatalf("missing=%d, want %d", len(missing), len(catalog)-1)
	}
	if existing[0].Name != "operator configured" || existing[0].State != 0 ||
		existing[0].Payload != "operator payload" {
		t.Fatal("an existing operator configuration was modified")
	}
	for _, row := range missing {
		if row.Id != 0 {
			t.Fatalf("new room carries an existing primary key: %+v", row)
		}
		if roomCatalogIdentity(row) == roomCatalogIdentity(existing[0]) {
			t.Fatal("existing room was selected for insertion")
		}
	}
}

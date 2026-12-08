package gogame

import (
	_ "embed"
	"encoding/json"
	"fmt"

	"gorm.io/gorm"
)

// roomCatalogJSON is generated from development createMemoryStore().listRooms.
//
//go:embed room_catalog.json
var roomCatalogJSON []byte

func developmentRoomCatalog() ([]*RoomConfig, error) {
	var rows []*RoomConfig
	if err := json.Unmarshal(roomCatalogJSON, &rows); err != nil {
		return nil, fmt.Errorf("decode development room catalog: %w", err)
	}
	if len(rows) != 147 {
		return nil, fmt.Errorf("development room catalog has %d entries, expected 147", len(rows))
	}
	return rows, nil
}

func roomCatalogIdentity(row *RoomConfig) string {
	return fmt.Sprintf("%d:%d:%d:%d", row.GameType, row.RoomType, row.GameRoomConfigId, row.RoomIndex)
}

func missingDevelopmentRooms(catalog, existing []*RoomConfig) []*RoomConfig {
	present := make(map[string]struct{}, len(existing))
	for _, row := range existing {
		present[roomCatalogIdentity(row)] = struct{}{}
	}
	missing := make([]*RoomConfig, 0, len(catalog))
	for _, source := range catalog {
		if _, ok := present[roomCatalogIdentity(source)]; ok {
			continue
		}
		row := *source
		row.Id = 0
		missing = append(missing, &row)
		present[roomCatalogIdentity(&row)] = struct{}{}
	}
	return missing
}

func seedDevelopmentRooms(m *gorm.DB, now int64) {
	catalog, err := developmentRoomCatalog()
	if err != nil {
		panic(err)
	}
	types := make(map[int32]struct{})
	for _, row := range catalog {
		types[row.RoomType] = struct{}{}
	}
	roomTypes := make([]int32, 0, len(types))
	for roomType := range types {
		roomTypes = append(roomTypes, roomType)
	}
	var existing []*RoomConfig
	if err := m.Where("room_type IN ?", roomTypes).Find(&existing).Error; err != nil {
		panic(err)
	}
	catalogByIdentity := make(map[string]*RoomConfig, len(catalog))
	for _, row := range catalog {
		catalogByIdentity[roomCatalogIdentity(row)] = row
	}
	for _, row := range existing {
		source := catalogByIdentity[roomCatalogIdentity(row)]
		if source != nil && row.GameNumber == nil && source.GameNumber != nil {
			if err := m.Model(row).UpdateColumn("game_number", *source.GameNumber).Error; err != nil {
				panic(fmt.Errorf("link existing room configuration to financial game: %w", err))
			}
		}
	}
	missing := missingDevelopmentRooms(catalog, existing)
	if len(missing) == 0 {
		return
	}
	for _, row := range missing {
		row.State = 1
		row.CreateTime = now
		row.UpdateTime = now
	}
	if err := m.Transaction(func(tx *gorm.DB) error {
		return tx.CreateInBatches(missing, 50).Error
	}); err != nil {
		panic(fmt.Errorf("seed missing development room configurations: %w", err))
	}
}

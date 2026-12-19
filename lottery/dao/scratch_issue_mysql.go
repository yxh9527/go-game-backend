package dao

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// SaveScratchIssueBatch mirrors one already-debited purchase. It must never
// overwrite an existing ticket: a reveal may have committed a newer version.
func (dd *DBDao) SaveScratchIssueBatch(parent context.Context, scope ScratchScope, payloads []string) error {
	if dd == nil || dd.player == nil || scope.UserID == 0 || scope.GameID == 0 || scope.Currency == "" || len(payloads) < 1 || len(payloads) > 100 {
		return fmt.Errorf("invalid scratch purchase batch")
	}
	type item struct {
		owner        scratchSoldOwner
		ticket, sold GameStorageRecord
	}
	items := make([]item, 0, len(payloads))
	seen := make(map[string]bool, len(payloads))
	now := time.Now().Unix()
	bytes := 0
	for _, payload := range payloads {
		bytes += len(payload)
		var data struct {
			Serial   string `json:"serialFull"`
			RoundID  string `json:"roundId"`
			UserID   uint32 `json:"userId"`
			Currency string `json:"currency"`
		}
		if len(payload) > 128*1024 || bytes > 2*1024*1024 || json.Unmarshal([]byte(payload), &data) != nil || data.UserID != scope.UserID || data.Currency != scope.Currency || data.RoundID == "" || seen[data.Serial] {
			return fmt.Errorf("invalid scratch purchase ticket")
		}
		key, err := scratchSoldKey(scope, data.Serial)
		if err != nil {
			return err
		}
		seen[data.Serial] = true
		owner := scratchSoldOwner{Version: 1, Agent: scope.Agent, GameID: scope.GameID, UserID: scope.UserID, Currency: scope.Currency, Serial: data.Serial, RoundID: data.RoundID}
		raw, err := json.Marshal(owner)
		if err != nil {
			return err
		}
		items = append(items, item{
			owner:  owner,
			sold:   GameStorageRecord{GameId: scope.GameID, CurrencySymbol: "*", StorageKey: key, Payload: string(raw), UpdatedAt: now},
			ticket: GameStorageRecord{UserId: scope.UserID, GameId: scope.GameID, CurrencySymbol: scope.Currency, StorageKey: "scratch:" + data.Serial, Payload: payload, UpdatedAt: now},
		})
	}
	sort.Slice(items, func(i, j int) bool { return items[i].sold.StorageKey < items[j].sold.StorageKey })
	owners, tickets := make([]GameStorageRecord, 0, len(items)), make([]GameStorageRecord, 0, len(items))
	keys := make([]string, 0, len(items))
	for _, entry := range items {
		owners = append(owners, entry.sold)
		tickets = append(tickets, entry.ticket)
		keys = append(keys, entry.sold.StorageKey)
	}
	ctx, cancel := context.WithTimeout(parent, 10*time.Second)
	defer cancel()
	return dd.player.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&owners).Error; err != nil {
			return err
		}
		var saved []GameStorageRecord
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Select("storage_key,payload,expire_at").
			Where("user_id=? AND game_id=? AND currency_symbol=? AND storage_key IN ?", 0, scope.GameID, "*", keys).
			Order("storage_key").Find(&saved).Error; err != nil {
			return err
		}
		if len(saved) != len(items) {
			return fmt.Errorf("SCRATCH_BATCH_OWNER_COUNT_MISMATCH")
		}
		byKey := make(map[string]GameStorageRecord, len(saved))
		for _, r := range saved {
			byKey[r.StorageKey] = r
		}
		for _, entry := range items {
			stored := byKey[entry.sold.StorageKey]
			var owner scratchSoldOwner
			if stored.ExpireAt != 0 || json.Unmarshal([]byte(stored.Payload), &owner) != nil || owner != entry.owner {
				return fmt.Errorf("SCRATCH_SERIAL_OWNER_CONFLICT")
			}
		}
		return tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&tickets).Error
	})
}

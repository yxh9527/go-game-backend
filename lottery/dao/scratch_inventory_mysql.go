package dao

import (
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"slices"
	"sort"
	"strings"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const ScratchSQLInventoryPrefix = "ggl-sql-"
const scratchSQLInventoryMaxBytes = 512 * 1024

func UsesScratchSQLInventory(batchID string) bool {
	if len(batchID) != len(ScratchSQLInventoryPrefix)+32 || !strings.HasPrefix(batchID, ScratchSQLInventoryPrefix) {
		return false
	}
	_, err := hex.DecodeString(batchID[len(ScratchSQLInventoryPrefix):])
	return err == nil
}

type scratchSQLBatch struct {
	Batch          ScratchInventoryBatch `json:"purchase"`
	Pending        []byte                `json:"pending"` // 1 by original ticket index, 0 consumed
	Remaining      int                   `json:"remaining"`
	Revealed       int                   `json:"revealed"`
	LastRevealedAt int64                 `json:"lastRevealedAt,omitempty"`
}

type scratchSQLStock struct {
	Version int                         `json:"version"`
	Batches map[string]*scratchSQLBatch `json:"batches,omitempty"`
}

func scratchSQLStockKey(s ScratchScope) string {
	return fmt.Sprintf("scratch-inventory:%d", s.Agent)
}

func scratchSQLStorageOK(dd *DBDao, s ScratchScope) bool {
	return dd != nil && dd.player != nil && s.GameID != 0 &&
		s.UserID != 0 && s.Currency != "" && len(s.Currency) <= 12
}

func loadScratchSQLStock(tx *gorm.DB, s ScratchScope, create bool, now int64) (GameStorageRecord, scratchSQLStock, error) {
	row := GameStorageRecord{UserId: s.UserID, GameId: s.GameID, CurrencySymbol: s.Currency, StorageKey: scratchSQLStockKey(s)}
	stock := scratchSQLStock{Version: 1, Batches: map[string]*scratchSQLBatch{}}
	if create {
		seed := row
		seed.Payload, seed.UpdatedAt = `{"version":1}`, now
		if err := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&seed).Error; err != nil {
			return row, stock, err
		}
	}
	result := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Select("id,payload,expire_at").
		Where("user_id=? AND game_id=? AND currency_symbol=? AND storage_key=?", s.UserID, s.GameID, s.Currency, row.StorageKey).
		Limit(1).Find(&row)
	if result.Error != nil {
		return row, stock, result.Error
	}
	if result.RowsAffected == 0 {
		if create {
			return row, stock, fmt.Errorf("scratch inventory row not created")
		}
		return row, stock, nil
	}
	if row.ID == 0 || row.ExpireAt != 0 || len(row.Payload) > scratchSQLInventoryMaxBytes ||
		json.Unmarshal([]byte(row.Payload), &stock) != nil || stock.Version != 1 {
		return row, stock, fmt.Errorf("invalid durable scratch inventory")
	}
	if stock.Batches == nil {
		stock.Batches = map[string]*scratchSQLBatch{}
	}
	total := 0
	for id, entry := range stock.Batches {
		if entry == nil || id != entry.Batch.ID || !UsesScratchSQLInventory(id) ||
			len(entry.Pending) != len(entry.Batch.Serials) || entry.Remaining <= 0 ||
			entry.Revealed < 0 || entry.Remaining+entry.Revealed > len(entry.Pending) {
			return row, stock, fmt.Errorf("invalid durable scratch inventory batch")
		}
		left := 0
		for _, pending := range entry.Pending {
			if pending > 1 {
				return row, stock, fmt.Errorf("invalid durable scratch ticket status")
			}
			left += int(pending)
		}
		if left != entry.Remaining {
			return row, stock, fmt.Errorf("durable scratch inventory count mismatch")
		}
		total += left
	}
	if total > MaxScratchInventoryTickets {
		return row, stock, fmt.Errorf("durable scratch inventory limit exceeded")
	}
	return row, stock, nil
}

func writeScratchSQLStock(tx *gorm.DB, row GameStorageRecord, stock scratchSQLStock, now int64) error {
	if len(stock.Batches) == 0 {
		return tx.Delete(&GameStorageRecord{}, row.ID).Error
	}
	raw, err := json.Marshal(stock)
	if err != nil {
		return fmt.Errorf("cannot encode bounded scratch inventory: %w", err)
	}
	if len(raw) > scratchSQLInventoryMaxBytes {
		return fmt.Errorf("durable scratch inventory exceeds storage limit")
	}
	return tx.Model(&GameStorageRecord{}).Where("id=?", row.ID).
		Updates(map[string]any{"payload": string(raw), "updated_at": now}).Error
}

func scratchStockOwner(s ScratchScope, serial, roundID string) scratchSoldOwner {
	return scratchSoldOwner{Version: 1, Agent: s.Agent, GameID: s.GameID, UserID: s.UserID, Currency: s.Currency, Serial: serial, RoundID: roundID}
}

// Market ownership is independent of the player's inventory row and remains
// immutable after the player uses their last ticket.
func findScratchStockOwners(tx *gorm.DB, s ScratchScope, expected map[string]scratchSoldOwner, keys []string) (int, error) {
	var rows []GameStorageRecord
	if err := tx.Select("storage_key,payload,expire_at").
		Where("user_id=? AND game_id=? AND currency_symbol=? AND storage_key IN ?", 0, s.GameID, "*", keys).Find(&rows).Error; err != nil {
		return 0, err
	}
	for _, row := range rows {
		var owner scratchSoldOwner
		if want, ok := expected[row.StorageKey]; !ok || row.ExpireAt != 0 ||
			json.Unmarshal([]byte(row.Payload), &owner) != nil || owner != want {
			return 0, fmt.Errorf("SCRATCH_SERIAL_OWNER_CONFLICT")
		}
	}
	return len(rows), nil
}

func normalizeScratchStockTemplate(raw []byte) ([]byte, error) {
	var template map[string]any
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	if len(raw) > 16*1024 || !json.Valid(raw) || decoder.Decode(&template) != nil || template == nil {
		return nil, fmt.Errorf("invalid scratch inventory ticket template")
	}
	return json.Marshal(template)
}

// SaveScratchInventoryIssue is a durable mirror of an already-debited purchase;
// this transaction cannot charge, settle, or change a previously sold serial.
func (dd *DBDao) SaveScratchInventoryIssue(parent context.Context, s ScratchScope, batch ScratchInventoryBatch) error {
	n := len(batch.Serials)
	if !scratchSQLStorageOK(dd, s) || !UsesScratchSQLInventory(batch.ID) || batch.RequestID == "" ||
		len(batch.RequestID) > 160 || n < 1 || n > MaxScratchInventoryTickets || batch.PurchasedAt <= 0 {
		return fmt.Errorf("invalid durable scratch purchase")
	}
	raw, err := normalizeScratchStockTemplate(batch.Template)
	if err != nil {
		return err
	}
	batch.Template, batch.Delivered = raw, true
	now := time.Now().Unix()
	keys := make([]string, 0, n)
	owners := make(map[string]scratchSoldOwner, n)
	for i, serial := range batch.Serials {
		key, err := scratchSoldKey(s, serial)
		if err != nil {
			return err
		}
		if _, ok := owners[key]; ok {
			return fmt.Errorf("duplicate serial in scratch inventory")
		}
		keys = append(keys, key)
		owners[key] = scratchStockOwner(s, serial, fmt.Sprintf("%s-%02d", batch.ID, i))
	}
	sort.Strings(keys)
	ctx, cancel := context.WithTimeout(parent, 10*time.Second)
	defer cancel()
	return dd.player.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		row, stock, err := loadScratchSQLStock(tx, s, true, now)
		if err != nil {
			return err
		}
		if prior := stock.Batches[batch.ID]; prior != nil {
			original := prior.Batch
			if original.RequestID != batch.RequestID || original.PurchaseBalance != batch.PurchaseBalance ||
				original.FullBook != batch.FullBook || original.PurchasedAt != batch.PurchasedAt ||
				!slices.Equal(original.Serials, batch.Serials) || !bytes.Equal(original.Template, batch.Template) {
				return fmt.Errorf("SCRATCH_INVENTORY_PURCHASE_CONFLICT")
			}
			return nil // Preserve all partial consumption; never append again.
		}
		old, err := findScratchStockOwners(tx, s, owners, keys)
		if err != nil {
			return err
		}
		if old != 0 {
			if old != n {
				return fmt.Errorf("SCRATCH_PARTIAL_DURABLE_OWNERSHIP")
			}
			// An aggregate and its sold markers originally committed together.
			// Their exact durable markers still exist after final consumption.
			if len(stock.Batches) == 0 {
				return writeScratchSQLStock(tx, row, stock, now)
			}
			return nil
		}
		left := n
		for _, b := range stock.Batches {
			left += b.Remaining
		}
		if left > MaxScratchInventoryTickets {
			return fmt.Errorf("SCRATCH_DURABLE_PENDING_LIMIT")
		}
		rows := make([]GameStorageRecord, 0, n)
		for _, key := range keys {
			raw, err := json.Marshal(owners[key])
			if err != nil {
				return err
			}
			rows = append(rows, GameStorageRecord{GameId: s.GameID, CurrencySymbol: "*", StorageKey: key, Payload: string(raw), UpdatedAt: now})
		}
		// Unique market ownership is a second guard against concurrent sales
		// across different players. Any collision rolls back the whole mirror.
		if err := tx.Create(&rows).Error; err != nil {
			return err
		}
		pending := make([]byte, n)
		for i := range pending {
			pending[i] = 1
		}
		stock.Batches[batch.ID] = &scratchSQLBatch{Batch: batch, Pending: pending, Remaining: n}
		return writeScratchSQLStock(tx, row, stock, now)
	})
}

// ConsumeScratchInventoryTicket mirrors an already-confirmed settlement or
// refund. It updates pending rights, not the wallet or the game report.
func (dd *DBDao) ConsumeScratchInventoryTicket(parent context.Context, s ScratchScope, batchID string, index int, serial string, completedAt int64, revealed bool) error {
	key, err := scratchSoldKey(s, serial)
	now := time.Now().Unix()
	if err != nil || !scratchSQLStorageOK(dd, s) || !UsesScratchSQLInventory(batchID) ||
		index < 0 || index >= MaxScratchInventoryTickets || completedAt <= 0 || completedAt > now {
		return fmt.Errorf("invalid durable scratch retirement")
	}
	ctx, cancel := context.WithTimeout(parent, 3*time.Second)
	defer cancel()
	return dd.player.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		row, stock, err := loadScratchSQLStock(tx, s, false, now)
		if err != nil {
			return err
		}
		batch := stock.Batches[batchID]
		if batch == nil {
			// Last ticket already consumed, possibly before the caller received
			// the SQL acknowledgement. Require the exact immutable market owner.
			owners := map[string]scratchSoldOwner{key: scratchStockOwner(s, serial, fmt.Sprintf("%s-%02d", batchID, index))}
			count, err := findScratchStockOwners(tx, s, owners, []string{key})
			if err == nil && count != 1 {
				return fmt.Errorf("durable scratch owner missing")
			}
			return err
		}
		if index >= len(batch.Pending) || batch.Batch.Serials[index] != serial {
			return fmt.Errorf("durable scratch ticket identity mismatch")
		}
		if batch.Pending[index] == 0 {
			return nil
		}
		batch.Pending[index] = 0
		batch.Remaining--
		if revealed {
			batch.Revealed++
			batch.LastRevealedAt = max(batch.LastRevealedAt, completedAt)
		}
		if batch.Remaining == 0 {
			delete(stock.Batches, batchID)
		}
		return writeScratchSQLStock(tx, row, stock, now)
	})
}

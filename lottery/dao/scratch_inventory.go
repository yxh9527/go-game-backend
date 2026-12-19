package dao

import (
	"app/cashwallet"
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/redis/go-redis/v9"
)

// ScratchInventoryBatch holds one shared paid ticket template and the original
// public serials. No individual snapshot or reservation exists until reveal.
type ScratchInventoryBatch struct {
	ID              string          `json:"id"`
	RequestID       string          `json:"requestId"`
	Template        json.RawMessage `json:"template"`
	Serials         []string        `json:"serials"`
	PurchaseBalance int64           `json:"purchaseBalance"`
	Delivered       bool            `json:"delivered"`
	PurchasedAt     int64           `json:"purchasedAt,omitempty"`
	FullBook        bool            `json:"fullBook,omitempty"`
}

const MaxScratchInventoryTickets = 100

func scratchInventoryKey(scope ScratchScope) string {
	return "gogame:scratch:inventory:" + scope.Key()
}

// ScratchMaterializedBatch makes a single round-trip for all book tickets
// not already in the Lottery instance cache, without reading their payloads.
func (rd *RedisDao) ScratchMaterializedBatch(ctx context.Context, ids []string) (map[string]bool, error) {
	out := make(map[string]bool, len(ids))
	if len(ids) == 0 {
		return out, nil
	}
	pipe := rd.cli.Pipeline()
	checks := make([]*redis.BoolCmd, len(ids))
	for i, id := range ids {
		checks[i] = pipe.HExists(ctx, "lottery_finance_rounds", id)
	}
	if _, err := pipe.Exec(ctx); err != nil {
		return nil, err
	}
	for i, id := range ids {
		out[id] = checks[i].Val()
	}
	return out, nil
}

func (rd *RedisDao) ScratchInventoryPending(ctx context.Context, s ScratchScope, id string) (bool, error) {
	return rd.cli.SIsMember(ctx, "gogame:scratch:pending:"+s.Key(), id).Result()
}

func (rd *RedisDao) ReadScratchInventory(ctx context.Context, scope ScratchScope, batchID string) (ScratchInventoryBatch, error) {
	raw, err := rd.cli.HGet(ctx, scratchInventoryKey(scope), batchID).Result()
	if err != nil {
		return ScratchInventoryBatch{}, err
	}
	return decodeScratchInventory(raw, batchID)
}

func decodeScratchInventory(raw, batchID string) (ScratchInventoryBatch, error) {
	var batch ScratchInventoryBatch
	if err := json.Unmarshal([]byte(raw), &batch); err != nil || batch.ID != batchID ||
		len(batch.Serials) < 1 || len(batch.Serials) > MaxScratchInventoryTickets || batch.RequestID == "" {
		return batch, fmt.Errorf("invalid scratch inventory batch")
	}
	return batch, nil
}

func (rd *RedisDao) ReadScratchInventories(ctx context.Context, scope ScratchScope, batchIDs []string) (map[string]ScratchInventoryBatch, error) {
	batches := make(map[string]ScratchInventoryBatch, len(batchIDs))
	if len(batchIDs) == 0 {
		return batches, nil
	}
	if len(batchIDs) > MaxScratchInventoryTickets {
		return nil, fmt.Errorf("invalid scratch inventory lookup count")
	}
	values, err := rd.cli.HMGet(ctx, scratchInventoryKey(scope), batchIDs...).Result()
	if err != nil {
		return nil, err
	}
	for i, value := range values {
		if value == nil {
			continue
		}
		raw, ok := value.(string)
		if !ok {
			return nil, fmt.Errorf("invalid scratch inventory entry")
		}
		batch, err := decodeScratchInventory(raw, batchIDs[i])
		if err != nil {
			return nil, err
		}
		batches[batchIDs[i]] = batch
	}
	return batches, nil
}

// Use the same cash engine and buy receipt namespace as legacy releases.
// All conditions, key types, and encodings are evaluated before debiting.
const scratchInventoryIssuePrefix = `
local issue=cjson.decode(ARGV[2]);local old=redis.call('GET',KEYS[9])
if old then local receipt=cjson.decode(old);if receipt.fingerprint~=issue.fingerprint then return redis.error_reply('SCRATCH_REQUEST_CONFLICT')end;return old end
local function typ(k,t)local a=redis.call('TYPE',k).ok;if a~='none' and a~=t then error('SCRATCH_INVENTORY_TYPE')end end
typ(KEYS[4],'hash');typ(KEYS[5],'zset');typ(KEYS[6],'hash');typ(KEYS[7],'set');typ(KEYS[10],'hash')
local batch=issue.batch
if redis.call('SCARD',KEYS[7])+#issue.ids>100 then return redis.error_reply('SCRATCH_PENDING_LIMIT')end
if redis.call('HEXISTS',KEYS[10],batch.id)==1 or redis.call('HEXISTS',KEYS[10],batch.id..':progress')==1 then return redis.error_reply('SCRATCH_ALREADY_SOLD')end
local seen={}
for i,id in ipairs(issue.ids)do
 local serial=batch.serials[i]
 if seen[serial] or redis.call('EXISTS',KEYS[10+i])~=0 or redis.call('HEXISTS',KEYS[4],id)==1 or redis.call('HEXISTS',KEYS[6],'scratch-res:'..id)==1 then return redis.error_reply('SCRATCH_ALREADY_SOLD')end
 seen[serial]=true
end
local reserved=tonumber(redis.call('ZSCORE',KEYS[5],issue.poolMember)or'0');local budget=tonumber(issue.basePoolAfterBet)
if not budget or budget>9007199254740991 or reserved<0 then return redis.error_reply('SCRATCH_POOL_INVALID')end
if budget<reserved then return redis.error_reply('SCRATCH_POOL_INSUFFICIENT')end
local cash=cjson.decode(ARGV[1]);local current=tonumber(redis.call('HGET',KEYS[2],'currency'))
if not current then return redis.error_reply('CASH_PLAYER_MISSING')end
local balance=current-cash.steps[1].amount;batch.purchaseBalance=balance;batch.purchasedAt=tonumber(ARGV[3]);issue.result.walletAmount=balance
local packed=cjson.encode(batch)
local receipt=cjson.encode({fingerprint=issue.fingerprint,result=issue.result,inventoryBatch=batch.id,createdAt=tonumber(ARGV[3])})
local function applyCash()
`
const scratchInventoryIssueSuffix = `
end
local result=applyCash();if type(result)~='string' then return result end
redis.call('HSET',KEYS[10],batch.id,packed,batch.id..':progress',tostring(#issue.ids)..':0:0')
for i,id in ipairs(issue.ids)do redis.call('SADD',KEYS[7],id);redis.call('SET',KEYS[10+i],id) end
redis.call('SET',KEYS[9],receipt,'EX',604800)
return receipt
`

func (rd *RedisDao) IssueScratchInventory(ctx context.Context, s ScratchScope, batch ScratchInventoryBatch, issue ScratchIssue, cash SeatNetBatch) (json.RawMessage, error) {
	if len(batch.Serials) < 1 || len(batch.Serials) > MaxScratchInventoryTickets ||
		len(issue.Rounds) != len(batch.Serials) || len(cash.Accounts) != 1 || len(cash.Steps) != 1 ||
		cash.Accounts[0].UserID != s.UserID || cash.Accounts[0].AgentID != s.Agent || cash.Accounts[0].Currency != s.Currency || cash.Steps[0].Kind != "debit" {
		return nil, fmt.Errorf("invalid scratch inventory purchase")
	}
	keys := []string{"dirty_list_imp", fmt.Sprintf("player_%d", s.UserID), "gogame:cash-carry:" + fmt.Sprintf("%d:%d:%s", s.Agent, s.UserID, s.Currency), "lottery_finance_rounds", "agent_reserved_data", "lottery:reservation_ledger", "gogame:scratch:pending:" + s.Key(), "gogame:scratch:offers:" + s.Key(), scratchBuyMarker(s, batch.RequestID), scratchInventoryKey(s)}
	ids := make([]string, len(batch.Serials))
	for i, round := range issue.Rounds {
		if round.Serial != batch.Serials[i] || round.PayoutCNY != "0" || round.RoundID != fmt.Sprintf("%s-%02d", batch.ID, i) {
			return nil, fmt.Errorf("invalid scratch inventory serial")
		}
		ids[i] = round.RoundID
		keys = append(keys, "gogame:scratch:sold:"+s.Market()+":"+round.Serial)
	}
	a, err := json.Marshal(cash)
	if err != nil {
		return nil, err
	}
	b, err := json.Marshal(map[string]any{"batch": batch, "ids": ids, "result": issue.Result, "fingerprint": issue.Fingerprint, "poolMember": issue.PoolMember, "basePoolAfterBet": issue.BasePoolAfterBet})
	if err != nil {
		return nil, err
	}
	raw, err := rd.cli.Eval(ctx, scratchInventoryIssuePrefix+cashwallet.Apply+scratchInventoryIssueSuffix, keys, string(a), string(b), time.Now().Unix()).Text()
	return json.RawMessage(raw), err
}

// A durable SQL receipt is required before a card can leave inventory. Update
// delivery and compact the buy reply together; state may repair after its TTL.
const scratchInventoryDeliver = `
local raw=redis.call('HGET',KEYS[1],ARGV[1])
local old=redis.call('GET',KEYS[2])
if not raw then
 if not ARGV[4] and old and cjson.decode(old).deliveryConfirmed==true then return 1 end
 return 0
end
local b=cjson.decode(raw);if b.requestId~=ARGV[2] then return 0 end
local packed;local left=0
if ARGV[4] and (old~=ARGV[4] or not b.delivered) then return 0 end
if old then
 local r=cjson.decode(old)
 if not r.deliveryConfirmed then
  if r.inventoryBatch~=ARGV[1] then return 0 end
  left=math.min(redis.call('PTTL',KEYS[2]),(r.createdAt+3600-tonumber(ARGV[3]))*1000)
  r.inventoryBatch=nil;r.deliveryConfirmed=true
  packed=cjson.encode(r)
 end
end
if not b.delivered then
 b.delivered=true
 redis.call('HSET',KEYS[1],ARGV[1],cjson.encode(b))
end
if packed then if left>0 then redis.call('SET',KEYS[2],packed,'PX',left)else redis.call('DEL',KEYS[2])end end
return 1
`

func (rd *RedisDao) ConfirmScratchInventory(ctx context.Context, s ScratchScope, b ScratchInventoryBatch) error {
	n, err := rd.cli.Eval(ctx, scratchInventoryDeliver, []string{scratchInventoryKey(s), scratchBuyMarker(s, b.RequestID)}, b.ID, b.RequestID, time.Now().Unix()).Int()
	if err == nil && n != 1 {
		return fmt.Errorf("scratch inventory delivery changed")
	}
	return err
}

const scratchInventoryOpen = `
local kind=redis.call('TYPE',KEYS[2]).ok
if kind~='none' and kind~='hash' then return redis.error_reply('SCRATCH_INVENTORY_TYPE')end
if redis.call('GET',KEYS[5])~=ARGV[1] then return 0 end
if redis.call('HEXISTS',KEYS[1],ARGV[1])==1 then return 2 end
local batch=redis.call('HGET',KEYS[3],ARGV[2]);if not batch then return 0 end
local b=cjson.decode(batch)
if not b.delivered or b.serials[tonumber(ARGV[3])+1]~=ARGV[4] or redis.call('SISMEMBER',KEYS[4],ARGV[1])~=1 then return 0 end
if redis.call('HEXISTS',KEYS[2],ARGV[5])==1 then return 0 end
redis.call('HSET',KEYS[1],ARGV[1],ARGV[6])
redis.call('HSET',KEYS[2],ARGV[5],ARGV[7])
return 1
`

func (rd *RedisDao) OpenScratchInventoryTicket(ctx context.Context, s ScratchScope, batch string, index int, r ScratchIssuedRound) error {
	n, err := rd.cli.Eval(ctx, scratchInventoryOpen, []string{"lottery_finance_rounds", "lottery:reservation_ledger", scratchInventoryKey(s), "gogame:scratch:pending:" + s.Key(), "gogame:scratch:sold:" + s.Market() + ":" + r.Serial}, r.RoundID, batch, index, r.Serial, r.ReservationID, r.Raw, r.Ledger).Int()
	if err == nil && n == 0 {
		return fmt.Errorf("scratch ticket unavailable in paid inventory")
	}
	return err
}

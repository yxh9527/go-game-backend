package entity

import (
	"fmt"
	"strconv"
	"strings"
)

// Keep the same cluster slot, identity and expiry as shared/public-round.ts.
// Only the short-lived idempotency mapping expires. The counter never expires.
const PublicRoundNamespace = "gogame:{public-round}:"
const PublicRoundScript = `local result = {}
for i = 2, #KEYS do
  local value = redis.call('GET', KEYS[i])
  if not value then
    value = redis.call('INCR', KEYS[1])
    if value > 99999999 then
      value = 0
      redis.call('SET', KEYS[1], '0')
    end
    redis.call('SET', KEYS[i], value, 'EX', 86400)
  end
  result[i - 1] = tostring(value)
end
return result`

// Only accept the unpadded output of the shared counter for this room.
func ValidTableRoundNumber(room int64, value string) bool {
	prefix := strconv.FormatInt(room, 10)
	if room <= 0 || !strings.HasPrefix(value, prefix) {
		return false
	}
	suffix := value[len(prefix):]
	n, err := strconv.ParseUint(suffix, 10, 32)
	return err == nil && n <= 99999999 && strconv.FormatUint(n, 10) == suffix
}

// Assign public IDs on copies at the ES boundary, after financial settlement.
// One script per bulk, including batches with multiple players in the same hand.
func PublicRoundRows(rows []*CacheRecordsReq, eval func(string, []string) ([]string, error)) ([]*CacheRecordsReq, error) {
	keys := []string{PublicRoundNamespace + "counter"}
	indices := make(map[string]int)
	out := make([]*CacheRecordsReq, len(rows))
	for i, source := range rows {
		if source == nil || source.RoundID == "" {
			return nil, fmt.Errorf("record identity missing")
		}
		row := *source
		out[i] = &row
		if row.FinancialRoundID != "" {
			continue
		}
		if row.PublicRoundKey == "" && row.GameId > 0 {
			row.PublicRoundPrefix = int64(row.GameId)
			row.PublicRoundKey = fmt.Sprintf("electronic:%d:%d:%s", row.AgentId, row.GameId, row.RoundID)
		}
		if row.PublicRoundPrefix <= 0 || row.PublicRoundKey == "" {
			continue
		}
		if _, ok := indices[row.PublicRoundKey]; !ok {
			indices[row.PublicRoundKey] = len(keys) - 1
			keys = append(keys, PublicRoundNamespace+row.PublicRoundKey)
		}
	}
	if len(keys) == 1 {
		return out, nil
	}
	values, err := eval(PublicRoundScript, keys)
	if err != nil {
		return nil, err
	}
	if len(values) != len(indices) {
		return nil, fmt.Errorf("incomplete Redis round allocation")
	}
	for _, row := range out {
		index, ok := indices[row.PublicRoundKey]
		if !ok || row.FinancialRoundID != "" || row.PublicRoundPrefix <= 0 {
			continue
		}
		serial, err := strconv.ParseUint(values[index], 10, 32)
		if err != nil || serial > 99999999 {
			return nil, fmt.Errorf("invalid Redis round number")
		}
		row.FinancialRoundID = row.RoundID
		row.RoundID = strconv.FormatInt(row.PublicRoundPrefix, 10) + strconv.FormatUint(serial, 10)
	}
	return out, nil
}

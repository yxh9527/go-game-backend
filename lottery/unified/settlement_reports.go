package unified

import (
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"app/config"
	"app/entity"

	"github.com/shopspring/decimal"
	"go.uber.org/zap"
)

// Backpressure applies only to a new round. Previously accepted rounds retain
// their ability to complete or refund while ES is unavailable.
func (d *LotteryService) reportBacklogFullLocked(at int64) bool {
	if d.reportAdmissionAt == at {
		return d.reportAdmissionBlocked
	}
	d.reportAdmissionAt = at
	count, bytes := 0, 0
	for _, round := range d.rounds {
		for _, bet := range round.Bets {
			if bet != nil && bet.BillID != "" && !bet.BillStored && !bet.BillAttempted {
				count++
				bytes += 512
			}
		}
		for _, claim := range round.CancelRequests {
			if claim != nil && claim.BillID != "" && !claim.BillStored && !claim.BillAttempted {
				count++
				bytes += 512
			}
		}
		if count >= 50000 || bytes >= 128*1024*1024 {
			d.reportAdmissionBlocked = true
			return true
		}
		if round.Settlement == nil || round.Settlement.ReportsIndexed || round.Settlement.ReportsAttempted {
			continue
		}
		for _, report := range round.Settlement.Reports {
			if report != nil {
				count++
				bytes += len(report.Log) + len(report.Init) + 512
			}
		}
		bytes += len(round.Settlement.Bills) * 512
		if count >= 50000 || bytes >= 128*1024*1024 {
			d.reportAdmissionBlocked = true
			return true
		}
	}
	d.reportAdmissionBlocked = false
	return false
}

func settlementReportBatch(round *financeRound) ([]*entity.CacheRecordsReq, error) {
	settlement := round.Settlement
	if settlement == nil || settlement.Status != financeSettlementStatusCompleted || settlement.ReportsIndexed || len(settlement.Reports) == 0 {
		return nil, nil
	}
	if round.State != string(financeStateSettled) && round.State != string(financeStateVoided) {
		return nil, fmt.Errorf("final reports require a terminal round")
	}
	balances := map[uint32]decimal.Decimal{}
	for _, result := range settlement.Results {
		if result == nil || result.Code != 0 {
			return nil, fmt.Errorf("final report result is not confirmed")
		}
		balance, err := parseMoney(result.Currency)
		if err != nil {
			return nil, fmt.Errorf("invalid confirmed report balance")
		}
		if _, exists := balances[result.UserID]; exists {
			return nil, fmt.Errorf("duplicate final report result")
		}
		balances[result.UserID] = balance
	}
	reports := make([]*entity.CacheRecordsReq, 0, len(settlement.Reports))
	seen := map[uint32]bool{}
	for _, source := range settlement.Reports {
		if source == nil || source.RoundID != round.RoundID || source.AgentId != round.Agent || !source.Complete || seen[source.UserId] {
			return nil, fmt.Errorf("invalid final reporting snapshot")
		}
		balance, exists := balances[source.UserId]
		if !exists {
			return nil, fmt.Errorf("final report has no confirmed result")
		}
		row := *source
		row.Balance = balance.InexactFloat64()
		row.BalanceCash = row.Balance
		if round.Scratch != nil {
			if err := attachScratchDisplayReport(round, &row); err != nil {
				return nil, err
			}
		}
		if err := projectGameSettlementAmounts(&row, round); err != nil {
			return nil, err
		}
		if err := attachSmartTaskSettlementProof(round, &row); err != nil {
			return nil, err
		}
		identifyPublicRound(&row, round)
		if round.Scratch == nil {
			cleanLog, logErr := settlementLogWithoutDisplayReport(row.Log)
			if logErr != nil {
				return nil, logErr
			}
			row.Log = cleanLog
		}
		reports = append(reports, &row)
		seen[source.UserId] = true
	}
	if len(reports) != len(balances) {
		return nil, fmt.Errorf("final reports do not cover every confirmed account")
	}
	return reports, nil
}

var settlementReportReserveFactors = map[int]int64{
	19: 1, 24: 1, 25: 1, 26: 1, 27: 1, 28: 1, 30: 1, 31: 1, 32: 1,
	50: 1, 51: 1, 52: 10, 53: 1, 54: 1, 55: 1, 56: 1, 57: 1,
	58: 1, 59: 1, 60: 1, 61: 1, 62: 1, 63: 1,
}

// Project the game's integer-cent report into existing currency fields. Check
// each room type's confirmed reserve and payout relation before changing a copy.
func projectGameSettlementAmounts(row *entity.CacheRecordsReq, round *financeRound) error {
	var envelope struct {
		CompletedDisplayReport struct {
			AgentID      uint32 `json:"agentId"`
			UserID       uint32 `json:"userId"`
			Currency     string `json:"currency"`
			RoomType     int    `json:"roomType"`
			EffectiveBet *int64 `json:"effectiveBet"`
			Net          *int64 `json:"net"`
		} `json:"completedDisplayReport"`
	}
	decoder := json.NewDecoder(strings.NewReader(row.Log))
	decoder.UseNumber()
	if err := decoder.Decode(&envelope); err != nil {
		return nil
	}
	report := envelope.CompletedDisplayReport
	if report.EffectiveBet == nil && report.Net == nil {
		return nil
	}
	if report.EffectiveBet == nil || report.Net == nil || report.AgentID != row.AgentId ||
		report.UserID != row.UserId || report.Currency != row.Currency {
		return fmt.Errorf("invalid game settlement amount report")
	}
	reserveFactor, supported := settlementReportReserveFactors[report.RoomType]
	if !supported {
		return fmt.Errorf("unsupported settlement report room type %d", report.RoomType)
	}
	if config.CfgIns == nil {
		return fmt.Errorf("settlement currency configuration unavailable")
	}
	exchange, ok := config.CfgIns.GetExchange(row.Currency)
	if !ok || !exchange.IsPositive() {
		return fmt.Errorf("settlement exchange rate unavailable for %s", row.Currency)
	}
	bet := decimalFromCent(*report.EffectiveBet)
	net := decimalFromCent(*report.Net)
	if bet.IsNegative() {
		return fmt.Errorf("negative game settlement bet")
	}
	reservedBet := bet.Mul(decimal.NewFromInt(reserveFactor))
	if !decimal.NewFromFloat(row.Bet).Equal(reservedBet) {
		return fmt.Errorf("game settlement bet does not match accepted reserve for room type %d", report.RoomType)
	}
	if !decimal.NewFromFloat(row.Win).Equal(reservedBet.Add(net)) {
		return fmt.Errorf("game settlement net does not match confirmed payout for room type %d", report.RoomType)
	}
	revenue := decimal.Zero
	if report.RoomType != 24 && report.RoomType != 26 && report.RoomType != 27 &&
		report.RoomType != 28 && report.RoomType != 30 {
		if pool := config.CfgIns.GetPoolItem(int64(row.AgentId), round.Symbol, round.Level); pool != nil {
			revenue = bet.Mul(pool.Revenue).Truncate(4)
		}
	}
	chips := bet.Add(net)
	if chips.LessThan(bet) {
		chips = bet
	}
	payout := bet.Add(net)
	row.Bet = bet.Truncate(4).InexactFloat64()
	row.ExBet = bet.Mul(exchange).Truncate(4).InexactFloat64()
	row.BaseBet = row.Bet
	row.Win = payout.Truncate(4).InexactFloat64()
	row.ExWin = payout.Mul(exchange).Truncate(4).InexactFloat64()
	row.Revenue = revenue.InexactFloat64()
	row.ExRevenue = revenue.Mul(exchange).Truncate(4).InexactFloat64()
	row.Chips = chips.Mul(exchange).Truncate(4).InexactFloat64()
	return nil
}

func settlementLogWithoutDisplayReport(raw string) (string, error) {
	var envelope map[string]json.RawMessage
	if err := json.Unmarshal([]byte(raw), &envelope); err != nil {
		return raw, nil
	}
	if envelope == nil {
		return raw, nil
	}
	if display, ok := envelope["completedDisplayReport"]; ok {
		var report map[string]json.RawMessage
		if err := json.Unmarshal(display, &report); err != nil {
			return "", fmt.Errorf("invalid personal settlement metadata")
		}
		metadata := map[string]json.RawMessage{}
		for _, key := range []string{"id", "gameId", "roomType", "roomId", "roomInstanceId", "inningId", "inning", "endedAt", "playMode", "privateRoom", "effectiveBet", "net", "name", "takeIn", "detail"} {
			if value, exists := report[key]; exists {
				metadata[key] = value
			}
		}
		encoded, err := json.Marshal(metadata)
		if err != nil {
			return "", fmt.Errorf("encode personal settlement metadata")
		}
		envelope["userCenter"] = encoded
	}
	delete(envelope, "completedDisplayReport")
	encoded, err := json.Marshal(envelope)
	if err != nil {
		return "", fmt.Errorf("encode personal settlement log")
	}
	return string(encoded), nil
}

// No Redis access while the finance round lock is held. Pass a stable
// identity to the bulk writer, including across pages of the same hand.
func identifyPublicRound(row *entity.CacheRecordsReq, round *financeRound) {
	// Missing room metadata is not evidence that this is an electronic game.
	// Keep the financial number if no trusted prefix is available.
	row.PublicRoundKey = fmt.Sprintf("legacy:%d:%s", row.AgentId, round.RoundID)
	if ticket := round.Scratch; ticket != nil {
		row.PublicRoundPrefix = ticket.RoomID
		row.PublicRoundKey = fmt.Sprintf("ticket:%d:%s", row.AgentId, ticket.Serial)
		return
	}
	var log struct {
		Report struct {
			RoomID   int64  `json:"roomId"`
			Instance string `json:"roomInstanceId"`
			InningID string `json:"inningId"`
			Detail   struct {
				PublicRoundID string `json:"publicRoundId"`
			} `json:"detail"`
			Inning   int64  `json:"inning"`
			AgentID  uint32 `json:"agentId"`
			UserID   uint32 `json:"userId"`
			Currency string `json:"currency"`
		} `json:"completedDisplayReport"`
	}
	if json.Unmarshal([]byte(row.Log), &log) != nil {
		return
	}
	report := log.Report
	if report.RoomID < 1 || report.RoomID > 9007199254740991 ||
		report.Inning < 1 || report.Inning > 9007199254740991 || report.AgentID != row.AgentId || report.UserID != row.UserId || report.Currency != row.Currency {
		return
	}
	// New tables bind the number at opening. Reuse the settled snapshot
	// even after the temporary Redis mapping has expired.
	if report.Instance != "" && report.InningID == fmt.Sprintf("%s:%d", report.Instance, report.Inning) &&
		entity.ValidTableRoundNumber(report.RoomID, report.Detail.PublicRoundID) {
		row.FinancialRoundID = row.RoundID
		row.RoundID = report.Detail.PublicRoundID
		return
	}
	// Older servers and hands that closed before the allocation reply.
	row.PublicRoundPrefix = report.RoomID
	if report.Instance != "" {
		row.PublicRoundKey = fmt.Sprintf("hand:%s:%d", report.Instance, report.Inning)
	}
}

// Use only the already existing final round snapshots. No wallet, balance
// mutation, refund, or settlement is replayed by this ES projection.
func (d *LotteryService) projectSettlementReports(limit int) (int, error) {
	return d.projectSettlementReportsWithBills(limit, d.storeSettlementBillBatch)
}

func (d *LotteryService) projectSettlementReportsWithBills(limit int, storeBills func([]*entity.CacheBillsReq) error) (int, error) {
	return d.projectSettlementOutputs(limit, storeBills, d.storeSettlementReportBatch)
}

func (d *LotteryService) storeSettlementReportBatch(rows []*entity.CacheRecordsReq) error {
	if len(rows) == 0 {
		return nil
	}
	if d.es == nil || d.es.Client == nil {
		return fmt.Errorf("record ES unavailable")
	}
	return d.es.BulkRecordsSave(rows)
}

func (d *LotteryService) projectSettlementOutputs(limit int, storeBills func([]*entity.CacheBillsReq) error, storeReports func([]*entity.CacheRecordsReq) error) (int, error) {
	if d.es == nil || d.roundLock == nil || limit < 1 {
		return 0, nil
	}
	d.roundLock.RLock()
	ids := make([]string, 0, limit)
	for id, round := range d.rounds {
		if !d.isRoundExpired(round, time.Now().Unix()) && round.Settlement != nil && len(round.Settlement.Reports) > 0 && !round.Settlement.ReportsIndexed && !round.Settlement.ReportsAttempted && round.Settlement.Status == financeSettlementStatusCompleted {
			ids = append(ids, id)
			if len(ids) >= limit {
				break
			}
		}
	}
	d.roundLock.RUnlock()
	count := 0
	for _, id := range ids {
		d.roundLock.RLock()
		round := d.rounds[id]
		if round == nil || d.isRoundExpired(round, time.Now().Unix()) {
			d.roundLock.RUnlock()
			continue
		}
		settlement := round.Settlement
		offset := settlement.ReportOffset
		billOffset := settlement.BillOffset
		reportFailed, billFailed := settlement.ReportWriteFailed, settlement.BillWriteFailed
		reports, err := settlementReportBatch(round)
		var bills []*entity.CacheBillsReq
		if err == nil {
			bills, err = settlementBillBatch(round)
		}
		d.roundLock.RUnlock()
		if err != nil {
			zap.L().Error("invalid final report; skipped without retry", zap.String("roundId", id), zap.Error(err))
			d.roundLock.Lock()
			settlement.ReportsAttempted = true
			settlement.ReportWriteFailed = true
			if saveErr := d.saveRoundLocked(round); saveErr != nil {
				zap.L().Error("report attempt marker not saved", zap.Error(saveErr))
			}
			d.roundLock.Unlock()
			continue
		}
		if len(reports) == 0 {
			continue
		}
		if offset < 0 || offset > len(reports) {
			return count, fmt.Errorf("invalid report projection position")
		}
		if billOffset < 0 || billOffset > len(bills) {
			return count, fmt.Errorf("invalid bill persistence position")
		}
		billStop := billOffset + 100
		if billStop > len(bills) {
			billStop = len(bills)
		}
		if billStop > billOffset {
			if err = storeBills(bills[billOffset:billStop]); err != nil {
				billFailed = true
				zap.L().Error("ES final bill write failed; no retry", zap.String("roundId", id), zap.Int("count", billStop-billOffset), zap.Error(err))
			}
		}
		stop := offset + 100
		if stop > len(reports) {
			stop = len(reports)
		}
		for start := offset; start < stop; start += 40 {
			end := start + 40
			if end > stop {
				end = stop
			}
			if err = storeReports(reports[start:end]); err != nil {
				reportFailed = true
				zap.L().Error("ES final record write failed; no retry", zap.String("roundId", id), zap.Int("count", end-start), zap.Error(err))
			}
		}
		d.roundLock.Lock()
		if current := d.rounds[id]; current == round && current.Settlement == settlement && !settlement.ReportsIndexed {
			settlement.ReportWriteFailed = reportFailed
			settlement.BillWriteFailed = billFailed
			settlement.ReportsAttempted = stop == len(reports) && billStop == len(bills)
			settlement.ReportsIndexed = settlement.ReportsAttempted && !settlement.ReportWriteFailed && !settlement.BillWriteFailed
			settlement.ReportOffset = stop
			settlement.BillOffset = billStop
			if err = d.saveRoundLocked(current); err != nil {
				zap.L().Error("final report attempt marker not saved; resident attempt retained", zap.String("roundId", id), zap.Error(err))
			}
			count++
		}
		d.roundLock.Unlock()
	}
	return count, nil
}

func (d *LotteryService) startSettlementReportProjection() {
	go func() {
		ticker := time.NewTicker(time.Second)
		defer ticker.Stop()
		for range ticker.C {
			for batch := 0; batch < 4; batch++ {
				count, err := d.projectBetBills(d.storeSettlementBillBatch)
				if err != nil {
					zap.L().Error("original bet bill persistence pending", zap.Error(err))
					break
				}
				if count < 100 {
					break
				}
			}
			if _, err := d.projectSettlementReports(4); err != nil {
				zap.L().Error("final settlement report ES projection pending", zap.Error(err))
			}
		}
	}()
}

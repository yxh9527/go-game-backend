package unified

import (
	"app/config"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"lottery/dao"
	"micro_service/services"
	"strings"

	"github.com/shopspring/decimal"
)

// isZeroPayoutSettlement reports whether a NORMAL settlement asks the system for
// no positive player credits. Predicate (NORMAL only): every item.Payout parses
// as money and Equals(0).
//
// This is the sole gate for skipping PrePay reservationId/outcomeHash matching.
// It is NOT "main bet lost", NOT "round net ≤ 0 with mixed wins", and NOT a
// stake refund/push (payout == betAmount). Side-bet wins, principal returns,
// VOID_REFUND, and any positive payout keep the original reservation contract.
// SEAT_NET uses seatNetNeedsPositivePoolFunding; BANKER_NET uses
// bankerNetNeedsPositivePoolFunding.
func isZeroPayoutSettlement(req *services.SettlementRequest) bool {
	if req == nil || normalizeFinanceMode(req.Mode) != financeModeNormal {
		return false
	}
	if len(req.Items) == 0 {
		return false
	}
	for _, item := range req.Items {
		if item == nil {
			return false
		}
		payout, err := parseMoney(item.Payout)
		if err != nil || !payout.IsZero() {
			return false
		}
	}
	return true
}

// seatNetNeedsPositivePoolFunding is true when sealed SEAT_NET items require the
// system pool to fund a positive totalNet. Sum uses FX without per-item
// Truncate(4) so a tiny original net cannot vanish in the gate (truncate still
// applies when sizing reservations elsewhere). Mixed wins/losses with total ≤ 0
// remain zero-pool. When false, mismatched/expired PrePay must not block
// settlement; carry transfers still run under original seat-net validations.
func seatNetNeedsPositivePoolFunding(req *services.SettlementRequest) (needs bool, ok bool) {
	if req == nil || len(req.Items) == 0 || config.CfgIns == nil {
		return true, false
	}
	total := decimal.Zero
	for _, item := range req.Items {
		if item == nil {
			return true, false
		}
		net, err := parseSignedMoney(item.NetScore)
		if err != nil {
			return true, false
		}
		exchange, found := config.CfgIns.GetExchange(item.CurrencyType)
		if !found || !exchange.IsPositive() {
			return true, false
		}
		total = total.Add(net.Mul(exchange))
	}
	return total.IsPositive(), true
}

// bankerNetNeedsPositivePoolFunding reports whether BANKER_NET settlement needs a
// matching pool reservation. Gate uses **original-currency** amounts only:
// any player payout > 0 or banker max(0, netScore) > 0 ⇒ needs=true.
// Exchange rates are for reservation sizing, NOT for this payable gate (a tiny
// original amount must not truncate to zero after FX and skip the reserve check).
//
// When needs=false, a missing/mismatched PrePay must not block settlement; old
// ACTIVE reservations keep their ExpiresAt and are released by expire (no REPLACE).
// This is NOT "main bet lost": any positive original payable keeps the contract.
func bankerNetNeedsPositivePoolFunding(req *services.SettlementRequest) (needs bool, ok bool) {
	if req == nil || len(req.Items) == 0 {
		return true, false
	}
	for _, item := range req.Items {
		if item == nil {
			return true, false
		}
		// Validate currency is known (same as settle path) without using FX for the gate.
		if config.CfgIns != nil {
			if exchange, found := config.CfgIns.GetExchange(item.CurrencyType); !found || !exchange.IsPositive() {
				return true, false
			}
		}
		if item.Carry != nil || item.NetScore != "" {
			net, err := parseSignedMoney(item.NetScore)
			if err != nil {
				return true, false
			}
			if net.IsPositive() {
				return true, true
			}
			continue
		}
		payout, err := parseMoney(item.Payout)
		if err != nil {
			return true, false
		}
		if payout.IsPositive() {
			return true, true
		}
	}
	return false, true
}

func sameCarry(a, b *services.FinanceCarryBinding) bool {
	if a == nil || b == nil {
		return a == b
	}
	return a.Token == b.Token && a.TableKey == b.TableKey && a.Revision == b.Revision
}
func validCarry(c *services.FinanceCarryBinding) bool {
	return c == nil || c.Token != "" && len(c.Token) <= 200 && c.TableKey != "" && len(c.TableKey) <= 200 && c.Revision >= 0 && c.Revision < 9007199254740991 && !strings.ContainsAny(c.Token, "|\r\n") && !strings.ContainsAny(c.TableKey, "|\r\n")
}
func settlementRequestHash(request *services.SettlementRequest) string {
	raw, _ := json.Marshal(request)
	return fmt.Sprintf("%x", sha256.Sum256(raw))
}
func settlementCarryArgs(request *services.SettlementRequest, userID uint32) []dao.FinanceCarryCredit {
	for _, item := range request.Items {
		if item != nil && item.UserId == userID && item.Carry != nil {
			return []dao.FinanceCarryCredit{{Agent: request.Agent, Currency: item.CurrencyType, Token: item.Carry.Token, TableKey: item.Carry.TableKey, Revision: item.Carry.Revision}}
		}
	}
	return nil
}
func validSettlementCarries(round *financeRound, request *services.SettlementRequest) bool {
	bindings := map[string]*services.FinanceCarryBinding{}
	for _, bet := range round.Bets {
		if !isActiveFinanceBet(bet) || bet.Carry == nil {
			continue
		}
		key := fmt.Sprintf("%d|%s", bet.UserID, bet.CurrencyType)
		old := bindings[key]
		if old != nil && (old.Token != bet.Carry.Token || old.TableKey != bet.Carry.TableKey) {
			return false
		}
		bindings[key] = bet.Carry
	}
	for _, item := range request.Items {
		if item == nil || !validCarry(item.Carry) {
			return false
		}
		carry := bindings[fmt.Sprintf("%d|%s", item.UserId, item.CurrencyType)]
		if carry == nil {
			if item.Carry != nil {
				return false
			}
		} else if item.Carry == nil || item.Carry.Token != carry.Token || item.Carry.TableKey != carry.TableKey {
			return false
		}
	}
	return true
}

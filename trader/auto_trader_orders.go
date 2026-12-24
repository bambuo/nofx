package trader

import (
	"errors"
	"fmt"
	"math"
	"nofx/kernel"
	"nofx/logger"
	"nofx/market"
	"nofx/store"
	tradertypes "nofx/trader/types"
	"strconv"
	"strings"
	"time"
)

const (
	// marginOverheadFactor and takerFeeRate approximate the total funds an
	// exchange reserves when opening a position:
	// totalRequired ≈ positionSize/leverage + positionSize*takerFeeRate + positionSize/leverage*1%
	//              = positionSize * (marginOverheadFactor/leverage + takerFeeRate)
	marginOverheadFactor = 1.01
	takerFeeRate         = 0.001

	// positionSizeSafetyFactor leaves a buffer below the maximum affordable
	// position size so a price move between sizing and execution cannot
	// trigger an insufficient-margin rejection.
	positionSizeSafetyFactor = 0.98
)

// executeDecisionWithRecord executes AI decision and records detailed information
func (at *AutoTrader) executeDecisionWithRecord(decision *kernel.Decision, actionRecord *store.DecisionAction) error {
	switch decision.Action {
	case "open_long":
		return at.executeOpenLongWithRecord(decision, actionRecord)
	case "open_short":
		return at.executeOpenShortWithRecord(decision, actionRecord)
	case "close_long":
		return at.executeCloseLongWithRecord(decision, actionRecord)
	case "close_short":
		return at.executeCloseShortWithRecord(decision, actionRecord)
	case "hold", "wait":
		// No execution needed, just record
		return nil
	default:
		return fmt.Errorf("unknown action: %s", decision.Action)
	}
}

// executeOpenLongWithRecord executes open long position and records detailed information
func (at *AutoTrader) executeOpenLongWithRecord(decision *kernel.Decision, actionRecord *store.DecisionAction) error {
	logger.Infof("  📈 Open long: %s", decision.Symbol)

	// ⚠️ Get current positions for multiple checks
	positions, err := at.trader.GetPositions()
	if err != nil {
		return fmt.Errorf("failed to get positions: %w", err)
	}

	// [CODE ENFORCED] Check max positions limit
	if err := at.enforceMaxPositions(len(positions)); err != nil {
		return err
	}

	// Check if there's already a position in the same symbol and direction
	for _, pos := range positions {
		if symbol, _ := pos["symbol"].(string); sameTradingSymbol(symbol, decision.Symbol) && pos["side"] == "long" {
			return fmt.Errorf("❌ %s already has long position, close it first", decision.Symbol)
		}
	}

	// Get current price
	marketData, err := market.GetWithExchange(decision.Symbol, at.exchange)
	if err != nil {
		return fmt.Errorf("failed to get market data for %s: %w", decision.Symbol, err)
	}

	// Get balance (needed for multiple checks)
	balance, err := at.trader.GetBalance()
	if err != nil {
		return fmt.Errorf("failed to get account balance: %w", err)
	}
	availableBalance := 0.0
	if avail, ok := balance["availableBalance"].(float64); ok {
		availableBalance = avail
	}

	// Get equity for position value ratio check
	equity := 0.0
	if eq, ok := balance["totalEquity"].(float64); ok && eq > 0 {
		equity = eq
	} else if eq, ok := balance["totalWalletBalance"].(float64); ok && eq > 0 {
		equity = eq
	} else {
		equity = availableBalance // Fallback to available balance
	}

	// [CODE ENFORCED] Position Value Ratio Check: position_value <= equity × ratio
	adjustedPositionSize, wasCapped := at.enforcePositionValueRatio(decision.PositionSizeUSD, equity, decision.Symbol)
	if wasCapped {
		decision.PositionSizeUSD = adjustedPositionSize
	}

	// ⚠️ Auto-adjust position size if insufficient margin
	marginFactor := marginOverheadFactor/float64(decision.Leverage) + takerFeeRate
	maxAffordablePositionSize := availableBalance / marginFactor

	actualPositionSize := decision.PositionSizeUSD
	if actualPositionSize > maxAffordablePositionSize {
		adjustedSize := maxAffordablePositionSize * positionSizeSafetyFactor
		logger.Infof("  ⚠️ Position size %.2f exceeds max affordable %.2f, auto-reducing to %.2f",
			actualPositionSize, maxAffordablePositionSize, adjustedSize)
		actualPositionSize = adjustedSize
		decision.PositionSizeUSD = actualPositionSize
	}

	// [CODE ENFORCED] Minimum position size check
	if err := at.enforceMinPositionSize(decision.PositionSizeUSD); err != nil {
		return err
	}

	// Calculate quantity with adjusted position size
	quantity := actualPositionSize / marketData.CurrentPrice
	actionRecord.Quantity = quantity
	actionRecord.Price = marketData.CurrentPrice

	// Set margin mode
	if err := at.trader.SetMarginMode(decision.Symbol, at.config.IsCrossMargin); err != nil {
		logger.Infof("  ⚠️ Failed to set margin mode: %v", err)
		// Continue execution, doesn't affect trading
	}

	// Open position
	return at.submitOpen(decision, actionRecord, "long")
}

// executeOpenShortWithRecord executes open short position and records detailed information
func (at *AutoTrader) executeOpenShortWithRecord(decision *kernel.Decision, actionRecord *store.DecisionAction) error {
	logger.Infof("  📉 Open short: %s", decision.Symbol)

	// ⚠️ Get current positions for multiple checks
	positions, err := at.trader.GetPositions()
	if err != nil {
		return fmt.Errorf("failed to get positions: %w", err)
	}

	// [CODE ENFORCED] Check max positions limit
	if err := at.enforceMaxPositions(len(positions)); err != nil {
		return err
	}

	// Check if there's already a position in the same symbol and direction
	for _, pos := range positions {
		if symbol, _ := pos["symbol"].(string); sameTradingSymbol(symbol, decision.Symbol) && pos["side"] == "short" {
			return fmt.Errorf("❌ %s already has short position, close it first", decision.Symbol)
		}
	}

	// Get current price
	marketData, err := market.GetWithExchange(decision.Symbol, at.exchange)
	if err != nil {
		return fmt.Errorf("failed to get market data for %s: %w", decision.Symbol, err)
	}

	// Get balance (needed for multiple checks)
	balance, err := at.trader.GetBalance()
	if err != nil {
		return fmt.Errorf("failed to get account balance: %w", err)
	}
	availableBalance := 0.0
	if avail, ok := balance["availableBalance"].(float64); ok {
		availableBalance = avail
	}

	// Get equity for position value ratio check
	equity := 0.0
	if eq, ok := balance["totalEquity"].(float64); ok && eq > 0 {
		equity = eq
	} else if eq, ok := balance["totalWalletBalance"].(float64); ok && eq > 0 {
		equity = eq
	} else {
		equity = availableBalance // Fallback to available balance
	}

	// [CODE ENFORCED] Position Value Ratio Check: position_value <= equity × ratio
	adjustedPositionSize, wasCapped := at.enforcePositionValueRatio(decision.PositionSizeUSD, equity, decision.Symbol)
	if wasCapped {
		decision.PositionSizeUSD = adjustedPositionSize
	}

	// ⚠️ Auto-adjust position size if insufficient margin
	marginFactor := marginOverheadFactor/float64(decision.Leverage) + takerFeeRate
	maxAffordablePositionSize := availableBalance / marginFactor

	actualPositionSize := decision.PositionSizeUSD
	if actualPositionSize > maxAffordablePositionSize {
		adjustedSize := maxAffordablePositionSize * positionSizeSafetyFactor
		logger.Infof("  ⚠️ Position size %.2f exceeds max affordable %.2f, auto-reducing to %.2f",
			actualPositionSize, maxAffordablePositionSize, adjustedSize)
		actualPositionSize = adjustedSize
		decision.PositionSizeUSD = actualPositionSize
	}

	// [CODE ENFORCED] Minimum position size check
	if err := at.enforceMinPositionSize(decision.PositionSizeUSD); err != nil {
		return err
	}

	// Calculate quantity with adjusted position size
	quantity := actualPositionSize / marketData.CurrentPrice
	actionRecord.Quantity = quantity
	actionRecord.Price = marketData.CurrentPrice

	// Set margin mode
	if err := at.trader.SetMarginMode(decision.Symbol, at.config.IsCrossMargin); err != nil {
		logger.Infof("  ⚠️ Failed to set margin mode: %v", err)
		// Continue execution, doesn't affect trading
	}

	// Open position
	return at.submitOpen(decision, actionRecord, "short")
}

// Keep a snapshot: the originating decision record may already be saved
// by the time the exchange confirms the market IOC.
type pendingOpen struct {
	index         int64
	orderID       string
	decision      kernel.Decision
	action        store.DecisionAction
	side          string
	stop, profit  protectionLeg
	missingChecks int
}

// Require consecutive fresh snapshots before concluding that a confirmed
// position was closed, so read lag cannot discard outstanding protection.
const protectionAbsentChecks = 3

func pendingOpenStatus(status string) bool {
	switch normalizedOrderStatus(status) {
	case "PENDING_CONFIRMATION", "SUBMITTED", "NEW", "OPEN":
		return true
	}
	return false
}

func pendingOrderID(value any) string {
	if value == nil {
		return ""
	}
	id := strings.TrimSpace(fmt.Sprint(value))
	if id == "" || id == "0" || id == "<nil>" {
		return ""
	}
	return id
}

func (at *AutoTrader) submitOpen(d *kernel.Decision, action *store.DecisionAction, side string) error {
	at.openMu.Lock()
	defer at.openMu.Unlock()
	for symbol := range at.pendingOpens {
		if sameTradingSymbol(symbol, d.Symbol) {
			return fmt.Errorf("open for %s still awaiting confirmation", symbol)
		}
	}
	open := at.trader.OpenLong
	if side == "short" {
		open = at.trader.OpenShort
	}
	order, err := open(d.Symbol, action.Quantity, d.Leverage)
	status := normalizedOrderStatus(order["status"])
	index, _ := order["client_order_index"].(int64)
	orderID := pendingOrderID(order["orderId"])
	if pendingOpenStatus(status) && (index > 0 || orderID != "") {
		if at.pendingOpens == nil {
			at.pendingOpens = make(map[string]pendingOpen)
		}
		snapshot := *action
		if submitted, e := SafeFloat64(order, "quantity"); e == nil && submitted > 0 {
			snapshot.Quantity = submitted
		}
		at.pendingOpens[d.Symbol] = pendingOpen{index: index, orderID: orderID, decision: *d, action: snapshot, side: side}
		if err != nil {
			return fmt.Errorf("open for %s awaiting confirmation: %w", d.Symbol, err)
		}
		return fmt.Errorf("open for %s awaiting confirmation", d.Symbol)
	}
	terminalFill := (status == "FILLED" || status == "CANCELED" || status == "CANCELLED" || status == "EXPIRED" || status == "REJECTED") && orderHasFill(order)
	if (err == nil && (orderHasFill(order) || status == "FILLED")) || (err != nil && terminalFill) {
		if finalErr := at.finishOpen(order, d, action, side); finalErr != nil {
			return finalErr
		}
		if err != nil {
			return fmt.Errorf("position opened but exchange reported an error: %w", err)
		}
		return nil
	}
	if err != nil {
		return fmt.Errorf("failed to open %s position for %s: %w", side, d.Symbol, err)
	}
	return fmt.Errorf("open %s position for %s has unconfirmed status %q", side, d.Symbol, status)
}

func orderHasFill(order map[string]any) bool {
	qty, err := SafeFloat64(order, "executedQty")
	return err == nil && qty > 0 && !math.IsNaN(qty) && !math.IsInf(qty, 0)
}

// Run before any model call. Only terminal IOC reports establish the final
// exposure, including canceled orders with a nonzero cumulative fill.
func (at *AutoTrader) reconcilePendingOpens() {
	at.openMu.Lock()
	defer at.openMu.Unlock()
	lookup, hasClientLookup := at.trader.(clientIndexLookup)
	for symbol, p := range at.pendingOpens {
		// A confirmed opening only needs outstanding protection legs.
		if p.index == 0 && p.orderID == "" {
			if err := at.retryProtection(&p); err != nil {
				at.pendingOpens[symbol] = p
				logger.Errorf("Unprotected position %s: %v", symbol, err)
			} else {
				delete(at.pendingOpens, symbol)
			}
			continue
		}
		var fill *LimitOrderResult
		if p.index > 0 {
			if !hasClientLookup {
				continue
			}
			var err error
			fill, err = lookup.OrderByClientIndex(symbol, p.index)
			if err != nil {
				logger.Warnf("Open %s client index %d still unconfirmed: %v", symbol, p.index, err)
				continue
			}
		} else {
			data, err := at.trader.GetOrderStatus(symbol, p.orderID)
			if err != nil {
				logger.Warnf("Open %s order %s still unconfirmed: %v", symbol, p.orderID, err)
				continue
			}
			if returned := pendingOrderID(data["orderId"]); returned != p.orderID {
				logger.Warnf("Open %s order %s returned a different order %q", symbol, p.orderID, returned)
				continue
			}
			qty, qtyErr := SafeFloat64(data, "executedQty")
			status := normalizedOrderStatus(data["status"])
			if status == "" || qtyErr != nil || qty < 0 || math.IsNaN(qty) || math.IsInf(qty, 0) {
				logger.Warnf("Open %s order %s has incomplete status or quantity", symbol, p.orderID)
				continue
			}
			avg, _ := SafeFloat64(data, "avgPrice")
			fill = &LimitOrderResult{OrderID: p.orderID, Status: status, ExecutedQty: qty, AvgPrice: avg}
		}
		if fill == nil || fill.OrderID == "" || (p.index > 0 && fill.ClientOrderIndex != p.index) || (p.orderID != "" && fill.OrderID != p.orderID) {
			logger.Warnf("Open %s order is not confirmed", symbol)
			continue
		}
		switch fill.Status {
		case "FILLED", "CANCELED", "CANCELLED", "EXPIRED", "REJECTED":
		default:
			continue
		}
		qty := fill.ExecutedQty
		if fill.Status == "FILLED" && qty == 0 {
			// Some venues report only the terminal state. FILLED confirms the
			// entire submitted quantity, including spot exchanges without fill quantities.
			qty = p.action.Quantity
		}
		if math.IsNaN(qty) || math.IsInf(qty, 0) || qty < 0 || qty > p.action.Quantity || (qty == 0 && fill.Status == "FILLED") {
			logger.Warnf("Open %s order %s has invalid terminal fill %v", symbol, fill.OrderID, qty)
			continue
		}
		if qty > 0 {
			order := map[string]any{"orderId": fill.OrderID, "executedQty": qty, "avgPrice": fill.AvgPrice, "status": fill.Status}
			if err := at.finishOpen(order, &p.decision, &p.action, p.side); err != nil {
				logger.Errorf("Failed to finalize open %s: %v", symbol, err)
				continue
			}
		}
		delete(at.pendingOpens, symbol)
	}
}

// A partially filled IOC has no working remainder. Protect just the actual exposure.
func (at *AutoTrader) finishOpen(order map[string]any, decision *kernel.Decision, actionRecord *store.DecisionAction, side string) error {
	if qty, err := SafeFloat64(order, "executedQty"); err == nil && qty > 0 {
		actionRecord.Quantity = qty
	}
	if price, err := SafeFloat64(order, "avgPrice"); err == nil && price > 0 {
		actionRecord.Price = price
	}
	if id, err := strconv.ParseInt(fmt.Sprint(order["orderId"]), 10, 64); err == nil {
		actionRecord.OrderID = id
	}
	quantity := actionRecord.Quantity
	logger.Infof("Opened %s order %v, status %v, quantity %.8f", side, order["orderId"], order["status"], quantity)
	at.recordAndConfirmOrder(order, decision.Symbol, "open_"+side, quantity, actionRecord.Price, decision.Leverage, 0)
	at.positionFirstSeenTime[decision.Symbol+"_"+side] = time.Now().UnixMilli()
	p := pendingOpen{decision: *decision, action: *actionRecord, side: side}
	if err := at.placeProtection(&p); err != nil {
		if at.pendingOpens == nil {
			at.pendingOpens = make(map[string]pendingOpen)
		}
		at.pendingOpens[decision.Symbol] = p
		return fmt.Errorf("position opened, protection incomplete: %w", err)
	}
	return nil
}

type protectionLeg struct {
	done  bool
	index int64 // Uncertain submission: look up before attempting another order.
}

func (at *AutoTrader) retryProtection(p *pendingOpen) error {
	positions, err := at.freshPositions()
	if err != nil {
		return err
	}
	for _, pos := range positions {
		symbol, _ := pos["symbol"].(string)
		side, _ := pos["side"].(string)
		if !sameTradingSymbol(symbol, p.decision.Symbol) || !strings.EqualFold(side, p.side) {
			continue
		}
		size, err := SafeFloat64(pos, "positionAmt")
		if err != nil || math.IsNaN(size) || math.IsInf(size, 0) {
			return errors.New("invalid protection position size")
		}
		if size == 0 {
			continue
		}
		p.missingChecks = 0
		p.action.Quantity = min(p.action.Quantity, math.Abs(size))
		return at.placeProtection(p)
	}
	p.missingChecks++
	if p.missingChecks < protectionAbsentChecks {
		return fmt.Errorf("protection position not observed yet (%d/%d fresh snapshots)", p.missingChecks, protectionAbsentChecks)
	}
	// Only a repeated absence clears the pending entry. Never attach an old
	// protection order to a later position.
	return nil
}

func (at *AutoTrader) placeProtection(p *pendingOpen) error {
	symbol := p.decision.Symbol
	side := strings.ToUpper(p.side)
	ensure := func(leg *protectionLeg, price float64, submit func(string, string, float64, float64) error) error {
		if leg.done {
			return nil
		}
		if leg.index > 0 {
			lookup, ok := at.trader.(clientIndexLookup)
			if !ok {
				return errors.New("protection order lookup unavailable")
			}
			order, err := lookup.OrderByClientIndex(symbol, leg.index)
			if err != nil {
				return err
			}
			if order == nil || order.ClientOrderIndex != leg.index || order.OrderID == "" {
				return errors.New("protection order unconfirmed")
			}
			switch order.Status {
			case "NEW", "OPEN", "PARTIALLY_FILLED", "FILLED":
				leg.done = true
				return nil
			case "CANCELED", "CANCELLED", "REJECTED", "EXPIRED":
				leg.index = 0
			default:
				return errors.New("unknown protection order status")
			}
		}
		if err := submit(symbol, side, p.action.Quantity, price); err != nil {
			if errors.Is(err, tradertypes.ErrProtectionUnsupported) {
				leg.done = true
				return nil
			}
			var unknown interface{ PendingClientIndex() int64 }
			if errors.As(err, &unknown) {
				leg.index = unknown.PendingClientIndex()
			}
			return err
		}
		leg.done = true
		return nil
	}
	stopErr := ensure(&p.stop, p.decision.StopLoss, at.trader.SetStopLoss)
	profitErr := ensure(&p.profit, p.decision.TakeProfit, at.trader.SetTakeProfit)
	return errors.Join(stopErr, profitErr)
}

// executeCloseLongWithRecord executes close long position and records detailed information
func (at *AutoTrader) executeCloseLongWithRecord(decision *kernel.Decision, actionRecord *store.DecisionAction) error {
	logger.Infof("  🔄 Close long: %s", decision.Symbol)

	// Get current price
	marketData, err := market.GetWithExchange(decision.Symbol, at.exchange)
	if err != nil {
		return fmt.Errorf("failed to get market data for %s: %w", decision.Symbol, err)
	}
	actionRecord.Price = marketData.CurrentPrice

	// Normalize symbol for database lookup
	normalizedSymbol := market.Normalize(decision.Symbol)

	// Get entry price and quantity - prioritize local database for accurate quantity
	var entryPrice float64
	var quantity float64

	// First try to get from local database (more accurate for quantity)
	if at.store != nil {
		if openPos, err := at.store.Position().GetOpenPositionBySymbol(at.id, normalizedSymbol, "LONG"); err == nil && openPos != nil {
			quantity = openPos.Quantity
			entryPrice = openPos.EntryPrice
			logger.Infof("  📊 Using local position data: qty=%.8f, entry=%.2f", quantity, entryPrice)
		}
	}

	// Fallback to exchange API if local data not found
	if quantity == 0 {
		positions, err := at.trader.GetPositions()
		if err == nil {
			for _, pos := range positions {
				if pos["symbol"] == decision.Symbol && pos["side"] == "long" {
					if ep, ok := pos["entryPrice"].(float64); ok {
						entryPrice = ep
					}
					if amt, ok := pos["positionAmt"].(float64); ok && amt > 0 {
						quantity = amt
					}
					break
				}
			}
		}
		logger.Infof("  📊 Using exchange position data: qty=%.8f, entry=%.2f", quantity, entryPrice)
	}

	// Close position
	order, err := at.trader.CloseLong(decision.Symbol, 0) // 0 = close all
	if err != nil {
		return fmt.Errorf("failed to close long position for %s: %w", decision.Symbol, err)
	}

	// Record order ID
	if orderID, ok := order["orderId"].(int64); ok {
		actionRecord.OrderID = orderID
	}

	// Record order to database and poll for confirmation
	at.recordAndConfirmOrder(order, decision.Symbol, "close_long", quantity, marketData.CurrentPrice, 0, entryPrice)

	logger.Infof("  ✓ Position closed successfully")
	return nil
}

// executeCloseShortWithRecord executes close short position and records detailed information
func (at *AutoTrader) executeCloseShortWithRecord(decision *kernel.Decision, actionRecord *store.DecisionAction) error {
	logger.Infof("  🔄 Close short: %s", decision.Symbol)

	// Get current price
	marketData, err := market.GetWithExchange(decision.Symbol, at.exchange)
	if err != nil {
		return fmt.Errorf("failed to get market data for %s: %w", decision.Symbol, err)
	}
	actionRecord.Price = marketData.CurrentPrice

	// Normalize symbol for database lookup
	normalizedSymbol := market.Normalize(decision.Symbol)

	// Get entry price and quantity - prioritize local database for accurate quantity
	var entryPrice float64
	var quantity float64

	// First try to get from local database (more accurate for quantity)
	if at.store != nil {
		if openPos, err := at.store.Position().GetOpenPositionBySymbol(at.id, normalizedSymbol, "SHORT"); err == nil && openPos != nil {
			quantity = openPos.Quantity
			entryPrice = openPos.EntryPrice
			logger.Infof("  📊 Using local position data: qty=%.8f, entry=%.2f", quantity, entryPrice)
		}
	}

	// Fallback to exchange API if local data not found
	if quantity == 0 {
		positions, err := at.trader.GetPositions()
		if err == nil {
			for _, pos := range positions {
				if pos["symbol"] == decision.Symbol && pos["side"] == "short" {
					if ep, ok := pos["entryPrice"].(float64); ok {
						entryPrice = ep
					}
					if amt, ok := pos["positionAmt"].(float64); ok {
						quantity = -amt // positionAmt is negative for short
					}
					break
				}
			}
		}
		logger.Infof("  📊 Using exchange position data: qty=%.8f, entry=%.2f", quantity, entryPrice)
	}

	// Close position
	order, err := at.trader.CloseShort(decision.Symbol, 0) // 0 = close all
	if err != nil {
		return fmt.Errorf("failed to close short position for %s: %w", decision.Symbol, err)
	}

	// Record order ID
	if orderID, ok := order["orderId"].(int64); ok {
		actionRecord.OrderID = orderID
	}

	// Record order to database and poll for confirmation
	at.recordAndConfirmOrder(order, decision.Symbol, "close_short", quantity, marketData.CurrentPrice, 0, entryPrice)

	logger.Infof("  ✓ Position closed successfully")
	return nil
}

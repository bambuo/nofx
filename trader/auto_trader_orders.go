package trader

import (
	"context"
	"errors"
	"fmt"
	"math"
	tradingdomain "nofx/domain/trading"
	"nofx/kernel"
	"nofx/logger"
	"nofx/market"
	"nofx/store"
	tradertypes "nofx/trader/types"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"
)

// executeProposalWithRecord executes a validated domain proposal. Wire action
// strings no longer participate in execution branching.
func (at *AutoTrader) executeProposalWithRecord(proposal tradingdomain.Proposal, actionRecord *store.DecisionAction) error {
	switch p := proposal.(type) {
	case tradingdomain.OpenPosition:
		return at.executeOpenWithRecord(p, actionRecord)
	case tradingdomain.ClosePosition:
		return at.executeCloseWithRecord(p, actionRecord)
	case tradingdomain.Hold:
		return nil
	default:
		return fmt.Errorf("unsupported proposal type %T", proposal)
	}
}

func (at *AutoTrader) executeOpenWithRecord(open tradingdomain.OpenPosition, actionRecord *store.DecisionAction) error {
	logger.Infof("  📈 Open %s: %s", open.Side(), open.Symbol())

	positions, err := at.executionVenue().Positions(context.Background())
	if err != nil {
		return fmt.Errorf("failed to get positions: %w", err)
	}
	for _, pos := range positions {
		if sameTradingSymbol(pos.Instrument.Symbol, open.Symbol()) && pos.Side == open.Side() {
			return fmt.Errorf("❌ %s already has %s position, close it first", open.Symbol(), open.Side())
		}
	}

	marketData, err := market.GetWithExchange(open.Symbol(), at.exchange)
	if err != nil {
		return fmt.Errorf("failed to get market data for %s: %w", open.Symbol(), err)
	}
	account, err := at.executionVenue().AccountSnapshot(context.Background())
	if err != nil {
		return fmt.Errorf("failed to get account balance: %w", err)
	}
	availableBalance := account.AvailableBalance.InexactFloat64()
	equity := account.TotalEquity.InexactFloat64()
	if equity <= 0 {
		equity = account.WalletBalance.InexactFloat64()
	}
	if equity <= 0 {
		equity = availableBalance
	}

	review, err := at.riskPolicy().ReviewOpenForExecution(open, tradingdomain.ExecutionRiskContext{
		AssetClass:       tradingdomain.ClassifyAsset(open.Symbol(), market.IsXyzDexAsset(open.Symbol())),
		EquityUSD:        equity,
		AvailableBalance: availableBalance,
		OpenPositions:    len(positions),
	})
	if err != nil {
		return err
	}
	for _, adjustment := range review.Adjustments {
		logger.Infof("  ⚠️ [RISK CONTROL] %s", adjustment.Message)
	}
	adjusted := review.Proposal
	actionRecord.Leverage = adjusted.Leverage()
	actionRecord.StopLoss = adjusted.StopLoss()
	actionRecord.TakeProfit = adjusted.TakeProfit()
	actionRecord.Quantity = adjusted.NotionalUSD() / marketData.CurrentPrice
	actionRecord.Price = marketData.CurrentPrice

	if err := at.trader.SetMarginMode(adjusted.Symbol(), at.config.IsCrossMargin); err != nil {
		logger.Infof("  ⚠️ Failed to set margin mode: %v", err)
	}
	return at.submitOpenPosition(adjusted, actionRecord)
}

// Keep a snapshot: the originating decision record may already be saved
// by the time the exchange confirms the market IOC.
type pendingOpen struct {
	index         int64
	orderID       string
	clientOrderID string
	plan          openOrderPlan
	action        store.DecisionAction
	stop, profit  protectionLeg
	missingChecks int
}

type openOrderPlan struct {
	symbol     string
	side       string
	leverage   int
	stopLoss   float64
	takeProfit float64
}

func openPlanFromPosition(open tradingdomain.OpenPosition) openOrderPlan {
	return openOrderPlan{
		symbol: open.Symbol(), side: open.Side().String(), leverage: open.Leverage(),
		stopLoss: open.StopLoss(), takeProfit: open.TakeProfit(),
	}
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

// submitOpenPosition is the typed production path.
func (at *AutoTrader) submitOpenPosition(open tradingdomain.OpenPosition, action *store.DecisionAction) error {
	quantity, err := tradingdomain.NewQuantity(decimal.NewFromFloat(action.Quantity))
	if err != nil || quantity.IsZero() {
		return fmt.Errorf("invalid open quantity %.12f", action.Quantity)
	}
	intent, err := tradingdomain.NewMarketOpenIntent(at.executionVenueName(), open.Symbol(), "nofx-open-"+uuid.NewString(), open.Side(), quantity, open.Leverage())
	if err != nil {
		return err
	}
	plan := openPlanFromPosition(open)
	at.openMu.Lock()
	defer at.openMu.Unlock()
	for symbol := range at.pendingOpens {
		if sameTradingSymbol(symbol, plan.symbol) {
			return fmt.Errorf("open for %s still awaiting confirmation", symbol)
		}
	}
	report, submitErr := at.executionVenue().SubmitOrder(context.Background(), intent)
	return at.handleOpenReportLocked(report, plan, action, submitErr)
}

// handleOpenReportLocked requires at.openMu to be held by the caller.
func (at *AutoTrader) handleOpenReportLocked(report tradingdomain.OrderReport, plan openOrderPlan, action *store.DecisionAction, submitErr error) error {
	pending := report.State == tradingdomain.OrderPendingConfirmation || report.State == tradingdomain.OrderSubmitted || report.State == tradingdomain.OrderOpen
	if pending && report.HasVenueReference() {
		if at.pendingOpens == nil {
			at.pendingOpens = make(map[string]pendingOpen)
		}
		snapshot := *action
		if report.RequestedQuantity.Decimal().IsPositive() {
			snapshot.Quantity = report.RequestedQuantity.Decimal().InexactFloat64()
		}
		at.pendingOpens[plan.symbol] = pendingOpen{
			index: report.ClientOrderIndex, orderID: report.VenueOrderID, clientOrderID: report.ClientOrderID,
			plan: plan, action: snapshot,
		}
		if submitErr != nil {
			return fmt.Errorf("open for %s awaiting confirmation: %w", plan.symbol, submitErr)
		}
		return fmt.Errorf("open for %s awaiting confirmation", plan.symbol)
	}
	terminalFill := report.IsTerminal() && report.HasFill()
	if (submitErr == nil && (report.HasFill() || report.State == tradingdomain.OrderFilled)) || (submitErr != nil && terminalFill) {
		if finalErr := at.finishOpenReport(report, plan, action); finalErr != nil {
			return finalErr
		}
		if submitErr != nil {
			return fmt.Errorf("position opened but exchange reported an error: %w", submitErr)
		}
		return nil
	}
	if submitErr != nil {
		return fmt.Errorf("failed to open %s position for %s: %w", plan.side, plan.symbol, submitErr)
	}
	return fmt.Errorf("open %s position for %s has unconfirmed status %q", plan.side, plan.symbol, report.State)
}

// submitOpen is the legacy compatibility shim used by older unit tests and
// pre-domain call sites. New code must submit a validated OpenPosition.
func (at *AutoTrader) submitOpen(d *kernel.Decision, action *store.DecisionAction, side string) error {
	return at.submitOpenPlan(openOrderPlan{
		symbol: d.Symbol, side: side, leverage: d.Leverage,
		stopLoss: d.StopLoss, takeProfit: d.TakeProfit,
	}, action)
}

func (at *AutoTrader) submitOpenPlan(plan openOrderPlan, action *store.DecisionAction) error {
	at.openMu.Lock()
	defer at.openMu.Unlock()
	for symbol := range at.pendingOpens {
		if sameTradingSymbol(symbol, plan.symbol) {
			return fmt.Errorf("open for %s still awaiting confirmation", symbol)
		}
	}
	open := at.trader.OpenLong
	if plan.side == "short" {
		open = at.trader.OpenShort
	}
	order, err := open(plan.symbol, action.Quantity, plan.leverage)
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
		at.pendingOpens[plan.symbol] = pendingOpen{index: index, orderID: orderID, plan: plan, action: snapshot}
		if err != nil {
			return fmt.Errorf("open for %s awaiting confirmation: %w", plan.symbol, err)
		}
		return fmt.Errorf("open for %s awaiting confirmation", plan.symbol)
	}
	terminalFill := (status == "FILLED" || status == "CANCELED" || status == "CANCELLED" || status == "EXPIRED" || status == "REJECTED") && orderHasFill(order)
	if (err == nil && (orderHasFill(order) || status == "FILLED")) || (err != nil && terminalFill) {
		if finalErr := at.finishOpenPlan(order, plan, action); finalErr != nil {
			return finalErr
		}
		if err != nil {
			return fmt.Errorf("position opened but exchange reported an error: %w", err)
		}
		return nil
	}
	if err != nil {
		return fmt.Errorf("failed to open %s position for %s: %w", plan.side, plan.symbol, err)
	}
	return fmt.Errorf("open %s position for %s has unconfirmed status %q", plan.side, plan.symbol, status)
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
		if p.index == 0 && p.orderID == "" {
			if err := at.retryProtection(&p); err != nil {
				at.pendingOpens[symbol] = p
				logger.Errorf("Unprotected position %s: %v", symbol, err)
			} else {
				delete(at.pendingOpens, symbol)
			}
			continue
		}
		var report tradingdomain.OrderReport
		if p.index > 0 {
			if !hasClientLookup {
				continue
			}
			fill, err := lookup.OrderByClientIndex(p.plan.symbol, p.index)
			if err != nil {
				logger.Warnf("Open %s client index %d still unconfirmed: %v", p.plan.symbol, p.index, err)
				continue
			}
			if fill == nil || fill.ClientOrderIndex != p.index || fill.OrderID == "" {
				logger.Warnf("Open %s order is not confirmed", p.plan.symbol)
				continue
			}
			report = orderReportFromLimitResult(fill, p.plan, at.executionVenueName())
		} else {
			instrument, err := tradingdomain.NewInstrumentID(at.executionVenueName(), p.plan.symbol)
			if err != nil {
				continue
			}
			report, err = at.executionVenue().Order(context.Background(), instrument, p.orderID)
			if err != nil {
				logger.Warnf("Open %s order %s still unconfirmed: %v", p.plan.symbol, p.orderID, err)
				continue
			}
			if report.VenueOrderID != p.orderID {
				logger.Warnf("Open %s order %s returned a different order %q", p.plan.symbol, p.orderID, report.VenueOrderID)
				continue
			}
		}
		if !report.IsTerminal() {
			continue
		}
		qty := report.FilledQuantity.Decimal()
		requested := decimal.NewFromFloat(p.action.Quantity)
		if report.State == tradingdomain.OrderFilled && !qty.IsPositive() {
			qty = requested
		}
		if qty.IsNegative() || qty.GreaterThan(requested) || (qty.IsZero() && report.State == tradingdomain.OrderFilled) {
			logger.Warnf("Open %s order %s has invalid terminal fill %s", p.plan.symbol, report.VenueOrderID, qty)
			continue
		}
		if qty.IsPositive() {
			if err := at.finishOpenReport(report, p.plan, &p.action); err != nil {
				logger.Errorf("Failed to finalize open %s: %v", p.plan.symbol, err)
				continue
			}
		}
		delete(at.pendingOpens, symbol)
	}
}

func orderReportFromLimitResult(fill *LimitOrderResult, plan openOrderPlan, exchange string) tradingdomain.OrderReport {
	instrument, _ := tradingdomain.NewInstrumentID(exchange, plan.symbol)
	fillQty, _ := tradingdomain.NewQuantity(decimal.NewFromFloat(fill.ExecutedQty))
	avgPrice, _ := tradingdomain.NewPrice(decimal.NewFromFloat(fill.AvgPrice))
	planSide := tradingdomain.PositionLong
	if plan.side == "short" {
		planSide = tradingdomain.PositionShort
	}
	return tradingdomain.OrderReport{
		VenueOrderID: fill.OrderID, ClientOrderID: fill.ClientID, ClientOrderIndex: fill.ClientOrderIndex,
		Instrument: instrument, Effect: tradingdomain.EffectOpen, PositionSide: planSide,
		State: tradingdomain.ParseOrderState(fill.Status), FilledQuantity: fillQty,
		AverageFillPrice: avgPrice,
	}
}

func legacyOrderMapFromReport(report tradingdomain.OrderReport) map[string]any {
	result := map[string]any{
		"status":      report.State.String(),
		"executedQty": report.FilledQuantity.Decimal().InexactFloat64(),
		"avgPrice":    report.AverageFillPrice.Decimal().InexactFloat64(),
	}
	if report.VenueOrderID != "" {
		result["orderId"] = report.VenueOrderID
	} else if report.ClientOrderIndex > 0 {
		result["orderId"] = strconv.FormatInt(report.ClientOrderIndex, 10)
	}
	if report.ClientOrderIndex > 0 {
		result["client_order_index"] = report.ClientOrderIndex
	}
	return result
}

// finishOpenReport is the typed production finalization path. The legacy map
// conversion is confined to the existing recording/protection boundary.
func (at *AutoTrader) finishOpenReport(report tradingdomain.OrderReport, plan openOrderPlan, actionRecord *store.DecisionAction) error {
	return at.finishOpenPlan(legacyOrderMapFromReport(report), plan, actionRecord)
}

// finishOpen is the legacy compatibility shim.
func (at *AutoTrader) finishOpen(order map[string]any, decision *kernel.Decision, actionRecord *store.DecisionAction, side string) error {
	return at.finishOpenPlan(order, openOrderPlan{
		symbol: decision.Symbol, side: side, leverage: decision.Leverage,
		stopLoss: decision.StopLoss, takeProfit: decision.TakeProfit,
	}, actionRecord)
}

// A partially filled IOC has no working remainder. Protect just the actual exposure.
func (at *AutoTrader) finishOpenPlan(order map[string]any, plan openOrderPlan, actionRecord *store.DecisionAction) error {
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
	logger.Infof("Opened %s order %v, status %v, quantity %.8f", plan.side, order["orderId"], order["status"], quantity)
	at.recordAndConfirmOrder(order, plan.symbol, "open_"+plan.side, quantity, actionRecord.Price, plan.leverage, 0)
	at.positionFirstSeenTime[plan.symbol+"_"+plan.side] = time.Now().UnixMilli()
	p := pendingOpen{plan: plan, action: *actionRecord}
	if err := at.placeProtection(&p); err != nil {
		if at.pendingOpens == nil {
			at.pendingOpens = make(map[string]pendingOpen)
		}
		at.pendingOpens[plan.symbol] = p
		return fmt.Errorf("position opened, protection incomplete: %w", err)
	}
	return nil
}

type protectionLeg struct {
	done  bool
	index int64
}

func (at *AutoTrader) retryProtection(p *pendingOpen) error {
	positions, err := at.freshPositions()
	if err != nil {
		return err
	}
	for _, pos := range positions {
		symbol, _ := pos["symbol"].(string)
		side, _ := pos["side"].(string)
		if !sameTradingSymbol(symbol, p.plan.symbol) || !strings.EqualFold(side, p.plan.side) {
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
	return nil
}

func (at *AutoTrader) placeProtection(p *pendingOpen) error {
	symbol := p.plan.symbol
	side := strings.ToUpper(p.plan.side)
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
	stopErr := ensure(&p.stop, p.plan.stopLoss, at.trader.SetStopLoss)
	profitErr := ensure(&p.profit, p.plan.takeProfit, at.trader.SetTakeProfit)
	return errors.Join(stopErr, profitErr)
}

func (at *AutoTrader) executeCloseWithRecord(close tradingdomain.ClosePosition, actionRecord *store.DecisionAction) error {
	logger.Infof("  🔄 Close %s: %s", close.Side(), close.Symbol())
	marketData, err := market.GetWithExchange(close.Symbol(), at.exchange)
	if err != nil {
		return fmt.Errorf("failed to get market data for %s: %w", close.Symbol(), err)
	}
	actionRecord.Price = marketData.CurrentPrice
	normalizedSymbol := market.Normalize(close.Symbol())
	sideUpper := strings.ToUpper(close.Side().String())
	var entryPrice, quantity float64
	if at.store != nil {
		if openPos, err := at.store.Position().GetOpenPositionBySymbol(at.id, normalizedSymbol, sideUpper); err == nil && openPos != nil {
			quantity = openPos.Quantity
			entryPrice = openPos.EntryPrice
			logger.Infof("  📊 Using local position data: qty=%.8f, entry=%.2f", quantity, entryPrice)
		}
	}
	if quantity == 0 {
		positions, _ := at.executionVenue().Positions(context.Background())
		for _, pos := range positions {
			if sameTradingSymbol(pos.Instrument.Symbol, close.Symbol()) && pos.Side == close.Side() {
				entryPrice = pos.EntryPrice.Decimal().InexactFloat64()
				quantity = pos.Quantity.Decimal().InexactFloat64()
				break
			}
		}
		logger.Infof("  📊 Using exchange position data: qty=%.8f, entry=%.2f", quantity, entryPrice)
	}
	quantityDec := decimal.NewFromFloat(quantity)
	if quantityDec.IsNegative() {
		quantityDec = quantityDec.Abs()
	}
	closeQty, err := tradingdomain.NewQuantity(quantityDec)
	if err != nil {
		return err
	}
	intent, err := tradingdomain.NewMarketCloseIntent(at.executionVenueName(), close.Symbol(), "nofx-close-"+uuid.NewString(), close.Side(), closeQty)
	if err != nil {
		return err
	}
	report, submitErr := at.executionVenue().SubmitOrder(context.Background(), intent)
	if report.VenueOrderID != "" {
		if orderID, parseErr := strconv.ParseInt(report.VenueOrderID, 10, 64); parseErr == nil {
			actionRecord.OrderID = orderID
		}
	}
	actualQuantity := quantity
	if report.FilledQuantity.Decimal().IsPositive() {
		actualQuantity = report.FilledQuantity.Decimal().InexactFloat64()
	}
	actualPrice := marketData.CurrentPrice
	if report.AverageFillPrice.IsPositive() {
		actualPrice = report.AverageFillPrice.Decimal().InexactFloat64()
	}
	if report.HasFill() || report.State == tradingdomain.OrderFilled || report.IsTerminal() {
		at.recordAndConfirmOrder(legacyOrderMapFromReport(report), close.Symbol(), "close_"+close.Side().String(), actualQuantity, actualPrice, 0, entryPrice)
	}
	if submitErr != nil {
		if report.IsTerminal() && report.HasFill() {
			return fmt.Errorf("position close was recorded but exchange reported an error: %w", submitErr)
		}
		return fmt.Errorf("failed to close %s position for %s: %w", close.Side(), close.Symbol(), submitErr)
	}
	if !report.IsTerminal() && !report.HasFill() {
		return fmt.Errorf("close %s position for %s has unconfirmed status %q", close.Side(), close.Symbol(), report.State)
	}
	logger.Infof("  ✓ Position closed successfully")
	return nil
}

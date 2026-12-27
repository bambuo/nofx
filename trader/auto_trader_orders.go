package trader

import (
	"context"
	"errors"
	"fmt"
	"nofx/domain/risk"
	tradingdomain "nofx/domain/trading"
	"nofx/kernel"
	"nofx/logger"
	"nofx/market"
	"nofx/store"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/shopspring/decimal"
)

// executeProposalWithRecord 执行经校验的领域提议。线协议 action
// 字符串不再参与执行分支判断。
func (at *AutoTrader) executeProposalWithRecord(proposal tradingdomain.Proposal, actionRecord *store.DecisionAction) error {
	return at.executeProposalWithRecordContext(context.Background(), proposal, actionRecord)
}

func (at *AutoTrader) executeProposalWithRecordContext(ctx context.Context, proposal tradingdomain.Proposal, actionRecord *store.DecisionAction) error {
	switch p := proposal.(type) {
	case tradingdomain.OpenPosition:
		return at.executeOpenWithRecordContext(ctx, p, actionRecord)
	case tradingdomain.ClosePosition:
		return at.executeCloseWithRecordContext(ctx, p, actionRecord)
	case tradingdomain.Hold:
		return nil
	default:
		return fmt.Errorf("unsupported proposal type %T", proposal)
	}
}

func (at *AutoTrader) executeOpenWithRecord(open tradingdomain.OpenPosition, actionRecord *store.DecisionAction) error {
	return at.executeOpenWithRecordContext(context.Background(), open, actionRecord)
}

func (at *AutoTrader) executeOpenWithRecordContext(ctx context.Context, open tradingdomain.OpenPosition, actionRecord *store.DecisionAction) error {
	logger.Infof("  📈 开仓 %s：%s", open.Side(), open.Symbol())

	positions, err := at.executionVenue().Positions(ctx)
	if err != nil {
		actionRecord.RiskChecks = append(actionRecord.RiskChecks, risk.Check{ID: "positions", Verdict: risk.Unavailable, Message: "实时持仓不可用"})
		return fmt.Errorf("failed to get positions: %w", err)
	}
	duplicate := slices.ContainsFunc(positions, func(pos tradingdomain.PositionSnapshot) bool {
		return sameTradingSymbol(pos.Instrument.Symbol, open.Symbol()) && pos.Side == open.Side()
	})
	check := risk.SameSidePosition(open, duplicate)
	actionRecord.RiskChecks = append(actionRecord.RiskChecks, check)
	if check.Verdict != risk.Pass {
		return errors.New(check.Message)
	}

	policy := at.riskPolicy()
	var price float64
	if policy.Limits().EnforceMarketRiskReward {
		price, err = at.marketPrice(ctx, open.Symbol())
	} else {
		marketData, marketErr := market.GetWithExchangeContext(ctx, open.Symbol(), at.exchange)
		err = marketErr
		if marketData != nil {
			price = marketData.CurrentPrice
		}
	}
	if err != nil {
		actionRecord.RiskChecks = append(actionRecord.RiskChecks, risk.Check{ID: "market_price", Verdict: risk.Unavailable, Message: "行情不可用"})
		return fmt.Errorf("failed to get market data for %s: %w", open.Symbol(), err)
	}
	// 行情层仍是浮点指标域，进入风控与换算前单点转为十进制。
	priceDec := decimal.NewFromFloat(price)
	priceCheck := risk.MarketPrice(priceDec)
	actionRecord.RiskChecks = append(actionRecord.RiskChecks, priceCheck)
	if priceCheck.Verdict != risk.Pass {
		return errors.New(priceCheck.Message)
	}
	instrument, err := at.instrument(open.Symbol())
	if err != nil {
		return err
	}
	marginMode := tradingdomain.MarginIsolated
	if at.config.IsCrossMargin {
		marginMode = tradingdomain.MarginCross
	}
	venue := at.executionVenue()
	var account tradingdomain.AccountSnapshot
	if policy.Limits().EnforceMaxMarginUsage {
		reviewer := at.openMarginCapability()
		if reviewer == nil {
			actionRecord.RiskChecks = append(actionRecord.RiskChecks, risk.Check{ID: "margin_review", Verdict: risk.Unavailable, Message: "交易所适配器不支持强制保证金复核"})
			return unsupportedManagedCapability(at.exchange, tradingdomain.CapabilityOpenMarginReview, "maximum margin enforcement requires fresh venue margin data")
		}
		basis, reviewErr := reviewer.ReviewOpenMargin(ctx, instrument, marginMode)
		if reviewErr != nil {
			actionRecord.RiskChecks = append(actionRecord.RiskChecks, risk.Check{ID: "margin_review", Verdict: risk.Unavailable, Message: reviewErr.Error()})
			return fmt.Errorf("review open margin: %w", reviewErr)
		}
		account = tradingdomain.AccountSnapshot{
			TotalEquity: basis.TotalEquity, MarginUsed: basis.MarginUsed, AvailableBalance: basis.AvailableBalance,
			MarginUsedKnown: true, ObservedAt: basis.ObservedAt,
		}
	} else {
		account, err = venue.AccountSnapshot(ctx)
		if err != nil {
			actionRecord.RiskChecks = append(actionRecord.RiskChecks, risk.Check{ID: "account", Verdict: risk.Unavailable, Message: "账户快照不可用"})
			return fmt.Errorf("failed to get account balance: %w", err)
		}
	}
	availableBalance := account.AvailableBalance.Amount()
	equity := account.TotalEquity.Amount()
	if !equity.IsPositive() {
		equity = account.WalletBalance.Amount()
	}
	if !equity.IsPositive() {
		equity = availableBalance
	}

	equityCurrency := account.TotalEquity.Currency()
	marginKnown := account.MarginUsedKnown && account.TotalEquity.Amount().IsPositive() &&
		equityCurrency != tradingdomain.CurrencyUnknown && equityCurrency == account.MarginUsed.Currency()
	review, err := policy.ReviewOpenForExecution(open, risk.ExecutionContext{
		AssetClass:       risk.ClassifyAsset(open.Symbol(), market.IsXyzDexAsset(open.Symbol())),
		EquityUSD:        equity,
		AvailableBalance: availableBalance,
		OpenPositions:    len(positions),
		MarginUsed:       account.MarginUsed.Amount(),
		MarginUsedKnown:  marginKnown,
		ReferencePrice:   priceDec,
	})
	actionRecord.RiskChecks = append(actionRecord.RiskChecks, review.Trace...)
	if err != nil {
		return err
	}
	for _, adjustment := range review.Trace {
		if adjustment.Verdict != risk.Adjust && adjustment.Verdict != risk.Warn {
			continue
		}
		logger.Infof("  ⚠️ [风控] %s", adjustment.Message)
	}
	adjusted := review.Proposal
	actionRecord.Leverage = adjusted.Leverage()
	// 决策记录是浮点 JSON 契约，十进制提议在此单点转换落库。
	actionRecord.StopLoss = adjusted.StopLoss().InexactFloat64()
	actionRecord.TakeProfit = adjusted.TakeProfit().InexactFloat64()
	quantity, qtyErr := tradingdomain.QuantityFromNotional(adjusted.Notional(), priceDec)
	if qtyErr != nil {
		return qtyErr
	}
	actionRecord.Quantity = quantity.Decimal().InexactFloat64()
	actionRecord.Price = price

	at.configureContractBestEffort(ctx, instrument, tradingdomain.ContractSettings{Leverage: adjusted.Leverage(), MarginMode: marginMode})
	return at.submitOpenPositionContext(ctx, adjusted, actionRecord, quantity)
}

// 保留快照：原始决策记录可能在交易所确认市价 IOC 前
// 就已经保存。
type pendingOpen struct {
	index         int64
	orderID       string
	clientOrderID tradingdomain.IdempotencyKey
	plan          openOrderPlan
	action        store.DecisionAction
	stop, profit  protectionLeg
	missingChecks int
	lastReport    tradingdomain.OrderReport
}

type openOrderPlan struct {
	symbol     string
	side       string
	leverage   int
	stopLoss   decimal.Decimal
	takeProfit decimal.Decimal
}

func openPlanFromPosition(open tradingdomain.OpenPosition) openOrderPlan {
	return openOrderPlan{
		symbol: open.Symbol(), side: open.Side().String(), leverage: open.Leverage(),
		stopLoss: open.StopLoss(), takeProfit: open.TakeProfit(),
	}
}

// planFromRecordPrices 从浮点决策记录恢复保护价，属于持久化边界的既有精度。
// 旧调用点允许只填触发价的测试桩；生产提议已在构造器校验保护价格为正。
func planFromRecordPrices(symbol, side string, leverage int, stopLoss, takeProfit float64) openOrderPlan {
	stop, profit := decimal.NewFromFloat(stopLoss), decimal.NewFromFloat(takeProfit)
	if !stop.IsPositive() {
		stop = decimal.NewFromInt(1)
	}
	if !profit.IsPositive() {
		profit = decimal.NewFromInt(1)
	}
	return openOrderPlan{symbol: symbol, side: side, leverage: leverage, stopLoss: stop, takeProfit: profit}
}

// 需要连续多次新鲜快照才能认定已确认的仓位已关闭，
// 使读取滞后不会丢弃仍未撤销的保护单。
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

// submitOpenPosition 是类型化生产路径。
func (at *AutoTrader) submitOpenPosition(open tradingdomain.OpenPosition, action *store.DecisionAction) error {
	quantity, err := quantityFromRecord(action.Quantity)
	if err != nil {
		return err
	}
	return at.submitOpenPositionContext(context.Background(), open, action, quantity)
}

// quantityFromRecord 从浮点决策记录恢复数量，属于持久化边界的既有精度。
func quantityFromRecord(value float64) (tradingdomain.Quantity, error) {
	return tradingdomain.NewQuantity(decimal.NewFromFloat(value))
}

func (at *AutoTrader) submitOpenPositionContext(ctx context.Context, open tradingdomain.OpenPosition, action *store.DecisionAction, quantity tradingdomain.Quantity) error {
	if quantity.IsZero() {
		return fmt.Errorf("invalid open quantity %s", quantity)
	}
	key := tradingdomain.DeriveIdempotencyKey("open", at.id, strconv.Itoa(at.cycleNumber+1), open.Symbol(), open.Side().String())
	intent, err := tradingdomain.NewMarketOpenIntent(at.executionVenueName(), open.Symbol(), key.String(), open.Side(), quantity, open.Leverage())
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
	report, submitErr := at.submitOrder(ctx, intent)
	return at.handleOpenReportLocked(ctx, report, plan, action, submitErr)
}

// handleOpenReportLocked 要求调用方持有 at.openMu。
func (at *AutoTrader) handleOpenReportLocked(ctx context.Context, report tradingdomain.OrderReport, plan openOrderPlan, action *store.DecisionAction, submitErr error) error {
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
			plan: plan, action: snapshot, lastReport: report,
		}
		if submitErr != nil {
			return fmt.Errorf("open for %s awaiting confirmation: %w", plan.symbol, submitErr)
		}
		return fmt.Errorf("open for %s awaiting confirmation", plan.symbol)
	}
	terminalFill := report.IsTerminal() && report.HasFill()
	if (submitErr == nil && (report.HasFill() || report.State == tradingdomain.OrderFilled)) || (submitErr != nil && terminalFill) {
		if finalErr := at.finishOpenReportContext(ctx, report, plan, action); finalErr != nil {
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

// submitOpen 是供旧单元测试和领域模型前调用点使用的
// 兼容垫片。新代码必须提交经校验的 OpenPosition。
func (at *AutoTrader) submitOpen(d *kernel.Decision, action *store.DecisionAction, side string) error {
	plan := planFromRecordPrices(d.Symbol, side, d.Leverage, d.StopLoss, d.TakeProfit)
	return at.submitOpenPlan(plan, action)
}

func (at *AutoTrader) submitOpenPlan(plan openOrderPlan, action *store.DecisionAction) error {
	at.openMu.Lock()
	defer at.openMu.Unlock()
	for symbol := range at.pendingOpens {
		if sameTradingSymbol(symbol, plan.symbol) {
			return fmt.Errorf("open for %s still awaiting confirmation", symbol)
		}
	}
	quantity, err := tradingdomain.NewQuantity(decimal.NewFromFloat(action.Quantity))
	if err != nil || quantity.IsZero() {
		return fmt.Errorf("invalid open quantity %.12f", action.Quantity)
	}
	side := tradingdomain.PositionLong
	if plan.side == "short" {
		side = tradingdomain.PositionShort
	}
	// 旧测试垫片没有携带杠杆时沿用交易所默认值 1；生产路径由 OpenPosition 保证杠杆为正。
	leverage := plan.leverage
	if leverage <= 0 {
		leverage = 1
	}
	key := tradingdomain.DeriveIdempotencyKey("open", at.id, strconv.Itoa(at.cycleNumber+1), plan.symbol, plan.side)
	intent, err := tradingdomain.NewMarketOpenIntent(at.executionVenueName(), plan.symbol, key.String(), side, quantity, leverage)
	if err != nil {
		return err
	}
	report, submitErr := at.submitOrder(context.Background(), intent)
	return at.handleOpenReportLocked(context.Background(), report, plan, action, submitErr)
}

// 在任何模型调用前运行。只有终态 IOC 报告才能确定最终风险敞口，
// 包括带有非零累计成交量的已撤销订单。
func (at *AutoTrader) reconcilePendingOpens() {
	at.reconcilePendingOpensContext(context.Background())
}

func (at *AutoTrader) reconcilePendingOpensContext(ctx context.Context) {
	at.openMu.Lock()
	defer at.openMu.Unlock()
	for symbol, p := range at.pendingOpens {
		if p.index == 0 && p.orderID == "" {
			if err := at.retryProtectionContext(ctx, &p); err != nil {
				at.pendingOpens[symbol] = p
				logger.Errorf("仓位 %s 未受保护：%v", symbol, err)
			} else {
				delete(at.pendingOpens, symbol)
			}
			continue
		}
		instrument, instrumentErr := tradingdomain.NewInstrumentID(at.executionVenueName(), p.plan.symbol)
		if instrumentErr != nil {
			continue
		}
		var report tradingdomain.OrderReport
		var err error
		reference := tradingdomain.OrderReference{VenueOrderID: p.orderID, ClientOrderIndex: p.index}
		report, err = at.executionVenue().ResolveOrder(ctx, instrument, reference)
		if err != nil {
			logger.Warnf("开仓 %s 的订单引用仍未确认：%v", p.plan.symbol, err)
			continue
		}
		if p.index > 0 && (report.ClientOrderIndex != p.index || report.VenueOrderID == "") {
			logger.Warnf("开仓 %s 订单未确认", p.plan.symbol)
			continue
		}
		if p.index == 0 && report.VenueOrderID != p.orderID {
			logger.Warnf("开仓 %s 订单 %s 返回了不同的订单 %q", p.plan.symbol, p.orderID, report.VenueOrderID)
			continue
		}
		if p.lastReport.State != "" || p.lastReport.Instrument.Venue != "" {
			merged, mergeErr := tradingdomain.ApplyOrderReport(p.lastReport, report)
			if mergeErr != nil {
				logger.Warnf("开仓 %s 订单状态无效：%v", p.plan.symbol, mergeErr)
				continue
			}
			report = merged
			p.lastReport = merged
		}
		if !report.IsTerminal() {
			at.pendingOpens[symbol] = p
			continue
		}
		qty := report.FilledQuantity.Decimal()
		requested := report.RequestedQuantity.Decimal()
		if !requested.IsPositive() {
			requested = decimal.NewFromFloat(p.action.Quantity)
		}
		if report.State == tradingdomain.OrderFilled && !qty.IsPositive() {
			qty = requested
		}
		if qty.IsNegative() || qty.GreaterThan(requested) || (qty.IsZero() && report.State == tradingdomain.OrderFilled) {
			logger.Warnf("开仓 %s 订单 %s 的终态成交量 %s 无效", p.plan.symbol, report.VenueOrderID, qty)
			continue
		}
		if qty.IsPositive() {
			if err := at.finishOpenReportContext(ctx, report, p.plan, &p.action); err != nil {
				logger.Errorf("完成开仓 %s 处理失败：%v", p.plan.symbol, err)
				continue
			}
		}
		delete(at.pendingOpens, symbol)
	}
}

// finishOpen 将已确认的开仓回执纳入保护单流程。
func (at *AutoTrader) finishOpen(report tradingdomain.OrderReport, decision *kernel.Decision, actionRecord *store.DecisionAction, side string) error {
	plan := planFromRecordPrices(decision.Symbol, side, decision.Leverage, decision.StopLoss, decision.TakeProfit)
	if report.Instrument.Venue == "" {
		if instrument, err := tradingdomain.NewInstrumentID(at.executionVenueName(), plan.symbol); err == nil {
			report.Instrument = instrument
		}
	}
	if report.Effect == "" {
		report.Effect = tradingdomain.EffectOpen
	}
	if report.PositionSide == "" {
		if strings.EqualFold(side, "short") {
			report.PositionSide = tradingdomain.PositionShort
		} else {
			report.PositionSide = tradingdomain.PositionLong
		}
	}
	if report.State == "" {
		report.State = tradingdomain.OrderUnknown
	}
	if report.RequestedQuantity.IsZero() && actionRecord.Quantity > 0 {
		if quantity, err := tradingdomain.NewQuantity(decimal.NewFromFloat(actionRecord.Quantity)); err == nil {
			report.RequestedQuantity = quantity
		}
	}
	if report.ObservedAt.IsZero() {
		report.ObservedAt = time.Now().UTC()
	}
	return at.finishOpenReportContext(context.Background(), report, plan, actionRecord)
}

// 部分成交的 IOC 没有仍在挂单的剩余部分。只保护实际敞口。
func (at *AutoTrader) finishOpenReportContext(ctx context.Context, report tradingdomain.OrderReport, plan openOrderPlan, actionRecord *store.DecisionAction) error {
	if report.FilledQuantity.Decimal().IsPositive() {
		actionRecord.Quantity = report.FilledQuantity.Decimal().InexactFloat64()
	}
	if report.AverageFillPrice.IsPositive() {
		actionRecord.Price = report.AverageFillPrice.Decimal().InexactFloat64()
	}
	if id, err := strconv.ParseInt(report.VenueOrderID, 10, 64); err == nil {
		actionRecord.OrderID = id
	}
	quantity := actionRecord.Quantity
	logger.Infof("已开仓 %s，订单 %s，状态 %s，数量 %.8f", plan.side, report.VenueOrderID, report.State, quantity)
	at.recordAndConfirmReportContext(ctx, report, plan.symbol, "open_"+plan.side, quantity, actionRecord.Price, plan.leverage, 0)
	at.positionFirstSeenTime[plan.symbol+"_"+plan.side] = time.Now().UnixMilli()
	p := pendingOpen{plan: plan, action: *actionRecord, lastReport: report, clientOrderID: report.ClientOrderID}
	if err := at.placeProtectionContext(ctx, &p); err != nil {
		if at.pendingOpens == nil {
			at.pendingOpens = make(map[string]pendingOpen)
		}
		at.pendingOpens[plan.symbol] = p
		return fmt.Errorf("position opened, protection incomplete: %w", err)
	}
	return nil
}

// protectionCoverage 统计本进程内已建立完整保护（止损+止盈）的仓位数量
// 与被跟踪的待开仓数量。
// 注意：只反映本进程跟踪到的仓位，进程重启后历史仓位不在统计内。
func (at *AutoTrader) protectionCoverage() (protected int, tracked int) {
	at.openMu.Lock()
	defer at.openMu.Unlock()
	for _, p := range at.pendingOpens {
		tracked++
		if p.stop.done && p.profit.done {
			protected++
		}
	}
	return protected, tracked
}

type protectionLeg struct {
	done   bool
	index  int64
	report tradingdomain.OrderReport
}

func (at *AutoTrader) retryProtection(p *pendingOpen) error {
	return at.retryProtectionContext(context.Background(), p)
}

func (at *AutoTrader) retryProtectionContext(ctx context.Context, p *pendingOpen) error {
	positions, err := at.executionVenue().Positions(ctx)
	if err != nil {
		return err
	}
	for _, pos := range positions {
		if !sameTradingSymbol(pos.Instrument.Symbol, p.plan.symbol) || !strings.EqualFold(pos.Side.String(), p.plan.side) {
			continue
		}
		if pos.Quantity.IsZero() {
			continue
		}
		p.missingChecks = 0
		p.action.Quantity = min(p.action.Quantity, pos.Quantity.Decimal().InexactFloat64())
		return at.placeProtectionContext(ctx, p)
	}
	p.missingChecks++
	if p.missingChecks < protectionAbsentChecks {
		return fmt.Errorf("protection position not observed yet (%d/%d fresh snapshots)", p.missingChecks, protectionAbsentChecks)
	}
	return nil
}

func (at *AutoTrader) placeProtection(p *pendingOpen) error {
	return at.placeProtectionContext(context.Background(), p)
}

func (at *AutoTrader) placeProtectionContext(ctx context.Context, p *pendingOpen) error {
	instrument, err := tradingdomain.NewInstrumentID(at.executionVenueName(), p.plan.symbol)
	if err != nil {
		return err
	}
	positionSide := tradingdomain.PositionLong
	if strings.EqualFold(p.plan.side, "short") {
		positionSide = tradingdomain.PositionShort
	}
	quantity, err := quantityFromRecord(p.action.Quantity)
	if err != nil || quantity.IsZero() {
		return fmt.Errorf("invalid protection quantity %.12f", p.action.Quantity)
	}
	ensure := func(leg *protectionLeg, kind tradingdomain.ProtectionKind, triggerPrice decimal.Decimal) error {
		if leg.done {
			return nil
		}
		if leg.index > 0 {
			reference, err := tradingdomain.NewClientIndexReference(leg.index)
			if err != nil {
				return err
			}
			report, err := at.executionVenue().ResolveOrder(ctx, instrument, reference)
			if err != nil {
				return err
			}
			if report.ClientOrderIndex != leg.index || report.VenueOrderID == "" {
				return errors.New("protection order unconfirmed")
			}
			if leg.report.State != "" {
				report, err = tradingdomain.ApplyOrderReport(leg.report, report)
				if err != nil {
					return err
				}
			}
			leg.report = report
			switch report.State {
			case tradingdomain.OrderOpen, tradingdomain.OrderPartiallyFilled, tradingdomain.OrderFilled:
				leg.done = true
				return nil
			case tradingdomain.OrderCanceled, tradingdomain.OrderRejected, tradingdomain.OrderExpired:
				leg.index = 0
				leg.report = tradingdomain.OrderReport{}
			default:
				return errors.New("unknown protection order status")
			}
		}
		trigger, err := tradingdomain.NewPrice(triggerPrice)
		if err != nil {
			return err
		}
		key := tradingdomain.DeriveIdempotencyKey("protect", p.clientOrderID.String(), string(kind), p.plan.symbol)
		intent, err := tradingdomain.NewProtectionIntent(at.executionVenueName(), p.plan.symbol, key.String(), positionSide, kind, quantity, trigger)
		if err != nil {
			return err
		}
		manager := at.protectionCapability()
		if manager == nil {
			logger.Warnf("⚠️ [能力限制] %s 不支持交易所侧保护单，%s 将依赖本地风险监控", at.exchange, p.plan.symbol)
			leg.done = true
			return nil
		}
		report, err := manager.SubmitProtection(ctx, intent)
		if report.ClientOrderID != "" || report.VenueOrderID != "" || report.ClientOrderIndex > 0 {
			leg.report = report
			leg.index = report.ClientOrderIndex

		}
		if err != nil {
			if errors.Is(err, tradingdomain.ErrUnsupportedCapability) || errors.Is(err, tradingdomain.ErrProtectionUnsupported) {
				leg.done = true
				return nil
			}
			var pending interface{ PendingClientIndex() int64 }
			if errors.As(err, &pending) && leg.index == 0 {
				leg.index = pending.PendingClientIndex()
			}
			return err
		}
		leg.done = true
		return nil
	}
	stopErr := ensure(&p.stop, tradingdomain.ProtectionStopLoss, p.plan.stopLoss)
	profitErr := ensure(&p.profit, tradingdomain.ProtectionTakeProfit, p.plan.takeProfit)
	return errors.Join(stopErr, profitErr)
}

func (at *AutoTrader) executeCloseWithRecord(close tradingdomain.ClosePosition, actionRecord *store.DecisionAction) error {
	return at.executeCloseWithRecordContext(context.Background(), close, actionRecord)
}

func (at *AutoTrader) executeCloseWithRecordContext(ctx context.Context, close tradingdomain.ClosePosition, actionRecord *store.DecisionAction) error {
	logger.Infof("  🔄 平仓 %s：%s", close.Side(), close.Symbol())
	marketData, err := market.GetWithExchangeContext(ctx, close.Symbol(), at.exchange)
	if err != nil {
		return fmt.Errorf("failed to get market data for %s: %w", close.Symbol(), err)
	}
	actionRecord.Price = marketData.CurrentPrice
	normalizedSymbol := market.Normalize(close.Symbol())
	sideUpper := strings.ToUpper(close.Side().String())
	var entryPrice, quantity float64
	var quantityRaw decimal.Decimal
	if at.store != nil {
		if openPos, err := at.store.Position().GetOpenPositionBySymbol(at.id, normalizedSymbol, sideUpper); err == nil && openPos != nil {
			quantity = openPos.Quantity
			entryPrice = openPos.EntryPrice
			quantityRaw = decimal.NewFromFloat(quantity)
			logger.Infof("  📊 使用本地仓位数据：qty=%.8f，entry=%.2f", quantity, entryPrice)
		}
	}
	if quantity == 0 {
		positions, err := at.executionVenue().Positions(ctx)
		if err != nil {
			return fmt.Errorf("failed to get positions: %w", err)
		}
		for _, pos := range positions {
			if sameTradingSymbol(pos.Instrument.Symbol, close.Symbol()) && pos.Side == close.Side() {
				entryPrice = pos.EntryPrice.Decimal().InexactFloat64()
				quantity = pos.Quantity.Decimal().InexactFloat64()
				quantityRaw = pos.Quantity.Decimal()
				break
			}
		}
		logger.Infof("  📊 使用交易所仓位数据：qty=%.8f，entry=%.2f", quantity, entryPrice)
	}
	quantityDec := quantityRaw
	if quantityDec.IsNegative() {
		quantityDec = quantityDec.Abs()
	}
	closeQty, err := tradingdomain.NewQuantity(quantityDec)
	if err != nil {
		return err
	}
	key := tradingdomain.DeriveIdempotencyKey("close", at.id, strconv.Itoa(at.cycleNumber+1), close.Symbol(), close.Side().String())
	intent, err := tradingdomain.NewMarketCloseIntent(at.executionVenueName(), close.Symbol(), key.String(), close.Side(), closeQty)
	if err != nil {
		return err
	}
	report, submitErr := at.submitOrder(ctx, intent)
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
		at.recordAndConfirmReportContext(ctx, report, close.Symbol(), "close_"+close.Side().String(), actualQuantity, actualPrice, 0, entryPrice)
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
	logger.Infof("  ✓ 仓位已成功平仓")
	return nil
}

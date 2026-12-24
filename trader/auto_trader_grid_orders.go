package trader

import (
	"context"
	"errors"
	"fmt"
	"math"
	griddomain "nofx/domain/grid"
	tradingdomain "nofx/domain/trading"
	"nofx/kernel"
	"nofx/logger"
	"strings"

	"github.com/shopspring/decimal"
)

// ============================================================================
// 网格订单下单与管理
// ============================================================================

// 裸永续合约代码可能代表任一定价币。关闭仓位时，绝不能将
// 两个明确不同的计价币种视为等价。
func sameTradingSymbol(a, b string) bool {
	split := func(symbol string) (string, string) {
		symbol = strings.ToUpper(strings.TrimSpace(symbol))
		symbol = strings.TrimSuffix(strings.TrimSuffix(symbol, "-PERP"), "-SWAP")
		for _, quote := range []string{"USDT", "USDC"} {
			if len(symbol) > len(quote) && strings.HasSuffix(symbol, quote) {
				return strings.TrimRight(strings.TrimSuffix(symbol, quote), "-_/"), quote
			}
		}
		return symbol, ""
	}
	x, q := split(a)
	y, r := split(b)
	return x != "" && x == y && (q == r || q == "" || r == "")
}

func (at *AutoTrader) freshPositions() ([]tradingdomain.PositionSnapshot, error) {
	return at.executionVenue().Positions(context.Background())
}

func (at *AutoTrader) gridPositionsContext(ctx context.Context, symbol string) ([]tradingdomain.PositionSnapshot, error) {
	positions, err := at.executionVenue().Positions(ctx)
	if err != nil {
		return nil, fmt.Errorf("query grid positions: %w", err)
	}
	matched := make([]tradingdomain.PositionSnapshot, 0, len(positions))
	for _, pos := range positions {
		sym := pos.Instrument.Symbol
		if strings.TrimSpace(sym) == "" {
			return nil, errors.New("missing position symbol")
		}
		if !sameTradingSymbol(sym, symbol) {
			continue
		}
		if !pos.Quantity.IsZero() {
			matched = append(matched, pos)
		}
	}
	return matched, nil
}

func exposureSide(side griddomain.Side) int {
	if side == griddomain.SideSell {
		return 1
	}
	return 0
}

// 比较数量而非名义价值：价格变化不是成交证据。
func (at *AutoTrader) gridExposureContext(ctx context.Context, symbol string) (sizes [2]float64, mark float64, err error) {
	positions, err := at.gridPositionsContext(ctx, symbol)
	if err != nil {
		return sizes, 0, err
	}
	for _, pos := range positions {
		size := pos.Quantity.Decimal().InexactFloat64()
		price := pos.MarkPrice.Decimal().InexactFloat64()
		if price <= 0 {
			price = pos.EntryPrice.Decimal().InexactFloat64()
		}
		if !(price > 0) || math.IsInf(price, 0) || math.IsNaN(price) {
			return sizes, 0, fmt.Errorf("invalid position price for %s", symbol)
		}
		sizes[exposureSide(griddomain.ParseSide(pos.Side.String()))] += math.Abs(size)
		mark = max(mark, price)
	}
	return sizes, mark, nil
}

// 仅在连续多次新鲜读取后才信任较低的交易所数量。这
// 限制临时读取滞后的保护时长，又不会永久占用已平仓位。
const exposureFreshConfirmations = 3

func (g *GridState) exposureLocked(sizes [2]float64, mark, price float64) float64 {
	var exposure float64
	for i, size := range sizes {
		if g.awaitingSnapshot[i] && math.Nextafter(size, math.Inf(1)) < g.exposureFloor[i] {
			g.exposureStaleChecks[i]++
			if g.exposureStaleChecks[i] < exposureFreshConfirmations {
				exposure += (g.exposureFloor[i] - size) * max(mark, price)
			} else {
				g.exposureFloor[i] = size
				g.awaitingSnapshot[i] = false
				g.exposureStaleChecks[i] = 0
			}
		} else {
			g.exposureFloor[i] = size
			g.awaitingSnapshot[i] = false
			g.exposureStaleChecks[i] = 0
		}
		exposure += size * mark
	}
	return exposure
}

// 调用方在预算检查和数量预留期间始终持有 g.mu。
func (g *GridState) pendingValueLocked() float64 {
	var pending float64
	for _, l := range g.Levels {
		if l.HasWorkingEntry() {
			price := l.OrderPrice
			if price <= 0 {
				price = l.Price
			}
			pending += l.OrderQuantity * price
		}
	}
	return pending
}

func (at *AutoTrader) reserveGridBudget(d *kernel.Decision, quantity float64) error {
	return at.reserveGridBudgetContext(context.Background(), d, quantity)
}

func (at *AutoTrader) reserveGridBudgetContext(ctx context.Context, d *kernel.Decision, quantity float64) error {
	cfg := at.config.StrategyConfig.GridConfig
	if !sameTradingSymbol(cfg.Symbol, d.Symbol) || !(quantity > 0) || !(d.Price > 0) || math.IsInf(quantity*d.Price, 0) {
		return errors.New("invalid grid order symbol, quantity or price")
	}
	g := at.gridState
	g.mu.RLock()
	version := g.entryFillVersion
	g.mu.RUnlock()
	sizes, mark, err := at.gridExposureContext(ctx, cfg.Symbol)
	if err != nil {
		return err
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if version != g.entryFillVersion {
		return errors.New("grid filled during position query, recheck exposure before placing order")
	}
	if g.IsPaused || d.LevelIndex >= len(g.Levels) || g.Levels[d.LevelIndex].State != griddomain.LevelSubmitting {
		return errors.New("grid submission no longer active")
	}
	limit := cfg.TotalInvestment * float64(cfg.Leverage)
	total := g.exposureLocked(sizes, mark, d.Price) + g.pendingValueLocked() + quantity*d.Price
	if !(total <= limit) {
		return fmt.Errorf("total position value $%.2f would exceed limit $%.2f", total, limit)
	}
	g.Levels[d.LevelIndex].OrderQuantity = quantity
	return nil
}

// placeGridLimitOrder 为网格交易下限价单
func (at *AutoTrader) placeGridLimitOrder(d *kernel.Decision, side string) error {
	return at.placeGridLimitOrderContext(context.Background(), d, side)
}

func (at *AutoTrader) placeGridLimitOrderContext(ctx context.Context, d *kernel.Decision, side string) error {
	g := at.gridState
	g.mu.Lock()
	if d.LevelIndex < 0 || d.LevelIndex >= len(g.Levels) {
		g.mu.Unlock()
		return fmt.Errorf("invalid grid level %d", d.LevelIndex)
	}
	previous := g.Levels[d.LevelIndex]
	if previous.HasWorkingEntry() || previous.PositionSize != 0 || previous.CloseClientIndex != 0 || previous.CloseOrderID != "" {
		g.mu.Unlock()
		return fmt.Errorf("grid level %d unavailable for new entry", d.LevelIndex)
	}
	reservedState, err := griddomain.Transition(previous.State, griddomain.EventReserve)
	if err != nil {
		g.mu.Unlock()
		return err
	}
	// 在任何网络调用前预留。被拒绝时释放原始价位；
	// 确认结果不明确时必须保持预留，直到对账完成。
	reserved := true
	g.Levels[d.LevelIndex].State = reservedState
	g.Levels[d.LevelIndex].OrderPrice = d.Price
	g.mu.Unlock()
	defer func() {
		if !reserved {
			return
		}
		g.mu.Lock()
		defer g.mu.Unlock()
		if d.LevelIndex < len(g.Levels) && g.Levels[d.LevelIndex].State == griddomain.LevelSubmitting {
			g.Levels[d.LevelIndex] = previous
		}
	}()

	gridConfig := at.config.StrategyConfig.GridConfig

	// 关键：校验并限制数量，防止仓位过大
	// 这可防止 AI 计算错误或杠杆配置错误
	quantity := d.Quantity
	if d.Price > 0 && gridConfig.TotalInvestment > 0 {
		// 计算每个网格价位的最大允许仓位价值
		// 每个价位按比例分配总投入
		maxMarginPerLevel := gridConfig.TotalInvestment / float64(gridConfig.GridCount)
		maxPositionValuePerLevel := maxMarginPerLevel * float64(gridConfig.Leverage)
		maxQuantityPerLevel := maxPositionValuePerLevel / d.Price

		levelAllocatedUSD := previous.AllocatedUSD

		// 如可用则使用价位专用分配
		if levelAllocatedUSD > 0 {
			levelMaxPositionValue := levelAllocatedUSD * float64(gridConfig.Leverage)
			levelMaxQuantity := levelMaxPositionValue / d.Price
			if levelMaxQuantity < maxQuantityPerLevel {
				maxQuantityPerLevel = levelMaxQuantity
			}
		}

		// 如果数量超过最大允许值则限制
		if quantity > maxQuantityPerLevel {
			logger.Warnf("[Grid] 数量 %.4f 超过最大允许值 %.4f（position_value $%.2f > max $%.2f），已限制数量",
				quantity, maxQuantityPerLevel, quantity*d.Price, maxPositionValuePerLevel)
			quantity = maxQuantityPerLevel
		}

		// 安全检查：确保仓位价值合理（绝对上限为预期最大值的 2 倍）
		positionValue := quantity * d.Price
		absoluteMaxValue := gridConfig.TotalInvestment * float64(gridConfig.Leverage) * 2 // 2x 安全余量
		if positionValue > absoluteMaxValue {
			logger.Errorf("[Grid] 严重：仓位价值 $%.2f 超过绝对上限 $%.2f！拒绝订单。",
				positionValue, absoluteMaxValue)
			return fmt.Errorf("position value $%.2f exceeds safety limit $%.2f", positionValue, absoluteMaxValue)
		}
	}

	if err := at.reserveGridBudgetContext(ctx, d, quantity); err != nil {
		return err
	}

	instrument, err := at.instrument(d.Symbol)
	if err != nil {
		return err
	}
	quantityValue, err := tradingdomain.NewQuantity(decimal.NewFromFloat(quantity))
	if err != nil {
		return err
	}
	priceValue, err := tradingdomain.NewPrice(decimal.NewFromFloat(d.Price))
	if err != nil {
		return err
	}
	orderSide := tradingdomain.OrderBuy
	positionSide := tradingdomain.PositionLong
	if strings.EqualFold(side, "SELL") {
		orderSide = tradingdomain.OrderSell
		positionSide = tradingdomain.PositionShort
	}
	key := tradingdomain.DeriveIdempotencyKey("grid", at.id, d.Symbol, strings.ToUpper(side), fmt.Sprintf("%d", d.LevelIndex), fmt.Sprintf("%d", at.cycleNumber+1), fmt.Sprintf("%.12g", d.Price))
	intent := tradingdomain.OrderIntent{
		ClientOrderID: key, Instrument: instrument, Effect: tradingdomain.EffectOpen,
		PositionSide: positionSide, Side: orderSide, Type: tradingdomain.OrderTypeLimit,
		TimeInForce: tradingdomain.TimeInForceGTC, Quantity: quantityValue,
		Leverage: gridConfig.Leverage, Price: priceValue, PostOnly: gridConfig.UseMakerOnly,
	}
	report, err := at.submitOrder(ctx, intent)
	uncertain := err != nil && report.State == tradingdomain.OrderPendingConfirmation && report.ClientOrderIndex > 0
	if err != nil && !uncertain {
		return fmt.Errorf("failed to place limit order: %w", err)
	}
	if report.RequestedQuantity.IsZero() {
		report.RequestedQuantity = quantityValue
	}
	g.mu.Lock()
	reserved = false
	level := &g.Levels[d.LevelIndex]
	if report.LimitPrice.IsPositive() {
		level.OrderPrice = report.LimitPrice.Decimal().InexactFloat64()
	}
	level.Side = griddomain.ParseSide(side)
	level.OrderID = report.VenueOrderID
	level.ClientOrderIndex = report.ClientOrderIndex
	level.OrderQuantity = report.RequestedQuantity.Decimal().InexactFloat64()
	level.PositionSize = 0
	level.PositionEntry = 0
	if uncertain {
		level.State, _ = griddomain.Transition(griddomain.LevelSubmitting, griddomain.EventSubmissionUnknown)
		g.mu.Unlock()
		if err != nil {
			return fmt.Errorf("grid entry awaiting confirmation: %w", err)
		}
		return fmt.Errorf("grid entry awaiting confirmation")
	}
	level.State, _ = griddomain.Transition(griddomain.LevelSubmitting, griddomain.EventSubmissionAccepted)
	if g.OrderBook == nil {
		g.OrderBook = make(map[string]int)
	}
	g.OrderBook[report.VenueOrderID] = d.LevelIndex
	g.applyGridFill(level, &report)
	g.mu.Unlock()
	logger.Infof("[Grid] %s %s 数量=%.8f，层级=%d，订单=%s，状态=%s", side, d.Symbol, level.OrderQuantity, d.LevelIndex, report.VenueOrderID, report.State)
	return nil
}

// cancelGridOrder 撤销指定网格订单
func (at *AutoTrader) cancelGridOrder(d *kernel.Decision) error {
	return at.cancelGridOrderContext(context.Background(), d)
}

func (at *AutoTrader) cancelGridOrderContext(ctx context.Context, d *kernel.Decision) error {
	instrument, err := at.instrument(d.Symbol)
	if err != nil {
		return err
	}
	request, err := tradingdomain.NewCancelOrderRequest(tradingdomain.CancelSingle, instrument, d.OrderID)
	if err != nil {
		return err
	}
	if err := at.executionVenue().CancelOrders(ctx, request); err != nil {
		return fmt.Errorf("failed to cancel order: %w", err)
	}

	return at.refreshGridOrdersContext(ctx, d.OrderID, true)
}

// cancelAllGridOrders 撤销所有网格订单
func (at *AutoTrader) cancelAllGridOrders() error {
	return at.cancelAllGridOrdersContext(context.Background())
}

func (at *AutoTrader) cancelAllGridOrdersContext(ctx context.Context) error {
	gridConfig := at.config.StrategyConfig.GridConfig
	instrument, err := at.instrument(gridConfig.Symbol)
	if err != nil {
		return err
	}
	request, err := tradingdomain.NewCancelOrderRequest(tradingdomain.CancelAll, instrument, "")
	if err != nil {
		return err
	}
	if err := at.executionVenue().CancelOrders(ctx, request); err != nil {
		return fmt.Errorf("failed to cancel all orders: %w", err)
	}

	return at.refreshGridOrdersContext(ctx, "", true)
}

// pauseGrid 暂停网格交易
func (at *AutoTrader) pauseGrid(reason string) error {
	return at.pauseGridContext(context.Background(), reason)
}

func (at *AutoTrader) pauseGridContext(ctx context.Context, reason string) error {
	err := at.cancelAllGridOrdersContext(ctx)

	at.gridState.mu.Lock()
	at.gridState.IsPaused = true
	at.gridState.mu.Unlock()

	logger.Infof("[Grid] 已暂停：%s", reason)
	return err
}

// resumeGrid 恢复网格交易
func (at *AutoTrader) resumeGrid() error {
	at.gridState.mu.Lock()
	at.gridState.IsPaused = false
	at.gridState.mu.Unlock()

	logger.Infof("[Grid] 已恢复")
	return nil
}

// adjustGrid 调整网格参数
func (at *AutoTrader) adjustGrid(d *kernel.Decision) error {
	return at.adjustGridContext(context.Background(), d)
}

func (at *AutoTrader) adjustGridContext(ctx context.Context, d *kernel.Decision) error {
	// 先撤销现有订单
	if err := at.cancelAllGridOrdersContext(ctx); err != nil {
		return err
	}

	gridConfig := at.config.StrategyConfig.GridConfig

	// 获取当前价格
	price, err := at.marketPrice(ctx, gridConfig.Symbol)
	if err != nil {
		return fmt.Errorf("failed to get market price: %w", err)
	}

	// 重新初始化网格价位
	at.gridState.mu.Lock()
	at.rebuildGridLevelsLocked(price, gridConfig)
	at.gridState.mu.Unlock()

	logger.Infof("[Grid] 已围绕价格 $%.2f 调整网格边界", price)
	return nil
}

// syncGridState 将网格状态与交易所同步
func (at *AutoTrader) syncGridState() {
	at.syncGridStateContext(context.Background())
}

func (at *AutoTrader) syncGridStateContext(ctx context.Context) {
	if err := at.refreshGridOrdersContext(ctx, "", false); err != nil {
		logger.Warnf("[网格] %v", err)
	}
	// 检查止损
	at.checkAndExecuteStopLossContext(ctx)
}

// 即使某个平仓分支失败也要尝试每个分支。仅凭确认
// 不能证明账户已空仓。
func (at *AutoTrader) closeAllPositions() error {
	return at.closeAllPositionsContext(context.Background())
}

func (at *AutoTrader) closeAllPositionsContext(ctx context.Context) error {
	symbol := at.config.StrategyConfig.GridConfig.Symbol
	positions, err := at.gridPositionsContext(ctx, symbol)
	if err != nil {
		return err
	}
	var failures []error
	for _, pos := range positions {
		side := pos.Side.String()
		err = at.submitGridClose(ctx, symbol, side, pos.Quantity.Decimal().InexactFloat64())
		if err != nil {
			failures = append(failures, fmt.Errorf("close %s %s: %w", symbol, side, err))
		}
	}
	remaining, err := at.gridPositionsContext(ctx, symbol)
	if err != nil {
		failures = append(failures, err)
	} else if len(remaining) > 0 {
		failures = append(failures, fmt.Errorf("%s still has %d open positions", symbol, len(remaining)))
	} else if at.gridState != nil {
		g := at.gridState
		g.mu.Lock()
		g.exposureFloor = [2]float64{}
		g.awaitingSnapshot = [2]bool{}
		g.exposureStaleChecks = [2]int{}
		for i := range g.Levels {
			l := &g.Levels[i]
			if l.State == griddomain.LevelFilled {
				l.State, _ = griddomain.Transition(l.State, griddomain.EventStopTriggered)
				l.PositionSize = 0
				l.UnrealizedPnL = 0
				l.CloseOrderID = ""
				l.CloseClientIndex = 0
			}
		}
		g.mu.Unlock()
	}
	return errors.Join(failures...)
}

// checkAndExecuteStopLoss 检查是否有已成交价位触发止损并平仓
func (at *AutoTrader) checkAndExecuteStopLoss() {
	at.checkAndExecuteStopLossContext(context.Background())
}

func (at *AutoTrader) checkAndExecuteStopLossContext(ctx context.Context) {
	cfg := at.config.StrategyConfig.GridConfig
	var price float64
	var priceChecked bool
	g := at.gridState
	g.mu.RLock()
	levels := append([]kernel.GridLevelInfo(nil), g.Levels...)
	g.mu.RUnlock()
	for i, l := range levels {
		if (l.State != griddomain.LevelFilled && l.State != griddomain.LevelPending) || l.PositionSize <= 0 {
			continue
		}
		if l.CloseClientIndex != 0 || l.CloseOrderID != "" {
			// 对原订单对账；超时时绝不重复下止损单。
			order, err := at.gridOrderStatusContext(ctx, cfg.Symbol, kernel.GridLevelInfo{OrderID: l.CloseOrderID, ClientOrderIndex: l.CloseClientIndex})
			if err != nil || order == nil || (l.CloseOrderID != "" && order.VenueOrderID != l.CloseOrderID) || (l.CloseClientIndex != 0 && order.ClientOrderIndex != l.CloseClientIndex) {
				continue
			}
			if !order.IsTerminal() {
				continue
			}
			g.mu.Lock()
			if i < len(g.Levels) && g.Levels[i].CloseClientIndex == l.CloseClientIndex && g.Levels[i].CloseOrderID == l.CloseOrderID {
				level := &g.Levels[i]
				qty := order.FilledQuantity.Decimal().InexactFloat64()
				if order.State == tradingdomain.OrderFilled && qty == 0 {
					g.mu.Unlock()
					continue
				}
				if qty >= 0 && qty <= math.Nextafter(level.PositionSize, math.Inf(1)) {
					level.CloseClientIndex = 0
					level.CloseOrderID = ""
					g.recordGridExit(level, qty, order.AverageFillPrice.Decimal().InexactFloat64(), level.PositionEntry)
				}
			}
			g.mu.Unlock()
			continue
		}
		if cfg.StopLossPct <= 0 || l.PositionEntry <= 0 {
			continue
		}
		if !priceChecked {
			priceChecked = true
			current, err := at.marketPrice(ctx, cfg.Symbol)
			if err != nil || !(current > 0) || math.IsInf(current, 0) {
				logger.Warnf("[Grid] 止损价格不可用：%v", err)
			} else {
				price = current
			}
		}
		if price <= 0 {
			continue
		}
		loss := (l.PositionEntry - price) / l.PositionEntry * 100
		if l.Side != griddomain.SideBuy {
			loss = -loss
		}
		if loss < cfg.StopLossPct {
			continue
		}
		if l.State == griddomain.LevelPending {
			// 平掉已成交部分前先停止未成交入场单。撤销过程中它仍可能
			// 继续成交。
			if err := at.cancelGridOrderContext(ctx, &kernel.Decision{Symbol: cfg.Symbol, OrderID: l.OrderID}); err != nil {
				logger.Errorf("[Grid] 止损前无法确认撤单：%v", err)
				continue
			}
		}
		g.mu.Lock()
		if i >= len(g.Levels) || g.Levels[i].State != griddomain.LevelFilled || g.Levels[i].PositionSize <= 0 || g.Levels[i].CloseClientIndex != 0 || g.Levels[i].CloseOrderID != "" || g.Levels[i].Side != l.Side {
			g.mu.Unlock()
			continue
		}
		level := &g.Levels[i]
		attempt := uint64(0)
		if g.closeAttempts != nil {
			attempt = g.closeAttempts[i]
		}
		side := "long"
		if level.Side == griddomain.SideBuy {
			result, closeErr := at.submitGridStopCloseContext(ctx, cfg.Symbol, side, level.PositionSize, i, attempt)
			if closeErr != nil {
				logger.Errorf("[Grid] 止损价位 %d：%v", i, closeErr)
			}
			at.applyGridCloseReport(g, i, level, result, closeErr, price)
		} else {
			side = "short"
			result, closeErr := at.submitGridStopCloseContext(ctx, cfg.Symbol, side, level.PositionSize, i, attempt)
			if closeErr != nil {
				logger.Errorf("[Grid] 止损价位 %d：%v", i, closeErr)
			}
			at.applyGridCloseReport(g, i, level, result, closeErr, price)
		}
		g.mu.Unlock()
	}
}

// applyGridCloseReport 把一次平仓回执归约到已成交网格层级。调用方持有网格锁。
func (at *AutoTrader) applyGridCloseReport(g *GridState, levelIndex int, level *kernel.GridLevelInfo, report tradingdomain.OrderReport, closeErr error, fallbackPrice float64) {
	index := report.ClientOrderIndex
	qty := report.FilledQuantity.Decimal().InexactFloat64()
	avg := report.AverageFillPrice.Decimal().InexactFloat64()
	switch report.State {
	case tradingdomain.OrderPendingSubmission:
		return
	case tradingdomain.OrderPendingConfirmation, tradingdomain.OrderSubmitted:
		if index > 0 {
			level.CloseClientIndex = index
		} else if report.VenueOrderID != "" {
			level.CloseOrderID = report.VenueOrderID
		}
	case tradingdomain.OrderOpen:
		level.CloseOrderID = report.VenueOrderID
	case tradingdomain.OrderPartiallyFilled:
		if index == 0 && report.VenueOrderID != "" && closeErr == nil {
			level.CloseOrderID = report.VenueOrderID
		} else {
			g.recordGridExit(level, qty, avg, fallbackPrice)
		}
	case tradingdomain.OrderUnknown:
		if strings.EqualFold(report.Reason, "NO_POSITION") {
			level.State = griddomain.LevelStopped
			level.PositionSize = 0
			return
		}
		if report.VenueOrderID != "" {
			level.CloseOrderID = report.VenueOrderID
		} else if index > 0 {
			level.CloseClientIndex = index
		} else {
			return
		}
		return
	default:
		if report.State == tradingdomain.OrderFilled && !(qty > 0) {
			if report.VenueOrderID != "" {
				level.CloseOrderID = report.VenueOrderID
			} else if index > 0 {
				level.CloseClientIndex = index
			}
		}
		g.recordGridExit(level, qty, avg, fallbackPrice)
		if !(qty > 0) && report.State != tradingdomain.OrderFilled {
			if g.closeAttempts == nil {
				g.closeAttempts = make(map[int]uint64)
			}
			g.closeAttempts[levelIndex]++
		}
	}
}

// SDK 可能在 any 中返回命名字符串类型（例如 futures.OrderStatusType）。
func normalizedOrderStatus(value any) string {
	if value == nil {
		return ""
	}
	return strings.ToUpper(strings.TrimSpace(fmt.Sprint(value)))
}

// 仅允许精确边界的相邻浮点表示。
// 绝不将明显超量成交当作舍入误差接受。
func snapGridQuantity(qty, limit float64) float64 {
	if qty > 0 && !math.IsInf(qty, 0) && qty >= math.Nextafter(limit, 0) && qty <= math.Nextafter(limit, math.Inf(1)) {
		return limit
	}
	return qty
}

// 只记录止损已确认的部分，包括带错误的部分成交 IOC。
func (g *GridState) recordGridExit(level *kernel.GridLevelInfo, qty, avg, price float64) {
	qty = snapGridQuantity(qty, level.PositionSize)
	if qty <= 0 || math.IsNaN(qty) || math.IsInf(qty, 0) || qty > level.PositionSize {
		return
	}
	if avg > 0 {
		price = avg
	}
	pnl := (price - level.PositionEntry) * qty
	if level.Side != griddomain.SideBuy {
		pnl = -pnl
	}
	i := exposureSide(level.Side)
	g.exposureFloor[i] = max(0, g.exposureFloor[i]-qty)
	g.exposureStaleChecks[i] = 0
	level.PositionSize = decimal.NewFromFloat(level.PositionSize).Sub(decimal.NewFromFloat(qty)).InexactFloat64()
	if level.PositionSize == 0 {
		level.State, _ = griddomain.Transition(level.State, griddomain.EventStopTriggered)
	}
	level.UnrealizedPnL = 0
	g.TotalTrades++
	g.DailyPnL += pnl
	g.TotalProfit += pnl
}

// applyGridFill 消耗累计数量，因此重放状态不会
// 重复计算成交。调用方持有网格锁。
func (g *GridState) applyGridFill(level *kernel.GridLevelInfo, result *tradingdomain.OrderReport) {
	total := decimal.NewFromFloat(level.PositionSize).Add(decimal.NewFromFloat(level.OrderQuantity))
	filled := snapGridQuantity(result.FilledQuantity.Decimal().InexactFloat64(), total.InexactFloat64())
	orderState := result.State
	switch orderState {
	case tradingdomain.OrderFilled:
		if filled == 0 {
			filled = total.InexactFloat64()
		}
	case tradingdomain.OrderCanceled, tradingdomain.OrderExpired, tradingdomain.OrderRejected:
		filled = max(filled, level.PositionSize)
	case tradingdomain.OrderOpen, tradingdomain.OrderPartiallyFilled:
	default:
		return
	}
	if math.IsNaN(filled) || math.IsInf(filled, 0) || filled < level.PositionSize || decimal.NewFromFloat(filled).GreaterThan(total) {
		return
	}
	if filled > level.PositionSize {
		g.entryFillVersion++
		i := exposureSide(level.Side)
		g.exposureFloor[i] += filled - level.PositionSize
		g.awaitingSnapshot[i] = true
		g.exposureStaleChecks[i] = 0
	}
	if filled > 0 {
		if level.PositionSize == 0 {
			g.TotalTrades++
		}
		level.PositionSize = filled
		if result.AverageFillPrice.IsPositive() {
			level.PositionEntry = result.AverageFillPrice.Decimal().InexactFloat64()
		} else if level.PositionEntry <= 0 {
			level.PositionEntry = result.LimitPrice.Decimal().InexactFloat64()
			if level.PositionEntry <= 0 {
				level.PositionEntry = level.OrderPrice
				if level.PositionEntry <= 0 {
					level.PositionEntry = level.Price
				}
			}
		}
	}
	level.OrderQuantity = total.Sub(decimal.NewFromFloat(filled)).InexactFloat64()
	if orderState == tradingdomain.OrderPartiallyFilled && level.OrderQuantity == 0 {
		orderState = tradingdomain.OrderFilled
	}
	filledQty, _ := tradingdomain.NewQuantity(decimal.NewFromFloat(filled))
	report := *result
	report.State = orderState
	report.FilledQuantity = filledQty
	nextState, err := griddomain.ApplyOrderReport(level.State, report)
	if err != nil {
		return
	}
	level.State = nextState
	if level.State.HasWorkingEntry() && level.OrderQuantity > 0 {
		return
	}
	delete(g.OrderBook, level.OrderID)
	level.OrderID = ""
	level.ClientOrderIndex = 0
	level.OrderQuantity = 0
	level.OrderPrice = 0
}

func (at *AutoTrader) gridOrderStatus(symbol string, level kernel.GridLevelInfo) (*tradingdomain.OrderReport, error) {
	return at.gridOrderStatusContext(context.Background(), symbol, level)
}

func (at *AutoTrader) gridOrderStatusContext(ctx context.Context, symbol string, level kernel.GridLevelInfo) (*tradingdomain.OrderReport, error) {
	instrument, err := at.instrument(symbol)
	if err != nil {
		return nil, err
	}
	var report tradingdomain.OrderReport
	if level.ClientOrderIndex > 0 {
		report, err = at.executionVenue().OrderByClientIndex(ctx, instrument, level.ClientOrderIndex)
	} else {
		if level.OrderID == "" {
			return nil, fmt.Errorf("missing order ID for %s", symbol)
		}
		report, err = at.executionVenue().Order(ctx, instrument, level.OrderID)
	}
	if err != nil {
		return nil, err
	}
	if report.State == tradingdomain.OrderUnknown && report.Reason == "" {
		return nil, fmt.Errorf("missing status for %s", level.OrderID)
	}
	return &report, nil
}

// 绝不将聚合仓位变化归因于单个网格订单。
func (at *AutoTrader) refreshGridOrders(onlyID string, expectTerminal bool) error {
	return at.refreshGridOrdersContext(context.Background(), onlyID, expectTerminal)
}

func (at *AutoTrader) refreshGridOrdersContext(ctx context.Context, onlyID string, expectTerminal bool) error {
	g := at.gridState
	g.mu.RLock()
	levels := append([]kernel.GridLevelInfo(nil), g.Levels...)
	g.mu.RUnlock()
	var failures []error
	for i, l := range levels {
		if !l.HasWorkingEntry() || (onlyID != "" && l.OrderID != onlyID) {
			continue
		}
		if l.State == griddomain.LevelSubmitting {
			if expectTerminal {
				failures = append(failures, fmt.Errorf("grid level %d still submitting", i))
			}
			continue
		}
		result, err := at.gridOrderStatusContext(ctx, at.config.StrategyConfig.GridConfig.Symbol, l)
		if err != nil {
			failures = append(failures, fmt.Errorf("query grid level %d order %s client index %d: %w", i, l.OrderID, l.ClientOrderIndex, err))
			continue
		}
		if result == nil || result.VenueOrderID == "" || (l.OrderID != "" && result.VenueOrderID != l.OrderID) || (l.ClientOrderIndex != 0 && result.ClientOrderIndex != l.ClientOrderIndex) {
			failures = append(failures, fmt.Errorf("grid order %s not confirmed", l.OrderID))
			continue
		}
		g.mu.Lock()
		if i < len(g.Levels) && g.Levels[i].State == l.State && g.Levels[i].OrderID == l.OrderID && g.Levels[i].ClientOrderIndex == l.ClientOrderIndex {
			if l.State == griddomain.LevelPendingConfirmation {
				g.Levels[i].State, _ = griddomain.Transition(l.State, griddomain.EventConfirmationObserved)
				g.Levels[i].OrderID = result.VenueOrderID
				if g.OrderBook == nil {
					g.OrderBook = make(map[string]int)
				}
				g.OrderBook[result.VenueOrderID] = i
			}
			g.applyGridFill(&g.Levels[i], result)
			if expectTerminal && g.Levels[i].State == griddomain.LevelPending {
				failures = append(failures, fmt.Errorf("order %s cancellation unconfirmed", l.OrderID))
			}
		}
		g.mu.Unlock()
	}
	return errors.Join(failures...)
}

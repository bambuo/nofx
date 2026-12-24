package trader

import (
	"errors"
	"fmt"
	"math"
	griddomain "nofx/domain/grid"
	tradingdomain "nofx/domain/trading"
	"nofx/kernel"
	"nofx/logger"
	"strings"
	"time"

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

func (at *AutoTrader) freshPositions() ([]map[string]any, error) {
	if reader, ok := at.trader.(interface {
		GetFreshPositions() ([]map[string]any, error)
	}); ok {
		return reader.GetFreshPositions()
	}
	return at.trader.GetPositions()
}

func (at *AutoTrader) gridPositions(symbol string) ([]map[string]any, error) {
	positions, err := at.freshPositions()
	if err != nil {
		return nil, fmt.Errorf("query grid positions: %w", err)
	}
	var matched []map[string]any
	for _, pos := range positions {
		sym, _ := pos["symbol"].(string)
		if strings.TrimSpace(sym) == "" {
			return nil, errors.New("missing position symbol")
		}
		if !sameTradingSymbol(sym, symbol) {
			continue
		}
		size, err := SafeFloat64(pos, "positionAmt")
		if err != nil || math.IsNaN(size) || math.IsInf(size, 0) {
			return nil, fmt.Errorf("invalid position amount for %s", sym)
		}
		if size != 0 {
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
func (at *AutoTrader) gridExposure(symbol string) (sizes [2]float64, mark float64, err error) {
	positions, err := at.gridPositions(symbol)
	if err != nil {
		return sizes, 0, err
	}
	for _, pos := range positions {
		size, _ := SafeFloat64(pos, "positionAmt")
		price, e := SafeFloat64(pos, "markPrice")
		if e != nil || price <= 0 {
			price, e = SafeFloat64(pos, "entryPrice")
		}
		if e != nil || !(price > 0) || math.IsInf(price, 0) {
			return sizes, 0, fmt.Errorf("invalid position price for %s", symbol)
		}
		side, _ := pos["side"].(string)
		if size < 0 && (side == "" || strings.EqualFold(side, "both")) {
			side = "short"
		}
		sizes[exposureSide(griddomain.ParseSide(side))] += math.Abs(size)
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
	cfg := at.config.StrategyConfig.GridConfig
	if !sameTradingSymbol(cfg.Symbol, d.Symbol) || !(quantity > 0) || !(d.Price > 0) || math.IsInf(quantity*d.Price, 0) {
		return errors.New("invalid grid order symbol, quantity or price")
	}
	g := at.gridState
	g.mu.RLock()
	version := g.entryFillVersion
	g.mu.RUnlock()
	sizes, mark, err := at.gridExposure(cfg.Symbol)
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

	// 检查交易员是否支持 GridTrader 接口
	gridTrader, ok := at.trader.(GridTrader)
	if !ok {
		// 回退到适配器
		gridTrader = NewGridTraderAdapter(at.trader)
	}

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
			logger.Warnf("[Grid] Quantity %.4f exceeds max allowed %.4f (position_value $%.2f > max $%.2f), capping",
				quantity, maxQuantityPerLevel, quantity*d.Price, maxPositionValuePerLevel)
			quantity = maxQuantityPerLevel
		}

		// 安全检查：确保仓位价值合理（绝对上限为预期最大值的 2 倍）
		positionValue := quantity * d.Price
		absoluteMaxValue := gridConfig.TotalInvestment * float64(gridConfig.Leverage) * 2 // 2x 安全余量
		if positionValue > absoluteMaxValue {
			logger.Errorf("[Grid] CRITICAL: Position value $%.2f exceeds absolute max $%.2f! Rejecting order.",
				positionValue, absoluteMaxValue)
			return fmt.Errorf("position value $%.2f exceeds safety limit $%.2f", positionValue, absoluteMaxValue)
		}
	}

	if err := at.reserveGridBudget(d, quantity); err != nil {
		return err
	}

	req := &LimitOrderRequest{
		Symbol:     d.Symbol,
		Side:       side,
		Price:      d.Price,
		Quantity:   quantity, // 使用已校验/限制后的数量
		Leverage:   gridConfig.Leverage,
		PostOnly:   gridConfig.UseMakerOnly,
		ReduceOnly: false,
		ClientID:   fmt.Sprintf("grid-%d-%d", d.LevelIndex, time.Now().UnixNano()%1000000),
	}

	result, err := gridTrader.PlaceLimitOrder(req)
	uncertain := result != nil && result.Status == "PENDING_CONFIRMATION" && result.ClientOrderIndex > 0
	if err != nil && !uncertain {
		return fmt.Errorf("failed to place limit order: %w", err)
	}
	if result == nil {
		return fmt.Errorf("missing limit order result")
	}
	if result.Quantity <= 0 || math.IsNaN(result.Quantity) || math.IsInf(result.Quantity, 0) {
		result.Quantity = quantity
	}
	g.mu.Lock()
	reserved = false
	level := &g.Levels[d.LevelIndex]
	if result.Price > 0 {
		level.OrderPrice = result.Price
	}
	level.Side = griddomain.ParseSide(side)
	level.OrderID = result.OrderID
	level.ClientOrderIndex = result.ClientOrderIndex
	level.OrderQuantity = result.Quantity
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
	g.OrderBook[result.OrderID] = d.LevelIndex
	g.applyGridFill(level, result)
	g.mu.Unlock()
	logger.Infof("[Grid] %s %s qty=%.8f, level=%d order=%s status=%s", side, d.Symbol, result.Quantity, d.LevelIndex, result.OrderID, result.Status)
	return nil
}

// cancelGridOrder 撤销指定网格订单
func (at *AutoTrader) cancelGridOrder(d *kernel.Decision) error {
	gridTrader, ok := at.trader.(GridTrader)
	if !ok {
		gridTrader = NewGridTraderAdapter(at.trader)
	}

	if err := gridTrader.CancelOrder(d.Symbol, d.OrderID); err != nil {
		return fmt.Errorf("failed to cancel order: %w", err)
	}

	return at.refreshGridOrders(d.OrderID, true)
}

// cancelAllGridOrders 撤销所有网格订单
func (at *AutoTrader) cancelAllGridOrders() error {
	gridConfig := at.config.StrategyConfig.GridConfig

	if err := at.trader.CancelAllOrders(gridConfig.Symbol); err != nil {
		return fmt.Errorf("failed to cancel all orders: %w", err)
	}

	return at.refreshGridOrders("", true)
}

// pauseGrid 暂停网格交易
func (at *AutoTrader) pauseGrid(reason string) error {
	err := at.cancelAllGridOrders()

	at.gridState.mu.Lock()
	at.gridState.IsPaused = true
	at.gridState.mu.Unlock()

	logger.Infof("[Grid] Paused: %s", reason)
	return err
}

// resumeGrid 恢复网格交易
func (at *AutoTrader) resumeGrid() error {
	at.gridState.mu.Lock()
	at.gridState.IsPaused = false
	at.gridState.mu.Unlock()

	logger.Infof("[Grid] Resumed")
	return nil
}

// adjustGrid 调整网格参数
func (at *AutoTrader) adjustGrid(d *kernel.Decision) error {
	// 先撤销现有订单
	if err := at.cancelAllGridOrders(); err != nil {
		return err
	}

	gridConfig := at.config.StrategyConfig.GridConfig

	// 获取当前价格
	price, err := at.trader.GetMarketPrice(gridConfig.Symbol)
	if err != nil {
		return fmt.Errorf("failed to get market price: %w", err)
	}

	// 重新初始化网格价位
	at.gridState.mu.Lock()
	at.rebuildGridLevelsLocked(price, gridConfig)
	at.gridState.mu.Unlock()

	logger.Infof("[Grid] Adjusted grid bounds around price $%.2f", price)
	return nil
}

// syncGridState 将网格状态与交易所同步
func (at *AutoTrader) syncGridState() {
	if err := at.refreshGridOrders("", false); err != nil {
		logger.Warnf("[Grid] %v", err)
	}
	// 检查止损
	at.checkAndExecuteStopLoss()
}

// 即使某个平仓分支失败也要尝试每个分支。仅凭确认
// 不能证明账户已空仓。
func (at *AutoTrader) closeAllPositions() error {
	symbol := at.config.StrategyConfig.GridConfig.Symbol
	positions, err := at.gridPositions(symbol)
	if err != nil {
		return err
	}
	var failures []error
	for _, pos := range positions {
		size, _ := SafeFloat64(pos, "positionAmt")
		side, _ := pos["side"].(string)
		side = strings.ToLower(strings.TrimSpace(side))
		if side == "" || side == "both" {
			side = "long"
			if size < 0 {
				side = "short"
			}
		}
		switch side {
		case "long":
			_, err = at.trader.CloseLong(symbol, math.Abs(size))
		case "short":
			_, err = at.trader.CloseShort(symbol, math.Abs(size))
		default:
			err = fmt.Errorf("unknown position side %q", side)
		}
		if err != nil {
			failures = append(failures, fmt.Errorf("close %s %s: %w", symbol, side, err))
		}
	}
	remaining, err := at.gridPositions(symbol)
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
			order, err := at.gridOrderStatus(cfg.Symbol, kernel.GridLevelInfo{OrderID: l.CloseOrderID, ClientOrderIndex: l.CloseClientIndex})
			if err != nil || order == nil || (l.CloseOrderID != "" && order.OrderID != l.CloseOrderID) || (l.CloseClientIndex != 0 && order.ClientOrderIndex != l.CloseClientIndex) {
				continue
			}
			switch order.Status {
			case "FILLED", "CANCELED", "CANCELLED", "EXPIRED", "REJECTED":
			default:
				continue
			}
			g.mu.Lock()
			if i < len(g.Levels) && g.Levels[i].CloseClientIndex == l.CloseClientIndex && g.Levels[i].CloseOrderID == l.CloseOrderID {
				level := &g.Levels[i]
				qty := order.ExecutedQty
				if order.Status == "FILLED" && qty == 0 {
					g.mu.Unlock()
					continue
				}
				if qty >= 0 && qty <= math.Nextafter(level.PositionSize, math.Inf(1)) {
					level.CloseClientIndex = 0
					level.CloseOrderID = ""
					g.recordGridExit(level, qty, order.AvgPrice, level.PositionEntry)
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
			current, err := at.trader.GetMarketPrice(cfg.Symbol)
			if err != nil || !(current > 0) || math.IsInf(current, 0) {
				logger.Warnf("[Grid] Stop loss price unavailable: %v", err)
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
			if err := at.cancelGridOrder(&kernel.Decision{Symbol: cfg.Symbol, OrderID: l.OrderID}); err != nil {
				logger.Errorf("[Grid] Cannot confirm cancellation before stop: %v", err)
				continue
			}
		}
		g.mu.Lock()
		if i >= len(g.Levels) || g.Levels[i].State != griddomain.LevelFilled || g.Levels[i].PositionSize <= 0 || g.Levels[i].CloseClientIndex != 0 || g.Levels[i].CloseOrderID != "" || g.Levels[i].Side != l.Side {
			g.mu.Unlock()
			continue
		}
		level := &g.Levels[i]
		var result map[string]any
		var closeErr error
		if level.Side == griddomain.SideBuy {
			result, closeErr = at.trader.CloseLong(cfg.Symbol, level.PositionSize)
		} else {
			result, closeErr = at.trader.CloseShort(cfg.Symbol, level.PositionSize)
		}
		if closeErr != nil {
			logger.Errorf("[Grid] Stop loss level %d: %v", i, closeErr)
		}
		qty, qtyErr := SafeFloat64(result, "executedQty")
		avg, _ := SafeFloat64(result, "avgPrice")
		status := normalizedOrderStatus(result["status"])
		index, _ := result["client_order_index"].(int64)
		switch {
		case status == "SUBMITTED" || status == "PENDING_CONFIRMATION":
			level.CloseClientIndex = index
		case status == "NEW" || status == "OPEN" || (status == "PARTIALLY_FILLED" && index == 0 && result["orderId"] != nil && closeErr == nil):
			// 活跃订单报告累计成交。仅在终态应用一次。
			if result["orderId"] != nil {
				level.CloseOrderID = fmt.Sprint(result["orderId"])
			}
		case status == "NO_POSITION":
			level.State = griddomain.LevelStopped
			level.PositionSize = 0
		default:
			if (status == "FILLED" || status == "") && (qtyErr != nil || !(qty > 0) || math.IsInf(qty, 0)) {
				if result["orderId"] != nil {
					level.CloseOrderID = fmt.Sprint(result["orderId"])
				} else if index > 0 {
					level.CloseClientIndex = index
				}
			}
			g.recordGridExit(level, qty, avg, price)
		}
		g.mu.Unlock()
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
func (g *GridState) applyGridFill(level *kernel.GridLevelInfo, result *LimitOrderResult) {
	total := decimal.NewFromFloat(level.PositionSize).Add(decimal.NewFromFloat(level.OrderQuantity))
	filled := snapGridQuantity(result.ExecutedQty, total.InexactFloat64())
	orderState := tradingdomain.ParseOrderState(result.Status)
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
		if result.AvgPrice > 0 {
			level.PositionEntry = result.AvgPrice
		} else if level.PositionEntry <= 0 {
			level.PositionEntry = result.Price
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
	nextState, err := griddomain.ApplyOrderReport(level.State, tradingdomain.OrderReport{
		VenueOrderID: result.OrderID, State: orderState, FilledQuantity: filledQty,
	})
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

type clientIndexLookup interface {
	OrderByClientIndex(string, int64) (*LimitOrderResult, error)
}

func (at *AutoTrader) gridOrderStatus(symbol string, level kernel.GridLevelInfo) (*LimitOrderResult, error) {
	if lookup, ok := at.trader.(clientIndexLookup); ok && level.ClientOrderIndex > 0 {
		return lookup.OrderByClientIndex(symbol, level.ClientOrderIndex)
	}
	data, err := at.trader.GetOrderStatus(symbol, level.OrderID)
	if err != nil {
		return nil, err
	}
	status := normalizedOrderStatus(data["status"])
	if status == "" {
		return nil, fmt.Errorf("missing status for %s", level.OrderID)
	}
	qty, err := SafeFloat64(data, "executedQty")
	if data["executedQty"] != nil && (err != nil || qty < 0 || math.IsNaN(qty) || math.IsInf(qty, 0)) {
		return nil, fmt.Errorf("invalid executedQty for %s", level.OrderID)
	}
	price, _ := SafeFloat64(data, "avgPrice")
	id := level.OrderID
	if data["orderId"] != nil {
		id = fmt.Sprint(data["orderId"])
	}
	return &LimitOrderResult{OrderID: id, Status: status, ExecutedQty: qty, AvgPrice: price}, nil
}

// 绝不将聚合仓位变化归因于单个网格订单。
func (at *AutoTrader) refreshGridOrders(onlyID string, expectTerminal bool) error {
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
		result, err := at.gridOrderStatus(at.config.StrategyConfig.GridConfig.Symbol, l)
		if err != nil {
			failures = append(failures, fmt.Errorf("query grid level %d order %s client index %d: %w", i, l.OrderID, l.ClientOrderIndex, err))
			continue
		}
		if result == nil || result.OrderID == "" || (l.OrderID != "" && result.OrderID != l.OrderID) || (l.ClientOrderIndex != 0 && result.ClientOrderIndex != l.ClientOrderIndex) {
			failures = append(failures, fmt.Errorf("grid order %s not confirmed", l.OrderID))
			continue
		}
		g.mu.Lock()
		if i < len(g.Levels) && g.Levels[i].State == l.State && g.Levels[i].OrderID == l.OrderID && g.Levels[i].ClientOrderIndex == l.ClientOrderIndex {
			if l.State == griddomain.LevelPendingConfirmation {
				g.Levels[i].State, _ = griddomain.Transition(l.State, griddomain.EventConfirmationObserved)
				g.Levels[i].OrderID = result.OrderID
				if g.OrderBook == nil {
					g.OrderBook = make(map[string]int)
				}
				g.OrderBook[result.OrderID] = i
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

package trader

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	griddomain "nofx/domain/grid"
	"nofx/domain/risk"
	tradingdomain "nofx/domain/trading"
	"nofx/kernel"
	"nofx/logger"
	"nofx/market"
	"nofx/realtime"
	"nofx/store"
	"sync"
	"time"
)

// ============================================================================
// 网格交易状态管理
// ============================================================================

// GridState 保存网格交易的运行时状态
type GridState struct {
	mu               sync.RWMutex
	entryFillVersion uint64         // 用于使跨越网格成交取得的仓位快照失效。
	closeAttempts    map[int]uint64 // 每个网格层级已确认失败的止损尝试次数，用于生成新幂等键。

	exposureFloor       [2]float64 // 交易所反映成交前的最小多头/空头数量。
	awaitingSnapshot    [2]bool
	exposureStaleChecks [2]int

	// 配置
	Config *store.GridStrategyConfig

	// 网格价位
	Levels []kernel.GridLevelInfo

	// 计算出的边界
	UpperPrice  float64
	LowerPrice  float64
	GridSpacing float64

	// 状态标志
	IsPaused      bool
	IsInitialized bool

	// 表现跟踪
	TotalProfit    float64
	TotalTrades    int
	WinningTrades  int
	MaxDrawdown    float64
	PeakEquity     float64
	DailyPnL       float64
	LastDailyReset time.Time

	// 订单跟踪
	OrderBook map[string]int // OrderID -> LevelIndex 映射

	// 箱体状态
	ShortBoxUpper float64
	ShortBoxLower float64
	MidBoxUpper   float64
	MidBoxLower   float64
	LongBoxUpper  float64
	LongBoxLower  float64

	// 突破状态
	BreakoutLevel        string
	BreakoutDirection    string
	BreakoutConfirmCount int

	// 仓位缩减（0 = 正常，50 = 假突破后已缩减）
	PositionReductionPct float64

	// 当前市场状态等级
	CurrentRegimeLevel string

	// 网格方向调整
	CurrentDirection     market.GridDirection
	DirectionChangedAt   time.Time
	DirectionChangeCount int
}

// NewGridState 创建新的网格状态
func NewGridState(config *store.GridStrategyConfig) *GridState {
	return &GridState{
		Config:           config,
		Levels:           make([]kernel.GridLevelInfo, 0),
		OrderBook:        make(map[string]int),
		CurrentDirection: market.GridDirectionNeutral,
	}
}

// ============================================================================
// 突破检测（价格相对网格边界）
// ============================================================================

// BreakoutType 表示价格突破类型
type BreakoutType string

const (
	BreakoutNone  BreakoutType = "none"
	BreakoutUpper BreakoutType = "upper"
	BreakoutLower BreakoutType = "lower"
)

// checkBreakout 检测价格是否突破网格范围
// 返回突破类型及超出边界的百分比
func (at *AutoTrader) checkBreakout() (BreakoutType, float64) {
	return at.checkBreakoutContext(context.Background())
}

func (at *AutoTrader) checkBreakoutContext(ctx context.Context) (BreakoutType, float64) {
	gridConfig := at.config.StrategyConfig.GridConfig

	currentPrice, err := at.marketPrice(ctx, gridConfig.Symbol)
	if err != nil {
		return BreakoutNone, 0
	}

	at.gridState.mu.RLock()
	upper := at.gridState.UpperPrice
	lower := at.gridState.LowerPrice
	at.gridState.mu.RUnlock()

	if upper <= 0 || lower <= 0 {
		return BreakoutNone, 0
	}

	// 检查向上突破
	if currentPrice > upper {
		breakoutPct := (currentPrice - upper) / upper * 100
		return BreakoutUpper, breakoutPct
	}

	// 检查向下突破
	if currentPrice < lower {
		breakoutPct := (lower - currentPrice) / lower * 100
		return BreakoutLower, breakoutPct
	}

	return BreakoutNone, 0
}

// checkMaxDrawdown 检查当前回撤是否超过允许上限
// 返回：(exceeded bool, currentDrawdown float64)
func (at *AutoTrader) checkMaxDrawdown() (bool, float64) {
	return at.checkMaxDrawdownContext(context.Background())
}

func (at *AutoTrader) checkMaxDrawdownContext(ctx context.Context) (bool, float64) {
	gridConfig := at.config.StrategyConfig.GridConfig
	if gridConfig.MaxDrawdownPct <= 0 {
		return false, 0
	}

	// 获取当前净值
	account, err := at.executionVenue().AccountSnapshot(ctx)
	if err != nil {
		return false, 0
	}

	currentEquity := account.TotalEquity.InexactFloat64()
	if currentEquity <= 0 {
		currentEquity = account.WalletBalance.InexactFloat64() + account.UnrealizedPnL.InexactFloat64()
	}

	if currentEquity <= 0 {
		return false, 0
	}

	// 更新峰值净值
	at.gridState.mu.Lock()
	if currentEquity > at.gridState.PeakEquity {
		at.gridState.PeakEquity = currentEquity
	}
	peakEquity := at.gridState.PeakEquity
	at.gridState.mu.Unlock()

	if peakEquity <= 0 {
		return false, 0
	}

	// 计算当前回撤
	result := risk.EquityDrawdown(peakEquity, currentEquity, gridConfig.MaxDrawdownPct)
	drawdown := result.Percent

	// 更新最大回撤跟踪
	at.gridState.mu.Lock()
	if drawdown > at.gridState.MaxDrawdown {
		at.gridState.MaxDrawdown = drawdown
	}
	at.gridState.mu.Unlock()

	return result.Action == risk.ExitGrid, drawdown
}

// checkDailyLossLimit 检查当日亏损是否超过限额
// 返回：(exceeded bool, dailyLossPct float64)
func (at *AutoTrader) checkDailyLossLimit() (bool, float64) {
	gridConfig := at.config.StrategyConfig.GridConfig
	if gridConfig.DailyLossLimitPct <= 0 {
		return false, 0
	}

	at.gridState.mu.Lock()
	// 如果是新的一天则重置当日 PnL
	now := time.Now()
	if now.YearDay() != at.gridState.LastDailyReset.YearDay() ||
		now.Year() != at.gridState.LastDailyReset.Year() {
		at.gridState.DailyPnL = 0
		at.gridState.LastDailyReset = now
	}
	dailyPnL := at.gridState.DailyPnL
	at.gridState.mu.Unlock()

	result := risk.DailyLoss(dailyPnL, gridConfig.TotalInvestment, gridConfig.DailyLossLimitPct)
	return result.Action == risk.PauseEntries, result.Percent
}

// updateDailyPnL 更新当日 PnL 跟踪
func (at *AutoTrader) updateDailyPnL(realizedPnL float64) {
	at.gridState.mu.Lock()
	at.gridState.DailyPnL += realizedPnL
	at.gridState.TotalProfit += realizedPnL
	at.gridState.mu.Unlock()
}

// emergencyExit 平掉所有仓位并撤销所有订单
func (at *AutoTrader) emergencyExit(reason string) error {
	return at.emergencyExitContext(context.Background(), reason)
}

func (at *AutoTrader) emergencyExitContext(ctx context.Context, reason string) error {
	logger.Errorf("[Grid] 紧急退出：%s", reason)
	at.gridState.mu.Lock()
	at.gridState.IsPaused = true
	at.gridState.mu.Unlock()
	cancelErr := at.cancelAllGridOrdersContext(ctx)
	closeErr := at.closeAllPositionsContext(ctx)
	return errors.Join(cancelErr, closeErr)
}

// handleBreakout 处理价格突破网格范围
func (at *AutoTrader) handleBreakout(breakoutType BreakoutType, breakoutPct float64) error {
	return at.handleBreakoutContext(context.Background(), breakoutType, breakoutPct)
}

func (at *AutoTrader) handleBreakoutContext(ctx context.Context, breakoutType BreakoutType, breakoutPct float64) error {
	logger.Warnf("[Grid] 检测到突破：%s，超出边界 %.2f%%", breakoutType, breakoutPct)

	// 如果突破超过 2%，暂停网格并撤销订单
	if breakoutPct >= 2.0 {
		logger.Warnf("[Grid] 突破幅度较大（%.2f%%），暂停网格并撤销订单", breakoutPct)

		// 撤销所有挂单以防进一步亏损
		if err := at.cancelAllGridOrdersContext(ctx); err != nil {
			logger.Errorf("[Grid] 突破后撤销订单失败：%v", err)
		}

		// 暂停网格交易
		at.gridState.mu.Lock()
		at.gridState.IsPaused = true
		at.gridState.mu.Unlock()

		return fmt.Errorf("grid paused due to %s breakout (%.2f%%)", breakoutType, breakoutPct)
	}

	// 如果突破较小（< 2%），考虑调整网格
	if breakoutPct >= 1.0 {
		logger.Infof("[Grid] 突破幅度较小（%.2f%%），考虑调整网格", breakoutPct)
		// 由 AI 决定是否调整
	}

	return nil
}

// ============================================================================
// AutoTrader 网格生命周期
// ============================================================================

// InitializeGrid 初始化网格状态并计算价位
func (at *AutoTrader) InitializeGrid() error {
	return at.initializeGridContext(context.Background())
}

func (at *AutoTrader) initializeGridContext(ctx context.Context) error {
	if at.config.StrategyConfig == nil || at.config.StrategyConfig.GridConfig == nil {
		return fmt.Errorf("grid configuration not found")
	}

	gridConfig := at.config.StrategyConfig.GridConfig
	at.gridState = NewGridState(gridConfig)
	instrument, err := tradingdomain.NewInstrumentID(at.executionVenueName(), gridConfig.Symbol)
	if err != nil {
		return err
	}
	caps, err := at.executionVenue().OrderCapabilities(ctx, instrument)
	if err != nil {
		return fmt.Errorf("read grid order capabilities: %w", err)
	}
	if !caps.Supports(tradingdomain.OrderTypeLimit, tradingdomain.EffectOpen) || !caps.Supports(tradingdomain.OrderTypeMarket, tradingdomain.EffectClose) {
		return tradingdomain.UnsupportedCapability(at.exchange, tradingdomain.CapabilityDerivativeOrder, "grid requires limit opens and market closes")
	}

	// 获取当前市场价格
	price, err := at.marketPrice(ctx, gridConfig.Symbol)
	if err != nil {
		return fmt.Errorf("failed to get market price: %w", err)
	}

	// 计算网格边界
	if gridConfig.UseATRBounds {
		// 获取用于计算边界的 ATR
		mktData, err := market.GetWithTimeframesContext(ctx, gridConfig.Symbol, []string{"4h"}, "4h", 20)
		if err != nil {
			logger.Warnf("获取 ATR 市场数据失败：%v，使用默认边界", err)
			at.calculateDefaultBounds(price, gridConfig)
		} else {
			at.calculateATRBounds(price, mktData, gridConfig)
		}
	} else {
		// 使用手动边界
		at.gridState.UpperPrice = gridConfig.UpperPrice
		at.gridState.LowerPrice = gridConfig.LowerPrice
	}

	// 计算网格间距
	at.gridState.GridSpacing = (at.gridState.UpperPrice - at.gridState.LowerPrice) / float64(gridConfig.GridCount-1)

	// 初始化网格价位
	at.initializeGridLevels(price, gridConfig)

	at.gridState.IsInitialized = true

	// 保持网格订单与交易员配置的全仓/逐仓模式一致。
	marginMode := tradingdomain.MarginIsolated
	if at.config.IsCrossMargin {
		marginMode = tradingdomain.MarginCross
	}
	at.configureContractBestEffort(ctx, instrument, tradingdomain.ContractSettings{Leverage: gridConfig.Leverage, MarginMode: marginMode})

	logger.Infof("[Grid] 初始化完成：%d 个价位，$%.2f - $%.2f，间距 $%.2f",
		gridConfig.GridCount, at.gridState.LowerPrice, at.gridState.UpperPrice, at.gridState.GridSpacing)

	return nil
}

// RunGridCycle 执行一次网格交易周期
func (at *AutoTrader) RunGridCycle() error {
	return at.RunGridCycleContext(context.Background())
}

func (at *AutoTrader) RunGridCycleContext(ctx context.Context) error {
	return at.runGridCycleContext(ctx, at.runGridDecisionPhase)
}

// runGridCycle 保留给已有内部测试的同步调用形式。
func (at *AutoTrader) runGridCycle(decide func() error) error {
	return at.runGridCycleContext(context.Background(), func(context.Context) error { return decide() })
}

func (at *AutoTrader) runGridCycleContext(ctx context.Context, decide func(context.Context) error) error {
	// 检查交易员是否已停止（提前退出，防止调用 Stop() 后仍交易）
	at.isRunningMutex.RLock()
	running := at.isRunning
	at.isRunningMutex.RUnlock()
	if !running {
		logger.Infof("[Grid] 交易员已停止，中止网格周期")
		return nil
	}

	if at.gridState == nil || !at.gridState.IsInitialized {
		if err := at.initializeGridContext(ctx); err != nil {
			return fmt.Errorf("failed to initialize grid: %w", err)
		}
	}

	// 即使暂停或模型离线，也要对账并保护风险敞口。
	at.syncGridStateContext(ctx)

	// 关键：执行任何交易前检查突破
	breakoutType, breakoutPct := at.checkBreakoutContext(ctx)
	if breakoutType != BreakoutNone {
		if err := at.handleBreakoutContext(ctx, breakoutType, breakoutPct); err != nil {
			return err // 因突破而暂停网格
		}
	}

	// 关键：检查最大回撤
	exceeded, drawdown := at.checkMaxDrawdownContext(ctx)
	if exceeded {
		return at.emergencyExitContext(ctx, fmt.Sprintf("max drawdown exceeded: %.2f%%", drawdown))
	}

	// 关键：检查当日亏损限额
	dailyExceeded, dailyLossPct := at.checkDailyLossLimit()
	if dailyExceeded {
		logger.Errorf("[Grid] 已超过每日亏损上限：%.2f%%", dailyLossPct)
		at.gridState.mu.Lock()
		at.gridState.IsPaused = true
		at.gridState.mu.Unlock()
		return fmt.Errorf("daily loss limit exceeded: %.2f%%", dailyLossPct)
	}

	return decide(ctx)
}

func (at *AutoTrader) runGridDecisionPhase(ctx context.Context) error {
	// 检查多周期箱体突破
	if err := at.checkBoxBreakout(ctx); err != nil {
		logger.Infof("箱体突破检查出错：%v", err)
	}

	// 检查假突破恢复
	if err := at.checkFalseBreakoutRecovery(ctx); err != nil {
		logger.Infof("假突破恢复检查出错：%v", err)
	}

	// 检查网格是否暂停
	at.gridState.mu.RLock()
	isPaused := at.gridState.IsPaused
	at.gridState.mu.RUnlock()
	if isPaused {
		logger.Infof("[Grid] 网格已暂停，跳过当前周期")
		return nil
	}

	gridConfig := at.config.StrategyConfig.GridConfig
	lang := at.config.StrategyConfig.Language
	if lang == "" {
		lang = "en"
	}

	// 构建网格上下文
	gridCtx, err := at.buildGridContext(ctx)
	if err != nil {
		return fmt.Errorf("failed to build grid context: %w", err)
	}

	// 获取 AI 决策
	decision, err := kernel.GetGridDecisionsContext(ctx, gridCtx, at.mcpClient, gridConfig, lang)
	if err != nil {
		return fmt.Errorf("failed to get grid decisions: %w", err)
	}

	// 执行任何决策前检查交易员是否已停止（防止 Stop() 后交易）
	at.isRunningMutex.RLock()
	running := at.isRunning
	at.isRunningMutex.RUnlock()
	if !running {
		logger.Infof("[Grid] 交易员在执行决策前停止，中止网格周期")
		return nil
	}

	// 执行决策
	for _, d := range decision.Decisions {
		// 每个决策执行前检查交易员是否仍在运行
		at.isRunningMutex.RLock()
		running := at.isRunning
		at.isRunningMutex.RUnlock()
		if !running {
			logger.Infof("[Grid] 交易员已停止，跳过剩余 %d 条决策", len(decision.Decisions))
			break
		}

		if err := at.executeGridDecisionContext(ctx, &d); err != nil {
			logger.Warnf("[Grid] 执行决策 %s 失败：%v", d.Action, err)
		}
	}

	// 包含模型运行期间收到的成交。
	at.syncGridStateContext(ctx)
	at.autoAdjustGridContext(ctx)

	// 保存决策记录
	at.saveGridDecisionRecord(decision)

	return nil
}

// buildGridContext 构建 AI 网格决策上下文
func (at *AutoTrader) buildGridContext(requestCtx context.Context) (*kernel.GridContext, error) {
	gridConfig := at.config.StrategyConfig.GridConfig

	// 获取市场数据
	mktData, err := market.GetWithTimeframesContext(requestCtx, gridConfig.Symbol, []string{"5m", "4h"}, "5m", 50)
	if err != nil {
		return nil, fmt.Errorf("failed to get market data: %w", err)
	}

	// 根据市场数据构建基础上下文
	ctx := kernel.BuildGridContextFromMarketData(mktData, gridConfig)

	// 添加网格状态
	at.gridState.mu.RLock()
	ctx.Levels = at.gridState.Levels
	ctx.UpperPrice = at.gridState.UpperPrice
	ctx.LowerPrice = at.gridState.LowerPrice
	ctx.GridSpacing = at.gridState.GridSpacing
	ctx.IsPaused = at.gridState.IsPaused
	ctx.TotalProfit = at.gridState.TotalProfit
	ctx.TotalTrades = at.gridState.TotalTrades
	ctx.WinningTrades = at.gridState.WinningTrades
	ctx.MaxDrawdown = at.gridState.MaxDrawdown
	ctx.DailyPnL = at.gridState.DailyPnL

	// 统计活跃订单和已成交价位
	for _, level := range at.gridState.Levels {
		if level.HasWorkingEntry() {
			ctx.ActiveOrderCount++
		} else if level.State == griddomain.LevelFilled {
			ctx.FilledLevelCount++
		}
	}
	at.gridState.mu.RUnlock()

	// 获取账户信息
	account, err := at.executionVenue().AccountSnapshot(requestCtx)
	if err == nil {
		ctx.TotalEquity = account.TotalEquity.InexactFloat64()
		ctx.AvailableBalance = account.AvailableBalance.InexactFloat64()
		ctx.UnrealizedPnL = account.UnrealizedPnL.InexactFloat64()
	}

	// 获取当前仓位
	positions, err := at.executionVenue().Positions(requestCtx)
	if err == nil {
		for _, pos := range positions {
			if sameTradingSymbol(pos.Instrument.Symbol, gridConfig.Symbol) {
				size := pos.Quantity.Decimal().InexactFloat64()
				if pos.Side == tradingdomain.PositionShort {
					size = -size
				}
				ctx.CurrentPosition = size
			}
		}
	}

	return ctx, nil
}

// executeGridDecision 执行单个网格决策
func (at *AutoTrader) executeGridDecision(d *kernel.Decision) error {
	return at.executeGridDecisionContext(context.Background(), d)
}

func (at *AutoTrader) executeGridDecisionContext(ctx context.Context, d *kernel.Decision) error {
	switch d.Action {
	case "place_buy_limit":
		return at.placeGridLimitOrder(d, "BUY")
	case "place_sell_limit":
		return at.placeGridLimitOrder(d, "SELL")
	case "cancel_order":
		return at.cancelGridOrder(d)
	case "cancel_all_orders":
		return at.cancelAllGridOrders()
	case "pause_grid":
		return at.pauseGrid(d.Reasoning)
	case "resume_grid":
		return at.resumeGrid()
	case "adjust_grid":
		return at.adjustGrid(d)
	case "hold":
		logger.Infof("[Grid] 保持当前状态：%s", d.Reasoning)
		return nil
	// 支持用于平仓的标准动作
	case "close_long":
		return at.submitGridClose(ctx, d.Symbol, "long", d.Quantity)
	case "close_short":
		return at.submitGridClose(ctx, d.Symbol, "short", d.Quantity)
	default:
		logger.Warnf("[Grid] 未知动作：%s", d.Action)
		return nil
	}
}

// 当前策略为网格交易时 IsGridStrategy 返回 true
func (at *AutoTrader) IsGridStrategy() bool {
	if at.config.StrategyConfig == nil {
		return false
	}
	return at.config.StrategyConfig.StrategyType == "grid_trading" && at.config.StrategyConfig.GridConfig != nil
}

// saveGridDecisionRecord 将网格决策保存到数据库
func (at *AutoTrader) saveGridDecisionRecord(decision *kernel.FullDecision) {
	if at.store == nil {
		return
	}

	at.cycleNumber++

	record := &store.DecisionRecord{
		TraderID:            at.id,
		CycleNumber:         at.cycleNumber,
		Timestamp:           time.Now().UTC(),
		SystemPrompt:        decision.SystemPrompt,
		InputPrompt:         decision.UserPrompt,
		CoTTrace:            decision.CoTTrace,
		RawResponse:         decision.RawResponse,
		AIRequestDurationMs: decision.AIRequestDurationMs,
		Success:             true,
	}

	if len(decision.Decisions) > 0 {
		decisionJSON, _ := json.MarshalIndent(decision.Decisions, "", "  ")
		record.DecisionJSON = string(decisionJSON)

		// 将 kernel.Decision 转换为 store.DecisionAction 供前端展示
		for _, d := range decision.Decisions {
			actionRecord := store.DecisionAction{
				Action:     d.Action,
				Symbol:     d.Symbol,
				Quantity:   d.Quantity,
				Leverage:   d.Leverage,
				Price:      d.Price,
				StopLoss:   d.StopLoss,
				TakeProfit: d.TakeProfit,
				Confidence: d.Confidence,
				Reasoning:  d.Reasoning,
				Timestamp:  time.Now().UTC(),
				Success:    true, // 网格决策以内联方式执行
			}
			record.Decisions = append(record.Decisions, actionRecord)
		}
	}

	record.ExecutionLog = append(record.ExecutionLog, fmt.Sprintf("Grid cycle completed with %d decisions", len(decision.Decisions)))

	if err := at.store.Decision().LogDecision(record); err != nil {
		logger.Warnf("[Grid] 保存决策记录失败：%v", err)
		return
	}
	realtime.Emit(realtime.Event{TraderID: record.TraderID, Domain: realtime.ChannelDecisions})
}

// GridRiskInfo 包含供前端展示的风险信息
type GridRiskInfo struct {
	CurrentLeverage     int     `json:"current_leverage"`
	EffectiveLeverage   float64 `json:"effective_leverage"`
	RecommendedLeverage int     `json:"recommended_leverage"`

	CurrentPosition float64 `json:"current_position"`
	MaxPosition     float64 `json:"max_position"`
	PositionPercent float64 `json:"position_percent"`

	LiquidationPrice    float64 `json:"liquidation_price"`
	LiquidationDistance float64 `json:"liquidation_distance"`

	RegimeLevel string `json:"regime_level"`

	ShortBoxUpper float64 `json:"short_box_upper"`
	ShortBoxLower float64 `json:"short_box_lower"`
	MidBoxUpper   float64 `json:"mid_box_upper"`
	MidBoxLower   float64 `json:"mid_box_lower"`
	LongBoxUpper  float64 `json:"long_box_upper"`
	LongBoxLower  float64 `json:"long_box_lower"`
	CurrentPrice  float64 `json:"current_price"`

	BreakoutLevel     string `json:"breakout_level"`
	BreakoutDirection string `json:"breakout_direction"`

	// 网格方向
	CurrentGridDirection  string `json:"current_grid_direction"`
	DirectionChangeCount  int    `json:"direction_change_count"`
	EnableDirectionAdjust bool   `json:"enable_direction_adjust"`
}

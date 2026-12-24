package binance

import (
	"context"
	"fmt"
	"nofx/logger"
	"nofx/market"
	"nofx/store"
	"nofx/trader/syncloop"
	"nofx/trader/types"
	"sort"
	"strings"
	"sync"
	"time"
)

// syncState 保存上次同步时间（Unix 毫秒）用于增量同步
var (
	binanceSyncState      = make(map[string]int64) // exchangeID -> lastSyncTimeMs（Unix 毫秒）
	binanceSyncStateMutex sync.RWMutex
)

// SyncOrdersFromBinance 将 Binance Futures 成交历史同步到本地数据库
// 使用 COMMISSION 检测和 fromId 实现高效增量同步
// 同时创建或更新仓位记录，确保订单、成交和仓位数据一致
func (t *FuturesTrader) SyncOrdersFromBinance(traderID string, exchangeID string, exchangeType string, st *store.Store) error {
	return t.SyncOrdersFromBinanceContext(context.Background(), traderID, exchangeID, exchangeType, st)
}

func (t *FuturesTrader) SyncOrdersFromBinanceContext(ctx context.Context, traderID string, exchangeID string, exchangeType string, st *store.Store) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if st == nil {
		return fmt.Errorf("store is nil")
	}

	orderStore := st.Order()

	// 获取上次同步时间（Unix 毫秒）—— 先查内存，再查数据库，最后用默认值
	binanceSyncStateMutex.RLock()
	lastSyncTimeMs, exists := binanceSyncState[exchangeID]
	binanceSyncStateMutex.RUnlock()

	nowMs := time.Now().UTC().UnixMilli()
	if !exists {
		// 尝试从数据库获取上次成交时间（跨重启持久化）
		lastFillTimeMs, err := orderStore.GetLastFillTimeByExchange(exchangeID)
		if err == nil && lastFillTimeMs > 0 {
			// 如果恢复的时间在未来，显然有误 —— 使用默认值
			if lastFillTimeMs > nowMs {
				logger.Infof("⚠️ 数据库同步时间 %d 位于未来（当前：%d），使用默认值",
					lastFillTimeMs, nowMs)
				lastSyncTimeMs = nowMs - 24*60*60*1000 // 24 小时前
			} else {
				// 增加 1 秒缓冲，避免重复获取同一笔成交
				lastSyncTimeMs = lastFillTimeMs + 1000
				logger.Infof("📅 已从数据库恢复上次同步时间：%s（UTC）",
					time.UnixMilli(lastSyncTimeMs).UTC().Format("2006-01-02 15:04:05"))
			}
		} else {
			// 首次同步：回溯 24 小时
			lastSyncTimeMs = nowMs - 24*60*60*1000
			logger.Infof("📅 首次同步，从 24 小时前开始：%s（UTC）",
				time.UnixMilli(lastSyncTimeMs).UTC().Format("2006-01-02 15:04:05"))
		}
	}

	logger.Infof("🔄 正在同步 Binance 交易：起始 %s（UTC）[毫秒：%d，当前：%d]",
		time.UnixMilli(lastSyncTimeMs).UTC().Format("2006-01-02 15:04:05"), lastSyncTimeMs, nowMs)

	// 步骤 1：从本地数据库获取最大成交 ID，用于增量同步
	maxTradeIDs, err := orderStore.GetMaxTradeIDsByExchange(exchangeID)
	if err != nil {
		logger.Infof("  ⚠️ 获取最大交易 ID 失败：%v，将使用基于时间的查询", err)
		maxTradeIDs = make(map[string]int64)
	}

	// 步骤 2：使用多种方法检测要同步的 symbol
	// COMMISSION 检测可能漏掉成交（VIP 用户、BNB 折扣、零手续费成交）
	symbolMap := make(map[string]bool)
	lastSyncTime := time.UnixMilli(lastSyncTimeMs) // 转换为 time.Time 用于 API 调用

	// 方法 1：COMMISSION 收入检测
	commissionSymbols, err := t.GetCommissionSymbolsContext(ctx, lastSyncTime)
	if err != nil {
		logger.Infof("  ⚠️ 获取 COMMISSION symbol 失败：%v", err)
	} else {
		logger.Infof("  📋 找到 COMMISSION symbol：%d 个 - %v", len(commissionSymbols), commissionSymbols)
		for _, s := range commissionSymbols {
			symbolMap[s] = true
		}
	}

	// 方法 2：始终包含活跃仓位（捕获 COMMISSION 漏掉的成交）
	positionSymbols := t.getPositionSymbolsContext(ctx)
	logger.Infof("  📋 找到持仓 symbol：%d 个 - %v", len(positionSymbols), positionSymbols)
	for _, s := range positionSymbols {
		symbolMap[s] = true
	}

	// 方法 3：包含数据库近期成交中的 symbol（以防部分同步不完整）
	recentSymbols, _ := orderStore.GetRecentFillSymbolsByExchange(exchangeID, lastSyncTimeMs)
	logger.Infof("  📋 找到近期成交 symbol：%d 个 - %v", len(recentSymbols), recentSymbols)
	for _, s := range recentSymbols {
		symbolMap[s] = true
	}

	// 方法 4：始终查询 REALIZED_PNL 收入以找出有已平仓成交的 symbol
	// 这可捕获 COMMISSION 漏掉的成交（VIP 用户、BNB 手续费折扣）
	// 重要：必须始终运行，而不仅在 symbolMap 为空时运行，
	// 因为仓位可能已完全平仓（无活跃仓位）但存在 PnL
	pnlSymbols, err := t.GetPnLSymbolsContext(ctx, lastSyncTime)
	if err != nil {
		logger.Infof("  ⚠️ 获取 PnL symbol 失败：%v", err)
	} else {
		logger.Infof("  📋 找到 REALIZED_PNL symbol：%d 个 - %v", len(pnlSymbols), pnlSymbols)
		for _, s := range pnlSymbols {
			symbolMap[s] = true
		}
	}

	var changedSymbols []string
	for s := range symbolMap {
		changedSymbols = append(changedSymbols, s)
	}

	if len(changedSymbols) == 0 {
		logger.Infof("📭 没有需要同步新交易的 symbol")
		// 不要在此将 lastSyncTime 更新为当前时间！
		// 持续使用数据库中上次实际成交时间，避免产生缺口
		// 数据库中的 lastSyncTimeMs 已增加 +1000ms 缓冲
		return nil
	}

	logger.Infof("📊 找到 %d 个有新交易的 symbol：%v", len(changedSymbols), changedSymbols)

	// 步骤 3：对变化的 symbol 使用 fromId 查询成交（增量），对新 symbol 按时间查询
	var allTrades []types.TradeRecord
	var failedSymbols []string
	apiCalls := 0
	for _, symbol := range changedSymbols {
		var trades []types.TradeRecord
		var queryErr error

		if lastID, ok := maxTradeIDs[symbol]; ok && lastID > 0 {
			// 增量同步：从上次已知成交 ID 开始查询
			trades, queryErr = t.GetTradesForSymbolFromIDContext(ctx, symbol, lastID+1, 500)
		} else {
			// 新 symbol 或首次同步：按时间查询
			trades, queryErr = t.GetTradesForSymbolContext(ctx, symbol, lastSyncTime, 500)
		}
		apiCalls++

		if queryErr != nil {
			logger.Infof("  ⚠️ 获取 %s 的交易失败：%v", symbol, queryErr)
			failedSymbols = append(failedSymbols, symbol)
			continue
		}
		allTrades = append(allTrades, trades...)
	}

	logger.Infof("📥 从 Binance 收到 %d 笔交易（%d 次 API 调用）", len(allTrades), apiCalls)

	if len(allTrades) == 0 {
		// 未返回成交，但检测到了 symbol —— 可能是 COMMISSION/PnL 检测的误报
		// 不要更新 lastSyncTime，继续使用数据库中的值
		if len(failedSymbols) > 0 {
			logger.Infof("  ⚠️ %d 个 symbol 失败：%v", len(failedSymbols), failedSymbols)
		}
		return nil
	}

	// 按时间升序排列成交记录（最早优先），以便正确重建仓位
	sort.Slice(allTrades, func(i, j int) bool {
		return allTrades[i].Time.UnixMilli() < allTrades[j].Time.UnixMilli()
	})

	// 逐笔处理成交
	positionStore := st.Position()
	posBuilder := store.NewPositionBuilder(positionStore)
	syncedCount := 0

	skippedCount := 0
	for _, trade := range allTrades {
		if err := ctx.Err(); err != nil {
			return err
		}
		// 检查成交是否已存在
		existing, err := orderStore.GetOrderByExchangeID(exchangeID, trade.TradeID)
		if err == nil && existing != nil {
			skippedCount++
			continue // 成交已存在，跳过
		}

		// 规范化交易符号
		symbol := market.Normalize(trade.Symbol)

		// 根据买卖方向与仓位方向确定订单动作
		orderAction := t.determineOrderAction(trade.Side, trade.PositionSide, trade.RealizedPnL)

		// 为仓位构建器确定仓位方向
		positionSide := trade.PositionSide
		if positionSide == "" || positionSide == "BOTH" {
			// 根据订单动作推断
			if strings.Contains(orderAction, "long") {
				positionSide = "LONG"
			} else {
				positionSide = "SHORT"
			}
		}

		// 规范化方向
		side := strings.ToUpper(trade.Side)

		// 创建订单记录，使用 UTC Unix 毫秒时间戳
		tradeTimeMs := trade.Time.UTC().UnixMilli()
		orderRecord := &store.TraderOrder{
			TraderID:        traderID,
			ExchangeID:      exchangeID,
			ExchangeType:    exchangeType,
			ExchangeOrderID: trade.TradeID,
			Symbol:          symbol,
			Side:            side,
			PositionSide:    positionSide,
			Type:            "MARKET",
			OrderAction:     orderAction,
			Quantity:        trade.Quantity,
			Price:           trade.Price,
			Status:          "FILLED",
			FilledQuantity:  trade.Quantity,
			AvgFillPrice:    trade.Price,
			Commission:      trade.Fee,
			FilledAt:        tradeTimeMs,
			CreatedAt:       tradeTimeMs,
			UpdatedAt:       tradeTimeMs,
		}

		// 插入订单记录
		if err := orderStore.CreateOrder(orderRecord); err != nil {
			logger.Infof("  ⚠️ 同步交易 %s 失败：%v", trade.TradeID, err)
			continue
		}

		// 创建成交记录，使用 UTC Unix 毫秒时间戳
		fillRecord := &store.TraderFill{
			TraderID:        traderID,
			ExchangeID:      exchangeID,
			ExchangeType:    exchangeType,
			OrderID:         orderRecord.ID,
			ExchangeOrderID: trade.TradeID,
			ExchangeTradeID: trade.TradeID,
			Symbol:          symbol,
			Side:            side,
			Price:           trade.Price,
			Quantity:        trade.Quantity,
			QuoteQuantity:   trade.Price * trade.Quantity,
			Commission:      trade.Fee,
			CommissionAsset: "USDT",
			RealizedPnL:     trade.RealizedPnL,
			IsMaker:         false,
			CreatedAt:       tradeTimeMs,
		}

		if err := orderStore.CreateFill(fillRecord); err != nil {
			logger.Infof("  ⚠️ 同步交易 %s 的成交失败：%v", trade.TradeID, err)
		}

		// 使用 PositionBuilder 创建或更新仓位记录
		if err := posBuilder.ProcessTrade(
			traderID, exchangeID, exchangeType,
			symbol, positionSide, orderAction,
			trade.Quantity, trade.Price, trade.Fee, trade.RealizedPnL,
			tradeTimeMs, trade.TradeID,
		); err != nil {
			logger.Infof("  ⚠️ 同步交易 %s 的仓位失败：%v", trade.TradeID, err)
		} else {
			logger.Infof("  📍 已更新交易对应仓位：%s（action：%s，qty：%.6f）", trade.TradeID, orderAction, trade.Quantity)
		}

		syncedCount++
		logger.Infof("  ✅ 已同步交易：%s %s %s qty=%.6f price=%.6f pnl=%.2f fee=%.6f action=%s time=%s（UTC）",
			trade.TradeID, symbol, side, trade.Quantity, trade.Price, trade.RealizedPnL, trade.Fee, orderAction,
			trade.Time.UTC().Format("01-02 15:04:05"))
	}

	// 将 lastSyncTime 更新为最新成交时间（而非当前时间！）
	// 确保下次同步从上次中断处开始，而不是从“现在”开始
	// allTrades 已按时间升序排序，因此最后一个元素最新
	if len(allTrades) > 0 && len(failedSymbols) == 0 {
		latestTradeTimeMs := allTrades[len(allTrades)-1].Time.UTC().UnixMilli()
		binanceSyncStateMutex.Lock()
		binanceSyncState[exchangeID] = latestTradeTimeMs
		binanceSyncStateMutex.Unlock()
		logger.Infof("📅 已将 lastSyncTime 更新为最新交易时间：%s（UTC）",
			time.UnixMilli(latestTradeTimeMs).UTC().Format("2006-01-02 15:04:05"))
	} else if len(failedSymbols) > 0 {
		logger.Infof("  ⚠️ %d 个 symbol 失败，不更新 lastSyncTime，以便下次重试：%v", len(failedSymbols), failedSymbols)
	}

	logger.Infof("✅ Binance 订单同步完成：同步 %d 笔新交易，跳过 %d 笔（已存在）", syncedCount, skippedCount)
	return nil
}

// getPositionSymbols 返回具有活跃仓位的 symbol 列表
// 在 COMMISSION 检测失败时作为回退
func (t *FuturesTrader) getPositionSymbols() []string {
	return t.getPositionSymbolsContext(context.Background())
}

func (t *FuturesTrader) getPositionSymbolsContext(ctx context.Context) []string {
	positions, err := t.GetPositionsContext(ctx)
	if err != nil {
		return nil
	}

	var symbols []string
	for _, pos := range positions {
		if symbol, ok := pos["symbol"].(string); ok && symbol != "" {
			symbols = append(symbols, symbol)
		}
	}
	return symbols
}

// determineOrderAction 根据成交数据确定订单动作
func (t *FuturesTrader) determineOrderAction(side, positionSide string, realizedPnL float64) string {
	side = strings.ToUpper(side)
	positionSide = strings.ToUpper(positionSide)

	// 如果存在已实现 PnL，很可能是平仓成交
	isClose := realizedPnL != 0

	if positionSide == "LONG" || positionSide == "" {
		if side == "BUY" {
			if isClose {
				return "close_short" // 买入平空
			}
			return "open_long"
		} else {
			if isClose {
				return "close_long" // 卖出平多
			}
			return "open_short"
		}
	} else if positionSide == "SHORT" {
		if side == "SELL" {
			if isClose {
				return "close_long"
			}
			return "open_short"
		} else {
			if isClose {
				return "close_short"
			}
			return "open_long"
		}
	}

	// 默认回退
	if side == "BUY" {
		return "open_long"
	}
	return "open_short"
}

// RunOrderSync 在当前调用方 goroutine 中运行同步循环并在退出前等待在途同步。
func (t *FuturesTrader) RunOrderSync(ctx context.Context, traderID string, exchangeID string, exchangeType string, st *store.Store, interval time.Duration) error {
	// 首次同步立即运行，但由同一个受管 context 控制。
	logger.Infof("🔄 正在执行首次 Binance 订单同步...")
	if err := t.SyncOrdersFromBinanceContext(ctx, traderID, exchangeID, exchangeType, st); err != nil && ctx.Err() == nil {
		logger.Infof("⚠️  首次 Binance 订单同步失败：%v", err)
	}
	return syncloop.RunContext(ctx, interval, "Binance", func(ctx context.Context) error {
		return t.SyncOrdersFromBinanceContext(ctx, traderID, exchangeID, exchangeType, st)
	})
}

package lighter

import (
	"fmt"
	"nofx/logger"
	"nofx/market"
	"nofx/store"
	"nofx/trader/syncloop"
	"sort"
	"strings"
	"time"
)

// SyncOrdersFromLighter 将 Lighter 交易所成交历史同步到本地数据库
// 同时创建或更新仓位记录，确保订单、成交和仓位数据一致
// exchangeID：交易所账户 UUID（来自 exchanges.id）
// exchangeType：交易所类型（"lighter"）
func (t *LighterTraderV2) SyncOrdersFromLighter(traderID string, exchangeID string, exchangeType string, st *store.Store) error {
	if st == nil {
		return fmt.Errorf("store is nil")
	}

	// 获取最近 24 小时的成交记录
	startTime := time.Now().Add(-24 * time.Hour)

	logger.Infof("🔄 Syncing Lighter trades from: %s", startTime.Format(time.RFC3339))

	// 使用 GetTrades 方法获取成交记录（与其他交易所相同）
	trades, err := t.GetTrades(startTime, 100)
	if err != nil {
		return fmt.Errorf("failed to get trades: %w", err)
	}

	logger.Infof("📥 Received %d trades from Lighter", len(trades))

	// 按时间升序排列成交记录（最早优先），以便正确重建仓位
	sort.Slice(trades, func(i, j int) bool {
		return trades[i].Time.UnixMilli() < trades[j].Time.UnixMilli()
	})

	// 逐笔处理成交（不使用长事务，避免死锁）
	orderStore := st.Order()
	positionStore := st.Position()
	posBuilder := store.NewPositionBuilder(positionStore)

	syncedCount := 0
	for _, trade := range trades {
		// 检查成交是否已存在（使用 UUID 形式的 exchangeID，而非交易所类型）
		existing, err := orderStore.GetOrderByExchangeID(exchangeID, trade.TradeID)
		if err == nil && existing != nil {
			continue // 成交已存在，跳过
		}

		// 规范化 symbol（添加 USDT 后缀）
		symbol := market.Normalize(trade.Symbol)

		// 使用 TradeRecord 中的 OrderAction（由 GetTrades 中的仓位变化确定）
		// 这比根据数据库状态猜测更准确
		positionSide := trade.PositionSide
		orderAction := trade.OrderAction
		side := trade.Side

		// OrderAction 为空时回退（更新后的 GetTrades 不应出现）
		if orderAction == "" {
			if strings.ToUpper(side) == "BUY" {
				positionSide = "LONG"
				orderAction = "open_long"
			} else {
				positionSide = "SHORT"
				orderAction = "open_short"
			}
		}

		// 创建订单记录，使用 UTC Unix 毫秒时间戳
		tradeTimeMs := trade.Time.UTC().UnixMilli()
		orderRecord := &store.TraderOrder{
			TraderID:        traderID,
			ExchangeID:      exchangeID,   // UUID
			ExchangeType:    exchangeType, // 交易所类型
			ExchangeOrderID: trade.TradeID,
			Symbol:          symbol,
			Side:            strings.ToUpper(side),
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
			logger.Infof("  ⚠️ Failed to sync trade %s: %v", trade.TradeID, err)
			continue
		}

		// 创建成交记录，使用 UTC Unix 毫秒时间戳
		fillRecord := &store.TraderFill{
			TraderID:        traderID,
			ExchangeID:      exchangeID,   // UUID
			ExchangeType:    exchangeType, // 交易所类型
			OrderID:         orderRecord.ID,
			ExchangeOrderID: trade.TradeID,
			ExchangeTradeID: trade.TradeID,
			Symbol:          symbol,
			Side:            strings.ToUpper(side),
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
			logger.Infof("  ⚠️ Failed to sync fill for trade %s: %v", trade.TradeID, err)
		}

		// 使用 PositionBuilder 创建或更新仓位记录
		if err := posBuilder.ProcessTrade(
			traderID, exchangeID, exchangeType,
			symbol, positionSide, orderAction,
			trade.Quantity, trade.Price, trade.Fee, trade.RealizedPnL,
			tradeTimeMs, trade.TradeID,
		); err != nil {
			logger.Infof("  ⚠️ Failed to sync position for trade %s: %v", trade.TradeID, err)
		} else {
			logger.Infof("  📍 Position updated for trade: %s (action: %s, qty: %.6f)", trade.TradeID, orderAction, trade.Quantity)
		}

		syncedCount++
		logger.Infof("  ✅ Synced trade: %s %s %s qty=%.6f price=%.6f pnl=%.2f fee=%.6f action=%s",
			trade.TradeID, symbol, side, trade.Quantity, trade.Price, trade.RealizedPnL, trade.Fee, orderAction)
	}

	logger.Infof("✅ Order sync completed: %d new trades synced", syncedCount)
	return nil
}

// StartOrderSync 启动后台订单同步任务
func (t *LighterTraderV2) StartOrderSync(traderID string, exchangeID string, exchangeType string, st *store.Store, interval time.Duration, stop <-chan struct{}) {
	syncloop.Run(stop, interval, "Lighter", func() error {
		err := t.SyncOrdersFromLighter(traderID, exchangeID, exchangeType, st)
		// 404 仅表示账户尚无成交 —— 视为
		// 成功的空同步，以避免日志刷屏和无意义退避。
		if err != nil && strings.Contains(err.Error(), "status 404") {
			return nil
		}
		return err
	})
}

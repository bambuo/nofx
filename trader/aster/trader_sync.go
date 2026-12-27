package aster

import (
	"context"
	"fmt"
	"nofx/logger"
	"nofx/market"
	"nofx/store"
	"nofx/trader/syncloop"
	"sort"
	"strings"
	"time"
)

// SyncOrdersFromAster 将 Aster 交易所订单历史同步到本地数据库
// 同时创建或更新仓位记录，确保订单、成交和仓位数据一致
// exchangeID：交易所账户 UUID（来自 exchanges.id）
// exchangeType：交易所类型（"aster"）
func (t *AsterTrader) SyncOrdersFromAster(traderID string, exchangeID string, exchangeType string, st *store.Store) error {
	return t.SyncOrdersFromAsterContext(context.Background(), traderID, exchangeID, exchangeType, st)
}

func (t *AsterTrader) SyncOrdersFromAsterContext(ctx context.Context, traderID string, exchangeID string, exchangeType string, st *store.Store) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if st == nil {
		return fmt.Errorf("store is nil")
	}

	// 获取最近 24 小时的成交记录
	startTime := time.Now().Add(-24 * time.Hour)

	logger.Infof("🔄 正在从 %s 同步 Aster 交易", startTime.Format(time.RFC3339))

	// 使用 GetTrades 方法获取成交记录
	trades, err := t.GetTradesContext(ctx, startTime, 500)
	if err != nil {
		return fmt.Errorf("failed to get trades: %w", err)
	}

	logger.Infof("📥 从 Aster 收到 %d 笔交易", len(trades))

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
		if err := ctx.Err(); err != nil {
			return err
		}
		// 检查成交是否已存在（使用 UUID 形式的 exchangeID，而非交易所类型）
		existing, err := orderStore.GetOrderByExchangeID(exchangeID, trade.TradeID)
		if err == nil && existing != nil {
			continue // 订单已存在，跳过
		}

		// 规范化交易符号
		symbol := market.Normalize(trade.Symbol)

		// 根据 side、positionSide 和 realizedPnL 确定订单动作
		// Aster 使用单向持仓模式（BOTH），因此需根据 PnL 推断
		// - RealizedPnL != 0 表示平仓成交
		// - RealizedPnL == 0 表示开仓成交
		orderAction := deriveAsterOrderAction(trade.Side, trade.PositionSide, trade.RealizedPnL)

		// 根据订单动作判断仓位方向
		positionSide := "LONG"
		if strings.Contains(orderAction, "short") {
			positionSide = "SHORT"
		}

		// 规范化方向后持久化
		side := strings.ToUpper(trade.Side)

		// 创建订单记录，使用 UTC Unix 毫秒时间戳
		tradeTimeMs := trade.Time.UTC().UnixMilli()
		orderRecord := &store.TraderOrder{
			TraderID:        traderID,
			ExchangeID:      exchangeID,   // UUID
			ExchangeType:    exchangeType, // 交易所类型
			ExchangeOrderID: trade.TradeID,
			Symbol:          symbol,
			Side:            side,
			PositionSide:    "BOTH", // Aster 使用单向持仓模式
			Type:            "LIMIT",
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
			ExchangeID:      exchangeID,   // UUID
			ExchangeType:    exchangeType, // 交易所类型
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
		logger.Infof("  ✅ 已同步交易：%s %s %s qty=%.6f price=%.6f pnl=%.2f fee=%.6f action=%s",
			trade.TradeID, symbol, side, trade.Quantity, trade.Price, trade.RealizedPnL, trade.Fee, orderAction)
	}

	logger.Infof("✅ Aster 订单同步完成：共同步 %d 笔新交易", syncedCount)
	return nil
}

// deriveAsterOrderAction 根据成交详情确定订单动作
// Aster 使用单向持仓模式（BOTH），因此根据以下信息推断：
// - Side：BUY 或 SELL
// - RealizedPnL：非零表示平仓成交
func deriveAsterOrderAction(side, positionSide string, realizedPnL float64) string {
	side = strings.ToUpper(side)
	positionSide = strings.ToUpper(positionSide)

	// 检查是否为平仓成交（有已实现 PnL）
	isClose := realizedPnL != 0

	if positionSide == "LONG" {
		if isClose {
			return "close_long"
		}
		return "open_long"
	} else if positionSide == "SHORT" {
		if isClose {
			return "close_short"
		}
		return "open_short"
	} else {
		// BOTH 模式 —— 根据方向和 PnL 推断
		if side == "BUY" {
			if isClose {
				return "close_short" // 买入平空
			}
			return "open_long" // 买入开多
		} else {
			if isClose {
				return "close_long" // 卖出平多
			}
			return "open_short" // 卖出开空
		}
	}
}

// RunOrderSync 在当前调用方 goroutine 中运行同步循环并在退出前等待在途同步。
func (t *AsterTrader) RunOrderSync(ctx context.Context, traderID string, exchangeID string, exchangeType string, st *store.Store, interval time.Duration) error {
	return syncloop.RunContextObserved(ctx, interval, "Aster", traderID, func(ctx context.Context) error {
		return t.SyncOrdersFromAsterContext(ctx, traderID, exchangeID, exchangeType, st)
	})
}

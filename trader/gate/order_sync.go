package gate

import (
	"context"
	"fmt"
	"nofx/logger"
	"nofx/market"
	"nofx/store"
	"nofx/trader/syncloop"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/antihax/optional"
	"github.com/gateio/gateapi-go/v6"
)

// GateTrade 表示 Gate 成交历史中的成交记录
type GateTrade struct {
	Symbol      string
	TradeID     string
	OrderID     string
	Side        string // 买入或卖出
	FillPrice   float64
	FillQty     float64 // 以基础币种计（例如 ETH），而非合约张数
	Fee         float64
	FeeAsset    string
	ExecTime    time.Time
	ProfitLoss  float64
	OrderType   string
	OrderAction string // 动作取值：open_long、open_short、close_long、close_short
}

// GetTrades 从 Gate 获取交易/成交记录
func (t *GateTrader) GetTrades(startTime time.Time, limit int) ([]GateTrade, error) {
	return t.GetTradesContext(context.Background(), startTime, limit)
}

func (t *GateTrader) GetTradesContext(ctx context.Context, startTime time.Time, limit int) ([]GateTrade, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	ctx = context.WithValue(ctx, gateapi.ContextGateAPIV4, t.ctx.Value(gateapi.ContextGateAPIV4))
	if limit <= 0 {
		limit = 100
	}
	if limit > 100 {
		limit = 100 // Gate 最大数量限制
	}

	opts := &gateapi.GetMyTradesOpts{
		Limit: optional.NewInt32(int32(limit)),
	}

	// 从 Gate API 获取成交
	trades, _, err := t.client.FuturesApi.GetMyTrades(ctx, "usdt", opts)
	if err != nil {
		return nil, fmt.Errorf("failed to get trade history: %w", err)
	}

	logger.Infof("📥 从 Gate 收到 %d 笔交易", len(trades))

	result := make([]GateTrade, 0, len(trades))

	for _, trade := range trades {
		// 按开始时间筛选
		createTime := int64(trade.CreateTime)
		if createTime < startTime.Unix() {
			continue
		}

		fillPrice, err := strconv.ParseFloat(trade.Price, 64)
		if err != nil || fillPrice == 0 {
			logger.Infof("⚠️  Gate 交易 %d：fillPrice 解析异常 - raw='%s'，parsed=%.8f，err=%v",
				trade.Id, trade.Price, fillPrice, err)
		}

		// 获取此合约的 quanto_multiplier 以将 size 转换为基础币种
		quantoMultiplier := 1.0
		contract, err := t.getContract(trade.Contract)
		if err == nil && contract != nil {
			qm, _ := strconv.ParseFloat(contract.QuantoMultiplier, 64)
			if qm > 0 {
				quantoMultiplier = qm
			}
		}

		// 将合约规模转换为实际数量
		absSize := trade.Size
		if absSize < 0 {
			absSize = -absSize
		}
		fillQty := float64(absSize) * quantoMultiplier

		// 根据 size 和 close_size 确定方向与订单动作
		// Gate 的 close_size 字段判断成交是开仓还是平仓：
		// close_size=0 && size>0：开多
		// close_size=0 && size<0：开空
		// close_size>0 && size>0：平空（若 size > close_size，也可能开多）
		// close_size<0 && size<0：平多（若 |size| > |close_size|，也可能开空）
		side := "BUY"
		orderAction := "open_long"

		if trade.Size > 0 {
			side = "BUY"
			if trade.CloseSize > 0 {
				// 平空头仓位
				orderAction = "close_short"
			} else {
				// 开多头仓位
				orderAction = "open_long"
			}
		} else if trade.Size < 0 {
			side = "SELL"
			if trade.CloseSize < 0 {
				// 平多头仓位
				orderAction = "close_long"
			} else {
				// 开空头仓位
				orderAction = "open_short"
			}
		}

		// 计算手续费（Gate 以负值返回手续费）
		fee, _ := strconv.ParseFloat(trade.Fee, 64)
		if fee < 0 {
			fee = -fee
		}

		// 对已平仓仓位估算 PnL（Gate 成交记录不直接提供）
		pnl := 0.0
		if strings.Contains(orderAction, "close") {
			// PnL 需要根据仓位历史计算
			// 目前保留为 0，由仓位构建器处理
		}

		gateTrade := GateTrade{
			Symbol:      trade.Contract,
			TradeID:     fmt.Sprintf("%d", trade.Id),
			OrderID:     trade.OrderId,
			Side:        side,
			FillPrice:   fillPrice,
			FillQty:     fillQty,
			Fee:         fee,
			FeeAsset:    "USDT",
			ExecTime:    time.Unix(createTime, 0).UTC(),
			ProfitLoss:  pnl,
			OrderType:   "MARKET",
			OrderAction: orderAction,
		}

		result = append(result, gateTrade)
	}

	return result, nil
}

// SyncOrdersFromGate 将 Gate 交易所订单历史同步到本地数据库
// 同时创建或更新仓位记录，确保订单、成交和仓位数据一致
// exchangeID：交易所账户 UUID（来自 exchanges.id）
// exchangeType：交易所类型（"gate"）
func (t *GateTrader) SyncOrdersFromGate(traderID string, exchangeID string, exchangeType string, st *store.Store) error {
	return t.SyncOrdersFromGateContext(context.Background(), traderID, exchangeID, exchangeType, st)
}

func (t *GateTrader) SyncOrdersFromGateContext(ctx context.Context, traderID string, exchangeID string, exchangeType string, st *store.Store) error {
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

	logger.Infof("🔄 正在从 %s 同步 Gate 交易", startTime.Format(time.RFC3339))

	// 使用 GetTrades 方法获取成交记录
	trades, err := t.GetTradesContext(ctx, startTime, 100)
	if err != nil {
		return fmt.Errorf("failed to get trades: %w", err)
	}

	logger.Infof("📥 从 Gate 收到 %d 笔交易", len(trades))

	// 按时间升序排列成交记录（最早优先），以便正确重建仓位
	sort.Slice(trades, func(i, j int) bool {
		return trades[i].ExecTime.UnixMilli() < trades[j].ExecTime.UnixMilli()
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
		// 规范化 symbol（Gate 使用 BTC_USDT，规范化为 BTCUSDT）
		symbol := market.Normalize(strings.ReplaceAll(trade.Symbol, "_", ""))

		// 根据订单动作判断仓位方向
		positionSide := "LONG"
		if strings.Contains(trade.OrderAction, "short") {
			positionSide = "SHORT"
		}

		execTimeMs := trade.ExecTime.UTC().UnixMilli()

		// 检查成交是否已存在（使用 UUID 形式的 exchangeID，而非交易所类型）
		existing, err := orderStore.GetOrderByExchangeID(exchangeID, trade.TradeID)
		if err == nil && existing != nil {
			// 订单已存在，但仍尝试为平仓成交更新仓位
			// 处理订单已创建但仓位更新失败的情况
			if strings.HasPrefix(trade.OrderAction, "close_") && trade.FillPrice > 0 {
				if err := posBuilder.ProcessTrade(
					traderID, exchangeID, exchangeType,
					symbol, positionSide, trade.OrderAction,
					trade.FillQty, trade.FillPrice, trade.Fee, trade.ProfitLoss,
					execTimeMs, trade.TradeID,
				); err != nil {
					logger.Infof("  ⚠️ 重试更新已有交易 %s 的仓位失败：%v", trade.TradeID, err)
				}
			}
			continue
		}

		// 规范化方向后持久化
		side := strings.ToUpper(trade.Side)

		// 创建订单记录
		orderRecord := &store.TraderOrder{
			TraderID:        traderID,
			ExchangeID:      exchangeID,   // UUID
			ExchangeType:    exchangeType, // 交易所类型
			ExchangeOrderID: trade.TradeID,
			Symbol:          symbol,
			Side:            side,
			PositionSide:    "BOTH", // Gate 使用单向持仓模式
			Type:            trade.OrderType,
			OrderAction:     trade.OrderAction,
			Quantity:        trade.FillQty,
			Price:           trade.FillPrice,
			Status:          "FILLED",
			FilledQuantity:  trade.FillQty,
			AvgFillPrice:    trade.FillPrice,
			Commission:      trade.Fee,
			FilledAt:        execTimeMs,
			CreatedAt:       execTimeMs,
			UpdatedAt:       execTimeMs,
		}

		// 插入订单记录
		if err := orderStore.CreateOrder(orderRecord); err != nil {
			logger.Infof("  ⚠️ 同步交易 %s 失败：%v", trade.TradeID, err)
			continue
		}

		// 创建成交记录，使用 UTC 毫秒时间戳
		fillRecord := &store.TraderFill{
			TraderID:        traderID,
			ExchangeID:      exchangeID,   // UUID
			ExchangeType:    exchangeType, // 交易所类型
			OrderID:         orderRecord.ID,
			ExchangeOrderID: trade.OrderID,
			ExchangeTradeID: trade.TradeID,
			Symbol:          symbol,
			Side:            side,
			Price:           trade.FillPrice,
			Quantity:        trade.FillQty,
			QuoteQuantity:   trade.FillPrice * trade.FillQty,
			Commission:      trade.Fee,
			CommissionAsset: trade.FeeAsset,
			RealizedPnL:     trade.ProfitLoss,
			IsMaker:         false,
			CreatedAt:       execTimeMs,
		}

		if err := orderStore.CreateFill(fillRecord); err != nil {
			logger.Infof("  ⚠️ 同步交易 %s 的成交失败：%v", trade.TradeID, err)
		}

		// 使用 PositionBuilder 创建或更新仓位记录
		// 调试：记录传入价格以确保不为 0
		if trade.FillPrice <= 0 {
			logger.Infof("  ⚠️ 警告：交易 %s 的 FillPrice=%.10f（无效），跳过仓位更新", trade.TradeID, trade.FillPrice)
		} else {
			if err := posBuilder.ProcessTrade(
				traderID, exchangeID, exchangeType,
				symbol, positionSide, trade.OrderAction,
				trade.FillQty, trade.FillPrice, trade.Fee, trade.ProfitLoss,
				execTimeMs, trade.TradeID,
			); err != nil {
				logger.Infof("  ⚠️ 同步交易 %s 的仓位失败：%v", trade.TradeID, err)
			} else {
				logger.Infof("  📍 已更新交易对应仓位：%s（action：%s，qty：%.6f，price：%.10f）", trade.TradeID, trade.OrderAction, trade.FillQty, trade.FillPrice)
			}
		}

		syncedCount++
		logger.Infof("  ✅ 已同步交易：%s %s %s qty=%.6f price=%.6f pnl=%.2f fee=%.6f action=%s",
			trade.TradeID, symbol, side, trade.FillQty, trade.FillPrice, trade.ProfitLoss, trade.Fee, trade.OrderAction)
	}

	logger.Infof("✅ Gate 订单同步完成：共同步 %d 笔新交易", syncedCount)
	return nil
}

// RunOrderSync 在当前调用方 goroutine 中运行同步循环并在退出前等待在途同步。
func (t *GateTrader) RunOrderSync(ctx context.Context, traderID string, exchangeID string, exchangeType string, st *store.Store, interval time.Duration) error {
	return syncloop.RunContextObserved(ctx, interval, "Gate", traderID, func(ctx context.Context) error {
		return t.SyncOrdersFromGateContext(ctx, traderID, exchangeID, exchangeType, st)
	})
}

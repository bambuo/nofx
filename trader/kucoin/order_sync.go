package kucoin

import (
	"context"
	"encoding/json"
	"fmt"
	"nofx/logger"
	"nofx/store"
	"nofx/trader/syncloop"
	"nofx/trader/types"
	"sort"
	"strings"
	"time"
)

// KuCoinTrade 表示 KuCoin 成交历史中的成交记录
type KuCoinTrade struct {
	Symbol      string
	TradeID     string
	OrderID     string
	Side        string // 买入或卖出
	FillPrice   float64
	FillQty     float64 // 以基础币种计（例如 ETH），而非张数
	Fee         float64
	FeeAsset    string
	ExecTime    time.Time
	ProfitLoss  float64
	OrderAction string // 动作取值：open_long、open_short、close_long、close_short
}

// GetTrades 从 KuCoin 获取交易/成交记录
func (t *KuCoinTrader) GetTrades(startTime time.Time, limit int) ([]KuCoinTrade, error) {
	return t.GetTradesContext(context.Background(), startTime, limit)
}

func (t *KuCoinTrader) GetTradesContext(ctx context.Context, startTime time.Time, limit int) ([]KuCoinTrade, error) {
	if limit <= 0 {
		limit = 100
	}
	if limit > 100 {
		limit = 100 // KuCoin 最大数量限制
	}

	// 构建查询路径
	path := fmt.Sprintf("%s?pageSize=%d", kucoinFillsPath, limit)
	if !startTime.IsZero() {
		path += fmt.Sprintf("&startAt=%d", startTime.UnixMilli())
	}

	data, err := t.doRequestContext(ctx, "GET", path, nil)
	if err != nil {
		return nil, fmt.Errorf("failed to get trade history: %w", err)
	}

	var response struct {
		CurrentPage int `json:"currentPage"`
		PageSize    int `json:"pageSize"`
		TotalNum    int `json:"totalNum"`
		TotalPage   int `json:"totalPage"`
		Items       []struct {
			Symbol      string `json:"symbol"`
			TradeId     string `json:"tradeId"`
			OrderId     string `json:"orderId"`
			Side        string `json:"side"`
			Price       string `json:"price"`
			Size        int64  `json:"size"`
			Value       string `json:"value"`       // 以计价币种计的成交价值
			Fee         string `json:"fee"`         // 总手续费
			FeeRate     string `json:"feeRate"`     // 手续费率
			FeeCurrency string `json:"feeCurrency"` // 手续费币种（USDT）
			OpenFeePay  string `json:"openFeePay"`  // 开仓手续费（>0 表示开仓成交）
			CloseFeePay string `json:"closeFeePay"` // 平仓手续费（>0 表示平仓成交）
			TradeTime   int64  `json:"tradeTime"`   // Nanoseconds
			MarginMode  string `json:"marginMode"`  // CROSS 或 ISOLATED
			OrderType   string `json:"orderType"`   // 订单类型：market、limit
		} `json:"items"`
	}

	if err := json.Unmarshal(data, &response); err != nil {
		return nil, fmt.Errorf("failed to parse trade history: %w", err)
	}

	logger.Infof("📥 从 KuCoin 收到 %d 笔交易", len(response.Items))

	result := make([]KuCoinTrade, 0, len(response.Items))

	for _, trade := range response.Items {
		// 从字符串解析数值
		var fillPrice, fee, openFeePay, closeFeePay float64
		fmt.Sscanf(trade.Price, "%f", &fillPrice)
		fmt.Sscanf(trade.Fee, "%f", &fee)
		fmt.Sscanf(trade.OpenFeePay, "%f", &openFeePay)
		fmt.Sscanf(trade.CloseFeePay, "%f", &closeFeePay)

		// 从合约信息获取乘数
		symbol := t.convertSymbolBack(trade.Symbol)
		var multiplier float64
		contract, err := t.getContract(symbol)
		if err == nil && contract != nil {
			multiplier = contract.Multiplier
		} else {
			// 根据 symbol 使用默认乘数
			if strings.Contains(symbol, "BTC") {
				multiplier = 0.001
			} else {
				multiplier = 0.01 // 山寨币默认值
			}
		}

		// 将张数转换为实际数量
		absSize := trade.Size
		if absSize < 0 {
			absSize = -absSize
		}
		fillQty := float64(absSize) * multiplier

		// 确定方向和订单动作
		// KuCoin 使用 openFeePay/closeFeePay 表示成交是开仓还是平仓
		side := strings.ToUpper(trade.Side) // BUY 或 SELL
		isClosing := closeFeePay > 0

		var orderAction string
		if trade.Side == "buy" {
			if isClosing {
				// 买入平空
				orderAction = "close_short"
			} else {
				// 买入开多
				orderAction = "open_long"
			}
		} else { // sell
			if isClosing {
				// 卖出平多
				orderAction = "close_long"
			} else {
				// 卖出开空
				orderAction = "open_short"
			}
		}

		// 成交时间单位为纳秒
		execTime := time.Unix(0, trade.TradeTime)

		result = append(result, KuCoinTrade{
			Symbol:      symbol,
			TradeID:     trade.TradeId,
			OrderID:     trade.OrderId,
			Side:        side,
			FillPrice:   fillPrice,
			FillQty:     fillQty,
			Fee:         fee,
			FeeAsset:    trade.FeeCurrency,
			ExecTime:    execTime,
			ProfitLoss:  0, // KuCoin fills API 不返回逐笔 PnL
			OrderAction: orderAction,
		})
	}

	// 按执行时间排序（最旧在前）
	sort.Slice(result, func(i, j int) bool {
		return result[i].ExecTime.Before(result[j].ExecTime)
	})

	return result, nil
}

// GetRecentTrades 获取近期成交（更快，无分页）
func (t *KuCoinTrader) GetRecentTrades() ([]KuCoinTrade, error) {
	data, err := t.doRequest("GET", kucoinRecentFillsPath, nil)
	if err != nil {
		return nil, fmt.Errorf("failed to get recent trades: %w", err)
	}

	var trades []struct {
		Symbol      string `json:"symbol"`
		TradeId     string `json:"tradeId"`
		OrderId     string `json:"orderId"`
		Side        string `json:"side"`
		Price       string `json:"price"`
		Size        int64  `json:"size"`
		Fee         string `json:"fee"`
		FeeCurrency string `json:"feeCurrency"`
		OpenFeePay  string `json:"openFeePay"`
		CloseFeePay string `json:"closeFeePay"`
		TradeTime   int64  `json:"tradeTime"`
	}

	if err := json.Unmarshal(data, &trades); err != nil {
		return nil, fmt.Errorf("failed to parse recent trades: %w", err)
	}

	result := make([]KuCoinTrade, 0, len(trades))

	for _, trade := range trades {
		var fillPrice, fee, openFeePay, closeFeePay float64
		fmt.Sscanf(trade.Price, "%f", &fillPrice)
		fmt.Sscanf(trade.Fee, "%f", &fee)
		fmt.Sscanf(trade.OpenFeePay, "%f", &openFeePay)
		fmt.Sscanf(trade.CloseFeePay, "%f", &closeFeePay)

		// 从合约信息获取乘数
		symbol := t.convertSymbolBack(trade.Symbol)
		var multiplier float64
		contract, err := t.getContract(symbol)
		if err == nil && contract != nil {
			multiplier = contract.Multiplier
		} else {
			if strings.Contains(symbol, "BTC") {
				multiplier = 0.001
			} else {
				multiplier = 0.01
			}
		}

		absSize := trade.Size
		if absSize < 0 {
			absSize = -absSize
		}
		fillQty := float64(absSize) * multiplier

		side := strings.ToUpper(trade.Side)
		isClosing := closeFeePay > 0

		var orderAction string
		if trade.Side == "buy" {
			if isClosing {
				orderAction = "close_short"
			} else {
				orderAction = "open_long"
			}
		} else {
			if isClosing {
				orderAction = "close_long"
			} else {
				orderAction = "open_short"
			}
		}

		execTime := time.Unix(0, trade.TradeTime)

		result = append(result, KuCoinTrade{
			Symbol:      symbol,
			TradeID:     trade.TradeId,
			OrderID:     trade.OrderId,
			Side:        side,
			FillPrice:   fillPrice,
			FillQty:     fillQty,
			Fee:         fee,
			FeeAsset:    trade.FeeCurrency,
			ExecTime:    execTime,
			ProfitLoss:  0,
			OrderAction: orderAction,
		})
	}

	return result, nil
}

// ToTradeRecord 将 KuCoinTrade 转换为 types.TradeRecord
func (t *KuCoinTrade) ToTradeRecord() types.TradeRecord {
	// 根据订单动作判断仓位方向
	positionSide := "LONG"
	if strings.Contains(t.OrderAction, "short") {
		positionSide = "SHORT"
	}

	return types.TradeRecord{
		TradeID:      t.TradeID,
		Symbol:       t.Symbol,
		Side:         t.Side,
		PositionSide: positionSide,
		OrderAction:  t.OrderAction,
		Price:        t.FillPrice,
		Quantity:     t.FillQty,
		RealizedPnL:  t.ProfitLoss,
		Fee:          t.Fee,
		Time:         t.ExecTime,
	}
}

// SyncOrdersFromKuCoin 将 KuCoin 交易所订单历史同步到本地数据库
// 同时创建或更新仓位记录，确保订单、成交和仓位数据一致
// exchangeID：交易所账户 UUID（来自 exchanges.id）
// exchangeType：交易所类型（"kucoin"）
func (t *KuCoinTrader) SyncOrdersFromKuCoin(traderID string, exchangeID string, exchangeType string, st *store.Store) error {
	return t.SyncOrdersFromKuCoinContext(context.Background(), traderID, exchangeID, exchangeType, st)
}

func (t *KuCoinTrader) SyncOrdersFromKuCoinContext(ctx context.Context, traderID string, exchangeID string, exchangeType string, st *store.Store) error {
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

	logger.Infof("🔄 正在从 %s 同步 KuCoin 交易", startTime.Format(time.RFC3339))

	// 使用 GetTrades 方法获取成交记录
	trades, err := t.GetTradesContext(ctx, startTime, 100)
	if err != nil {
		return fmt.Errorf("failed to get trades: %w", err)
	}

	logger.Infof("📥 从 KuCoin 收到 %d 笔交易", len(trades))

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
		// 检查成交是否已存在（使用 UUID 形式的 exchangeID，而非交易所类型）
		existing, err := orderStore.GetOrderByExchangeID(exchangeID, trade.TradeID)
		if err == nil && existing != nil {
			continue // 订单已存在，跳过
		}

		// symbol 已在 GetTrades 中规范化
		symbol := trade.Symbol

		// 根据订单动作判断仓位方向
		positionSide := "LONG"
		if strings.Contains(trade.OrderAction, "short") {
			positionSide = "SHORT"
		}

		// 规范化方向后持久化
		side := strings.ToUpper(trade.Side)

		// 创建订单记录，使用 UTC 毫秒时间戳避免时区问题
		execTimeMs := trade.ExecTime.UTC().UnixMilli()
		orderRecord := &store.TraderOrder{
			TraderID:        traderID,
			ExchangeID:      exchangeID,   // UUID
			ExchangeType:    exchangeType, // 交易所类型
			ExchangeOrderID: trade.TradeID,
			Symbol:          symbol,
			Side:            side,
			PositionSide:    "BOTH", // KuCoin 使用单向持仓模式
			Type:            "MARKET",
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
		if err := posBuilder.ProcessTrade(
			traderID, exchangeID, exchangeType,
			symbol, positionSide, trade.OrderAction,
			trade.FillQty, trade.FillPrice, trade.Fee, trade.ProfitLoss,
			execTimeMs, trade.TradeID,
		); err != nil {
			logger.Infof("  ⚠️ 同步交易 %s 的仓位失败：%v", trade.TradeID, err)
		} else {
			logger.Infof("  📍 已更新交易对应仓位：%s（action：%s，qty：%.6f）", trade.TradeID, trade.OrderAction, trade.FillQty)
		}

		syncedCount++
		logger.Infof("  ✅ 已同步交易：%s %s %s qty=%.6f price=%.6f pnl=%.2f fee=%.6f action=%s",
			trade.TradeID, symbol, side, trade.FillQty, trade.FillPrice, trade.ProfitLoss, trade.Fee, trade.OrderAction)
	}

	logger.Infof("✅ KuCoin 订单同步完成：共同步 %d 笔新交易", syncedCount)
	return nil
}

// RunOrderSync 在当前调用方 goroutine 中运行同步循环并在退出前等待在途同步。
func (t *KuCoinTrader) RunOrderSync(ctx context.Context, traderID string, exchangeID string, exchangeType string, st *store.Store, interval time.Duration) error {
	return syncloop.RunContextObserved(ctx, interval, "KuCoin", traderID, func(ctx context.Context) error {
		return t.SyncOrdersFromKuCoinContext(ctx, traderID, exchangeID, exchangeType, st)
	})
}

package bitget

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"nofx/logger"
	"nofx/market"
	"nofx/store"
	"nofx/trader/syncloop"
	"sort"
	"strconv"
	"strings"
	"time"
)

// BitgetTrade 表示 Bitget 成交历史中的成交记录
type BitgetTrade struct {
	Symbol      string
	TradeID     string
	OrderID     string
	Side        string // 买入或卖出
	FillPrice   float64
	FillQty     float64
	Fee         float64
	FeeAsset    string
	ExecTime    time.Time
	ProfitLoss  float64
	OrderType   string
	OrderAction string // 动作取值：open_long、open_short、close_long、close_short
}

// GetTrades 从 Bitget 获取交易/成交记录
func (t *BitgetTrader) GetTrades(startTime time.Time, limit int) ([]BitgetTrade, error) {
	return t.GetTradesContext(context.Background(), startTime, limit)
}

func (t *BitgetTrader) GetTradesContext(ctx context.Context, startTime time.Time, limit int) ([]BitgetTrade, error) {
	if limit <= 0 {
		limit = 100
	}
	if limit > 100 {
		limit = 100 // Bitget 最大上限为 100
	}

	params := url.Values{
		"productType": {"USDT-FUTURES"},
		"startTime":   {fmt.Sprintf("%d", startTime.UnixMilli())},
		"limit":       {fmt.Sprintf("%d", limit)},
	}

	data, err := t.doRequestContext(ctx, "GET", "/api/v2/mix/order/fill-history", params)
	if err != nil {
		return nil, fmt.Errorf("failed to get fill history: %w", err)
	}

	// Bitget 成交结构 —— 同时支持单向和对冲模式
	type BitgetFill struct {
		TradeID    string `json:"tradeId"`
		Symbol     string `json:"symbol"`
		OrderID    string `json:"orderId"`
		Side       string `json:"side"`       // 方向取值：buy、sell
		Price      string `json:"price"`      // 成交价格
		BaseVolume string `json:"baseVolume"` // 以基础币种计的成交数量
		Profit     string `json:"profit"`     // 已实现 PnL
		CTime      string `json:"cTime"`      // 成交时间（毫秒）
		TradeSide  string `json:"tradeSide"`  // 单向：buy_single/sell_single；对冲：open/close
		FeeDetail  []struct {
			FeeCoin  string `json:"feeCoin"`
			TotalFee string `json:"totalFee"`
		} `json:"feeDetail"`
	}

	// 先尝试解析封装响应（fillList 字段）
	var wrappedResp struct {
		FillList []BitgetFill `json:"fillList"`
	}

	// 尝试直接数组格式（Bitget V2 API 以直接数组返回 data）
	var directFills []BitgetFill

	// 先尝试封装格式
	if err := json.Unmarshal(data, &wrappedResp); err == nil && len(wrappedResp.FillList) > 0 {
		logger.Infof("🔍 Bitget：已按封装格式解析，fillList 数量：%d", len(wrappedResp.FillList))
		directFills = wrappedResp.FillList
	} else {
		// 尝试直接数组格式
		if err := json.Unmarshal(data, &directFills); err != nil {
			logger.Infof("⚠️ Bitget 成交历史解析失败，原始内容：%s", string(data))
			return nil, fmt.Errorf("failed to parse fills: %w", err)
		}
		logger.Infof("🔍 Bitget：已按直接数组解析，成交数量：%d", len(directFills))
	}

	trades := make([]BitgetTrade, 0, len(directFills))

	for _, fill := range directFills {
		fillPrice, _ := strconv.ParseFloat(fill.Price, 64)
		fillQty, _ := strconv.ParseFloat(fill.BaseVolume, 64)
		profit, _ := strconv.ParseFloat(fill.Profit, 64)
		cTime, _ := strconv.ParseInt(fill.CTime, 10, 64)

		// 从 feeDetail 数组提取手续费（Bitget V2 API）
		var fee float64
		var feeAsset string
		if len(fill.FeeDetail) > 0 {
			fee, _ = strconv.ParseFloat(fill.FeeDetail[0].TotalFee, 64)
			feeAsset = fill.FeeDetail[0].FeeCoin
		}

		// 根据 side 和 tradeSide 确定订单动作
		// Bitget 单向模式：buy_single（开多）、sell_single（平多）
		// Bitget 对冲模式：open + buy = open_long，close + sell = close_long
		orderAction := "open_long"
		side := strings.ToLower(fill.Side)
		tradeSide := strings.ToLower(fill.TradeSide)

		// 单向持仓模式（buy_single/sell_single）
		if tradeSide == "buy_single" {
			orderAction = "open_long"
		} else if tradeSide == "sell_single" {
			orderAction = "close_long"
		} else if tradeSide == "open" {
			// 对冲模式：open
			if side == "buy" {
				orderAction = "open_long"
			} else {
				orderAction = "open_short"
			}
		} else if tradeSide == "close" {
			// 对冲模式：close
			if side == "sell" {
				orderAction = "close_long"
			} else {
				orderAction = "close_short"
			}
		}

		trade := BitgetTrade{
			Symbol:      fill.Symbol,
			TradeID:     fill.TradeID,
			OrderID:     fill.OrderID,
			Side:        fill.Side,
			FillPrice:   fillPrice,
			FillQty:     fillQty,
			Fee:         -fee, // Bitget 返回负手续费，转换为正数
			FeeAsset:    feeAsset,
			ExecTime:    time.UnixMilli(cTime).UTC(),
			ProfitLoss:  profit,
			OrderType:   "MARKET",
			OrderAction: orderAction,
		}

		trades = append(trades, trade)
	}

	return trades, nil
}

// SyncOrdersFromBitget 将 Bitget 交易所订单历史同步到本地数据库
// 同时创建或更新仓位记录，确保订单、成交和仓位数据一致
// exchangeID：交易所账户 UUID（来自 exchanges.id）
// exchangeType：交易所类型（"bitget"）
func (t *BitgetTrader) SyncOrdersFromBitget(traderID string, exchangeID string, exchangeType string, st *store.Store) error {
	return t.SyncOrdersFromBitgetContext(context.Background(), traderID, exchangeID, exchangeType, st)
}

func (t *BitgetTrader) SyncOrdersFromBitgetContext(ctx context.Context, traderID string, exchangeID string, exchangeType string, st *store.Store) error {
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

	logger.Infof("🔄 正在从 %s 同步 Bitget 交易", startTime.Format(time.RFC3339))

	// 使用 GetTrades 方法获取成交记录
	trades, err := t.GetTradesContext(ctx, startTime, 100)
	if err != nil {
		return fmt.Errorf("failed to get trades: %w", err)
	}

	logger.Infof("📥 从 Bitget 收到 %d 笔交易", len(trades))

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

		// 规范化交易符号
		symbol := market.Normalize(trade.Symbol)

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
			PositionSide:    "BOTH", // Bitget 使用单向持仓模式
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

	logger.Infof("✅ Bitget 订单同步完成：共同步 %d 笔新交易", syncedCount)
	return nil
}

// RunOrderSync 在当前调用方 goroutine 中运行同步循环并在退出前等待在途同步。
func (t *BitgetTrader) RunOrderSync(ctx context.Context, traderID string, exchangeID string, exchangeType string, st *store.Store, interval time.Duration) error {
	return syncloop.RunContextObserved(ctx, interval, "Bitget", traderID, func(ctx context.Context) error {
		return t.SyncOrdersFromBitgetContext(ctx, traderID, exchangeID, exchangeType, st)
	})
}

package okx

import (
	"context"
	"encoding/json"
	"fmt"
	"nofx/logger"
	"nofx/market"
	"nofx/store"
	"nofx/trader/syncloop"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/shopspring/decimal"
)

// OKXTrade 表示来自 OKX 成交历史的成交记录
type OKXTrade struct {
	InstID      string
	Symbol      string
	TradeID     string
	OrderID     string
	Side        string // 买入或卖出
	PosSide     string // long 或 short
	FillPrice   float64
	FillQty     float64 // 以合约张数计
	FillQtyBase float64 // 以基础资产计（BTC、ETH 等）
	Fee         float64
	FeeAsset    string
	ExecTime    time.Time
	IsMaker     bool
	OrderType   string
	OrderAction string // 动作取值：open_long、open_short、close_long、close_short
}

// GetTrades 从 OKX 获取交易/成交记录
func (t *OKXTrader) GetTrades(startTime time.Time, limit int) ([]OKXTrade, error) {
	return t.GetTradesContext(context.Background(), startTime, limit)
}

func (t *OKXTrader) GetTradesContext(ctx context.Context, startTime time.Time, limit int) ([]OKXTrade, error) {
	if limit <= 0 {
		limit = 100
	}
	if limit > 100 {
		limit = 100 // OKX 最大上限为 100
	}

	// 构建查询路径
	// OKX fills-history 端点用于获取历史成交
	path := fmt.Sprintf("/api/v5/trade/fills-history?instType=SWAP&limit=%d", limit)
	if !startTime.IsZero() {
		path += fmt.Sprintf("&begin=%d", startTime.UnixMilli())
	}

	data, err := t.doRequestContext(ctx, "GET", path, nil)
	if err != nil {
		return nil, fmt.Errorf("failed to get fills history: %w", err)
	}

	var fills []struct {
		InstID   string `json:"instId"`   // 例如 "BTC-USDT-SWAP"
		TradeID  string `json:"tradeId"`  // 成交 ID
		OrdID    string `json:"ordId"`    // 订单 ID
		BillID   string `json:"billId"`   // 账单 ID
		Side     string `json:"side"`     // 买入或卖出
		PosSide  string `json:"posSide"`  // long、short 或 net
		FillPx   string `json:"fillPx"`   // 成交价格
		FillSz   string `json:"fillSz"`   // 成交数量（张）
		Fee      string `json:"fee"`      // 手续费（费用为负值）
		FeeCcy   string `json:"feeCcy"`   // 手续费币种
		Ts       string `json:"ts"`       // 成交时间戳（毫秒）
		ExecType string `json:"execType"` // 类型：T 为 taker，M 为 maker
		Tag      string `json:"tag"`      // 订单标签
	}

	if err := json.Unmarshal(data, &fills); err != nil {
		return nil, fmt.Errorf("failed to parse fills: %w", err)
	}

	trades := make([]OKXTrade, 0, len(fills))

	for _, fill := range fills {
		fillPrice, _ := strconv.ParseFloat(fill.FillPx, 64)
		fillSz, _ := strconv.ParseFloat(fill.FillSz, 64)
		fee, _ := strconv.ParseFloat(fill.Fee, 64)
		ts, _ := strconv.ParseInt(fill.Ts, 10, 64)

		// 转换 symbol：BTC-USDT-SWAP -> BTCUSDT
		symbol := t.convertSymbolBack(fill.InstID)

		// 将合约张数转换为基础资产数量（面值乘法用十进制完成，落库边界转 float）
		fillQtyBase := fillSz
		inst, err := t.getInstrument(symbol)
		if err == nil && inst.CtVal.IsPositive() {
			if fillSzDec, decErr := decimal.NewFromString(strings.TrimSpace(fill.FillSz)); decErr == nil {
				fillQtyBase = fillSzDec.Mul(inst.CtVal).InexactFloat64()
			}
		}

		// 根据 side 和 posSide 判断订单动作
		// OKX 使用双向持仓模式：
		// - buy + long = 开多
		// - sell + long = 平多
		// - sell + short = 开空
		// - buy + short = 平空
		orderAction := "open_long"
		posSide := strings.ToLower(fill.PosSide)
		side := strings.ToLower(fill.Side)

		if posSide == "long" {
			if side == "buy" {
				orderAction = "open_long"
			} else {
				orderAction = "close_long"
			}
		} else if posSide == "short" {
			if side == "sell" {
				orderAction = "open_short"
			} else {
				orderAction = "close_short"
			}
		} else {
			// 单向模式（净仓位）
			if side == "buy" {
				orderAction = "open_long"
			} else {
				orderAction = "open_short"
			}
		}

		trade := OKXTrade{
			InstID:      fill.InstID,
			Symbol:      symbol,
			TradeID:     fill.TradeID,
			OrderID:     fill.OrdID,
			Side:        fill.Side,
			PosSide:     fill.PosSide,
			FillPrice:   fillPrice,
			FillQty:     fillSz,
			FillQtyBase: fillQtyBase,
			Fee:         -fee, // OKX 返回负手续费
			FeeAsset:    fill.FeeCcy,
			ExecTime:    time.UnixMilli(ts).UTC(),
			IsMaker:     fill.ExecType == "M",
			OrderType:   "MARKET",
			OrderAction: orderAction,
		}

		trades = append(trades, trade)
	}

	return trades, nil
}

// SyncOrdersFromOKX 将 OKX 交易所订单历史同步到本地数据库
// 同时创建或更新仓位记录，确保订单、成交和仓位数据一致
// exchangeID：交易所账户 UUID（来自 exchanges.id）
// exchangeType：交易所类型（"okx"）
func (t *OKXTrader) SyncOrdersFromOKX(traderID string, exchangeID string, exchangeType string, st *store.Store) error {
	return t.SyncOrdersFromOKXContext(context.Background(), traderID, exchangeID, exchangeType, st)
}

func (t *OKXTrader) SyncOrdersFromOKXContext(ctx context.Context, traderID string, exchangeID string, exchangeType string, st *store.Store) error {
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

	logger.Infof("🔄 正在从 %s 同步 OKX 交易", startTime.Format(time.RFC3339))

	// 使用 GetTrades 方法获取成交记录
	trades, err := t.GetTradesContext(ctx, startTime, 100)
	if err != nil {
		return fmt.Errorf("failed to get trades: %w", err)
	}

	logger.Infof("📥 从 OKX 收到 %d 笔交易", len(trades))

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
			PositionSide:    positionSide,
			Type:            trade.OrderType,
			OrderAction:     trade.OrderAction,
			Quantity:        trade.FillQtyBase,
			Price:           trade.FillPrice,
			Status:          "FILLED",
			FilledQuantity:  trade.FillQtyBase,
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
			Quantity:        trade.FillQtyBase,
			QuoteQuantity:   trade.FillPrice * trade.FillQtyBase,
			Commission:      trade.Fee,
			CommissionAsset: trade.FeeAsset,
			RealizedPnL:     0, // OKX 成交不包含逐笔 PnL
			IsMaker:         trade.IsMaker,
			CreatedAt:       execTimeMs,
		}

		if err := orderStore.CreateFill(fillRecord); err != nil {
			logger.Infof("  ⚠️ 同步交易 %s 的成交失败：%v", trade.TradeID, err)
		}

		// 使用 PositionBuilder 创建或更新仓位记录
		if err := posBuilder.ProcessTrade(
			traderID, exchangeID, exchangeType,
			symbol, positionSide, trade.OrderAction,
			trade.FillQtyBase, trade.FillPrice, trade.Fee, 0, // OKX 不提供逐笔 PnL
			execTimeMs, trade.TradeID,
		); err != nil {
			logger.Infof("  ⚠️ 同步交易 %s 的仓位失败：%v", trade.TradeID, err)
		} else {
			logger.Infof("  📍 已更新交易对应仓位：%s（action：%s，qty：%.6f）", trade.TradeID, trade.OrderAction, trade.FillQtyBase)
		}

		syncedCount++
		logger.Infof("  ✅ 已同步交易：%s %s %s qty=%.6f price=%.6f fee=%.6f action=%s",
			trade.TradeID, trade.Symbol, side, trade.FillQtyBase, trade.FillPrice, trade.Fee, trade.OrderAction)
	}

	logger.Infof("✅ OKX 订单同步完成：共同步 %d 笔新交易", syncedCount)
	return nil
}

// RunOrderSync 在当前调用方 goroutine 中运行同步循环并在退出前等待在途同步。
func (t *OKXTrader) RunOrderSync(ctx context.Context, traderID string, exchangeID string, exchangeType string, st *store.Store, interval time.Duration) error {
	return syncloop.RunContextObserved(ctx, interval, "OKX", traderID, func(ctx context.Context) error {
		return t.SyncOrdersFromOKXContext(ctx, traderID, exchangeID, exchangeType, st)
	})
}

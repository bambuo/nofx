package bybit

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"nofx/logger"
	"nofx/market"
	"nofx/store"
	"nofx/trader/syncloop"
	"sort"
	"strconv"
	"strings"
	"time"
)

// BybitTrade 表示 Bybit 执行列表中的成交记录
type BybitTrade struct {
	Symbol      string
	OrderID     string
	ExecID      string
	Side        string // Buy 或 Sell
	ExecPrice   float64
	ExecQty     float64
	ExecFee     float64
	ExecTime    time.Time
	IsMaker     bool
	OrderType   string
	ClosedSize  float64 // 用于平仓订单
	ClosedPnL   float64
	OrderAction string // 动作取值：open_long、open_short、close_long、close_short
}

// GetTrades 从 Bybit 获取交易/执行记录
func (t *BybitTrader) GetTrades(startTime time.Time, limit int) ([]BybitTrade, error) {
	return t.GetTradesContext(context.Background(), startTime, limit)
}

func (t *BybitTrader) GetTradesContext(ctx context.Context, startTime time.Time, limit int) ([]BybitTrade, error) {
	return t.getTradesViaHTTPContext(ctx, startTime, limit)
}

// getTradesViaHTTPContext 通过携带调用方 context 的 HTTP 请求获取执行列表。
func (t *BybitTrader) getTradesViaHTTPContext(ctx context.Context, startTime time.Time, limit int) ([]BybitTrade, error) {
	// 构建查询字符串
	queryParams := fmt.Sprintf("category=linear&startTime=%d&limit=%d", startTime.UnixMilli(), limit)
	url := "https://api.bybit.com/v5/execution/list?" + queryParams

	// 生成时间戳
	timestamp := fmt.Sprintf("%d", time.Now().UnixMilli())
	recvWindow := "5000"

	// 构建签名载荷：timestamp + api_key + recv_window + queryString
	signPayload := timestamp + t.apiKey + recvWindow + queryParams

	// 生成 HMAC-SHA256 签名
	h := hmac.New(sha256.New, []byte(t.secretKey))
	h.Write([]byte(signPayload))
	signature := hex.EncodeToString(h.Sum(nil))

	// 创建请求
	req, err := http.NewRequestWithContext(ctx, "GET", url, nil)
	if err != nil {
		return nil, fmt.Errorf("failed to create request: %w", err)
	}

	// 添加 Bybit V5 API 请求头
	req.Header.Set("X-BAPI-API-KEY", t.apiKey)
	req.Header.Set("X-BAPI-SIGN", signature)
	req.Header.Set("X-BAPI-SIGN-TYPE", "2")
	req.Header.Set("X-BAPI-TIMESTAMP", timestamp)
	req.Header.Set("X-BAPI-RECV-WINDOW", recvWindow)
	req.Header.Set("Content-Type", "application/json")

	// 使用 http.DefaultClient 发起请求
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("failed to call Bybit API: %w", err)
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, fmt.Errorf("failed to read response: %w", err)
	}

	var result struct {
		RetCode int    `json:"retCode"`
		RetMsg  string `json:"retMsg"`
		Result  struct {
			List []bybitExecutionRow `json:"list"`
		} `json:"result"`
	}

	if err := json.Unmarshal(body, &result); err != nil {
		return nil, fmt.Errorf("failed to parse response: %w", err)
	}

	if result.RetCode != 0 {
		return nil, fmt.Errorf("Bybit API error: %s", result.RetMsg)
	}

	return t.parseTradesResult(result.Result.List)
}

// parseTradesResult 解析 Bybit API 的执行列表结果
type bybitExecutionRow struct {
	Symbol     string `json:"symbol"`
	OrderID    string `json:"orderId"`
	ExecID     string `json:"execId"`
	Side       string `json:"side"`
	OrderType  string `json:"orderType"`
	IsMaker    bool   `json:"isMaker"`
	ExecPrice  string `json:"execPrice"`
	ExecQty    string `json:"execQty"`
	ExecFee    string `json:"execFee"`
	ClosedSize string `json:"closedSize"`
	ClosedPnL  string `json:"closedPnl"`
	ExecTime   string `json:"execTime"`
}

func (t *BybitTrader) parseTradesResult(list []bybitExecutionRow) ([]BybitTrade, error) {
	var trades []BybitTrade

	for _, item := range list {
		symbol := item.Symbol
		orderID := item.OrderID
		execID := item.ExecID
		side := item.Side
		orderType := item.OrderType
		isMaker := item.IsMaker
		execPriceStr := item.ExecPrice
		execQtyStr := item.ExecQty
		execFeeStr := item.ExecFee
		closedSizeStr := item.ClosedSize
		closedPnlStr := item.ClosedPnL
		execTimeStr := item.ExecTime

		execPrice, _ := strconv.ParseFloat(execPriceStr, 64)
		execQty, _ := strconv.ParseFloat(execQtyStr, 64)
		execFee, _ := strconv.ParseFloat(execFeeStr, 64)
		closedSize, _ := strconv.ParseFloat(closedSizeStr, 64)
		closedPnl, _ := strconv.ParseFloat(closedPnlStr, 64)
		execTimeMs, _ := strconv.ParseInt(execTimeStr, 10, 64)
		execTime := time.UnixMilli(execTimeMs).UTC()

		// 根据 side 和 closedSize 确定订单动作
		// 如果 closedSize > 0，则为平仓成交
		// Side：Buy = 多头方向，Sell = 空头方向
		orderAction := "open_long"
		if closedSize > 0 {
			// 这是平仓成交
			if strings.ToLower(side) == "sell" {
				orderAction = "close_long" // 卖出平多
			} else {
				orderAction = "close_short" // 买入平空
			}
		} else {
			// 这是开仓成交
			if strings.ToLower(side) == "buy" {
				orderAction = "open_long"
			} else {
				orderAction = "open_short"
			}
		}

		trade := BybitTrade{
			Symbol:      symbol,
			OrderID:     orderID,
			ExecID:      execID,
			Side:        side,
			ExecPrice:   execPrice,
			ExecQty:     execQty,
			ExecFee:     execFee,
			ExecTime:    execTime,
			IsMaker:     isMaker,
			OrderType:   orderType,
			ClosedSize:  closedSize,
			ClosedPnL:   closedPnl,
			OrderAction: orderAction,
		}

		trades = append(trades, trade)
	}

	return trades, nil
}

// SyncOrdersFromBybit 将 Bybit 交易所订单历史同步到本地数据库
// 同时创建或更新仓位记录，确保订单、成交和仓位数据一致
// exchangeID：交易所账户 UUID（来自 exchanges.id）
// exchangeType：交易所类型（"bybit"）
func (t *BybitTrader) SyncOrdersFromBybit(traderID string, exchangeID string, exchangeType string, st *store.Store) error {
	return t.SyncOrdersFromBybitContext(context.Background(), traderID, exchangeID, exchangeType, st)
}

func (t *BybitTrader) SyncOrdersFromBybitContext(ctx context.Context, traderID string, exchangeID string, exchangeType string, st *store.Store) error {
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

	logger.Infof("🔄 正在从 %s 同步 Bybit 交易", startTime.Format(time.RFC3339))

	// 使用 GetTrades 方法获取成交记录
	trades, err := t.GetTradesContext(ctx, startTime, 1000)
	if err != nil {
		return fmt.Errorf("failed to get trades: %w", err)
	}

	logger.Infof("📥 从 Bybit 收到 %d 笔交易", len(trades))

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
		existing, err := orderStore.GetOrderByExchangeID(exchangeID, trade.ExecID)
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
			ExchangeOrderID: trade.ExecID, // 使用 ExecID 作为唯一标识
			Symbol:          symbol,
			Side:            side,
			PositionSide:    "BOTH", // Bybit 使用单向持仓模式
			Type:            trade.OrderType,
			OrderAction:     trade.OrderAction,
			Quantity:        trade.ExecQty,
			Price:           trade.ExecPrice,
			Status:          "FILLED",
			FilledQuantity:  trade.ExecQty,
			AvgFillPrice:    trade.ExecPrice,
			Commission:      trade.ExecFee,
			FilledAt:        execTimeMs,
			CreatedAt:       execTimeMs,
			UpdatedAt:       execTimeMs,
		}

		// 插入订单记录
		if err := orderStore.CreateOrder(orderRecord); err != nil {
			logger.Infof("  ⚠️ 同步交易 %s 失败：%v", trade.ExecID, err)
			continue
		}

		// 创建成交记录 —— 使用 UTC 时间
		fillRecord := &store.TraderFill{
			TraderID:        traderID,
			ExchangeID:      exchangeID,   // UUID
			ExchangeType:    exchangeType, // 交易所类型
			OrderID:         orderRecord.ID,
			ExchangeOrderID: trade.OrderID,
			ExchangeTradeID: trade.ExecID,
			Symbol:          symbol,
			Side:            side,
			Price:           trade.ExecPrice,
			Quantity:        trade.ExecQty,
			QuoteQuantity:   trade.ExecPrice * trade.ExecQty,
			Commission:      trade.ExecFee,
			CommissionAsset: "USDT",
			RealizedPnL:     trade.ClosedPnL,
			IsMaker:         trade.IsMaker,
			CreatedAt:       execTimeMs,
		}

		if err := orderStore.CreateFill(fillRecord); err != nil {
			logger.Infof("  ⚠️ 同步交易 %s 的成交失败：%v", trade.ExecID, err)
		}

		// 使用 PositionBuilder 创建或更新仓位记录
		if err := posBuilder.ProcessTrade(
			traderID, exchangeID, exchangeType,
			symbol, positionSide, trade.OrderAction,
			trade.ExecQty, trade.ExecPrice, trade.ExecFee, trade.ClosedPnL,
			execTimeMs, trade.ExecID,
		); err != nil {
			logger.Infof("  ⚠️ 同步交易 %s 的仓位失败：%v", trade.ExecID, err)
		} else {
			logger.Infof("  📍 已更新交易对应仓位：%s（action：%s，qty：%.6f）", trade.ExecID, trade.OrderAction, trade.ExecQty)
		}

		syncedCount++
		logger.Infof("  ✅ 已同步交易：%s %s %s qty=%.6f price=%.6f pnl=%.2f fee=%.6f action=%s",
			trade.ExecID, symbol, side, trade.ExecQty, trade.ExecPrice, trade.ClosedPnL, trade.ExecFee, trade.OrderAction)
	}

	logger.Infof("✅ Bybit 订单同步完成：共同步 %d 笔新交易", syncedCount)
	return nil
}

// RunOrderSync 在当前调用方 goroutine 中运行同步循环并在退出前等待在途同步。
func (t *BybitTrader) RunOrderSync(ctx context.Context, traderID string, exchangeID string, exchangeType string, st *store.Store, interval time.Duration) error {
	return syncloop.RunContextObserved(ctx, interval, "Bybit", traderID, func(ctx context.Context) error {
		return t.SyncOrdersFromBybitContext(ctx, traderID, exchangeID, exchangeType, st)
	})
}

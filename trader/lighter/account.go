package lighter

import (
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net/http"
	tradingdomain "nofx/domain/trading"
	"nofx/logger"
	"nofx/trader/types"
	"strconv"
	"strings"

	"github.com/shopspring/decimal"
)

// getFullAccountInfo 从 Lighter API 获取完整账户信息（包括余额和仓位）
// 同时支持主账户和子账户
func (t *LighterTraderV2) getFullAccountInfo() (*AccountInfo, error) {
	endpoint := fmt.Sprintf("%s/api/v1/account?by=l1_address&value=%s", t.baseURL, t.walletAddr)

	req, err := http.NewRequest("GET", endpoint, nil)
	if err != nil {
		return nil, err
	}

	resp, err := t.client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, err
	}

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("failed to get account (status %d): %s", resp.StatusCode, string(body))
	}

	// 解析响应 —— Lighter 可能在 "accounts" 或 "sub_accounts" 字段返回账户
	var accountResp AccountResponse
	if err := json.Unmarshal(body, &accountResp); err != nil {
		return nil, fmt.Errorf("failed to parse account response: %w", err)
	}

	// 检查 API 错误码
	if accountResp.Code != 0 && accountResp.Code != 200 {
		return nil, fmt.Errorf("Lighter API error (code %d): %s", accountResp.Code, accountResp.Message)
	}

	// 合并 accounts 和 sub_accounts —— 部分用户有子账户
	var allAccounts []AccountInfo
	allAccounts = append(allAccounts, accountResp.Accounts...)
	allAccounts = append(allAccounts, accountResp.SubAccounts...)

	if len(allAccounts) == 0 {
		return nil, fmt.Errorf("no account found for wallet address: %s (try depositing funds first at app.lighter.xyz)", t.walletAddr)
	}

	// 查找匹配已保存 accountIndex 的账户，否则使用第一个
	var account *AccountInfo
	for i := range allAccounts {
		acc := &allAccounts[i]
		// 如果 account_index 为 0，则使用 index 字段
		if acc.AccountIndex == 0 && acc.Index != 0 {
			acc.AccountIndex = acc.Index
		}
		// 如有已保存的 accountIndex 则据此匹配
		if t.accountIndex != 0 && acc.AccountIndex == t.accountIndex {
			account = acc
			break
		}
	}

	// 如果没有特定匹配，使用第一个账户
	if account == nil {
		account = &allAccounts[0]
		if account.AccountIndex == 0 && account.Index != 0 {
			account.AccountIndex = account.Index
		}
	}

	return account, nil
}

// GetBalance 获取账户余额（实现 Trader 接口）
func (t *LighterTraderV2) GetBalance() (map[string]any, error) {
	balance, err := t.GetAccountBalance()
	if err != nil {
		return nil, err
	}

	// 计算钱包余额（总净值 - 未实现 PnL）
	walletBalance := balance.TotalEquity - balance.UnrealizedPnL

	// 以兼容 auto_types.go 的标准格式返回
	// 计算公式：totalEquity = totalWalletBalance + totalUnrealizedProfit
	return map[string]any{
		"totalWalletBalance":    walletBalance,            // 钱包余额（不含未实现 PnL）
		"totalUnrealizedProfit": balance.UnrealizedPnL,    // 未实现 PnL
		"availableBalance":      balance.AvailableBalance, // 可用余额
		// 保留额外字段供参考
		"total_equity":       balance.TotalEquity,
		"margin_used":        balance.MarginUsed,
		"maintenance_margin": balance.MaintenanceMargin,
	}, nil
}

// GetAccountBalance 获取详细账户余额信息
func (t *LighterTraderV2) GetAccountBalance() (*AccountBalance, error) {
	// 从 Lighter API 获取完整账户信息
	accountInfo, err := t.getFullAccountInfo()
	if err != nil {
		return nil, fmt.Errorf("failed to get account info: %w", err)
	}

	// 将字符串值解析为 float64
	availableBalance, err := types.ParseFloatField("available_balance", accountInfo.AvailableBalance)
	if err != nil {
		return nil, err
	}
	collateral, err := types.ParseFloatField("collateral", accountInfo.Collateral)
	if err != nil {
		return nil, err
	}
	crossAssetValue, err := types.ParseFloatField("cross_asset_value", accountInfo.CrossAssetValue)
	if err != nil {
		return nil, err
	}
	totalEquity, err := types.ParseFloatField("total_equity", accountInfo.TotalEquity)
	if err != nil {
		return nil, err
	}
	unrealizedPnl, err := types.ParseFloatField("unrealized_pnl", accountInfo.UnrealizedPnl)
	if err != nil {
		return nil, err
	}

	// 如果 total_equity 为 0，则使用 collateral 作为总净值
	if totalEquity == 0 {
		totalEquity = collateral
	}

	// 计算已用保证金（collateral - available）
	marginUsed := collateral - availableBalance
	if marginUsed < 0 {
		marginUsed = 0
	}

	// 根据仓位计算维持保证金
	// Lighter API 不直接返回 maintenance_margin，根据 initial_margin_fraction 估算
	var maintenanceMargin float64
	for _, pos := range accountInfo.Positions {
		posValue, _ := strconv.ParseFloat(pos.PositionValue, 64)
		imf, _ := strconv.ParseFloat(pos.InitialMarginFraction, 64)
		// 维持保证金通常约为初始保证金的一半
		if imf > 0 {
			maintenanceMargin += posValue * (imf / 100.0) * 0.5
		}
	}

	balance := &AccountBalance{
		TotalEquity:       totalEquity,
		AvailableBalance:  availableBalance,
		MarginUsed:        marginUsed,
		UnrealizedPnL:     unrealizedPnl,
		MaintenanceMargin: maintenanceMargin,
	}

	logger.Infof("✓ Lighter 余额：equity=%.2f，available=%.2f，crossValue=%.2f",
		totalEquity, availableBalance, crossAssetValue)

	return balance, nil
}

// GetPositions 获取所有仓位（实现 Trader 接口）
func (t *LighterTraderV2) GetPositions() ([]map[string]any, error) {
	positions, err := t.GetPositionsRaw("")
	if err != nil {
		return nil, err
	}

	result := make([]map[string]any, 0, len(positions))
	for _, pos := range positions {
		// 以兼容 auto_types.go 的标准格式返回
		result = append(result, map[string]any{
			"symbol":           pos.Symbol,
			"side":             pos.Side,
			"positionAmt":      pos.Size,             // 标准字段名
			"entryPrice":       pos.EntryPrice,       // 标准字段名
			"markPrice":        pos.MarkPrice,        // 标准字段名
			"liquidationPrice": pos.LiquidationPrice, // 标准字段名
			"unRealizedProfit": pos.UnrealizedPnL,    // 标准字段名
			"leverage":         pos.Leverage,
			"marginUsed":       pos.MarginUsed,
		})
	}

	return result, nil
}

// GetPositionsRaw 获取所有仓位（返回原始类型）
func (t *LighterTraderV2) GetPositionsRaw(symbol string) ([]Position, error) {
	// 从 Lighter API 获取完整账户信息
	accountInfo, err := t.getFullAccountInfo()
	if err != nil {
		return nil, fmt.Errorf("failed to get account info: %w", err)
	}

	if accountInfo.AccountIndex != t.accountIndex || accountInfo.Positions == nil {
		return nil, fmt.Errorf("missing positions for account %d", t.accountIndex)
	}
	// 规范化 symbol 以供筛选
	normalizedSymbol := ""
	if symbol != "" {
		normalizedSymbol = normalizeSymbol(symbol)
	}

	// 将 Lighter 仓位转换为我们的 Position 类型
	var positions []Position
	for _, lPos := range accountInfo.Positions {
		// 如果指定了交易对象则进行过滤
		if normalizedSymbol != "" && !strings.EqualFold(lPos.Symbol, normalizedSymbol) {
			continue
		}

		// 从 Lighter API 响应解析字段
		size, err := strconv.ParseFloat(lPos.Position, 64)
		if err != nil || math.IsNaN(size) || math.IsInf(size, 0) || size < 0 || (size > 0 && lPos.Sign != 1 && lPos.Sign != -1) {
			return nil, fmt.Errorf("invalid position for %s", lPos.Symbol)
		}
		entryPrice, _ := strconv.ParseFloat(lPos.AvgEntryPrice, 64) // API 返回 "avg_entry_price"
		positionValue, _ := strconv.ParseFloat(lPos.PositionValue, 64)
		liqPrice, _ := strconv.ParseFloat(lPos.LiquidationPrice, 64)
		pnl, _ := strconv.ParseFloat(lPos.UnrealizedPnl, 64)
		initialMarginFraction, _ := strconv.ParseFloat(lPos.InitialMarginFraction, 64)
		allocatedMargin, _ := strconv.ParseFloat(lPos.AllocatedMargin, 64)

		// 跳过空仓位
		if size == 0 {
			continue
		}

		// 根据仓位价值计算标记价格：mark_price = position_value / position
		markPrice := 0.0
		if size != 0 {
			markPrice = positionValue / size
		}

		// 根据初始保证金比例计算杠杆：leverage = 100 / margin_fraction
		leverage := 1.0
		if initialMarginFraction > 0 {
			leverage = 100.0 / initialMarginFraction
		}

		// 计算已用保证金（全仓使用 position_value / leverage）
		marginUsed := allocatedMargin
		if marginUsed == 0 && leverage > 0 {
			marginUsed = positionValue / leverage
		}

		// 根据 sign 字段确定方向（1 = 多头，-1 = 空头）
		side := "long"
		if lPos.Sign < 0 {
			side = "short"
		}

		pos := Position{
			Symbol:           lPos.Symbol,
			Side:             side,
			Size:             size,
			EntryPrice:       entryPrice,
			MarkPrice:        markPrice,
			LiquidationPrice: liqPrice,
			UnrealizedPnL:    pnl,
			Leverage:         leverage,
			MarginUsed:       marginUsed,
		}
		positions = append(positions, pos)

		logger.Infof("✓ Lighter 仓位：%s %s size=%.4f entry=%.2f mark=%.2f lev=%.1fx pnl=%.4f",
			lPos.Symbol, side, size, entryPrice, markPrice, leverage, pnl)
	}

	logger.Infof("✓ Lighter 仓位：找到 %d 个仓位", len(positions))
	return positions, nil
}

// GetPosition 获取指定 symbol 的仓位
func (t *LighterTraderV2) GetPosition(symbol string) (*Position, error) {
	positions, err := t.GetPositionsRaw(symbol)
	if err != nil {
		return nil, err
	}

	normalizedSymbol := normalizeSymbol(symbol)
	for _, pos := range positions {
		if strings.EqualFold(pos.Symbol, normalizedSymbol) && pos.Size > 0 {
			return &pos, nil
		}
	}

	return nil, nil // 无仓位
}

// GetMarketPrice 获取市场价格（实现 Trader 接口）
func (t *LighterTraderV2) GetMarketPrice(symbol string) (float64, error) {
	// 将 symbol 规范化为 Lighter 格式
	normalizedSymbol := normalizeSymbol(symbol)

	// 先获取 market_id
	marketID, err := t.getMarketIndex(symbol)
	if err != nil {
		return 0, fmt.Errorf("failed to get market ID: %w", err)
	}

	// 使用包含价格信息的 orderBookDetails 端点
	endpoint := fmt.Sprintf("%s/api/v1/orderBookDetails?market_id=%d", t.baseURL, marketID)

	req, err := http.NewRequest("GET", endpoint, nil)
	if err != nil {
		return 0, err
	}

	resp, err := t.client.Do(req)
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return 0, err
	}

	if resp.StatusCode != http.StatusOK {
		return 0, fmt.Errorf("failed to get market price (status %d): %s", resp.StatusCode, string(body))
	}

	// 解析响应
	var apiResp struct {
		Code             int `json:"code"`
		OrderBookDetails []struct {
			Symbol         string  `json:"symbol"`
			LastTradePrice float64 `json:"last_trade_price"`
			DailyPriceLow  float64 `json:"daily_price_low"`
			DailyPriceHigh float64 `json:"daily_price_high"`
		} `json:"order_book_details"`
	}

	if err := json.Unmarshal(body, &apiResp); err != nil {
		return 0, fmt.Errorf("failed to parse response: %w", err)
	}

	if apiResp.Code != 200 {
		return 0, fmt.Errorf("API error code: %d", apiResp.Code)
	}

	// 查找市场
	for _, ob := range apiResp.OrderBookDetails {
		if strings.EqualFold(ob.Symbol, normalizedSymbol) {
			price := ob.LastTradePrice
			if price <= 0 {
				return 0, fmt.Errorf("invalid price for %s: %.2f", normalizedSymbol, price)
			}

			logger.Infof("✓ Lighter %s 价格：%.2f", normalizedSymbol, price)
			return price, nil
		}
	}

	return 0, fmt.Errorf("market not found: %s", normalizedSymbol)
}

// FormatQuantity 将数量格式化为正确精度（实现 Trader 接口）
func (t *LighterTraderV2) FormatQuantity(symbol string, quantity float64) (string, error) {
	precision, err := tradingdomain.NewPrecisionFromDecimals(4)
	if err != nil {
		return "", err
	}
	value := decimal.NewFromFloat(quantity)
	return precision.Format(precision.Align(value, tradingdomain.RoundNearest)), nil
}

// GetOrderBook 获取订单簿（实现 GridTrader 接口）
// 将买卖盘返回为 [][]float64，每个元素为 [price, quantity]
func (t *LighterTraderV2) GetOrderBook(symbol string, depth int) (bids, asks [][]float64, err error) {
	// 先获取 market_id
	marketID, err := t.getMarketIndex(symbol)
	if err != nil {
		return nil, nil, fmt.Errorf("failed to get market ID: %w", err)
	}

	// 从 Lighter API 获取订单簿
	endpoint := fmt.Sprintf("%s/api/v1/orderBook?market_id=%d", t.baseURL, marketID)

	req, err := http.NewRequest("GET", endpoint, nil)
	if err != nil {
		return nil, nil, err
	}

	resp, err := t.client.Do(req)
	if err != nil {
		return nil, nil, err
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, nil, err
	}

	if resp.StatusCode != http.StatusOK {
		return nil, nil, fmt.Errorf("failed to get order book (status %d): %s", resp.StatusCode, string(body))
	}

	// 解析响应
	var apiResp struct {
		Code int `json:"code"`
		Data struct {
			Bids [][]any `json:"bids"` // 格式：[[price, quantity], ...]
			Asks [][]any `json:"asks"` // 格式：[[price, quantity], ...]
		} `json:"data"`
	}

	if err := json.Unmarshal(body, &apiResp); err != nil {
		return nil, nil, fmt.Errorf("failed to parse order book: %w", err)
	}

	if apiResp.Code != 200 {
		return nil, nil, fmt.Errorf("API error code: %d", apiResp.Code)
	}

	// 从 interface{} 解析价格/数量的辅助函数
	parseFloat := func(v any) float64 {
		if f, ok := v.(float64); ok {
			return f
		}
		if s, ok := v.(string); ok {
			f, _ := strconv.ParseFloat(s, 64)
			return f
		}
		return 0
	}

	// 将买盘转换为 [][]float64
	maxBids := len(apiResp.Data.Bids)
	if depth > 0 && depth < maxBids {
		maxBids = depth
	}
	bids = make([][]float64, 0, maxBids)
	for i := 0; i < maxBids; i++ {
		if len(apiResp.Data.Bids[i]) >= 2 {
			price := parseFloat(apiResp.Data.Bids[i][0])
			qty := parseFloat(apiResp.Data.Bids[i][1])
			if price > 0 && qty > 0 {
				bids = append(bids, []float64{price, qty})
			}
		}
	}

	// 将卖盘转换为 [][]float64
	maxAsks := len(apiResp.Data.Asks)
	if depth > 0 && depth < maxAsks {
		maxAsks = depth
	}
	asks = make([][]float64, 0, maxAsks)
	for i := 0; i < maxAsks; i++ {
		if len(apiResp.Data.Asks[i]) >= 2 {
			price := parseFloat(apiResp.Data.Asks[i][0])
			qty := parseFloat(apiResp.Data.Asks[i][1])
			if price > 0 && qty > 0 {
				asks = append(asks, []float64{price, qty})
			}
		}
	}

	if len(bids) > 0 && len(asks) > 0 {
		logger.Infof("✓ Lighter 订单簿：%s best_bid=%.2f，best_ask=%.2f，depth=%d/%d",
			symbol, bids[0][0], asks[0][0], len(bids), len(asks))
	}

	return bids, asks, nil
}

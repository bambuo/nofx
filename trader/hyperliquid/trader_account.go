package hyperliquid

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"nofx/logger"
	"nofx/trader/types"
	"strconv"
	"strings"
	"time"

	"github.com/shopspring/decimal"
	"github.com/sonirico/go-hyperliquid"
)

// GetBalance 获取账户余额
func (t *HyperliquidTrader) GetBalance() (map[string]any, error) {
	logger.Infof("🔄 Calling Hyperliquid API to get account balance...")

	// 步骤 1：查询现货账户余额
	spotState, err := t.exchange.Info().SpotUserState(t.ctx, t.walletAddr)
	var spotUSDCBalance float64 = 0.0
	if err != nil {
		logger.Infof("⚠️ Failed to query Spot balance (may have no spot assets): %v", err)
	} else if spotState != nil && len(spotState.Balances) > 0 {
		for _, balance := range spotState.Balances {
			if balance.Coin == "USDC" {
				spotUSDCBalance, _ = strconv.ParseFloat(balance.Total, 64)
				logger.Infof("✓ Found Spot balance: %.2f USDC", spotUSDCBalance)
				break
			}
		}
	}

	// 步骤 2：查询永续合约账户状态
	accountState, err := t.exchange.Info().UserState(t.ctx, t.walletAddr)
	if err != nil {
		logger.Infof("❌ Hyperliquid Perpetuals API call failed: %v", err)
		return nil, fmt.Errorf("failed to get account information: %w", err)
	}

	// 解析余额信息（MarginSummary 字段均为字符串）
	result := make(map[string]any)

	// 步骤 3：根据保证金模式动态选择正确摘要（CrossMarginSummary 或 MarginSummary）
	var accountValue, totalMarginUsed float64
	var summaryType string
	var summary any

	var parseErr error
	if t.isCrossMargin {
		// 全仓模式：使用 CrossMarginSummary
		if accountValue, parseErr = types.ParseFloatField("accountValue", accountState.CrossMarginSummary.AccountValue); parseErr != nil {
			return nil, parseErr
		}
		if totalMarginUsed, parseErr = types.ParseFloatField("totalMarginUsed", accountState.CrossMarginSummary.TotalMarginUsed); parseErr != nil {
			return nil, parseErr
		}
		summaryType = "CrossMarginSummary (cross margin)"
		summary = accountState.CrossMarginSummary
	} else {
		// 逐仓模式：使用 MarginSummary
		if accountValue, parseErr = types.ParseFloatField("accountValue", accountState.MarginSummary.AccountValue); parseErr != nil {
			return nil, parseErr
		}
		if totalMarginUsed, parseErr = types.ParseFloatField("totalMarginUsed", accountState.MarginSummary.TotalMarginUsed); parseErr != nil {
			return nil, parseErr
		}
		summaryType = "MarginSummary (isolated margin)"
		summary = accountState.MarginSummary
	}

	// 调试：打印 API 返回的完整摘要结构
	summaryJSON, _ := json.MarshalIndent(summary, "  ", "  ")
	logger.Infof("🔍 [DEBUG] Hyperliquid API %s complete data:", summaryType)
	logger.Infof("%s", string(summaryJSON))

	// 关键修复：汇总所有仓位的实际未实现 PnL
	totalUnrealizedPnl := 0.0
	for _, assetPos := range accountState.AssetPositions {
		unrealizedPnl, _ := strconv.ParseFloat(assetPos.Position.UnrealizedPnl, 64)
		totalUnrealizedPnl += unrealizedPnl
	}

	// 正确理解 Hyperliquid 字段：
	// AccountValue = 账户总净值（包含闲置资金 + 仓位价值 + 未实现 PnL）
	// TotalMarginUsed = 仓位占用保证金（已包含在 AccountValue 中，仅用于展示）
	//
	// 为兼容 auto_types.go 的计算逻辑（totalEquity = totalWalletBalance + totalUnrealizedProfit）
	// 需要返回“不含未实现 PnL 的钱包余额”
	walletBalanceWithoutUnrealized := accountValue - totalUnrealizedPnl

	// 步骤 4：使用 Withdrawable 字段（PR #443）
	// Withdrawable 是官方实际可提取余额，比简单计算更可靠
	availableBalance := 0.0
	if accountState.Withdrawable != "" {
		withdrawable, err := strconv.ParseFloat(accountState.Withdrawable, 64)
		if err == nil && withdrawable > 0 {
			availableBalance = withdrawable
			logger.Infof("✓ Using Withdrawable as available balance: %.2f", availableBalance)
		}
	}

	// 回退：如果没有 Withdrawable，使用简单计算
	if availableBalance == 0 && accountState.Withdrawable == "" {
		availableBalance = accountValue - totalMarginUsed
		if availableBalance < 0 {
			logger.Infof("⚠️ Calculated available balance is negative (%.2f), reset to 0", availableBalance)
			availableBalance = 0
		}
	}

	// 步骤 5：查询 xyz dex 余额（股票永续合约、外汇、商品）
	var xyzAccountValue, xyzUnrealizedPnl float64
	var xyzPositions []xyzAssetPosition
	xyzAccountValue, xyzUnrealizedPnl, xyzPositions, err = t.getXYZDexBalance()
	if err != nil {
		// xyz dex 查询失败 —— 记录警告但不使整个余额查询失败
		logger.Infof("⚠️ Failed to query xyz dex balance: %v", err)
	}
	// 始终记录 xyz dex 状态以供调试
	logger.Infof("🔍 xyz dex state: accountValue=%.4f, unrealizedPnl=%.4f, positions=%d",
		xyzAccountValue, xyzUnrealizedPnl, len(xyzPositions))
	for _, pos := range xyzPositions {
		entryPx := "nil"
		if pos.Position.EntryPx != nil {
			entryPx = *pos.Position.EntryPx
		}
		logger.Infof("   └─ %s: size=%s, entryPx=%s, posValue=%s, pnl=%s",
			pos.Position.Coin, pos.Position.Szi, entryPx, pos.Position.PositionValue, pos.Position.UnrealizedPnl)
	}
	xyzMarginUsed := calculateXYZMarginUsed(xyzPositions)
	balanceBreakdown := calculateHyperliquidBalanceBreakdown(
		t.isUnifiedAccount,
		spotUSDCBalance,
		accountValue,
		totalUnrealizedPnl,
		totalMarginUsed,
		availableBalance,
		xyzAccountValue,
		xyzUnrealizedPnl,
		xyzMarginUsed,
	)
	totalWalletBalance := balanceBreakdown.TotalWalletBalance
	totalUnrealizedPnlAll := balanceBreakdown.TotalUnrealizedProfit
	totalEquityCalculated := balanceBreakdown.TotalEquity
	availableBalance = balanceBreakdown.AvailableBalance

	// 步骤 7：统一账户模式 —— 现货 USDC 用作永续合约保证金
	// 在此模式下，xyz/core 账户价值是由同一笔现货 USDC 支撑的
	// 保证金视图。绝不能将其叠加到现货之上，否则开仓后
	// 仪表盘会重复计算净值。
	if t.isUnifiedAccount && spotUSDCBalance > 0 {
		logger.Infof("✓ Unified Account: Spot %.2f USDC used as shared collateral (available: %.2f)",
			spotUSDCBalance, availableBalance)
	}

	// 抑制未使用变量警告
	_ = totalUnrealizedPnlAll

	result["totalWalletBalance"] = totalWalletBalance       // 总资产（Perp + Spot + xyz）减去未实现盈亏
	result["totalEquity"] = totalEquityCalculated           // 总净值 = Perp AV + Spot + xyz AV
	result["availableBalance"] = availableBalance           // 可用余额（统一账户为 Perp + Spot）
	result["totalUnrealizedProfit"] = totalUnrealizedPnlAll // 未实现 PnL（永续合约 + xyz）
	result["spotBalance"] = spotUSDCBalance                 // 现货余额
	result["xyzDexBalance"] = xyzAccountValue               // xyz dex 净值（股票永续合约、外汇、商品）
	result["xyzDexUnrealizedPnl"] = xyzUnrealizedPnl        // xyz dex 未实现 PnL
	result["perpAccountValue"] = accountValue               // 用于调试的永续合约账户价值
	result["totalMarginUsed"] = balanceBreakdown.TotalMarginUsed

	logger.Infof("✓ Hyperliquid complete account:")
	logger.Infof("  • Spot balance: %.2f USDC", spotUSDCBalance)
	logger.Infof("  • Perpetuals equity: %.2f USDC (wallet %.2f + unrealized %.2f)",
		accountValue,
		walletBalanceWithoutUnrealized,
		totalUnrealizedPnl)
	logger.Infof("  • Perpetuals available balance: %.2f USDC", availableBalance)
	logger.Infof("  • Margin used: %.2f USDC", totalMarginUsed)
	logger.Infof("  • xyz dex equity: %.2f USDC (wallet %.2f + unrealized %.2f)",
		xyzAccountValue,
		balanceBreakdown.XYZWalletBalance,
		xyzUnrealizedPnl)
	logger.Infof("  • Total wallet balance: %.2f USDC", totalWalletBalance)
	logger.Infof("  ⭐ Total equity: %.2f USDC | Available: %.2f | Spot: %.2f | xyz view: %.2f",
		totalEquityCalculated, availableBalance, spotUSDCBalance, xyzAccountValue)

	return result, nil
}

type hyperliquidBalanceBreakdown struct {
	TotalWalletBalance    float64
	TotalEquity           float64
	AvailableBalance      float64
	TotalUnrealizedProfit float64
	TotalMarginUsed       float64
	PerpWalletBalance     float64
	XYZWalletBalance      float64
}

func calculateHyperliquidBalanceBreakdown(
	isUnifiedAccount bool,
	spotUSDCBalance float64,
	perpAccountValue float64,
	perpUnrealizedPnl float64,
	perpMarginUsed float64,
	perpWithdrawable float64,
	xyzAccountValue float64,
	xyzUnrealizedPnl float64,
	xyzMarginUsed float64,
) hyperliquidBalanceBreakdown {
	perpWalletBalance := perpAccountValue - perpUnrealizedPnl
	xyzWalletBalance := xyzAccountValue - xyzUnrealizedPnl
	totalUnrealizedPnl := perpUnrealizedPnl + xyzUnrealizedPnl
	totalMarginUsed := perpMarginUsed + xyzMarginUsed

	if isUnifiedAccount && spotUSDCBalance > 0 {
		totalEquity := spotUSDCBalance + totalUnrealizedPnl
		availableBalance := totalEquity - totalMarginUsed
		if availableBalance < 0 {
			availableBalance = 0
		}
		return hyperliquidBalanceBreakdown{
			TotalWalletBalance:    spotUSDCBalance,
			TotalEquity:           totalEquity,
			AvailableBalance:      availableBalance,
			TotalUnrealizedProfit: totalUnrealizedPnl,
			TotalMarginUsed:       totalMarginUsed,
			PerpWalletBalance:     perpWalletBalance,
			XYZWalletBalance:      xyzWalletBalance,
		}
	}

	availableBalance := perpWithdrawable
	if availableBalance == 0 {
		availableBalance = perpAccountValue - perpMarginUsed
	}
	if availableBalance < 0 {
		availableBalance = 0
	}

	return hyperliquidBalanceBreakdown{
		TotalWalletBalance:    perpWalletBalance + spotUSDCBalance + xyzWalletBalance,
		TotalEquity:           perpAccountValue + spotUSDCBalance + xyzAccountValue,
		AvailableBalance:      availableBalance,
		TotalUnrealizedProfit: totalUnrealizedPnl,
		TotalMarginUsed:       totalMarginUsed,
		PerpWalletBalance:     perpWalletBalance,
		XYZWalletBalance:      xyzWalletBalance,
	}
}

func calculateXYZMarginUsed(positions []xyzAssetPosition) float64 {
	total := 0.0
	for _, pos := range positions {
		positionValue, _ := strconv.ParseFloat(pos.Position.PositionValue, 64)
		if positionValue < 0 {
			positionValue = -positionValue
		}
		leverage := float64(pos.Position.Leverage.Value)
		if leverage <= 0 {
			leverage = 1
		}
		total += positionValue / leverage
	}
	return total
}

// xyzDexState 表示 xyz dex 的清算所状态
type xyzDexState struct {
	MarginSummary      *xyzMarginSummary  `json:"marginSummary,omitempty"`
	CrossMarginSummary *xyzMarginSummary  `json:"crossMarginSummary,omitempty"`
	Withdrawable       string             `json:"withdrawable,omitempty"`
	AssetPositions     []xyzAssetPosition `json:"assetPositions,omitempty"`
}

type xyzMarginSummary struct {
	AccountValue    string `json:"accountValue"`
	TotalMarginUsed string `json:"totalMarginUsed"`
}

type xyzAssetPosition struct {
	Position struct {
		Coin          string  `json:"coin"`
		Szi           string  `json:"szi"`
		EntryPx       *string `json:"entryPx"`
		PositionValue string  `json:"positionValue"`
		UnrealizedPnl string  `json:"unrealizedPnl"`
		LiquidationPx *string `json:"liquidationPx"`
		Leverage      struct {
			Type  string `json:"type"`
			Value int    `json:"value"`
		} `json:"leverage"`
	} `json:"position"`
}

// getXYZDexBalance 查询 xyz dex 余额（股票永续合约、外汇、商品）
func (t *HyperliquidTrader) getXYZDexBalance() (accountValue float64, unrealizedPnl float64, positions []xyzAssetPosition, err error) {
	// 构建 xyz dex 清算所状态请求
	reqBody := map[string]any{
		"type": "clearinghouseState",
		"user": t.walletAddr,
		"dex":  "xyz",
	}

	jsonBody, err := json.Marshal(reqBody)
	if err != nil {
		return 0, 0, nil, fmt.Errorf("failed to marshal request: %w", err)
	}

	// 确定 API URL
	apiURL := "https://api.hyperliquid.xyz/info"
	// 注意：测试网上可能没有 xyz dex

	req, err := http.NewRequestWithContext(t.ctx, "POST", apiURL, bytes.NewBuffer(jsonBody))
	if err != nil {
		return 0, 0, nil, fmt.Errorf("failed to create request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")

	client := &http.Client{Timeout: 30 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return 0, 0, nil, fmt.Errorf("failed to execute request: %w", err)
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return 0, 0, nil, fmt.Errorf("failed to read response: %w", err)
	}

	if resp.StatusCode != http.StatusOK {
		return 0, 0, nil, fmt.Errorf("xyz dex API error (status %d): %s", resp.StatusCode, string(body))
	}

	var state xyzDexState
	if err := json.Unmarshal(body, &state); err != nil {
		return 0, 0, nil, fmt.Errorf("failed to parse response: %w", err)
	}

	// 解析账户价值 —— xyz dex 的逐仓模式使用 MarginSummary
	// CrossMarginSummary 可能存在但值为 0，因此先检查 MarginSummary
	if state.MarginSummary != nil && state.MarginSummary.AccountValue != "" {
		av, _ := strconv.ParseFloat(state.MarginSummary.AccountValue, 64)
		if av > 0 {
			accountValue = av
		}
	}
	// MarginSummary 为 0 时回退到 CrossMarginSummary
	if accountValue == 0 && state.CrossMarginSummary != nil && state.CrossMarginSummary.AccountValue != "" {
		accountValue, _ = strconv.ParseFloat(state.CrossMarginSummary.AccountValue, 64)
	}

	// 汇总仓位的总未实现 PnL
	for _, pos := range state.AssetPositions {
		pnl, _ := strconv.ParseFloat(pos.Position.UnrealizedPnl, 64)
		unrealizedPnl += pnl
	}

	return accountValue, unrealizedPnl, state.AssetPositions, nil
}

// GetMarketPrice 获取市场价格（同时支持加密货币和 xyz dex 资产）
func (t *HyperliquidTrader) GetMarketPrice(symbol string) (float64, error) {
	coin := convertSymbolToHyperliquid(symbol)

	// 检查是否为 xyz DEX 资产
	if strings.HasPrefix(coin, "xyz:") {
		return t.getXyzMarketPrice(coin)
	}

	// 获取所有加密货币市场价格
	allMids, err := t.exchange.Info().AllMids(t.ctx)
	if err != nil {
		return 0, fmt.Errorf("failed to get price: %w", err)
	}

	// 查找对应币种的价格（allMids 为 map[string]string）
	if priceStr, ok := allMids[coin]; ok {
		priceFloat, err := strconv.ParseFloat(priceStr, 64)
		if err == nil {
			return priceFloat, nil
		}
		return 0, fmt.Errorf("price format error: %v", err)
	}

	return 0, fmt.Errorf("price not found for %s", symbol)
}

// getXyzMarketPrice 获取 xyz dex 资产的市场价格
func (t *HyperliquidTrader) getXyzMarketPrice(coin string) (float64, error) {
	// 构建 xyz dex allMids 请求
	reqBody := map[string]string{
		"type": "allMids",
		"dex":  "xyz",
	}

	jsonBody, err := json.Marshal(reqBody)
	if err != nil {
		return 0, fmt.Errorf("failed to marshal request: %w", err)
	}

	apiURL := "https://api.hyperliquid.xyz/info"

	req, err := http.NewRequestWithContext(t.ctx, "POST", apiURL, bytes.NewBuffer(jsonBody))
	if err != nil {
		return 0, fmt.Errorf("failed to create request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")

	client := &http.Client{Timeout: 30 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return 0, fmt.Errorf("failed to execute request: %w", err)
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return 0, fmt.Errorf("failed to read response: %w", err)
	}

	if resp.StatusCode != http.StatusOK {
		return 0, fmt.Errorf("xyz dex allMids API error (status %d): %s", resp.StatusCode, string(body))
	}

	var mids map[string]string
	if err := json.Unmarshal(body, &mids); err != nil {
		return 0, fmt.Errorf("failed to parse response: %w", err)
	}

	// API 返回带 xyz: 前缀的键，因此确保 coin 也有该前缀
	lookupKey := coin
	if !strings.HasPrefix(lookupKey, "xyz:") {
		lookupKey = "xyz:" + lookupKey
	}

	if priceStr, ok := mids[lookupKey]; ok {
		priceFloat, err := strconv.ParseFloat(priceStr, 64)
		if err == nil {
			return priceFloat, nil
		}
		return 0, fmt.Errorf("price format error: %v", err)
	}

	return 0, fmt.Errorf("xyz dex price not found for %s (lookup key: %s)", coin, lookupKey)
}

// GetOrderStatus 获取订单状态
func (t *HyperliquidTrader) GetOrderStatus(symbol string, orderID string) (map[string]any, error) {
	oid, err := strconv.ParseInt(orderID, 10, 64)
	if err != nil || oid <= 0 {
		return nil, fmt.Errorf("invalid order ID %q", orderID)
	}
	response, err := t.exchange.Info().QueryOrderByOid(t.ctx, t.walletAddr, oid)
	if err != nil {
		return nil, fmt.Errorf("query order %d: %w", oid, err)
	}
	return gridOrderStatus(convertSymbolToHyperliquid(symbol), oid, response)
}

func gridOrderStatus(coin string, oid int64, response *hyperliquid.OrderQueryResult) (map[string]any, error) {
	if response == nil || response.Status != hyperliquid.OrderQueryStatusSuccess || response.Order.Order.Oid != oid || response.Order.Order.Coin != coin {
		return nil, fmt.Errorf("order %d not confirmed for %s", oid, coin)
	}
	order := response.Order.Order
	original, err := decimal.NewFromString(order.OrigSz)
	if err != nil || !original.IsPositive() {
		return nil, fmt.Errorf("invalid original size for order %d", oid)
	}
	remaining, err := decimal.NewFromString(order.Sz)
	if err != nil || remaining.IsNegative() || remaining.GreaterThan(original) {
		return nil, fmt.Errorf("invalid remaining size for order %d", oid)
	}
	qty := original.Sub(remaining)
	status := strings.ToUpper(string(response.Order.Status))
	switch {
	case status == "FILLED":
		qty = original
	case status == "OPEN":
		status = "NEW"
		if qty.IsPositive() {
			status = "PARTIALLY_FILLED"
		}
	case strings.HasSuffix(status, "CANCELED") || status == "SCHEDULEDCANCEL":
		status = "CANCELED"
	case strings.HasSuffix(status, "REJECTED"):
		status = "REJECTED"
		qty = decimal.Zero
	default:
		return nil, fmt.Errorf("unconfirmed status %q for order %d", status, oid)
	}
	return map[string]any{"orderId": strconv.FormatInt(oid, 10), "status": status, "executedQty": qty.InexactFloat64()}, nil
}

// GetClosedPnL 从 Hyperliquid 获取近期平仓成交
// 注意：Hyperliquid 没有仓位历史 API，只有成交历史。
// 返回逐笔平仓成交，用于实时检测仓位关闭。
func (t *HyperliquidTrader) GetClosedPnL(startTime time.Time, limit int) ([]types.ClosedPnLRecord, error) {
	trades, err := t.GetTrades(startTime, limit)
	if err != nil {
		return nil, err
	}

	// 仅筛选平仓成交（realizedPnl 不为 0）
	var records []types.ClosedPnLRecord
	for _, trade := range trades {
		if trade.RealizedPnL == 0 {
			continue
		}

		// 判断方向（Hyperliquid 使用单向模式）
		side := "long"
		if trade.Side == "SELL" || trade.Side == "Sell" {
			side = "long" // 卖出平多
		} else {
			side = "short" // 买入平空
		}

		// 根据 PnL 计算入场价
		var entryPrice float64
		if trade.Quantity > 0 {
			if side == "long" {
				entryPrice = trade.Price - trade.RealizedPnL/trade.Quantity
			} else {
				entryPrice = trade.Price + trade.RealizedPnL/trade.Quantity
			}
		}

		records = append(records, types.ClosedPnLRecord{
			Symbol:      trade.Symbol,
			Side:        side,
			EntryPrice:  entryPrice,
			ExitPrice:   trade.Price,
			Quantity:    trade.Quantity,
			RealizedPnL: trade.RealizedPnL,
			Fee:         trade.Fee,
			ExitTime:    trade.Time,
			EntryTime:   trade.Time,
			OrderID:     trade.TradeID,
			ExchangeID:  trade.TradeID,
			CloseType:   "unknown",
		})
	}

	return records, nil
}

// GetTrades 从 Hyperliquid 获取成交历史
func (t *HyperliquidTrader) GetTrades(startTime time.Time, limit int) ([]types.TradeRecord, error) {
	// 使用 UserFillsByTime API
	startTimeMs := startTime.UnixMilli()
	fills, err := t.exchange.Info().UserFillsByTime(t.ctx, t.walletAddr, startTimeMs, nil, nil, nil)
	if err != nil {
		return nil, fmt.Errorf("failed to get user fills: %w", err)
	}

	var trades []types.TradeRecord
	for _, fill := range fills {
		price, _ := strconv.ParseFloat(fill.Price, 64)
		qty, _ := strconv.ParseFloat(fill.Size, 64)
		fee, _ := strconv.ParseFloat(fill.Fee, 64)
		pnl, _ := strconv.ParseFloat(fill.ClosedPnl, 64)

		// 判断方向："B" = Buy，"S" = Sell（或 "A" = Ask，"B" = Bid）
		var side string
		if fill.Side == "B" || fill.Side == "Buy" || fill.Side == "bid" {
			side = "BUY"
		} else {
			side = "SELL"
		}

		// 解析 Dir 字段以获取订单动作
		// Hyperliquid Dir 取值："Open Long"、"Open Short"、"Close Long"、"Close Short"
		var orderAction string
		switch strings.ToLower(fill.Dir) {
		case "open long":
			orderAction = "open_long"
		case "open short":
			orderAction = "open_short"
		case "close long":
			orderAction = "close_long"
		case "close short":
			orderAction = "close_short"
		default:
			// 回退：如果 Dir 缺失或未知，则使用 RealizedPnL
			if pnl != 0 {
				if side == "BUY" {
					orderAction = "close_short"
				} else {
					orderAction = "close_long"
				}
			} else {
				if side == "BUY" {
					orderAction = "open_long"
				} else {
					orderAction = "open_short"
				}
			}
		}

		// Hyperliquid 使用单向模式，因此 PositionSide 为 "BOTH"
		trade := types.TradeRecord{
			TradeID:      strconv.FormatInt(fill.Tid, 10),
			Symbol:       fill.Coin,
			Side:         side,
			PositionSide: "BOTH", // Hyperliquid 没有对冲模式
			OrderAction:  orderAction,
			Price:        price,
			Quantity:     qty,
			RealizedPnL:  pnl,
			Fee:          fee,
			Time:         time.UnixMilli(fill.Time).UTC(),
		}
		trades = append(trades, trade)
	}

	return trades, nil
}

// GetOpenOrders 获取指定交易对象的全部挂单
func (t *HyperliquidTrader) GetOpenOrders(symbol string) ([]types.OpenOrder, error) {
	openOrders, err := t.exchange.Info().OpenOrders(t.ctx, t.walletAddr)
	if err != nil {
		return nil, fmt.Errorf("failed to get open orders: %w", err)
	}

	var result []types.OpenOrder
	for _, order := range openOrders {
		if order.Coin != symbol {
			continue
		}

		side := "BUY"
		if order.Side == "A" {
			side = "SELL"
		}

		result = append(result, types.OpenOrder{
			OrderID:      fmt.Sprintf("%d", order.Oid),
			Symbol:       order.Coin,
			Side:         side,
			PositionSide: "",
			Type:         "LIMIT",
			Price:        order.LimitPx,
			StopPrice:    0,
			Quantity:     order.Size,
			Status:       "NEW",
		})
	}

	return result, nil
}

// GetOrderBook 获取指定交易对象的订单簿
// 实现 GridTrader 接口
func (t *HyperliquidTrader) GetOrderBook(symbol string, depth int) (bids, asks [][]float64, err error) {
	coin := convertSymbolToHyperliquid(symbol)

	l2Book, err := t.exchange.Info().L2Snapshot(t.ctx, coin)
	if err != nil {
		return nil, nil, fmt.Errorf("failed to get order book: %w", err)
	}

	if l2Book == nil || len(l2Book.Levels) < 2 {
		return nil, nil, fmt.Errorf("invalid order book data")
	}

	// 解析买盘（第一个档位数组）
	for i, level := range l2Book.Levels[0] {
		if i >= depth {
			break
		}
		bids = append(bids, []float64{level.Px, level.Sz})
	}

	// 解析卖盘（第二个档位数组）
	for i, level := range l2Book.Levels[1] {
		if i >= depth {
			break
		}
		asks = append(asks, []float64{level.Px, level.Sz})
	}

	return bids, asks, nil
}

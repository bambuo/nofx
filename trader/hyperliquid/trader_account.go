package hyperliquid

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	tradingdomain "nofx/domain/trading"
	"nofx/logger"
	"nofx/trader/types"
	"strconv"
	"strings"
	"time"

	"github.com/shopspring/decimal"
)

// AccountSnapshot 获取账户余额快照。
func (t *HyperliquidTrader) AccountSnapshot(ctx context.Context) (tradingdomain.AccountSnapshot, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	logger.Infof("🔄 正在调用 Hyperliquid API 获取账户余额...")

	spotState, err := t.exchange.Info().SpotUserState(ctx, t.walletAddr)
	spotUSDCBalance := 0.0
	if err != nil {
		logger.Infof("⚠️ 查询现货余额失败（可能没有现货资产）：%v", err)
	} else if spotState != nil {
		for _, balance := range spotState.Balances {
			if balance.Coin == "USDC" {
				spotUSDCBalance, _ = strconv.ParseFloat(balance.Total, 64)
				break
			}
		}
	}

	accountState, err := t.exchange.Info().UserState(ctx, t.walletAddr)
	if err != nil {
		return tradingdomain.AccountSnapshot{}, fmt.Errorf("failed to get account information: %w", err)
	}
	var accountValue, totalMarginUsed float64
	if t.isCrossMargin {
		accountValue, err = strconv.ParseFloat(accountState.CrossMarginSummary.AccountValue, 64)
		if err != nil {
			return tradingdomain.AccountSnapshot{}, fmt.Errorf("invalid accountValue: %w", err)
		}
		totalMarginUsed, err = strconv.ParseFloat(accountState.CrossMarginSummary.TotalMarginUsed, 64)
		if err != nil {
			return tradingdomain.AccountSnapshot{}, fmt.Errorf("invalid totalMarginUsed: %w", err)
		}
	} else {
		accountValue, err = strconv.ParseFloat(accountState.MarginSummary.AccountValue, 64)
		if err != nil {
			return tradingdomain.AccountSnapshot{}, fmt.Errorf("invalid accountValue: %w", err)
		}
		totalMarginUsed, err = strconv.ParseFloat(accountState.MarginSummary.TotalMarginUsed, 64)
		if err != nil {
			return tradingdomain.AccountSnapshot{}, fmt.Errorf("invalid totalMarginUsed: %w", err)
		}
	}
	totalUnrealizedPnl := 0.0
	for _, assetPos := range accountState.AssetPositions {
		pnl, _ := strconv.ParseFloat(assetPos.Position.UnrealizedPnl, 64)
		totalUnrealizedPnl += pnl
	}
	availableBalance := 0.0
	if accountState.Withdrawable != "" {
		if withdrawable, parseErr := strconv.ParseFloat(accountState.Withdrawable, 64); parseErr == nil && withdrawable > 0 {
			availableBalance = withdrawable
		}
	}
	if availableBalance == 0 && accountState.Withdrawable == "" {
		availableBalance = accountValue - totalMarginUsed
		if availableBalance < 0 {
			availableBalance = 0
		}
	}
	xyzAccountValue, xyzUnrealizedPnl, xyzPositions, xyzErr := t.getXYZDexBalance(ctx)
	if xyzErr != nil {
		logger.Infof("⚠️ 查询 xyz dex 余额失败：%v", xyzErr)
	}
	xyzMarginUsed := calculateXYZMarginUsed(xyzPositions)
	breakdown := calculateHyperliquidBalanceBreakdown(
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
	toMoney := func(value float64) tradingdomain.Money {
		return tradingdomain.NewMoney(decimal.NewFromFloat(value), "USDC")
	}
	return tradingdomain.AccountSnapshot{
		Currency:         "USDC",
		TotalEquity:      toMoney(breakdown.TotalEquity),
		WalletBalance:    toMoney(breakdown.TotalWalletBalance),
		AvailableBalance: toMoney(breakdown.AvailableBalance),
		UnrealizedPnL:    toMoney(breakdown.TotalUnrealizedProfit),
		MarginUsed:       toMoney(breakdown.TotalMarginUsed),
		ObservedAt:       time.Now().UTC(),
	}, nil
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
func (t *HyperliquidTrader) getXYZDexBalance(ctx context.Context) (accountValue float64, unrealizedPnl float64, positions []xyzAssetPosition, err error) {
	// 构建 xyz dex 清算所状态请求
	reqBody := hyperliquidInfoRequest{Type: "clearinghouseState", User: t.walletAddr, Dex: "xyz"}

	jsonBody, err := json.Marshal(reqBody)
	if err != nil {
		return 0, 0, nil, fmt.Errorf("failed to marshal request: %w", err)
	}

	// 确定 API URL
	apiURL := "https://api.hyperliquid.xyz/info"
	// 注意：测试网上可能没有 xyz dex

	req, err := http.NewRequestWithContext(ctx, "POST", apiURL, bytes.NewBuffer(jsonBody))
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

// MarketPrice 获取市场价格（同时支持加密货币和 xyz dex 资产）。
func (t *HyperliquidTrader) MarketPrice(ctx context.Context, instrument tradingdomain.InstrumentID) (tradingdomain.Price, error) {
	coin := convertSymbolToHyperliquid(instrument.Symbol)
	if strings.HasPrefix(coin, "xyz:") {
		price, err := t.getXyzMarketPrice(ctx, coin)
		if err != nil {
			return tradingdomain.Price{}, err
		}
		return tradingdomain.NewPrice(decimal.NewFromFloat(price))
	}
	allMids, err := t.exchange.Info().AllMids(ctx)
	if err != nil {
		return tradingdomain.Price{}, fmt.Errorf("failed to get price: %w", err)
	}
	priceStr, ok := allMids[coin]
	if !ok {
		return tradingdomain.Price{}, fmt.Errorf("price not found for %s", instrument.Symbol)
	}
	price, err := decimal.NewFromString(priceStr)
	if err != nil {
		return tradingdomain.Price{}, fmt.Errorf("price format error: %w", err)
	}
	return tradingdomain.NewPrice(price)
}

func (t *HyperliquidTrader) getXyzMarketPrice(ctx context.Context, coin string) (float64, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	reqBody := map[string]string{"type": "allMids", "dex": "xyz"}
	jsonBody, err := json.Marshal(reqBody)
	if err != nil {
		return 0, fmt.Errorf("failed to marshal request: %w", err)
	}
	req, err := http.NewRequestWithContext(ctx, "POST", "https://api.hyperliquid.xyz/info", bytes.NewBuffer(jsonBody))
	if err != nil {
		return 0, fmt.Errorf("failed to create request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := (&http.Client{Timeout: 30 * time.Second}).Do(req)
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
	lookupKey := coin
	if !strings.HasPrefix(lookupKey, "xyz:") {
		lookupKey = "xyz:" + lookupKey
	}
	priceStr, ok := mids[lookupKey]
	if !ok {
		return 0, fmt.Errorf("xyz dex price not found for %s (lookup key: %s)", coin, lookupKey)
	}
	price, err := strconv.ParseFloat(priceStr, 64)
	if err != nil {
		return 0, fmt.Errorf("price format error: %w", err)
	}
	return price, nil
}

// ClosedPnL 从 Hyperliquid 获取近期平仓成交。
func (t *HyperliquidTrader) ClosedPnL(ctx context.Context, query tradingdomain.ClosedPnLQuery) ([]tradingdomain.ClosedPnL, error) {
	trades, err := t.GetTradesContext(ctx, query.Since, query.Limit)
	if err != nil {
		return nil, err
	}
	records := make([]tradingdomain.ClosedPnL, 0)
	for _, trade := range trades {
		if trade.RealizedPnL == 0 {
			continue
		}
		instrument, err := tradingdomain.NewInstrumentID("hyperliquid", trade.Symbol)
		if err != nil {
			return nil, err
		}
		side := tradingdomain.PositionShort
		if strings.EqualFold(trade.Side, "SELL") {
			side = tradingdomain.PositionLong
		}
		exitRaw := decimal.NewFromFloat(trade.Price)
		pnlRaw := decimal.NewFromFloat(trade.RealizedPnL)
		entryRaw := exitRaw
		if trade.Quantity > 0 {
			adjustment := pnlRaw.Div(decimal.NewFromFloat(trade.Quantity))
			if side == tradingdomain.PositionLong {
				entryRaw = exitRaw.Sub(adjustment)
			} else {
				entryRaw = exitRaw.Add(adjustment)
			}
		}
		if entryRaw.IsNegative() {
			entryRaw = decimal.Zero
		}
		entry, _ := tradingdomain.NewPrice(entryRaw)
		exitPrice, _ := tradingdomain.NewPrice(exitRaw)
		quantity, _ := tradingdomain.NewQuantity(decimal.NewFromFloat(trade.Quantity).Abs())
		records = append(records, tradingdomain.ClosedPnL{
			Instrument:   instrument,
			PositionSide: side,
			EntryPrice:   entry,
			ExitPrice:    exitPrice,
			Quantity:     quantity,
			RealizedPnL:  tradingdomain.NewMoney(pnlRaw, "USDC"),
			Commission:   tradingdomain.NewMoney(decimal.NewFromFloat(trade.Fee), "USDC"),
			OpenedAt:     trade.Time,
			ClosedAt:     trade.Time,
			OrderID:      trade.TradeID,
			CloseType:    "unknown",
		})
	}
	return records, nil
}

// GetTrades 从 Hyperliquid 获取成交历史
func (t *HyperliquidTrader) GetTrades(startTime time.Time, limit int) ([]types.TradeRecord, error) {
	return t.GetTradesContext(context.Background(), startTime, limit)
}

func (t *HyperliquidTrader) GetTradesContext(ctx context.Context, startTime time.Time, limit int) ([]types.TradeRecord, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	// 使用 UserFillsByTime API
	startTimeMs := startTime.UnixMilli()
	fills, err := t.exchange.Info().UserFillsByTime(ctx, t.walletAddr, startTimeMs, nil, nil, nil)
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

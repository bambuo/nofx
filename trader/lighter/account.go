package lighter

import (
	"context"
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
	"time"

	"github.com/shopspring/decimal"
)

// getFullAccountInfo 从 Lighter API 获取完整账户信息（包括余额和仓位）
// 同时支持主账户和子账户
func (t *LighterTraderV2) getFullAccountInfo() (*AccountInfo, error) {
	return t.getFullAccountInfoContext(context.Background())
}

func (t *LighterTraderV2) getFullAccountInfoContext(ctx context.Context) (*AccountInfo, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	endpoint := fmt.Sprintf("%s/api/v1/account?by=l1_address&value=%s", t.baseURL, t.walletAddr)

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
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

// AccountSnapshot 获取账户余额快照。
func (t *LighterTraderV2) AccountSnapshot(ctx context.Context) (tradingdomain.AccountSnapshot, error) {
	balance, err := t.getAccountBalanceContext(ctx)
	if err != nil {
		return tradingdomain.AccountSnapshot{}, err
	}
	toMoney := func(value float64) tradingdomain.Money {
		return tradingdomain.NewMoney(decimal.NewFromFloat(value), "USDC")
	}
	return tradingdomain.AccountSnapshot{
		Currency:         "USDC",
		TotalEquity:      toMoney(balance.TotalEquity),
		WalletBalance:    toMoney(balance.TotalEquity - balance.UnrealizedPnL),
		AvailableBalance: toMoney(balance.AvailableBalance),
		UnrealizedPnL:    toMoney(balance.UnrealizedPnL),
		MarginUsed:       toMoney(balance.MarginUsed),
		ObservedAt:       time.Now().UTC(),
	}, nil
}

// GetAccountBalance 获取详细账户余额信息
func (t *LighterTraderV2) GetAccountBalance() (*AccountBalance, error) {
	return t.getAccountBalanceContext(context.Background())
}

func (t *LighterTraderV2) getAccountBalanceContext(ctx context.Context) (*AccountBalance, error) {
	// 从 Lighter API 获取完整账户信息
	accountInfo, err := t.getFullAccountInfoContext(ctx)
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

// Positions 获取所有仓位。
func (t *LighterTraderV2) Positions(ctx context.Context) ([]tradingdomain.PositionSnapshot, error) {
	positions, err := t.getPositionsRawContext(ctx, "")
	if err != nil {
		return nil, err
	}
	observedAt := time.Now().UTC()
	result := make([]tradingdomain.PositionSnapshot, 0, len(positions))
	for _, pos := range positions {
		instrument, err := tradingdomain.NewInstrumentID("lighter", pos.Symbol)
		if err != nil {
			return nil, err
		}
		side := tradingdomain.PositionLong
		if strings.EqualFold(pos.Side, "short") {
			side = tradingdomain.PositionShort
		}
		quantity, err := tradingdomain.NewQuantity(decimal.NewFromFloat(pos.Size))
		if err != nil {
			return nil, err
		}
		entry, err := tradingdomain.NewPrice(decimal.NewFromFloat(pos.EntryPrice))
		if err != nil {
			return nil, err
		}
		mark, err := tradingdomain.NewPrice(decimal.NewFromFloat(pos.MarkPrice))
		if err != nil {
			return nil, err
		}
		liquidation, err := tradingdomain.NewPrice(decimal.NewFromFloat(pos.LiquidationPrice))
		if err != nil {
			return nil, err
		}
		result = append(result, tradingdomain.PositionSnapshot{
			Instrument:       instrument,
			Side:             side,
			Quantity:         quantity,
			EntryPrice:       entry,
			MarkPrice:        mark,
			Leverage:         int(pos.Leverage + 0.5),
			UnrealizedPnL:    tradingdomain.NewMoney(decimal.NewFromFloat(pos.UnrealizedPnL), "USDC"),
			LiquidationPrice: liquidation,
			MarginUsed:       tradingdomain.NewMoney(decimal.NewFromFloat(pos.MarginUsed), "USDC"),
			ObservedAt:       observedAt,
		})
	}
	return result, nil
}

// GetPositionsRaw 获取所有仓位（返回原始类型）
func (t *LighterTraderV2) GetPositionsRaw(symbol string) ([]Position, error) {
	return t.getPositionsRawContext(context.Background(), symbol)
}

func (t *LighterTraderV2) getPositionsRawContext(ctx context.Context, symbol string) ([]Position, error) {
	// 从 Lighter API 获取完整账户信息
	accountInfo, err := t.getFullAccountInfoContext(ctx)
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
	return t.getPositionContext(context.Background(), symbol)
}

func (t *LighterTraderV2) getPositionContext(ctx context.Context, symbol string) (*Position, error) {
	positions, err := t.getPositionsRawContext(ctx, symbol)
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

// MarketPrice 获取市场价格。
func (t *LighterTraderV2) MarketPrice(ctx context.Context, instrument tradingdomain.InstrumentID) (tradingdomain.Price, error) {
	normalizedSymbol := normalizeSymbol(instrument.Symbol)
	marketID, err := t.getMarketIndex(instrument.Symbol)
	if err != nil {
		return tradingdomain.Price{}, fmt.Errorf("failed to get market ID: %w", err)
	}
	endpoint := fmt.Sprintf("%s/api/v1/orderBookDetails?market_id=%d", t.baseURL, marketID)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return tradingdomain.Price{}, err
	}
	resp, err := t.client.Do(req)
	if err != nil {
		return tradingdomain.Price{}, err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return tradingdomain.Price{}, err
	}
	if resp.StatusCode != http.StatusOK {
		return tradingdomain.Price{}, fmt.Errorf("failed to get market price (status %d): %s", resp.StatusCode, string(body))
	}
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
		return tradingdomain.Price{}, fmt.Errorf("failed to parse response: %w", err)
	}
	if apiResp.Code != 200 {
		return tradingdomain.Price{}, fmt.Errorf("API error code: %d", apiResp.Code)
	}
	for _, ob := range apiResp.OrderBookDetails {
		if strings.EqualFold(ob.Symbol, normalizedSymbol) {
			if ob.LastTradePrice <= 0 {
				return tradingdomain.Price{}, fmt.Errorf("invalid price for %s: %.2f", normalizedSymbol, ob.LastTradePrice)
			}
			return tradingdomain.NewPrice(decimal.NewFromFloat(ob.LastTradePrice))
		}
	}
	return tradingdomain.Price{}, fmt.Errorf("market not found: %s", normalizedSymbol)
}

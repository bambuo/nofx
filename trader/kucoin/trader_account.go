package kucoin

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	tradingdomain "nofx/domain/trading"
	"nofx/logger"
	"nofx/trader/types"

	"github.com/shopspring/decimal"
)

func kucoinDecimal(value string) (decimal.Decimal, error) {
	value = strings.TrimSpace(value)
	if value == "" {
		return decimal.Zero, nil
	}
	parsed, err := decimal.NewFromString(value)
	if err != nil {
		return decimal.Zero, fmt.Errorf("invalid decimal %q: %w", value, err)
	}
	return parsed, nil
}

func kucoinNumber(value json.Number) (decimal.Decimal, error) {
	return kucoinDecimal(value.String())
}

// AccountSnapshot 获取账户余额快照。
func (t *KuCoinTrader) AccountSnapshot(ctx context.Context) (tradingdomain.AccountSnapshot, error) {
	t.balanceCacheMutex.RLock()
	if t.cachedBalance != nil && time.Since(t.balanceCacheTime) < t.cacheDuration {
		cached := *t.cachedBalance
		t.balanceCacheMutex.RUnlock()
		return cached, nil
	}
	t.balanceCacheMutex.RUnlock()

	return t.FreshAccountSnapshot(ctx)
}

func (t *KuCoinTrader) FreshAccountSnapshot(ctx context.Context) (tradingdomain.AccountSnapshot, error) {
	data, err := t.doRequestContext(ctx, "GET", kucoinAccountPath+"?currency=USDT", nil)
	if err != nil {
		return tradingdomain.AccountSnapshot{}, fmt.Errorf("failed to get account balance: %w", err)
	}
	var account struct {
		AccountEquity    json.Number `json:"accountEquity"`
		UnrealisedPNL    json.Number `json:"unrealisedPNL"`
		MarginBalance    json.Number `json:"marginBalance"`
		PositionMargin   json.Number `json:"positionMargin"`
		OrderMargin      json.Number `json:"orderMargin"`
		FrozenFunds      json.Number `json:"frozenFunds"`
		AvailableBalance json.Number `json:"availableBalance"`
		Currency         string      `json:"currency"`
	}
	if err := json.Unmarshal(data, &account); err != nil {
		return tradingdomain.AccountSnapshot{}, fmt.Errorf("failed to parse balance data: %w", err)
	}
	equity, err := kucoinNumber(account.AccountEquity)
	if err != nil {
		return tradingdomain.AccountSnapshot{}, err
	}
	unrealized, err := kucoinNumber(account.UnrealisedPNL)
	if err != nil {
		return tradingdomain.AccountSnapshot{}, err
	}
	wallet, err := kucoinNumber(account.MarginBalance)
	if err != nil {
		return tradingdomain.AccountSnapshot{}, err
	}
	available, err := kucoinNumber(account.AvailableBalance)
	if err != nil {
		return tradingdomain.AccountSnapshot{}, err
	}
	positionMargin, err := kucoinNumber(account.PositionMargin)
	if err != nil {
		return tradingdomain.AccountSnapshot{}, err
	}
	currency := tradingdomain.ParseCurrency(account.Currency)
	if currency == tradingdomain.CurrencyUnknown {
		currency = "USDT"
	}
	_, occupied, marginKnown := types.ParseMarginAmounts(account.AccountEquity.String(), account.PositionMargin.String(), account.OrderMargin.String())
	marginKnown = marginKnown && account.Currency == "USDT" && account.AvailableBalance != ""
	if marginKnown {
		positionMargin = occupied
	}
	snapshot := tradingdomain.AccountSnapshot{
		MarginUsedKnown:  marginKnown,
		Currency:         currency,
		TotalEquity:      tradingdomain.NewMoney(equity, currency),
		WalletBalance:    tradingdomain.NewMoney(wallet, currency),
		AvailableBalance: tradingdomain.NewMoney(available, currency),
		UnrealizedPnL:    tradingdomain.NewMoney(unrealized, currency),
		MarginUsed:       tradingdomain.NewMoney(positionMargin, currency),
		ObservedAt:       time.Now().UTC(),
	}
	logger.Infof("✓ KuCoin 余额：总净值=%.2f，可用=%.2f，未实现 PnL=%.2f",
		equity.InexactFloat64(), available.InexactFloat64(), unrealized.InexactFloat64())
	t.balanceCacheMutex.Lock()
	t.cachedBalance = &snapshot
	t.balanceCacheTime = time.Now()
	t.balanceCacheMutex.Unlock()
	return snapshot, nil
}

// SetMarginMode 设置保证金模式。KuCoin 按仓位处理。
func (t *KuCoinTrader) SetMarginMode(_ context.Context, instrument tradingdomain.InstrumentID, mode tradingdomain.MarginMode) error {
	if mode != tradingdomain.MarginCross && mode != tradingdomain.MarginIsolated {
		return fmt.Errorf("invalid KuCoin margin mode %q", mode)
	}
	logger.Infof("✓ KuCoin 保证金模式：%s（按仓位处理，标的 %s）", mode, instrument.Symbol)
	return nil
}

// SetLeverage 设置标的杠杆。
func (t *KuCoinTrader) SetLeverage(ctx context.Context, instrument tradingdomain.InstrumentID, leverage int) error {
	if leverage <= 0 {
		return fmt.Errorf("leverage must be greater than zero")
	}
	kcSymbol := t.convertSymbol(instrument.Symbol)
	body := struct {
		Symbol   string `json:"symbol"`
		Leverage string `json:"leverage"`
	}{Symbol: kcSymbol, Leverage: fmt.Sprintf("%d", leverage)}
	if _, err := t.doRequestContext(ctx, "POST", kucoinLeveragePath, body); err != nil {
		if containsAny(err.Error(), "same", "already") {
			logger.Infof("✓ %s 的杠杆已是 %dx", instrument.Symbol, leverage)
			return nil
		}
		return fmt.Errorf("failed to set leverage: %w", err)
	}
	logger.Infof("✓ %s 的杠杆已设为 %dx", instrument.Symbol, leverage)
	return nil
}

// MarketPrice 获取市场价格。
func (t *KuCoinTrader) MarketPrice(ctx context.Context, instrument tradingdomain.InstrumentID) (tradingdomain.Price, error) {
	kcSymbol := t.convertSymbol(instrument.Symbol)
	path := fmt.Sprintf("%s?symbol=%s", kucoinTickerPath, kcSymbol)
	data, err := t.doRequestContext(ctx, "GET", path, nil)
	if err != nil {
		return tradingdomain.Price{}, fmt.Errorf("failed to get price: %w", err)
	}
	var ticker struct {
		Price string `json:"price"`
	}
	if err := json.Unmarshal(data, &ticker); err != nil {
		return tradingdomain.Price{}, err
	}
	price, err := kucoinDecimal(ticker.Price)
	if err != nil {
		return tradingdomain.Price{}, err
	}
	return tradingdomain.NewPrice(price)
}

func containsAny(value string, needles ...string) bool {
	for _, needle := range needles {
		if strings.Contains(value, needle) {
			return true
		}
	}
	return false
}

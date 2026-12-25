package bitget

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"strconv"
	"strings"
	"time"

	tradingdomain "nofx/domain/trading"
	"nofx/logger"
	"nofx/trader/types"

	"github.com/shopspring/decimal"
)

func bitgetDecimal(value string) (decimal.Decimal, error) {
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

// AccountSnapshot 获取账户余额快照。
func (t *BitgetTrader) AccountSnapshot(ctx context.Context) (tradingdomain.AccountSnapshot, error) {
	t.balanceCacheMutex.RLock()
	if t.cachedBalance != nil && time.Since(t.balanceCacheTime) < t.cacheDuration {
		cached := *t.cachedBalance
		t.balanceCacheMutex.RUnlock()
		return cached, nil
	}
	t.balanceCacheMutex.RUnlock()

	return t.FreshAccountSnapshot(ctx)
}

func (t *BitgetTrader) FreshAccountSnapshot(ctx context.Context) (tradingdomain.AccountSnapshot, error) {
	params := url.Values{"productType": {"USDT-FUTURES"}}
	data, err := t.doRequestContext(ctx, "GET", bitgetAccountPath, params)
	if err != nil {
		return tradingdomain.AccountSnapshot{}, fmt.Errorf("failed to get account balance: %w", err)
	}

	var accounts []struct {
		MarginCoin     string `json:"marginCoin"`
		AssetMode      string `json:"assetMode"`
		CrossedMargin  string `json:"crossedMargin"`
		IsolatedMargin string `json:"isolatedMargin"`
		Available      string `json:"available"`
		AccountEquity  string `json:"accountEquity"`
		UsdtEquity     string `json:"usdtEquity"`
		UnrealizedPL   string `json:"unrealizedPL"`
	}
	if err := json.Unmarshal(data, &accounts); err != nil {
		return tradingdomain.AccountSnapshot{}, fmt.Errorf("failed to parse balance data: %w, raw: %s", err, string(data))
	}

	totalEquity, availableBalance, unrealizedPnL := decimal.Zero, decimal.Zero, decimal.Zero
	found := false
	marginUsed, marginKnown := decimal.Zero, false
	for _, acc := range accounts {
		if acc.MarginCoin != "USDT" {
			continue
		}
		if totalEquity, err = bitgetDecimal(acc.AccountEquity); err != nil {
			return tradingdomain.AccountSnapshot{}, fmt.Errorf("accountEquity: %w", err)
		}
		if availableBalance, err = bitgetDecimal(acc.Available); err != nil {
			return tradingdomain.AccountSnapshot{}, fmt.Errorf("available: %w", err)
		}
		if unrealizedPnL, err = bitgetDecimal(acc.UnrealizedPL); err != nil {
			return tradingdomain.AccountSnapshot{}, fmt.Errorf("unrealizedPL: %w", err)
		}
		if acc.AssetMode == "single" && acc.Available != "" {
			_, marginUsed, marginKnown = types.ParseMarginAmounts(acc.AccountEquity, acc.CrossedMargin, acc.IsolatedMargin)
		}
		found = true
		break
	}
	if !found {
		return tradingdomain.AccountSnapshot{}, fmt.Errorf("USDT account not found in Bitget balance response")
	}

	snapshot := tradingdomain.AccountSnapshot{
		Currency:         "USDT",
		TotalEquity:      tradingdomain.NewMoney(totalEquity, "USDT"),
		WalletBalance:    tradingdomain.NewMoney(totalEquity.Sub(unrealizedPnL), "USDT"),
		AvailableBalance: tradingdomain.NewMoney(availableBalance, "USDT"),
		UnrealizedPnL:    tradingdomain.NewMoney(unrealizedPnL, "USDT"),
		MarginUsed:       tradingdomain.NewMoney(marginUsed, "USDT"),
		MarginUsedKnown:  marginKnown,
		ObservedAt:       time.Now().UTC(),
	}
	logger.Infof("✓ [Bitget] 余额：equity=%.2f，available=%.2f", totalEquity.InexactFloat64(), availableBalance.InexactFloat64())

	t.balanceCacheMutex.Lock()
	t.cachedBalance = &snapshot
	t.balanceCacheTime = time.Now()
	t.balanceCacheMutex.Unlock()

	return snapshot, nil
}

// SetMarginMode 设置保证金模式。
func (t *BitgetTrader) SetMarginMode(ctx context.Context, instrument tradingdomain.InstrumentID, mode tradingdomain.MarginMode) error {
	symbol := t.convertSymbol(instrument.Symbol)
	marginMode := "isolated"
	if mode.IsCross() {
		marginMode = "crossed"
	} else if mode != tradingdomain.MarginIsolated {
		return fmt.Errorf("invalid margin mode %q", mode)
	}

	body := struct {
		Symbol      string `json:"symbol"`
		ProductType string `json:"productType"`
		MarginCoin  string `json:"marginCoin"`
		MarginMode  string `json:"marginMode"`
	}{
		Symbol: symbol, ProductType: "USDT-FUTURES", MarginCoin: "USDT", MarginMode: marginMode,
	}
	if _, err := t.doRequestContext(ctx, "POST", bitgetMarginModePath, body); err != nil {
		if strings.Contains(err.Error(), "same") || strings.Contains(err.Error(), "already") {
			return nil
		}
		if strings.Contains(err.Error(), "position") {
			logger.Infof("  ⚠️ %s 存在仓位，无法更改保证金模式", symbol)
			return nil
		}
		return err
	}
	logger.Infof("  ✓ %s 的保证金模式已设置为 %s", symbol, marginMode)
	return nil
}

// SetLeverage 设置杠杆。
func (t *BitgetTrader) SetLeverage(ctx context.Context, instrument tradingdomain.InstrumentID, leverage int) error {
	symbol := t.convertSymbol(instrument.Symbol)
	body := struct {
		Symbol      string `json:"symbol"`
		ProductType string `json:"productType"`
		MarginCoin  string `json:"marginCoin"`
		Leverage    string `json:"leverage"`
	}{
		Symbol: symbol, ProductType: "USDT-FUTURES", MarginCoin: "USDT", Leverage: strconv.Itoa(leverage),
	}
	if _, err := t.doRequestContext(ctx, "POST", bitgetLeveragePath, body); err != nil {
		if strings.Contains(err.Error(), "same") {
			return nil
		}
		logger.Infof("  ⚠️ 设置 %s 杠杆失败：%v", symbol, err)
		return err
	}
	logger.Infof("  ✓ %s 的杠杆已设为 %dx", symbol, leverage)
	return nil
}

// MarketPrice 获取市场价格。
func (t *BitgetTrader) MarketPrice(ctx context.Context, instrument tradingdomain.InstrumentID) (tradingdomain.Price, error) {
	symbol := t.convertSymbol(instrument.Symbol)
	params := url.Values{"symbol": {symbol}, "productType": {"USDT-FUTURES"}}
	data, err := t.doRequestContext(ctx, "GET", bitgetTickerPath, params)
	if err != nil {
		return tradingdomain.Price{}, fmt.Errorf("failed to get price: %w", err)
	}
	var tickers []struct {
		LastPr string `json:"lastPr"`
	}
	if err := json.Unmarshal(data, &tickers); err != nil {
		return tradingdomain.Price{}, fmt.Errorf("failed to parse ticker: %w", err)
	}
	if len(tickers) == 0 {
		return tradingdomain.Price{}, fmt.Errorf("no price data received")
	}
	price, err := bitgetDecimal(tickers[0].LastPr)
	if err != nil {
		return tradingdomain.Price{}, err
	}
	return tradingdomain.NewPrice(price)
}

// OrderBook 获取指定交易对象的订单簿。
func (t *BitgetTrader) OrderBook(ctx context.Context, instrument tradingdomain.InstrumentID, depth int) (tradingdomain.OrderBook, error) {
	symbol := t.convertSymbol(instrument.Symbol)
	path := fmt.Sprintf("/api/v2/mix/market/depth?symbol=%s&productType=USDT-FUTURES&limit=%d", symbol, depth)
	data, err := t.doRequestContext(ctx, "GET", path, nil)
	if err != nil {
		return tradingdomain.OrderBook{}, fmt.Errorf("failed to get order book: %w", err)
	}
	var result struct {
		Bids [][]string `json:"bids"`
		Asks [][]string `json:"asks"`
	}
	if err := json.Unmarshal(data, &result); err != nil {
		return tradingdomain.OrderBook{}, fmt.Errorf("failed to parse order book: %w", err)
	}
	convertLevels := func(rows [][]string) ([]tradingdomain.PriceLevel, error) {
		levels := make([]tradingdomain.PriceLevel, 0, len(rows))
		for _, row := range rows {
			if len(row) < 2 {
				continue
			}
			price, err := bitgetDecimal(row[0])
			if err != nil {
				return nil, err
			}
			quantity, err := bitgetDecimal(row[1])
			if err != nil {
				return nil, err
			}
			priceValue, err := tradingdomain.NewPrice(price)
			if err != nil {
				return nil, err
			}
			quantityValue, err := tradingdomain.NewQuantity(quantity)
			if err != nil {
				return nil, err
			}
			levels = append(levels, tradingdomain.PriceLevel{Price: priceValue, Quantity: quantityValue})
		}
		return levels, nil
	}
	book := tradingdomain.OrderBook{Instrument: instrument}
	if book.Bids, err = convertLevels(result.Bids); err != nil {
		return tradingdomain.OrderBook{}, err
	}
	if book.Asks, err = convertLevels(result.Asks); err != nil {
		return tradingdomain.OrderBook{}, err
	}
	return book, nil
}

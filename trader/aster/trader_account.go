package aster

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	tradingdomain "nofx/domain/trading"
	"nofx/logger"
	"nofx/trader/types"

	"github.com/shopspring/decimal"
)

func asterDecimal(value string) (decimal.Decimal, error) {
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
func (t *AsterTrader) AccountSnapshot(ctx context.Context) (tradingdomain.AccountSnapshot, error) {
	body, err := t.requestContext(ctx, "GET", "/fapi/v3/balance", nil)
	if err != nil {
		return tradingdomain.AccountSnapshot{}, err
	}
	var balances []struct {
		Asset              string `json:"asset"`
		AvailableBalance   string `json:"availableBalance"`
		CrossUnPnl         string `json:"crossUnPnl"`
		CrossWalletBalance string `json:"crossWalletBalance"`
	}
	if err := json.Unmarshal(body, &balances); err != nil {
		return tradingdomain.AccountSnapshot{}, err
	}
	availableBalance, crossUnPnl, crossWalletBalance := decimal.Zero, decimal.Zero, decimal.Zero
	foundUSDT := false
	for _, bal := range balances {
		if bal.Asset != "USDT" {
			continue
		}
		foundUSDT = true
		if availableBalance, err = asterDecimal(bal.AvailableBalance); err != nil {
			return tradingdomain.AccountSnapshot{}, err
		}
		if crossUnPnl, err = asterDecimal(bal.CrossUnPnl); err != nil {
			return tradingdomain.AccountSnapshot{}, err
		}
		if crossWalletBalance, err = asterDecimal(bal.CrossWalletBalance); err != nil {
			return tradingdomain.AccountSnapshot{}, err
		}
		break
	}
	if !foundUSDT {
		logger.Infof("⚠️  未找到 USDT 资产记录！")
	}
	positions, posErr := t.Positions(ctx)
	if posErr != nil {
		logger.Infof("⚠️  获取仓位信息失败：%v", posErr)
		totalEquity := crossWalletBalance.Add(crossUnPnl)
		return tradingdomain.AccountSnapshot{
			Currency:         "USDT",
			TotalEquity:      tradingdomain.NewMoney(totalEquity, "USDT"),
			WalletBalance:    tradingdomain.NewMoney(crossWalletBalance, "USDT"),
			AvailableBalance: tradingdomain.NewMoney(availableBalance, "USDT"),
			UnrealizedPnL:    tradingdomain.NewMoney(crossUnPnl, "USDT"),
			MarginUsed:       tradingdomain.ZeroMoney("USDT"),
			ObservedAt:       time.Now().UTC(),
		}, nil
	}
	totalMarginUsed, realUnrealizedPnl := decimal.Zero, decimal.Zero
	for _, pos := range positions {
		realUnrealizedPnl = realUnrealizedPnl.Add(pos.UnrealizedPnL.Amount())
		margin := pos.MarginUsed.Amount()
		if !margin.IsPositive() && pos.Leverage > 0 {
			margin = pos.Quantity.Decimal().Mul(pos.MarkPrice.Decimal()).Div(decimal.NewFromInt(int64(pos.Leverage)))
		}
		totalMarginUsed = totalMarginUsed.Add(margin)
	}
	totalEquity := availableBalance.Add(totalMarginUsed)
	totalWalletBalance := totalEquity.Sub(realUnrealizedPnl)
	return tradingdomain.AccountSnapshot{
		Currency:         "USDT",
		TotalEquity:      tradingdomain.NewMoney(totalEquity, "USDT"),
		WalletBalance:    tradingdomain.NewMoney(totalWalletBalance, "USDT"),
		AvailableBalance: tradingdomain.NewMoney(availableBalance, "USDT"),
		UnrealizedPnL:    tradingdomain.NewMoney(realUnrealizedPnl, "USDT"),
		MarginUsed:       tradingdomain.NewMoney(totalMarginUsed, "USDT"),
		ObservedAt:       time.Now().UTC(),
	}, nil
}

// MarketPrice 获取市场价格。
func (t *AsterTrader) MarketPrice(ctx context.Context, instrument tradingdomain.InstrumentID) (tradingdomain.Price, error) {
	endpoint := fmt.Sprintf("%s/fapi/v3/ticker/price?symbol=%s", t.baseURL, url.QueryEscape(instrument.Symbol))
	req, err := http.NewRequestWithContext(ctx, "GET", endpoint, nil)
	if err != nil {
		return tradingdomain.Price{}, err
	}
	resp, err := t.client.Do(req)
	if err != nil {
		return tradingdomain.Price{}, err
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK {
		return tradingdomain.Price{}, fmt.Errorf("HTTP %d: %s", resp.StatusCode, string(body))
	}
	var result struct {
		Price string `json:"price"`
	}
	if err := json.Unmarshal(body, &result); err != nil {
		return tradingdomain.Price{}, err
	}
	if result.Price == "" {
		return tradingdomain.Price{}, fmt.Errorf("unable to get price")
	}
	price, err := asterDecimal(result.Price)
	if err != nil {
		return tradingdomain.Price{}, err
	}
	return tradingdomain.NewPrice(price)
}

// ClosedPnL 从 Aster 成交历史推导已实现盈亏记录。
func (t *AsterTrader) ClosedPnL(ctx context.Context, query tradingdomain.ClosedPnLQuery) ([]tradingdomain.ClosedPnL, error) {
	trades, err := t.GetTradesContext(ctx, query.Since, query.Limit)
	if err != nil {
		return nil, err
	}
	records := make([]tradingdomain.ClosedPnL, 0)
	for _, trade := range trades {
		if trade.RealizedPnL == 0 {
			continue
		}
		instrument, err := tradingdomain.NewInstrumentID("aster", trade.Symbol)
		if err != nil {
			return nil, err
		}
		side := tradingdomain.PositionLong
		if strings.EqualFold(trade.PositionSide, "SHORT") {
			side = tradingdomain.PositionShort
		} else if trade.PositionSide == "" || strings.EqualFold(trade.PositionSide, "BOTH") {
			if strings.EqualFold(trade.Side, "SELL") {
				side = tradingdomain.PositionLong
			} else {
				side = tradingdomain.PositionShort
			}
		}
		price, err := tradingdomain.NewPrice(decimal.NewFromFloat(trade.Price))
		if err != nil {
			return nil, err
		}
		quantity, err := tradingdomain.NewQuantity(decimal.NewFromFloat(trade.Quantity))
		if err != nil {
			return nil, err
		}
		pnl := decimal.NewFromFloat(trade.RealizedPnL)
		entry := price.Decimal()
		if trade.Quantity > 0 {
			adjustment := pnl.Div(decimal.NewFromFloat(trade.Quantity))
			if side == tradingdomain.PositionLong {
				entry = entry.Sub(adjustment)
			} else {
				entry = entry.Add(adjustment)
			}
		}
		if entry.IsNegative() {
			entry = decimal.Zero
		}
		entryPrice, _ := tradingdomain.NewPrice(entry)
		records = append(records, tradingdomain.ClosedPnL{
			Instrument:   instrument,
			PositionSide: side,
			EntryPrice:   entryPrice,
			ExitPrice:    price,
			Quantity:     quantity,
			RealizedPnL:  tradingdomain.NewMoney(pnl, "USDT"),
			Commission:   tradingdomain.NewMoney(decimal.NewFromFloat(trade.Fee), "USDT"),
			OpenedAt:     trade.Time,
			ClosedAt:     trade.Time,
			OrderID:      trade.TradeID,
			CloseType:    "unknown",
		})
	}
	return records, nil
}

// AsterTradeRecord 表示 Aster API 的成交。
type AsterTradeRecord struct {
	ID           int64  `json:"id"`
	Symbol       string `json:"symbol"`
	OrderID      int64  `json:"orderId"`
	Side         string `json:"side"`
	PositionSide string `json:"positionSide"`
	Price        string `json:"price"`
	Qty          string `json:"qty"`
	RealizedPnl  string `json:"realizedPnl"`
	Commission   string `json:"commission"`
	Time         int64  `json:"time"`
	Buyer        bool   `json:"buyer"`
	Maker        bool   `json:"maker"`
}

// GetTrades 从 Aster 获取成交历史。
func (t *AsterTrader) GetTrades(startTime time.Time, limit int) ([]types.TradeRecord, error) {
	return t.GetTradesContext(context.Background(), startTime, limit)
}

func (t *AsterTrader) GetTradesContext(ctx context.Context, startTime time.Time, limit int) ([]types.TradeRecord, error) {
	if limit <= 0 {
		limit = 500
	}
	params := url.Values{
		"startTime": {strconv.FormatInt(startTime.UnixMilli(), 10)},
		"limit":     {strconv.Itoa(limit)},
	}
	body, err := t.requestContext(ctx, "GET", "/fapi/v3/userTrades", params)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		logger.Infof("⚠️  Aster userTrades API 出错：%v", err)
		return []types.TradeRecord{}, nil
	}
	var asterTrades []AsterTradeRecord
	if err := json.Unmarshal(body, &asterTrades); err != nil {
		logger.Infof("⚠️  解析 Aster 交易响应失败：%v", err)
		return []types.TradeRecord{}, nil
	}
	result := make([]types.TradeRecord, 0, len(asterTrades))
	for _, at := range asterTrades {
		price, _ := strconv.ParseFloat(at.Price, 64)
		qty, _ := strconv.ParseFloat(at.Qty, 64)
		fee, _ := strconv.ParseFloat(at.Commission, 64)
		pnl, _ := strconv.ParseFloat(at.RealizedPnl, 64)
		result = append(result, types.TradeRecord{
			TradeID:      strconv.FormatInt(at.ID, 10),
			Symbol:       at.Symbol,
			Side:         at.Side,
			PositionSide: at.PositionSide,
			Price:        price,
			Quantity:     qty,
			RealizedPnL:  pnl,
			Fee:          fee,
			Time:         time.UnixMilli(at.Time).UTC(),
		})
	}
	return result, nil
}

// OrderBook 获取指定交易对象的订单簿。
func (t *AsterTrader) OrderBook(ctx context.Context, instrument tradingdomain.InstrumentID, depth int) (tradingdomain.OrderBook, error) {
	if depth <= 0 {
		depth = 20
	}
	endpoint := fmt.Sprintf("%s/fapi/v3/depth?symbol=%s&limit=%d", t.baseURL, url.QueryEscape(instrument.Symbol), depth)
	req, err := http.NewRequestWithContext(ctx, "GET", endpoint, nil)
	if err != nil {
		return tradingdomain.OrderBook{}, err
	}
	resp, err := t.client.Do(req)
	if err != nil {
		return tradingdomain.OrderBook{}, fmt.Errorf("failed to fetch order book: %w", err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK {
		return tradingdomain.OrderBook{}, fmt.Errorf("HTTP %d: %s", resp.StatusCode, string(body))
	}
	var result struct {
		Bids [][]string `json:"bids"`
		Asks [][]string `json:"asks"`
	}
	if err := json.Unmarshal(body, &result); err != nil {
		return tradingdomain.OrderBook{}, fmt.Errorf("failed to parse order book: %w", err)
	}
	convert := func(rows [][]string) ([]tradingdomain.PriceLevel, error) {
		levels := make([]tradingdomain.PriceLevel, 0, len(rows))
		for _, row := range rows {
			if len(row) < 2 {
				continue
			}
			priceRaw, err := asterDecimal(row[0])
			if err != nil {
				return nil, err
			}
			qtyRaw, err := asterDecimal(row[1])
			if err != nil {
				return nil, err
			}
			price, err := tradingdomain.NewPrice(priceRaw)
			if err != nil {
				return nil, err
			}
			quantity, err := tradingdomain.NewQuantity(qtyRaw)
			if err != nil {
				return nil, err
			}
			levels = append(levels, tradingdomain.PriceLevel{Price: price, Quantity: quantity})
		}
		return levels, nil
	}
	book := tradingdomain.OrderBook{Instrument: instrument}
	if book.Bids, err = convert(result.Bids); err != nil {
		return book, err
	}
	if book.Asks, err = convert(result.Asks); err != nil {
		return book, err
	}
	return book, nil
}

// FreshAccountSnapshot uses the per-settlement-asset values from the authenticated
// futures account API. The normal balance path may estimate margin from positions.
func (t *AsterTrader) FreshAccountSnapshot(ctx context.Context) (tradingdomain.AccountSnapshot, error) {
	body, err := t.requestContext(ctx, "GET", "/fapi/v3/account", nil)
	if err != nil {
		return tradingdomain.AccountSnapshot{}, err
	}
	return parseMarginAccount(body)
}

func parseMarginAccount(body []byte) (tradingdomain.AccountSnapshot, error) {
	var account struct {
		Assets []struct {
			Asset      string `json:"asset"`
			Equity     string `json:"marginBalance"`
			PositionIM string `json:"positionInitialMargin"`
			OrderIM    string `json:"openOrderInitialMargin"`
			Available  string `json:"availableBalance"`
			Wallet     string `json:"walletBalance"`
			Unrealized string `json:"unrealizedProfit"`
		} `json:"assets"`
	}
	if err := json.Unmarshal(body, &account); err != nil {
		return tradingdomain.AccountSnapshot{}, err
	}
	for _, asset := range account.Assets {
		if asset.Asset != "USDT" {
			continue
		}
		equity, used, known := types.ParseMarginAmounts(asset.Equity, asset.PositionIM, asset.OrderIM)
		available, err := decimal.NewFromString(strings.TrimSpace(asset.Available))
		if !known || err != nil {
			break
		}
		wallet, _ := asterDecimal(asset.Wallet)
		pnl, _ := asterDecimal(asset.Unrealized)
		return tradingdomain.AccountSnapshot{
			Currency: "USDT", TotalEquity: tradingdomain.NewMoney(equity, "USDT"),
			MarginUsed: tradingdomain.NewMoney(used, "USDT"), MarginUsedKnown: true,
			AvailableBalance: tradingdomain.NewMoney(available, "USDT"), WalletBalance: tradingdomain.NewMoney(wallet, "USDT"),
			UnrealizedPnL: tradingdomain.NewMoney(pnl, "USDT"), ObservedAt: time.Now().UTC(),
		}, nil
	}
	return tradingdomain.AccountSnapshot{}, fmt.Errorf("Aster 未返回完整的 USDT 合约权益或初始保证金")
}

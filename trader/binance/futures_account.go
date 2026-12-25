package binance

import (
	"context"
	"fmt"
	"strings"
	"time"

	tradingdomain "nofx/domain/trading"
	"nofx/logger"
	"nofx/trader/types"

	"github.com/shopspring/decimal"
)

func binanceDecimal(value string) (decimal.Decimal, error) {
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
func (t *FuturesTrader) AccountSnapshot(ctx context.Context) (tradingdomain.AccountSnapshot, error) {
	t.balanceCacheMutex.RLock()
	if t.cachedBalance != nil && time.Since(t.balanceCacheTime) < t.cacheDuration {
		cached := *t.cachedBalance
		t.balanceCacheMutex.RUnlock()
		return cached, nil
	}
	t.balanceCacheMutex.RUnlock()

	return t.FreshAccountSnapshot(ctx)
}

// FreshAccountSnapshot 使用当前交易所余额复核强制保证金规则。
func (t *FuturesTrader) FreshAccountSnapshot(ctx context.Context) (tradingdomain.AccountSnapshot, error) {
	account, err := t.client.NewGetAccountService().Do(ctx)
	if err != nil {
		logger.Infof("❌ Binance API 调用失败：%v", err)
		return tradingdomain.AccountSnapshot{}, fmt.Errorf("failed to get account info: %w", err)
	}
	wallet, err := binanceDecimal(account.TotalWalletBalance)
	if err != nil {
		return tradingdomain.AccountSnapshot{}, err
	}
	available, err := binanceDecimal(account.AvailableBalance)
	if err != nil {
		return tradingdomain.AccountSnapshot{}, err
	}
	unrealized, err := binanceDecimal(account.TotalUnrealizedProfit)
	if err != nil {
		return tradingdomain.AccountSnapshot{}, err
	}
	equity, err := binanceDecimal(account.TotalMarginBalance)
	if err != nil {
		return tradingdomain.AccountSnapshot{}, err
	}
	if !equity.IsPositive() {
		equity = wallet.Add(unrealized)
	}
	marginUsed, err := binanceDecimal(account.TotalInitialMargin)
	if err != nil {
		return tradingdomain.AccountSnapshot{}, err
	}
	marginKnown := false
	// 账户级初始保证金字段的逐仓口径有限。单资产账户使用 USDT 资产明细。
	if !account.MultiAssetsMargin {
		for _, asset := range account.Assets {
			if asset == nil || asset.Asset != "USDT" {
				continue
			}
			net, occupied, known := types.ParseMarginAmounts(asset.MarginBalance, asset.PositionInitialMargin, asset.OpenOrderInitialMargin)
			if known && strings.TrimSpace(asset.AvailableBalance) != "" {
				assetAvailable, parseErr := binanceDecimal(asset.AvailableBalance)
				if parseErr == nil {
					equity, marginUsed, available = net, occupied, assetAvailable
					marginKnown = true
				}
			}
			break
		}
	}
	snapshot := tradingdomain.AccountSnapshot{
		Currency:         "USDT",
		TotalEquity:      tradingdomain.NewMoney(equity, "USDT"),
		WalletBalance:    tradingdomain.NewMoney(wallet, "USDT"),
		AvailableBalance: tradingdomain.NewMoney(available, "USDT"),
		UnrealizedPnL:    tradingdomain.NewMoney(unrealized, "USDT"),
		MarginUsed:       tradingdomain.NewMoney(marginUsed, "USDT"),
		MarginUsedKnown:  marginKnown,
		ObservedAt:       time.Now().UTC(),
	}
	logger.Infof("✓ Binance API 返回：总余额=%s，可用=%s，未实现 PnL=%s",
		account.TotalWalletBalance, account.AvailableBalance, account.TotalUnrealizedProfit)
	t.balanceCacheMutex.Lock()
	t.cachedBalance = &snapshot
	t.balanceCacheTime = time.Now()
	t.balanceCacheMutex.Unlock()
	return snapshot, nil
}

// ClosedPnL 从 Binance 成交历史推导近期平仓记录。
func (t *FuturesTrader) ClosedPnL(ctx context.Context, query tradingdomain.ClosedPnLQuery) ([]tradingdomain.ClosedPnL, error) {
	trades, err := t.GetTradesContext(ctx, query.Since, query.Limit)
	if err != nil {
		return nil, err
	}
	records := make([]tradingdomain.ClosedPnL, 0)
	for _, trade := range trades {
		if trade.RealizedPnL == 0 {
			continue
		}
		instrument, err := tradingdomain.NewInstrumentID("binance", trade.Symbol)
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
			RealizedPnL:  tradingdomain.NewMoney(pnlRaw, "USDT"),
			Commission:   tradingdomain.NewMoney(decimal.NewFromFloat(trade.Fee), "USDT"),
			OpenedAt:     trade.Time,
			ClosedAt:     trade.Time,
			OrderID:      trade.TradeID,
			CloseType:    "unknown",
		})
	}
	return records, nil
}

// GetTrades 使用 Income API 从 Binance Futures 获取成交历史。
func (t *FuturesTrader) GetTrades(startTime time.Time, limit int) ([]types.TradeRecord, error) {
	return t.GetTradesContext(context.Background(), startTime, limit)
}

func (t *FuturesTrader) GetTradesContext(ctx context.Context, startTime time.Time, limit int) ([]types.TradeRecord, error) {
	if limit <= 0 {
		limit = 100
	}
	if limit > 1000 {
		limit = 1000
	}
	incomes, err := t.client.NewGetIncomeHistoryService().
		IncomeType("REALIZED_PNL").
		StartTime(startTime.UnixMilli()).
		Limit(int64(limit)).
		Do(ctx)
	if err != nil {
		return nil, fmt.Errorf("failed to get income history: %w", err)
	}
	trades := make([]types.TradeRecord, 0, len(incomes))
	for _, income := range incomes {
		pnl, _ := binanceDecimal(income.Income)
		if pnl.IsZero() {
			continue
		}
		trades = append(trades, types.TradeRecord{
			TradeID:     fmt.Sprintf("%d", income.TranID),
			Symbol:      income.Symbol,
			RealizedPnL: pnl.InexactFloat64(),
			Time:        time.UnixMilli(income.Time).UTC(),
		})
	}
	return trades, nil
}

// GetTradesForSymbol 获取指定 symbol 的成交历史。
func (t *FuturesTrader) GetTradesForSymbol(symbol string, startTime time.Time, limit int) ([]types.TradeRecord, error) {
	return t.GetTradesForSymbolContext(context.Background(), symbol, startTime, limit)
}

func (t *FuturesTrader) GetTradesForSymbolContext(ctx context.Context, symbol string, startTime time.Time, limit int) ([]types.TradeRecord, error) {
	if limit <= 0 {
		limit = 100
	}
	if limit > 1000 {
		limit = 1000
	}
	accountTrades, err := t.client.NewListAccountTradeService().
		Symbol(symbol).
		StartTime(startTime.UnixMilli()).
		Limit(limit).
		Do(ctx)
	if err != nil {
		return nil, fmt.Errorf("failed to get trade history for %s: %w", symbol, err)
	}
	trades := make([]types.TradeRecord, 0, len(accountTrades))
	for _, at := range accountTrades {
		trades = append(trades, types.TradeRecord{
			TradeID:      fmt.Sprintf("%d", at.ID),
			Symbol:       at.Symbol,
			Side:         string(at.Side),
			PositionSide: string(at.PositionSide),
			Price:        parseBinanceFloat(at.Price),
			Quantity:     parseBinanceFloat(at.Quantity),
			RealizedPnL:  parseBinanceFloat(at.RealizedPnl),
			Fee:          parseBinanceFloat(at.Commission),
			Time:         time.UnixMilli(at.Time).UTC(),
		})
	}
	return trades, nil
}

func parseBinanceFloat(value string) float64 {
	parsed, _ := binanceDecimal(value)
	return parsed.InexactFloat64()
}

// GetTradesForSymbolFromID 从给定成交 ID 开始增量获取指定 symbol 的成交。
func (t *FuturesTrader) GetTradesForSymbolFromID(symbol string, fromID int64, limit int) ([]types.TradeRecord, error) {
	return t.GetTradesForSymbolFromIDContext(context.Background(), symbol, fromID, limit)
}

func (t *FuturesTrader) GetTradesForSymbolFromIDContext(ctx context.Context, symbol string, fromID int64, limit int) ([]types.TradeRecord, error) {
	if limit <= 0 {
		limit = 100
	}
	if limit > 1000 {
		limit = 1000
	}
	accountTrades, err := t.client.NewListAccountTradeService().
		Symbol(symbol).
		FromID(fromID).
		Limit(limit).
		Do(ctx)
	if err != nil {
		return nil, fmt.Errorf("failed to get trade history for %s from ID %d: %w", symbol, fromID, err)
	}
	trades := make([]types.TradeRecord, 0, len(accountTrades))
	for _, at := range accountTrades {
		trades = append(trades, types.TradeRecord{
			TradeID:      fmt.Sprintf("%d", at.ID),
			Symbol:       at.Symbol,
			Side:         string(at.Side),
			PositionSide: string(at.PositionSide),
			Price:        parseBinanceFloat(at.Price),
			Quantity:     parseBinanceFloat(at.Quantity),
			RealizedPnL:  parseBinanceFloat(at.RealizedPnl),
			Fee:          parseBinanceFloat(at.Commission),
			Time:         time.UnixMilli(at.Time).UTC(),
		})
	}
	return trades, nil
}

// GetCommissionSymbols 返回自 lastSyncTime 以来有新佣金记录的 symbol。
func (t *FuturesTrader) GetCommissionSymbols(lastSyncTime time.Time) ([]string, error) {
	return t.GetCommissionSymbolsContext(context.Background(), lastSyncTime)
}

func (t *FuturesTrader) GetCommissionSymbolsContext(ctx context.Context, lastSyncTime time.Time) ([]string, error) {
	incomes, err := t.client.NewGetIncomeHistoryService().
		IncomeType("COMMISSION").
		StartTime(lastSyncTime.UnixMilli()).
		Limit(1000).
		Do(ctx)
	if err != nil {
		return nil, fmt.Errorf("failed to get commission history: %w", err)
	}
	symbolMap := make(map[string]bool)
	for _, income := range incomes {
		if income.Symbol != "" {
			symbolMap[income.Symbol] = true
		}
	}
	symbols := make([]string, 0, len(symbolMap))
	for symbol := range symbolMap {
		symbols = append(symbols, symbol)
	}
	return symbols, nil
}

// GetPnLSymbols 返回自 lastSyncTime 以来有 REALIZED_PNL 记录的 symbol。
func (t *FuturesTrader) GetPnLSymbols(lastSyncTime time.Time) ([]string, error) {
	return t.GetPnLSymbolsContext(context.Background(), lastSyncTime)
}

func (t *FuturesTrader) GetPnLSymbolsContext(ctx context.Context, lastSyncTime time.Time) ([]string, error) {
	incomes, err := t.client.NewGetIncomeHistoryService().
		IncomeType("REALIZED_PNL").
		StartTime(lastSyncTime.UnixMilli()).
		Limit(1000).
		Do(ctx)
	if err != nil {
		return nil, fmt.Errorf("failed to get PnL history: %w", err)
	}
	symbolMap := make(map[string]bool)
	for _, income := range incomes {
		if income.Symbol != "" {
			symbolMap[income.Symbol] = true
		}
	}
	symbols := make([]string, 0, len(symbolMap))
	for symbol := range symbolMap {
		symbols = append(symbols, symbol)
	}
	return symbols, nil
}

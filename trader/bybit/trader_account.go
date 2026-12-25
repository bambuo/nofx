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
	"strings"
	"time"

	tradingdomain "nofx/domain/trading"
	"nofx/trader/types"

	"github.com/shopspring/decimal"
)

func bybitDecimal(value string) (decimal.Decimal, error) {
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

func decodeBybitResult(result any, out any) error {
	if result == nil {
		return fmt.Errorf("Bybit returned empty result")
	}
	raw, err := json.Marshal(result)
	if err != nil {
		return err
	}
	return json.Unmarshal(raw, out)
}

// AccountSnapshot 获取账户余额快照。
func (t *BybitTrader) AccountSnapshot(ctx context.Context) (tradingdomain.AccountSnapshot, error) {
	t.balanceCacheMutex.RLock()
	if t.cachedBalance != nil && time.Since(t.balanceCacheTime) < t.cacheDuration {
		cached := *t.cachedBalance
		t.balanceCacheMutex.RUnlock()
		return cached, nil
	}
	t.balanceCacheMutex.RUnlock()

	return t.readAccountSnapshot(ctx, false)
}

// FreshAccountSnapshot verifies the account margin mode before trusting account-wide USD totals.
func (t *BybitTrader) FreshAccountSnapshot(ctx context.Context) (tradingdomain.AccountSnapshot, error) {
	result, err := t.client.NewUtaBybitServiceWithParams(nil).GetAccountInfo(ctx)
	if err != nil {
		return tradingdomain.AccountSnapshot{}, fmt.Errorf("获取 Bybit 保证金模式失败：%w", err)
	}
	if result.RetCode != 0 {
		return tradingdomain.AccountSnapshot{}, fmt.Errorf("获取 Bybit 保证金模式失败：%s", result.RetMsg)
	}
	var info struct {
		MarginMode string `json:"marginMode"`
	}
	if err := decodeBybitResult(result.Result, &info); err != nil {
		return tradingdomain.AccountSnapshot{}, err
	}
	if info.MarginMode != "REGULAR_MARGIN" {
		return tradingdomain.AccountSnapshot{}, fmt.Errorf("Bybit 保证金利用率强制模式需要统一账户全仓模式")
	}
	return t.readAccountSnapshot(ctx, true)
}

func (t *BybitTrader) readAccountSnapshot(ctx context.Context, verifiedCross bool) (tradingdomain.AccountSnapshot, error) {
	params := bybitParams(bybitAccountParams{AccountType: "UNIFIED"})
	result, err := t.client.NewUtaBybitServiceWithParams(params).GetAccountWallet(ctx)
	if err != nil {
		return tradingdomain.AccountSnapshot{}, fmt.Errorf("failed to get Bybit balance: %w", err)
	}
	if result.RetCode != 0 {
		return tradingdomain.AccountSnapshot{}, fmt.Errorf("Bybit API error: %s", result.RetMsg)
	}
	var data struct {
		List []struct {
			AccountType           string `json:"accountType"`
			TotalInitialMargin    string `json:"totalInitialMargin"`
			TotalEquity           string `json:"totalEquity"`
			TotalAvailableBalance string `json:"totalAvailableBalance"`
			TotalWalletBalance    string `json:"totalWalletBalance"`
			TotalPerpUPL          string `json:"totalPerpUPL"`
		} `json:"list"`
	}
	if err := decodeBybitResult(result.Result, &data); err != nil {
		return tradingdomain.AccountSnapshot{}, err
	}
	totalEquity, availableBalance, walletBalance, perpUPL := decimal.Zero, decimal.Zero, decimal.Zero, decimal.Zero
	marginUsed, marginKnown := decimal.Zero, false
	if len(data.List) == 1 {
		account := data.List[0]
		if account.AccountType == "UNIFIED" {
			_, marginUsed, marginKnown = types.ParseMarginAmounts(account.TotalEquity, account.TotalInitialMargin)
			marginKnown = marginKnown && verifiedCross && strings.TrimSpace(account.TotalAvailableBalance) != ""
		}
		if totalEquity, err = bybitDecimal(account.TotalEquity); err != nil {
			return tradingdomain.AccountSnapshot{}, err
		}
		if availableBalance, err = bybitDecimal(account.TotalAvailableBalance); err != nil {
			return tradingdomain.AccountSnapshot{}, err
		}
		if walletBalance, err = bybitDecimal(account.TotalWalletBalance); err != nil {
			return tradingdomain.AccountSnapshot{}, err
		}
		if perpUPL, err = bybitDecimal(account.TotalPerpUPL); err != nil {
			return tradingdomain.AccountSnapshot{}, err
		}
	}
	if walletBalance.IsZero() {
		walletBalance = totalEquity
	}
	snapshot := tradingdomain.AccountSnapshot{
		Currency:         "USD",
		TotalEquity:      tradingdomain.NewMoney(totalEquity, "USD"),
		WalletBalance:    tradingdomain.NewMoney(walletBalance, "USD"),
		AvailableBalance: tradingdomain.NewMoney(availableBalance, "USD"),
		UnrealizedPnL:    tradingdomain.NewMoney(perpUPL, "USD"),
		MarginUsed:       tradingdomain.NewMoney(marginUsed, "USD"),
		MarginUsedKnown:  marginKnown,
		ObservedAt:       time.Now().UTC(),
	}
	t.balanceCacheMutex.Lock()
	t.cachedBalance = &snapshot
	t.balanceCacheTime = time.Now()
	t.balanceCacheMutex.Unlock()
	return snapshot, nil
}

// ClosedPnL 获取已平仓仓位的 PnL 记录。
func (t *BybitTrader) ClosedPnL(ctx context.Context, query tradingdomain.ClosedPnLQuery) ([]tradingdomain.ClosedPnL, error) {
	limit := query.Limit
	if limit <= 0 {
		limit = 100
	}
	queryParams := fmt.Sprintf("category=linear&startTime=%d&limit=%d", query.Since.UnixMilli(), limit)
	url := "https://api.bybit.com/v5/position/closed-pnl?" + queryParams
	timestamp := fmt.Sprintf("%d", time.Now().UnixMilli())
	recvWindow := "5000"
	signPayload := timestamp + t.apiKey + recvWindow + queryParams
	h := hmac.New(sha256.New, []byte(t.secretKey))
	h.Write([]byte(signPayload))
	signature := hex.EncodeToString(h.Sum(nil))

	req, err := http.NewRequestWithContext(ctx, "GET", url, nil)
	if err != nil {
		return nil, fmt.Errorf("failed to create request: %w", err)
	}
	req.Header.Set("X-BAPI-API-KEY", t.apiKey)
	req.Header.Set("X-BAPI-SIGN", signature)
	req.Header.Set("X-BAPI-SIGN-TYPE", "2")
	req.Header.Set("X-BAPI-TIMESTAMP", timestamp)
	req.Header.Set("X-BAPI-RECV-WINDOW", recvWindow)
	req.Header.Set("Content-Type", "application/json")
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
			List []struct {
				Symbol        string `json:"symbol"`
				Side          string `json:"side"`
				OrderID       string `json:"orderId"`
				AvgEntryPrice string `json:"avgEntryPrice"`
				AvgExitPrice  string `json:"avgExitPrice"`
				Qty           string `json:"qty"`
				ClosedPnL     string `json:"closedPnl"`
				CumEntryValue string `json:"cumEntryValue"`
				CumExitValue  string `json:"cumExitValue"`
				Leverage      string `json:"leverage"`
				CreatedTime   string `json:"createdTime"`
				UpdatedTime   string `json:"updatedTime"`
			} `json:"list"`
		} `json:"result"`
	}
	if err := json.Unmarshal(body, &result); err != nil {
		return nil, fmt.Errorf("failed to parse response: %w", err)
	}
	if result.RetCode != 0 {
		return nil, fmt.Errorf("Bybit API error: %s", result.RetMsg)
	}
	records := make([]tradingdomain.ClosedPnL, 0, len(result.Result.List))
	for _, item := range result.Result.List {
		instrument, err := tradingdomain.NewInstrumentID("bybit", item.Symbol)
		if err != nil {
			return nil, err
		}
		side := tradingdomain.PositionLong
		if strings.EqualFold(item.Side, "Sell") {
			side = tradingdomain.PositionShort
		}
		entryRaw, err := bybitDecimal(item.AvgEntryPrice)
		if err != nil {
			return nil, err
		}
		exitRaw, err := bybitDecimal(item.AvgExitPrice)
		if err != nil {
			return nil, err
		}
		qtyRaw, err := bybitDecimal(item.Qty)
		if err != nil {
			return nil, err
		}
		closedPnL, err := bybitDecimal(item.ClosedPnL)
		if err != nil {
			return nil, err
		}
		cumEntry, err := bybitDecimal(item.CumEntryValue)
		if err != nil {
			return nil, err
		}
		cumExit, err := bybitDecimal(item.CumExitValue)
		if err != nil {
			return nil, err
		}
		leverage, err := bybitDecimal(item.Leverage)
		if err != nil {
			return nil, err
		}
		createdTime, err := bybitDecimal(item.CreatedTime)
		if err != nil {
			return nil, err
		}
		updatedTime, err := bybitDecimal(item.UpdatedTime)
		if err != nil {
			return nil, err
		}
		expectedPnL := cumExit.Sub(cumEntry)
		if strings.EqualFold(item.Side, "Sell") {
			expectedPnL = cumEntry.Sub(cumExit)
		}
		fee := expectedPnL.Sub(closedPnL)
		if fee.IsNegative() {
			fee = decimal.Zero
		}
		entry, _ := tradingdomain.NewPrice(entryRaw)
		exitPrice, _ := tradingdomain.NewPrice(exitRaw)
		quantity, _ := tradingdomain.NewQuantity(qtyRaw.Abs())
		records = append(records, tradingdomain.ClosedPnL{
			Instrument:   instrument,
			PositionSide: side,
			EntryPrice:   entry,
			ExitPrice:    exitPrice,
			Quantity:     quantity,
			RealizedPnL:  tradingdomain.NewMoney(closedPnL, "USDT"),
			Commission:   tradingdomain.NewMoney(fee, "USDT"),
			Leverage:     int(leverage.IntPart()),
			OpenedAt:     time.UnixMilli(createdTime.IntPart()).UTC(),
			ClosedAt:     time.UnixMilli(updatedTime.IntPart()).UTC(),
			OrderID:      item.OrderID,
			CloseType:    "unknown",
		})
	}
	return records, nil
}

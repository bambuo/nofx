package okx

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"time"

	tradingdomain "nofx/domain/trading"
	"nofx/logger"
	"nofx/trader/types"

	"github.com/shopspring/decimal"
)

func okxDecimal(value string) (decimal.Decimal, error) {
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
func (t *OKXTrader) AccountSnapshot(ctx context.Context) (tradingdomain.AccountSnapshot, error) {
	t.balanceCacheMutex.RLock()
	if t.cachedBalance != nil && time.Since(t.balanceCacheTime) < t.cacheDuration {
		cached := *t.cachedBalance
		t.balanceCacheMutex.RUnlock()
		logger.Infof("✓ 使用缓存的 OKX 账户余额")
		return cached, nil
	}
	t.balanceCacheMutex.RUnlock()

	return t.readAccountSnapshot(ctx, false)
}

func (t *OKXTrader) FreshAccountSnapshot(ctx context.Context) (tradingdomain.AccountSnapshot, error) {
	data, err := t.doRequestContext(ctx, "GET", okxAccountConfigPath, nil)
	if err != nil {
		return tradingdomain.AccountSnapshot{}, err
	}
	var config []struct {
		Level string `json:"acctLv"`
	}
	if err := json.Unmarshal(data, &config); err != nil {
		return tradingdomain.AccountSnapshot{}, err
	}
	if len(config) != 1 || config[0].Level != "3" {
		return tradingdomain.AccountSnapshot{}, fmt.Errorf("OKX 保证金利用率强制模式需要多币种保证金账户")
	}
	return t.readAccountSnapshot(ctx, true)
}

func (t *OKXTrader) readAccountSnapshot(ctx context.Context, verifiedAccount bool) (tradingdomain.AccountSnapshot, error) {
	logger.Infof("🔄 正在调用 OKX API 获取账户余额...")
	data, err := t.doRequestContext(ctx, "GET", okxAccountPath, nil)
	if err != nil {
		return tradingdomain.AccountSnapshot{}, fmt.Errorf("failed to get account balance: %w", err)
	}
	var balances []struct {
		TotalEq       string `json:"totalEq"`
		InitialMargin string `json:"imr"`
		IsoEq         string `json:"isoEq"`

		Details []struct {
			Ccy         string `json:"ccy"`
			Eq          string `json:"eq"`
			CashBal     string `json:"cashBal"`
			AvailBal    string `json:"availBal"`
			OrderFrozen string `json:"ordFrozen"`
			UPL         string `json:"upl"`
		} `json:"details"`
	}
	if err := json.Unmarshal(data, &balances); err != nil {
		return tradingdomain.AccountSnapshot{}, fmt.Errorf("failed to parse balance data: %w", err)
	}
	if len(balances) == 0 {
		return tradingdomain.AccountSnapshot{}, fmt.Errorf("no balance data received")
	}
	balance := balances[0]
	usdtAvail, usdtUPL := decimal.Zero, decimal.Zero
	for _, detail := range balance.Details {
		if detail.Ccy != "USDT" {
			continue
		}
		if usdtAvail, err = okxDecimal(detail.AvailBal); err != nil {
			return tradingdomain.AccountSnapshot{}, fmt.Errorf("availBal: %w", err)
		}
		if usdtUPL, err = okxDecimal(detail.UPL); err != nil {
			return tradingdomain.AccountSnapshot{}, fmt.Errorf("upl: %w", err)
		}
		break
	}
	totalEq, err := okxDecimal(balance.TotalEq)
	if err != nil {
		return tradingdomain.AccountSnapshot{}, fmt.Errorf("totalEq: %w", err)
	}
	_, marginUsed, validMargin := types.ParseMarginAmounts(balance.TotalEq, balance.InitialMargin)
	isolated, isolatedErr := decimal.NewFromString(strings.TrimSpace(balance.IsoEq))
	// USD imr includes cross exposure only. Currency-level order holds may include
	// isolated orders, so require an explicit zero hold before trusting that total.
	marginKnown := verifiedAccount && validMargin && isolatedErr == nil && isolated.IsZero() && len(balance.Details) > 0
	usdtAvailableKnown := false
	for _, detail := range balance.Details {
		frozen, err := decimal.NewFromString(strings.TrimSpace(detail.OrderFrozen))
		marginKnown = marginKnown && err == nil && frozen.IsZero()
		if detail.Ccy == "USDT" {
			usdtAvailableKnown = strings.TrimSpace(detail.AvailBal) != ""
		}
	}
	snapshot := tradingdomain.AccountSnapshot{
		MarginUsedKnown:  marginKnown && usdtAvailableKnown,
		Currency:         "USD",
		TotalEquity:      tradingdomain.NewMoney(totalEq, "USD"),
		WalletBalance:    tradingdomain.NewMoney(totalEq.Sub(usdtUPL), "USD"),
		AvailableBalance: tradingdomain.NewMoney(usdtAvail, "USDT"),
		UnrealizedPnL:    tradingdomain.NewMoney(usdtUPL, "USDT"),
		MarginUsed:       tradingdomain.NewMoney(marginUsed, "USD"),
		ObservedAt:       time.Now().UTC(),
	}
	logger.Infof("✓ OKX 余额：总净值=%.2f，可用=%.2f，未实现 PnL=%.2f",
		totalEq.InexactFloat64(), usdtAvail.InexactFloat64(), usdtUPL.InexactFloat64())

	t.balanceCacheMutex.Lock()
	t.cachedBalance = &snapshot
	t.balanceCacheTime = time.Now()
	t.balanceCacheMutex.Unlock()
	return snapshot, nil
}

// SetMarginMode 配置后续杠杆和订单请求使用的保证金模式。
func (t *OKXTrader) SetMarginMode(_ context.Context, instrument tradingdomain.InstrumentID, mode tradingdomain.MarginMode) error {
	switch mode {
	case tradingdomain.MarginCross:
		t.isCrossMargin = true
	case tradingdomain.MarginIsolated:
		t.isCrossMargin = false
	default:
		return fmt.Errorf("invalid OKX margin mode %q", mode)
	}
	logger.Infof("  ✓ %s 的保证金模式已配置为 %s（后续请求通过 tdMode/mgnMode 应用）", instrument.Symbol, t.marginMode())
	return nil
}

// SetLeverage 设置杠杆。
func (t *OKXTrader) SetLeverage(ctx context.Context, instrument tradingdomain.InstrumentID, leverage int) error {
	if leverage <= 0 {
		return fmt.Errorf("leverage must be greater than zero")
	}
	instID := t.convertSymbol(instrument.Symbol)
	mode := t.marginMode()
	for _, posSide := range []string{"long", "short"} {
		body := struct {
			InstID  string `json:"instId"`
			Lever   string `json:"lever"`
			MgnMode string `json:"mgnMode"`
			PosSide string `json:"posSide"`
		}{
			InstID: instID, Lever: strconv.Itoa(leverage), MgnMode: mode, PosSide: posSide,
		}
		if _, err := t.doRequestContext(ctx, "POST", okxLeveragePath, body); err != nil {
			if strings.Contains(err.Error(), "same") {
				continue
			}
			logger.Infof("  ⚠️ 设置 %s %s 杠杆失败：%v", instrument.Symbol, posSide, err)
		}
	}
	logger.Infof("  ✓ %s 的杠杆已设为 %dx（%s）", instrument.Symbol, leverage, mode)
	return nil
}

// MarketPrice 获取市场价格。
func (t *OKXTrader) MarketPrice(ctx context.Context, instrument tradingdomain.InstrumentID) (tradingdomain.Price, error) {
	instID := t.convertSymbol(instrument.Symbol)
	path := fmt.Sprintf("%s?instId=%s", okxTickerPath, instID)
	data, err := t.doRequestContext(ctx, "GET", path, nil)
	if err != nil {
		return tradingdomain.Price{}, fmt.Errorf("failed to get price: %w", err)
	}
	var tickers []struct {
		Last string `json:"last"`
	}
	if err := json.Unmarshal(data, &tickers); err != nil {
		return tradingdomain.Price{}, fmt.Errorf("failed to parse ticker: %w", err)
	}
	if len(tickers) == 0 {
		return tradingdomain.Price{}, fmt.Errorf("no price data received")
	}
	price, err := okxDecimal(tickers[0].Last)
	if err != nil {
		return tradingdomain.Price{}, err
	}
	return tradingdomain.NewPrice(price)
}

// ClosedPnL 从 OKX 获取已平仓仓位的 PnL 记录。
func (t *OKXTrader) ClosedPnL(ctx context.Context, query tradingdomain.ClosedPnLQuery) ([]tradingdomain.ClosedPnL, error) {
	limit := query.Limit
	if limit <= 0 {
		limit = 100
	}
	if limit > 100 {
		limit = 100
	}
	path := fmt.Sprintf("/api/v5/account/positions-history?instType=SWAP&limit=%d", limit)
	if !query.Since.IsZero() {
		path += fmt.Sprintf("&after=%d", query.Since.UnixMilli())
	}
	data, err := t.doRequestContext(ctx, "GET", path, nil)
	if err != nil {
		return nil, fmt.Errorf("failed to get positions history: %w", err)
	}
	var resp struct {
		Code string `json:"code"`
		Msg  string `json:"msg"`
		Data []struct {
			InstID        string `json:"instId"`
			Direction     string `json:"direction"`
			OpenAvgPx     string `json:"openAvgPx"`
			CloseAvgPx    string `json:"closeAvgPx"`
			CloseTotalPos string `json:"closeTotalPos"`
			RealizedPnl   string `json:"realizedPnl"`
			Fee           string `json:"fee"`
			FundingFee    string `json:"fundingFee"`
			Lever         string `json:"lever"`
			CTime         string `json:"cTime"`
			UTime         string `json:"uTime"`
			Type          string `json:"type"`
			PosID         string `json:"posId"`
		} `json:"data"`
	}
	if err := json.Unmarshal(data, &resp); err != nil {
		return nil, fmt.Errorf("failed to parse response: %w", err)
	}
	if resp.Code != "" && resp.Code != "0" {
		return nil, fmt.Errorf("OKX API error: %s - %s", resp.Code, resp.Msg)
	}
	records := make([]tradingdomain.ClosedPnL, 0, len(resp.Data))
	for _, pos := range resp.Data {
		instrument, err := tradingdomain.NewInstrumentID("okx", t.convertSymbolBack(pos.InstID))
		if err != nil {
			return nil, err
		}
		side, err := tradingdomain.ParsePositionSide(pos.Direction)
		if err != nil {
			return nil, fmt.Errorf("closed PnL %s: %w", pos.InstID, err)
		}
		entry, err := okxDecimal(pos.OpenAvgPx)
		if err != nil {
			return nil, err
		}
		exitPrice, err := okxDecimal(pos.CloseAvgPx)
		if err != nil {
			return nil, err
		}
		quantity, err := okxDecimal(pos.CloseTotalPos)
		if err != nil {
			return nil, err
		}
		realized, err := okxDecimal(pos.RealizedPnl)
		if err != nil {
			return nil, err
		}
		fee, err := okxDecimal(pos.Fee)
		if err != nil {
			return nil, err
		}
		fundingFee, err := okxDecimal(pos.FundingFee)
		if err != nil {
			return nil, err
		}
		leverage, err := okxDecimal(pos.Lever)
		if err != nil {
			return nil, err
		}
		cTime, err := okxDecimal(pos.CTime)
		if err != nil {
			return nil, err
		}
		uTime, err := okxDecimal(pos.UTime)
		if err != nil {
			return nil, err
		}
		entryPrice, err := tradingdomain.NewPrice(entry)
		if err != nil {
			return nil, err
		}
		exitPriceValue, err := tradingdomain.NewPrice(exitPrice)
		if err != nil {
			return nil, err
		}
		quantityValue, err := tradingdomain.NewQuantity(quantity.Abs())
		if err != nil {
			return nil, err
		}
		commission := fee.Neg().Add(fundingFee)
		closeType := "unknown"
		if pos.Type == "3" || pos.Type == "4" {
			closeType = "liquidation"
		}
		records = append(records, tradingdomain.ClosedPnL{
			Instrument:   instrument,
			PositionSide: side,
			EntryPrice:   entryPrice,
			ExitPrice:    exitPriceValue,
			Quantity:     quantityValue,
			RealizedPnL:  tradingdomain.NewMoney(realized, "USDT"),
			Commission:   tradingdomain.NewMoney(commission, "USDT"),
			Leverage:     int(leverage.IntPart()),
			OpenedAt:     time.UnixMilli(cTime.IntPart()).UTC(),
			ClosedAt:     time.UnixMilli(uTime.IntPart()).UTC(),
			CloseType:    closeType,
		})
	}
	return records, nil
}

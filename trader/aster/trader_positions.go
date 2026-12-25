package aster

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

	"github.com/shopspring/decimal"
)

// Positions 获取仓位信息。
func (t *AsterTrader) Positions(ctx context.Context) ([]tradingdomain.PositionSnapshot, error) {
	body, err := t.requestContext(ctx, "GET", "/fapi/v3/positionRisk", nil)
	if err != nil {
		return nil, err
	}
	var positions []struct {
		Symbol           string `json:"symbol"`
		PositionAmt      string `json:"positionAmt"`
		EntryPrice       string `json:"entryPrice"`
		MarkPrice        string `json:"markPrice"`
		UnRealizedProfit string `json:"unRealizedProfit"`
		Leverage         string `json:"leverage"`
		LiquidationPrice string `json:"liquidationPrice"`
	}
	if err := json.Unmarshal(body, &positions); err != nil {
		return nil, err
	}
	result := make([]tradingdomain.PositionSnapshot, 0, len(positions))
	observedAt := time.Now().UTC()
	for _, pos := range positions {
		amountRaw, err := asterDecimal(pos.PositionAmt)
		if err != nil {
			return nil, err
		}
		if amountRaw.IsZero() {
			continue
		}
		entryRaw, err := asterDecimal(pos.EntryPrice)
		if err != nil {
			return nil, err
		}
		markRaw, err := asterDecimal(pos.MarkPrice)
		if err != nil {
			return nil, err
		}
		pnlRaw, err := asterDecimal(pos.UnRealizedProfit)
		if err != nil {
			return nil, err
		}
		leverageRaw, err := asterDecimal(pos.Leverage)
		if err != nil {
			return nil, err
		}
		liqRaw, err := asterDecimal(pos.LiquidationPrice)
		if err != nil {
			return nil, err
		}
		instrument, err := tradingdomain.NewInstrumentID("aster", pos.Symbol)
		if err != nil {
			return nil, err
		}
		side := tradingdomain.PositionLong
		if amountRaw.IsNegative() {
			side = tradingdomain.PositionShort
		}
		quantity, err := tradingdomain.NewQuantity(amountRaw.Abs())
		if err != nil {
			return nil, err
		}
		entry, _ := tradingdomain.NewPrice(entryRaw)
		mark, _ := tradingdomain.NewPrice(markRaw)
		liq, _ := tradingdomain.NewPrice(liqRaw)
		leverage := int(leverageRaw.IntPart())
		margin := decimal.Zero
		if markRaw.IsPositive() && leverage > 0 {
			margin = amountRaw.Abs().Mul(markRaw).Div(decimal.NewFromInt(int64(leverage)))
		}
		result = append(result, tradingdomain.PositionSnapshot{
			Instrument:       instrument,
			Side:             side,
			Quantity:         quantity,
			EntryPrice:       entry,
			MarkPrice:        mark,
			Leverage:         leverage,
			UnrealizedPnL:    tradingdomain.NewMoney(pnlRaw, "USDT"),
			LiquidationPrice: liq,
			MarginUsed:       tradingdomain.NewMoney(margin, "USDT"),
			ObservedAt:       observedAt,
		})
	}
	return result, nil
}

// SetMarginMode 设置保证金模式。
func (t *AsterTrader) SetMarginMode(ctx context.Context, instrument tradingdomain.InstrumentID, mode tradingdomain.MarginMode) error {
	marginType := "CROSSED"
	if mode == tradingdomain.MarginIsolated {
		marginType = "ISOLATED"
	} else if mode != tradingdomain.MarginCross {
		return fmt.Errorf("invalid Aster margin mode %q", mode)
	}
	params := url.Values{"symbol": {instrument.Symbol}, "marginType": {marginType}}
	_, err := t.requestContext(ctx, "POST", "/fapi/v3/marginType", params)
	if err != nil {
		if strings.Contains(err.Error(), "No need to change") ||
			strings.Contains(err.Error(), "Margin type cannot be changed") {
			logger.Infof("  ✓ %s 的保证金模式已是 %s，或因现有仓位而无法更改", instrument.Symbol, marginType)
			return nil
		}
		if strings.Contains(err.Error(), "Multi-Assets mode") ||
			strings.Contains(err.Error(), "-4168") ||
			strings.Contains(err.Error(), "4168") {
			logger.Infof("  ⚠️ %s 检测到多资产模式，强制使用全仓保证金模式", instrument.Symbol)
			return nil
		}
		if strings.Contains(err.Error(), "unified") ||
			strings.Contains(err.Error(), "portfolio") ||
			strings.Contains(err.Error(), "Portfolio") {
			return fmt.Errorf("please use 'Spot & Futures Trading' API permission, not 'Unified Account API'")
		}
		logger.Infof("  ⚠️ 设置保证金模式失败：%v", err)
		return nil
	}
	logger.Infof("  ✓ %s 的保证金模式已设置为 %s", instrument.Symbol, marginType)
	return nil
}

// SetLeverage 设置杠杆倍数。
func (t *AsterTrader) SetLeverage(ctx context.Context, instrument tradingdomain.InstrumentID, leverage int) error {
	params := url.Values{"symbol": {instrument.Symbol}, "leverage": {strconv.Itoa(leverage)}}
	_, err := t.requestContext(ctx, "POST", "/fapi/v3/leverage", params)
	return err
}

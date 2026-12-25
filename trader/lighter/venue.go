package lighter

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"

	tradingdomain "nofx/domain/trading"

	"github.com/shopspring/decimal"
)

var _ tradingdomain.ExecutionVenue = (*LighterTraderV2)(nil)

// FormatQuantity 将数量格式化为 Lighter 的 4 位小数精度。
func (t *LighterTraderV2) FormatQuantity(_ context.Context, instrument tradingdomain.InstrumentID, quantity tradingdomain.Quantity) (tradingdomain.FormattedQuantity, error) {
	_ = instrument
	precision, err := tradingdomain.NewPrecisionFromDecimals(4)
	if err != nil {
		return tradingdomain.FormattedQuantity{}, err
	}
	aligned := precision.Align(quantity.Decimal(), tradingdomain.RoundDown)
	return tradingdomain.FormattedQuantity{Text: precision.Format(aligned), Value: aligned}, nil
}

// OrderBook 获取订单簿。
func (t *LighterTraderV2) OrderBook(ctx context.Context, instrument tradingdomain.InstrumentID, depth int) (tradingdomain.OrderBook, error) {
	marketID, err := t.getMarketIndex(instrument.Symbol)
	if err != nil {
		return tradingdomain.OrderBook{}, fmt.Errorf("failed to get market ID: %w", err)
	}
	endpoint := fmt.Sprintf("%s/api/v1/orderBook?market_id=%d", t.baseURL, marketID)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return tradingdomain.OrderBook{}, err
	}
	resp, err := t.client.Do(req)
	if err != nil {
		return tradingdomain.OrderBook{}, err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return tradingdomain.OrderBook{}, err
	}
	if resp.StatusCode != http.StatusOK {
		return tradingdomain.OrderBook{}, fmt.Errorf("failed to get order book (status %d): %s", resp.StatusCode, string(body))
	}
	var apiResp struct {
		Code int `json:"code"`
		Data struct {
			Bids [][]any `json:"bids"`
			Asks [][]any `json:"asks"`
		} `json:"data"`
	}
	if err := json.Unmarshal(body, &apiResp); err != nil {
		return tradingdomain.OrderBook{}, fmt.Errorf("failed to parse order book: %w", err)
	}
	if apiResp.Code != 200 {
		return tradingdomain.OrderBook{}, fmt.Errorf("API error code: %d", apiResp.Code)
	}
	parseLevelValue := func(v any) (decimal.Decimal, error) {
		switch value := v.(type) {
		case float64:
			return decimal.NewFromFloat(value), nil
		case string:
			return decimal.NewFromString(strings.TrimSpace(value))
		default:
			return decimal.NewFromString(strings.TrimSpace(fmt.Sprint(v)))
		}
	}
	convert := func(rows [][]any) ([]tradingdomain.PriceLevel, error) {
		levels := make([]tradingdomain.PriceLevel, 0, len(rows))
		for _, row := range rows {
			if depth > 0 && len(levels) >= depth {
				break
			}
			if len(row) < 2 {
				continue
			}
			priceRaw, err := parseLevelValue(row[0])
			if err != nil {
				return nil, err
			}
			quantityRaw, err := parseLevelValue(row[1])
			if err != nil {
				return nil, err
			}
			if !priceRaw.IsPositive() || !quantityRaw.IsPositive() {
				continue
			}
			price, err := tradingdomain.NewPrice(priceRaw)
			if err != nil {
				return nil, err
			}
			quantity, err := tradingdomain.NewQuantity(quantityRaw)
			if err != nil {
				return nil, err
			}
			levels = append(levels, tradingdomain.PriceLevel{Price: price, Quantity: quantity})
		}
		return levels, nil
	}
	book := tradingdomain.OrderBook{Instrument: instrument}
	if book.Bids, err = convert(apiResp.Data.Bids); err != nil {
		return book, err
	}
	if book.Asks, err = convert(apiResp.Data.Asks); err != nil {
		return book, err
	}
	return book, nil
}

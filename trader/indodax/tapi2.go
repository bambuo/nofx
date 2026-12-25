package indodax

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/shopspring/decimal"
	tradingdomain "nofx/domain/trading"
)

var _ tradingdomain.SpotTradeHistoryReader = (*IndodaxTrader)(nil)

// SpotTrades 使用专用 TAPI v2 密钥读取现货成交历史。旧版 tradeHistory 已由官方下线。
func (t *IndodaxTrader) SpotTrades(ctx context.Context, query tradingdomain.SpotTradeQuery) ([]tradingdomain.SpotTrade, error) {
	if strings.TrimSpace(t.tapi2APIKey) == "" || strings.TrimSpace(t.tapi2SecretKey) == "" {
		return nil, tradingdomain.UnsupportedCapability("indodax", tradingdomain.CapabilityTradeHistory, "Spot trade history requires dedicated Trade API 2.0 credentials")
	}
	if query.Instrument.Venue != "indodax" || strings.TrimSpace(query.Instrument.Symbol) == "" {
		return nil, fmt.Errorf("indodax spot trade query requires an instrument")
	}
	if query.OrderID != "" && query.ClientOrderID != "" {
		return nil, fmt.Errorf("indodax spot trade query accepts orderId or clientOrderId, not both")
	}
	if query.Limit != 0 && (query.Limit < 10 || query.Limit > 1000) {
		return nil, fmt.Errorf("indodax spot trade limit must be between 10 and 1000")
	}
	if !query.StartTime.IsZero() && !query.EndTime.IsZero() {
		if query.EndTime.Before(query.StartTime) {
			return nil, fmt.Errorf("indodax trade end time precedes start time")
		}
		if query.EndTime.Sub(query.StartTime) > 7*24*time.Hour {
			return nil, fmt.Errorf("indodax spot trade time range cannot exceed 7 days")
		}
	}
	tapiSymbol := strings.ToLower(strings.ReplaceAll(t.convertSymbol(query.Instrument.Symbol), "_", ""))
	params := url.Values{"symbol": {tapiSymbol}, "timestamp": {strconv.FormatInt(time.Now().UnixMilli(), 10)}, "recvWindow": {"5000"}}
	if query.OrderID != "" {
		params.Set("orderId", query.OrderID)
	}
	if query.ClientOrderID != "" {
		params.Set("clientOrderId", query.ClientOrderID.String())
	}
	if !query.StartTime.IsZero() {
		params.Set("startTime", strconv.FormatInt(query.StartTime.UTC().UnixMilli(), 10))
	}
	if !query.EndTime.IsZero() {
		params.Set("endTime", strconv.FormatInt(query.EndTime.UTC().UnixMilli(), 10))
	}
	if query.Limit > 0 {
		params.Set("limit", strconv.Itoa(query.Limit))
	}
	encoded := params.Encode()
	mac := hmac.New(sha256.New, []byte(t.tapi2SecretKey))
	_, _ = mac.Write([]byte(encoded))
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, indodaxTAPI2BaseURL+"/api/v2/myTrades?"+encoded, nil)
	if err != nil {
		return nil, err
	}
	request.Header.Set("Accept", "application/json")
	request.Header.Set("X-APIKEY", t.tapi2APIKey)
	request.Header.Set("Sign", hex.EncodeToString(mac.Sum(nil)))
	client := t.httpClient
	if client == nil {
		client = http.DefaultClient
	}
	response, err := client.Do(request)
	if err != nil {
		return nil, fmt.Errorf("indodax TAPI v2 trade history request failed: %w", err)
	}
	defer response.Body.Close()
	body, err := io.ReadAll(response.Body)
	if err != nil {
		return nil, fmt.Errorf("read indodax TAPI v2 trade history response: %w", err)
	}
	var payload tapi2TradeHistoryResponse
	if err := json.Unmarshal(body, &payload); err != nil {
		if response.StatusCode != http.StatusOK {
			return nil, tradingdomain.CapabilityUnavailable("indodax", tradingdomain.CapabilityTradeHistory, fmt.Sprintf("TAPI v2 HTTP %d: %s", response.StatusCode, strings.TrimSpace(string(body))), err)
		}
		return nil, fmt.Errorf("parse indodax TAPI v2 trade history response: %w", err)
	}
	if response.StatusCode != http.StatusOK || payload.Code != 0 {
		reason := strings.TrimSpace(payload.Msg)
		if reason == "" {
			reason = strings.TrimSpace(string(body))
		}
		return nil, tradingdomain.CapabilityUnavailable("indodax", tradingdomain.CapabilityTradeHistory, fmt.Sprintf("TAPI v2 HTTP %d code %d: %s", response.StatusCode, payload.Code, reason), nil)
	}
	quoteCurrency := spotQuoteCurrency(query.Instrument.Symbol)
	trades := make([]tradingdomain.SpotTrade, 0, len(payload.Data))
	for _, fill := range payload.Data {
		if fill.Symbol != "" && strings.ToLower(strings.ReplaceAll(fill.Symbol, "_", "")) != tapiSymbol {
			return nil, fmt.Errorf("indodax TAPI v2 returned another symbol %q for %q", fill.Symbol, tapiSymbol)
		}
		priceValue, err := decimalFromJSONNumber("price", fill.Price)
		if err != nil {
			return nil, err
		}
		quantityValue, err := decimalFromJSONNumber("qty", fill.Qty)
		if err != nil {
			return nil, err
		}
		quoteValue, err := decimalFromJSONNumber("quoteQty", fill.QuoteQty)
		if err != nil {
			return nil, err
		}
		commissionValue, err := decimalFromJSONNumber("commission", fill.Commission)
		if err != nil {
			return nil, err
		}
		if !priceValue.IsPositive() || !quantityValue.IsPositive() || quoteValue.IsNegative() || commissionValue.IsNegative() {
			return nil, fmt.Errorf("invalid indodax spot fill amounts for %s", fill.TradeID)
		}
		price, _ := tradingdomain.NewPrice(priceValue)
		quantity, err := tradingdomain.NewQuantity(quantityValue)
		if err != nil {
			return nil, err
		}
		side := tradingdomain.OrderSell
		if fill.IsBuyer {
			side = tradingdomain.OrderBuy
		}
		commissionAsset := tradingdomain.ParseCurrency(fill.CommissionAsset)
		if commissionAsset == tradingdomain.CurrencyUnknown {
			commissionAsset = quoteCurrency
		}
		var clientOrderID tradingdomain.IdempotencyKey
		if fill.ClientOrderID != "" {
			key, keyErr := tradingdomain.NewIdempotencyKey(fill.ClientOrderID)
			if keyErr != nil {
				return nil, fmt.Errorf("invalid indodax fill clientOrderId: %w", keyErr)
			}
			clientOrderID = key
		}
		trades = append(trades, tradingdomain.SpotTrade{
			TradeID: fill.TradeID, OrderID: fill.OrderID, ClientOrderID: clientOrderID, Instrument: query.Instrument,
			Side: side, Price: price, Quantity: quantity, QuoteQuantity: tradingdomain.NewMoney(quoteValue, quoteCurrency),
			Commission: tradingdomain.NewMoney(commissionValue, commissionAsset), IsMaker: fill.IsMaker, ExecutedAt: time.UnixMilli(fill.Time).UTC(),
		})
	}
	return trades, nil
}

type tapi2TradeHistoryResponse struct {
	Code int    `json:"code"`
	Msg  string `json:"msg"`
	Data []struct {
		TradeID         string      `json:"tradeId"`
		OrderID         string      `json:"orderId"`
		ClientOrderID   string      `json:"clientOrderId"`
		Symbol          string      `json:"symbol"`
		Price           json.Number `json:"price"`
		Qty             json.Number `json:"qty"`
		QuoteQty        json.Number `json:"quoteQty"`
		Commission      json.Number `json:"commission"`
		CommissionAsset string      `json:"commissionAsset"`
		IsBuyer         bool        `json:"isBuyer"`
		IsMaker         bool        `json:"isMaker"`
		Time            int64       `json:"time"`
	} `json:"data"`
}

func decimalFromJSONNumber(field string, value json.Number) (decimal.Decimal, error) {
	if strings.TrimSpace(value.String()) == "" {
		return decimal.Zero, fmt.Errorf("indodax TAPI v2 missing %s", field)
	}
	parsed, err := decimal.NewFromString(value.String())
	if err != nil {
		return decimal.Zero, fmt.Errorf("invalid indodax TAPI v2 %s %q: %w", field, value, err)
	}
	return parsed, nil
}

func spotQuoteCurrency(symbol string) tradingdomain.Currency {
	upper := strings.ToUpper(strings.TrimSpace(symbol))
	for _, quote := range []string{"USDT", "USDC", "IDR"} {
		if strings.HasSuffix(upper, quote) {
			return tradingdomain.ParseCurrency(quote)
		}
	}
	return tradingdomain.CurrencyUnknown
}

package indodax

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"strconv"
	"strings"
	"time"

	tradingdomain "nofx/domain/trading"

	"github.com/shopspring/decimal"
)

var _ tradingdomain.ExecutionVenue = (*IndodaxTrader)(nil)

type indodaxAccountResponse struct {
	ServerTime  int64                      `json:"server_time"`
	Balance     map[string]json.RawMessage `json:"balance"`
	BalanceHold map[string]json.RawMessage `json:"balance_hold"`
}

func decodeJSONDecimal(raw json.RawMessage) decimal.Decimal {
	value := strings.Trim(strings.TrimSpace(string(raw)), "\"")
	if value == "" || value == "null" {
		return decimal.Zero
	}
	parsed, err := decimal.NewFromString(value)
	if err != nil {
		return decimal.Zero
	}
	return parsed
}

func decodeJSONScalar(raw json.RawMessage) string {
	return strings.Trim(strings.TrimSpace(string(raw)), "\"")
}

func (t *IndodaxTrader) fetchAccount(ctx context.Context) (indodaxAccountResponse, error) {
	params := url.Values{"method": {"getInfo"}}
	data, err := t.doPrivateRequestContext(ctx, params)
	if err != nil {
		return indodaxAccountResponse{}, fmt.Errorf("failed to get account info: %w", err)
	}
	var result indodaxAccountResponse
	if err := json.Unmarshal(data, &result); err != nil {
		return indodaxAccountResponse{}, fmt.Errorf("failed to parse account info: %w", err)
	}
	return result, nil
}

func (t *IndodaxTrader) AccountSnapshot(ctx context.Context) (tradingdomain.AccountSnapshot, error) {
	result, err := t.fetchAccount(ctx)
	if err != nil {
		return tradingdomain.AccountSnapshot{}, err
	}
	idrAvailable := decodeJSONDecimal(result.Balance["idr"])
	idrHold := decodeJSONDecimal(result.BalanceHold["idr"])
	totalIDR := idrAvailable.Add(idrHold)
	return tradingdomain.AccountSnapshot{
		Currency:         "IDR",
		TotalEquity:      tradingdomain.NewMoney(totalIDR, "IDR"),
		WalletBalance:    tradingdomain.NewMoney(totalIDR, "IDR"),
		AvailableBalance: tradingdomain.NewMoney(idrAvailable, "IDR"),
		UnrealizedPnL:    tradingdomain.ZeroMoney("IDR"),
		MarginUsed:       tradingdomain.ZeroMoney("IDR"),
		ObservedAt:       time.Now().UTC(),
	}, nil
}

func (t *IndodaxTrader) Positions(ctx context.Context) ([]tradingdomain.PositionSnapshot, error) {
	result, err := t.fetchAccount(ctx)
	if err != nil {
		return nil, fmt.Errorf("failed to get positions: %w", err)
	}
	positions := make([]tradingdomain.PositionSnapshot, 0, len(result.Balance))
	observedAt := time.Now().UTC()
	for currency, rawAmount := range result.Balance {
		if strings.EqualFold(currency, "idr") {
			continue
		}
		amount := decodeJSONDecimal(rawAmount).Add(decodeJSONDecimal(result.BalanceHold[currency]))
		if !amount.IsPositive() {
			continue
		}
		symbol := strings.ToUpper(currency) + "IDR"
		instrument, err := tradingdomain.NewInstrumentID("indodax", symbol)
		if err != nil {
			return nil, err
		}
		mark, err := t.MarketPrice(ctx, instrument)
		if err != nil {
			mark = tradingdomain.ZeroPrice()
		}
		quantity, err := tradingdomain.NewQuantity(amount)
		if err != nil {
			return nil, err
		}
		notional := amount.Mul(mark.Decimal())
		positions = append(positions, tradingdomain.PositionSnapshot{
			Instrument: instrument, Side: tradingdomain.PositionLong, Quantity: quantity,
			EntryPrice: mark, MarkPrice: mark, Leverage: 1,
			UnrealizedPnL: tradingdomain.ZeroMoney("IDR"), MarginUsed: tradingdomain.NewMoney(notional, "IDR"),
			ObservedAt: observedAt,
		})
	}
	return positions, nil
}

func (t *IndodaxTrader) MarketPrice(ctx context.Context, instrument tradingdomain.InstrumentID) (tradingdomain.Price, error) {
	pairID := strings.ToLower(strings.ReplaceAll(t.convertSymbol(instrument.Symbol), "_", ""))
	data, err := t.doPublicRequestContext(ctx, "/ticker/"+pairID)
	if err != nil {
		return tradingdomain.Price{}, fmt.Errorf("failed to get ticker: %w", err)
	}
	var ticker IndodaxTickerResponse
	if err := json.Unmarshal(data, &ticker); err != nil {
		return tradingdomain.Price{}, fmt.Errorf("failed to parse ticker: %w", err)
	}
	price, err := decimal.NewFromString(ticker.Ticker.Last)
	if err != nil {
		return tradingdomain.Price{}, fmt.Errorf("failed to parse price %q: %w", ticker.Ticker.Last, err)
	}
	return tradingdomain.NewPrice(price)
}

func (t *IndodaxTrader) SetLeverage(context.Context, tradingdomain.InstrumentID, int) error {
	return nil
}

func (t *IndodaxTrader) SetMarginMode(context.Context, tradingdomain.InstrumentID, tradingdomain.MarginMode) error {
	return nil
}

func (t *IndodaxTrader) FormatQuantity(_ context.Context, instrument tradingdomain.InstrumentID, quantity tradingdomain.Quantity) (tradingdomain.FormattedQuantity, error) {
	precisionDecimals := int32(8)
	if pair, err := t.getPair(instrument.Symbol); err == nil && pair.PriceRound > 0 {
		precisionDecimals = int32(pair.PriceRound)
	}
	precision, err := tradingdomain.NewPrecisionFromDecimals(precisionDecimals)
	if err != nil {
		return tradingdomain.FormattedQuantity{}, err
	}
	aligned := precision.Align(quantity.Decimal(), tradingdomain.RoundDown)
	return tradingdomain.FormattedQuantity{Text: precision.Format(aligned), Value: aligned}, nil
}

func (t *IndodaxTrader) SubmitOrder(ctx context.Context, intent tradingdomain.OrderIntent) (tradingdomain.OrderReport, error) {
	base := tradingdomain.OrderReport{
		ClientOrderID: intent.ClientOrderID, Instrument: intent.Instrument, Effect: intent.Effect,
		PositionSide: intent.PositionSide, Side: intent.Side, State: tradingdomain.OrderUnknown,
		RequestedQuantity: intent.Quantity, LimitPrice: intent.Price, Commission: tradingdomain.ZeroMoney("IDR"),
		ObservedAt: time.Now().UTC(),
	}
	if intent.PositionSide != tradingdomain.PositionLong || intent.Effect == tradingdomain.EffectProtect {
		return base, fmt.Errorf("short selling is not supported on Indodax (spot-only exchange)")
	}
	quantity := intent.Quantity.Decimal()
	if intent.CloseAll || quantity.IsZero() {
		account, err := t.fetchAccount(ctx)
		if err != nil {
			return base, err
		}
		coin := t.getCoinFromSymbol(intent.Instrument.Symbol)
		quantity = decodeJSONDecimal(account.Balance[coin]).Add(decodeJSONDecimal(account.BalanceHold[coin]))
		if !quantity.IsPositive() {
			return base, fmt.Errorf("no %s balance to sell", coin)
		}
	}
	price := intent.Price
	if !price.IsPositive() {
		var err error
		price, err = t.MarketPrice(ctx, intent.Instrument)
		if err != nil {
			return base, err
		}
	}
	coin := t.getCoinFromSymbol(intent.Instrument.Symbol)
	params := url.Values{
		"method": {"trade"}, "pair": {t.convertSymbol(intent.Instrument.Symbol)},
		"type": {strings.ToLower(intent.Side.String())}, "price": {price.Decimal().StringFixed(0)},
		coin: {quantity.StringFixed(8)}, "order_type": {"limit"},
	}
	data, err := t.doPrivateRequestContext(ctx, params)
	if err != nil {
		return base, fmt.Errorf("failed to place %s order: %w", intent.Side, err)
	}
	var result map[string]json.RawMessage
	if err := json.Unmarshal(data, &result); err != nil {
		return base, fmt.Errorf("failed to parse trade response: %w", err)
	}
	base.RequestedQuantity, _ = tradingdomain.NewQuantity(quantity)
	base.LimitPrice = price
	base.VenueOrderID = decodeJSONScalar(result["order_id"])
	base.State = tradingdomain.OrderOpen
	base.ObservedAt = time.Now().UTC()
	return base, nil
}

func (t *IndodaxTrader) Order(ctx context.Context, instrument tradingdomain.InstrumentID, orderID string) (tradingdomain.OrderReport, error) {
	base := tradingdomain.OrderReport{VenueOrderID: orderID, Instrument: instrument, State: tradingdomain.OrderUnknown, Commission: tradingdomain.ZeroMoney("IDR")}
	params := url.Values{"method": {"getOrder"}, "pair": {t.convertSymbol(instrument.Symbol)}, "order_id": {orderID}}
	data, err := t.doPrivateRequestContext(ctx, params)
	if err != nil {
		return base, fmt.Errorf("failed to get order status: %w", err)
	}
	var result struct {
		Order struct {
			OrderID string `json:"order_id"`
			Price   string `json:"price"`
			Type    string `json:"type"`
			Status  string `json:"status"`
		} `json:"order"`
	}
	if err := json.Unmarshal(data, &result); err != nil {
		return base, fmt.Errorf("failed to parse order: %w", err)
	}
	if result.Order.OrderID != "" {
		base.VenueOrderID = result.Order.OrderID
	}
	base.Side = tradingdomain.OrderSide(strings.ToUpper(result.Order.Type))
	base.State = tradingdomain.ParseOrderState(result.Order.Status)
	if price, err := decimal.NewFromString(result.Order.Price); err == nil {
		base.LimitPrice, _ = tradingdomain.NewPrice(price)
		if base.State == tradingdomain.OrderFilled {
			base.AverageFillPrice = base.LimitPrice
		}
	}
	base.ObservedAt = time.Now().UTC()
	return base, nil
}

func (t *IndodaxTrader) OrderByClientIndex(context.Context, tradingdomain.InstrumentID, int64) (tradingdomain.OrderReport, error) {
	return tradingdomain.OrderReport{}, fmt.Errorf("client order index lookup is not supported by indodax")
}

func (t *IndodaxTrader) OpenOrders(ctx context.Context, instrument tradingdomain.InstrumentID) ([]tradingdomain.RestingOrder, error) {
	params := url.Values{"method": {"openOrders"}, "pair": {t.convertSymbol(instrument.Symbol)}}
	data, err := t.doPrivateRequestContext(ctx, params)
	if err != nil {
		return nil, fmt.Errorf("failed to get open orders: %w", err)
	}
	return decodeIndodaxOpenOrders(data, instrument)
}

func decodeIndodaxOpenOrders(data []byte, instrument tradingdomain.InstrumentID) ([]tradingdomain.RestingOrder, error) {
	var result struct {
		Orders []struct {
			OrderID    json.RawMessage `json:"order_id"`
			SubmitTime string          `json:"submit_time"`
			Price      string          `json:"price"`
			Type       string          `json:"type"`
			OrderType  string          `json:"order_type"`
		} `json:"orders"`
	}
	if err := json.Unmarshal(data, &result); err != nil {
		return nil, fmt.Errorf("failed to parse open orders: %w", err)
	}
	orders := make([]tradingdomain.RestingOrder, 0, len(result.Orders))
	for _, raw := range result.Orders {
		price, _ := tradingdomain.NewPrice(decodeJSONDecimal(json.RawMessage(raw.Price)))
		orders = append(orders, tradingdomain.RestingOrder{
			OrderID: decodeJSONScalar(raw.OrderID), Instrument: instrument,
			Side: tradingdomain.OrderSide(strings.ToUpper(raw.Type)), PositionSide: tradingdomain.PositionLong,
			Type: tradingdomain.OrderTypeLimit, Price: price, State: tradingdomain.OrderOpen,
		})
	}
	return orders, nil
}

func (t *IndodaxTrader) SubmitProtection(context.Context, tradingdomain.ProtectionIntent) (tradingdomain.OrderReport, error) {
	return tradingdomain.OrderReport{}, fmt.Errorf("%w: protective orders are not supported on Indodax", tradingdomain.ErrProtectionUnsupported)
}

func (t *IndodaxTrader) CancelOrders(ctx context.Context, request tradingdomain.CancelOrderRequest) error {
	pair := t.convertSymbol(request.Instrument.Symbol)
	if request.Scope == tradingdomain.CancelStopLoss || request.Scope == tradingdomain.CancelTakeProfit || request.Scope == tradingdomain.CancelAllProtection {
		return nil
	}
	params := url.Values{"method": {"openOrders"}, "pair": {pair}}
	data, err := t.doPrivateRequestContext(ctx, params)
	if err != nil {
		return fmt.Errorf("failed to get open orders: %w", err)
	}
	orders, err := decodeIndodaxOpenOrders(data, request.Instrument)
	if err != nil {
		return err
	}
	for _, order := range orders {
		if request.Scope == tradingdomain.CancelSingle && order.OrderID != request.OrderID {
			continue
		}
		cancelParams := url.Values{"method": {"cancelOrder"}, "pair": {pair}, "order_id": {order.OrderID}, "type": {strings.ToLower(order.Side.String())}}
		if _, err := t.doPrivateRequestContext(ctx, cancelParams); err != nil {
			return fmt.Errorf("cancel order %s: %w", order.OrderID, err)
		}
	}
	return nil
}

func (t *IndodaxTrader) OrderBook(context.Context, tradingdomain.InstrumentID, int) (tradingdomain.OrderBook, error) {
	return tradingdomain.OrderBook{}, fmt.Errorf("order book is not supported by indodax")
}

func (t *IndodaxTrader) ClosedPnL(ctx context.Context, query tradingdomain.ClosedPnLQuery) ([]tradingdomain.ClosedPnL, error) {
	params := url.Values{"method": {"tradeHistory"}, "pair": {"btc_idr"}}
	if query.Limit > 0 {
		params.Set("count", strconv.Itoa(query.Limit))
	}
	if !query.Since.IsZero() {
		params.Set("since", strconv.FormatInt(query.Since.Unix(), 10))
	}
	data, err := t.doPrivateRequestContext(ctx, params)
	if err != nil {
		return nil, fmt.Errorf("failed to get trade history: %w", err)
	}
	var result struct {
		Trades []struct {
			OrderID   string `json:"order_id"`
			Type      string `json:"type"`
			Price     string `json:"price"`
			Fee       string `json:"fee"`
			TradeTime string `json:"trade_time"`
		} `json:"trades"`
	}
	if err := json.Unmarshal(data, &result); err != nil {
		return nil, nil
	}
	instrument, _ := tradingdomain.NewInstrumentID("indodax", "BTCIDR")
	records := make([]tradingdomain.ClosedPnL, 0, len(result.Trades))
	for _, trade := range result.Trades {
		ts, _ := strconv.ParseInt(trade.TradeTime, 10, 64)
		price, _ := tradingdomain.NewPrice(decodeJSONDecimal(json.RawMessage(trade.Price)))
		records = append(records, tradingdomain.ClosedPnL{
			Instrument: instrument, PositionSide: tradingdomain.PositionLong, ExitPrice: price,
			RealizedPnL: tradingdomain.ZeroMoney("IDR"), Commission: tradingdomain.NewMoney(decodeJSONDecimal(json.RawMessage(trade.Fee)), "IDR"),
			ClosedAt: time.Unix(ts, 0).UTC(), OrderID: trade.OrderID, CloseType: "manual",
		})
	}
	return records, nil
}

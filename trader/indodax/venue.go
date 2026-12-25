package indodax

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"sort"
	"strings"
	"time"

	tradingdomain "nofx/domain/trading"

	"github.com/shopspring/decimal"
)

var (
	_ tradingdomain.SpotVenue         = (*IndodaxTrader)(nil)
	_ tradingdomain.AccountReader     = (*IndodaxTrader)(nil)
	_ tradingdomain.SpotBalanceReader = (*IndodaxTrader)(nil)
	_ tradingdomain.MarketQuoteReader = (*IndodaxTrader)(nil)
	_ tradingdomain.SpotOrderExecutor = (*IndodaxTrader)(nil)
	_ tradingdomain.OrderResolver     = (*IndodaxTrader)(nil)
	_ tradingdomain.OpenOrderReader   = (*IndodaxTrader)(nil)
	_ tradingdomain.OrderCanceler     = (*IndodaxTrader)(nil)
	_ tradingdomain.OrderBookReader   = (*IndodaxTrader)(nil)
)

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

// SpotBalances 返回现货资产的可用数量与挂单冻结数量。它不是合约仓位。
func (t *IndodaxTrader) SpotBalances(ctx context.Context) ([]tradingdomain.SpotBalance, error) {
	result, err := t.fetchAccount(ctx)
	if err != nil {
		return nil, err
	}
	observedAt := time.Now().UTC()
	availableByAsset := make(map[string]json.RawMessage, len(result.Balance))
	heldByAsset := make(map[string]json.RawMessage, len(result.BalanceHold))
	assets := make(map[string]bool)
	for asset, raw := range result.Balance {
		name := strings.ToLower(strings.TrimSpace(asset))
		availableByAsset[name] = raw
		assets[name] = true
	}
	for asset, raw := range result.BalanceHold {
		name := strings.ToLower(strings.TrimSpace(asset))
		heldByAsset[name] = raw
		assets[name] = true
	}
	names := make([]string, 0, len(assets))
	for asset := range assets {
		names = append(names, asset)
	}
	sort.Strings(names)
	balances := make([]tradingdomain.SpotBalance, 0, len(names))
	for _, asset := range names {
		available, err := tradingdomain.NewQuantity(decodeJSONDecimal(availableByAsset[asset]))
		if err != nil {
			return nil, fmt.Errorf("invalid indodax available balance for %s: %w", asset, err)
		}
		held, err := tradingdomain.NewQuantity(decodeJSONDecimal(heldByAsset[asset]))
		if err != nil {
			return nil, fmt.Errorf("invalid indodax held balance for %s: %w", asset, err)
		}
		balances = append(balances, tradingdomain.SpotBalance{Asset: tradingdomain.ParseCurrency(asset), Available: available, Held: held, ObservedAt: observedAt})
	}
	return balances, nil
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

// OrderCapabilities 报告现货限价单能力；合约订单类型不在此对象上声明。
func (t *IndodaxTrader) OrderCapabilities(context.Context, tradingdomain.InstrumentID) (tradingdomain.OrderCapabilities, error) {
	return tradingdomain.OrderCapabilities{
		OrderTypes: []tradingdomain.OrderType{tradingdomain.OrderTypeLimit, tradingdomain.OrderTypeMarket},
		Effects:    []tradingdomain.OrderEffect{tradingdomain.EffectSpot},
	}, nil
}

// SubmitSpotOrder 提交现货限价或市价买卖。市价买入按官方接口要求使用计价币金额。
func (t *IndodaxTrader) SubmitSpotOrder(ctx context.Context, intent tradingdomain.SpotOrderIntent) (tradingdomain.OrderReport, error) {
	base := tradingdomain.OrderReport{
		ClientOrderID: intent.ClientOrderID, Instrument: intent.Instrument, Effect: tradingdomain.EffectSpot, Side: intent.Side,
		State: tradingdomain.OrderUnknown, RequestedQuantity: intent.Quantity, LimitPrice: intent.Price,
		Commission: tradingdomain.ZeroMoney("IDR"), ObservedAt: time.Now().UTC(),
	}
	if !intent.Side.Valid() || intent.Instrument.Venue != "indodax" {
		return base, fmt.Errorf("invalid indodax spot intent")
	}
	coin := t.getCoinFromSymbol(intent.Instrument.Symbol)
	if coin == "" || !strings.HasSuffix(strings.ToUpper(intent.Instrument.Symbol), "IDR") {
		return base, fmt.Errorf("invalid indodax spot instrument %q", intent.Instrument.Symbol)
	}
	params := url.Values{
		"method": {"trade"}, "pair": {t.convertSymbol(intent.Instrument.Symbol)},
		"type": {strings.ToLower(intent.Side.String())}, "client_order_id": {intent.ClientOrderID.String()},
	}
	switch intent.Type {
	case tradingdomain.OrderTypeLimit:
		if intent.Quantity.IsZero() || !intent.Price.IsPositive() {
			return base, fmt.Errorf("invalid indodax spot limit intent")
		}
		if intent.TimeInForce != "" && intent.TimeInForce != tradingdomain.TimeInForceGTC {
			return base, tradingdomain.UnsupportedCapability("indodax", tradingdomain.CapabilitySpotOrder, "only GTC time in force is implemented for spot limit orders")
		}
		params.Set("price", intent.Price.Decimal().StringFixed(0))
		params.Set(coin, intent.Quantity.Decimal().StringFixed(8))
		params.Set("order_type", "limit")
	case tradingdomain.OrderTypeMarket:
		params.Set("order_type", "market")
		if intent.Side == tradingdomain.OrderBuy {
			if intent.QuoteAmount.Currency() != "IDR" || !intent.QuoteAmount.Amount().IsPositive() {
				return base, fmt.Errorf("indodax spot market buy requires a positive IDR quote amount")
			}
			params.Set("idr", intent.QuoteAmount.Amount().StringFixed(0))
			base.RequestedQuantity = tradingdomain.ZeroQuantity()
		} else {
			if intent.Quantity.IsZero() {
				return base, fmt.Errorf("indodax spot market sell requires a positive base quantity")
			}
			params.Set(coin, intent.Quantity.Decimal().StringFixed(8))
		}
		base.LimitPrice = tradingdomain.ZeroPrice()
	default:
		return base, tradingdomain.UnsupportedCapability("indodax", tradingdomain.CapabilitySpotOrder, fmt.Sprintf("unsupported spot order type %s", intent.Type))
	}
	data, err := t.doPrivateRequestContext(ctx, params)
	if err != nil {
		return base, fmt.Errorf("failed to place %s spot order: %w", intent.Side, err)
	}
	var result map[string]json.RawMessage
	if err := json.Unmarshal(data, &result); err != nil {
		return base, fmt.Errorf("failed to parse trade response: %w", err)
	}
	base.VenueOrderID = decodeJSONScalar(result["order_id"])
	if base.VenueOrderID == "" {
		return base, tradingdomain.CapabilityUnavailable("indodax", tradingdomain.CapabilitySpotOrder, "spot order acknowledgement has no order ID", nil)
	}
	base.State = tradingdomain.OrderOpen
	base.ObservedAt = time.Now().UTC()
	return base, nil
}

func (t *IndodaxTrader) ResolveOrder(ctx context.Context, instrument tradingdomain.InstrumentID, ref tradingdomain.OrderReference) (tradingdomain.OrderReport, error) {
	if err := ref.Validate(); err != nil {
		return tradingdomain.OrderReport{}, err
	}
	if ref.VenueOrderID != "" {
		return t.Order(ctx, instrument, ref.VenueOrderID)
	}
	if ref.ClientOrderID != "" {
		return t.orderByClientOrderID(ctx, instrument, ref.ClientOrderID)
	}
	return tradingdomain.OrderReport{}, tradingdomain.UnsupportedCapability("indodax", tradingdomain.CapabilityOrderResolution, "client order index lookup is not supported")
}

func (t *IndodaxTrader) orderByClientOrderID(ctx context.Context, instrument tradingdomain.InstrumentID, clientOrderID tradingdomain.IdempotencyKey) (tradingdomain.OrderReport, error) {
	base := tradingdomain.OrderReport{ClientOrderID: clientOrderID, Instrument: instrument, State: tradingdomain.OrderUnknown, Commission: tradingdomain.ZeroMoney("IDR")}
	params := url.Values{"method": {"getOrderByClientOrderId"}, "client_order_id": {clientOrderID.String()}}
	data, err := t.doPrivateRequestContext(ctx, params)
	if err != nil {
		return base, fmt.Errorf("failed to get order by client order ID: %w", err)
	}
	report, err := decodeIndodaxOrder(data, base)
	if err != nil {
		return base, err
	}
	if report.VenueOrderID == "" {
		return base, fmt.Errorf("indodax client order lookup returned no order ID")
	}
	return report, nil
}

func (t *IndodaxTrader) Order(ctx context.Context, instrument tradingdomain.InstrumentID, orderID string) (tradingdomain.OrderReport, error) {
	base := tradingdomain.OrderReport{VenueOrderID: orderID, Instrument: instrument, State: tradingdomain.OrderUnknown, Commission: tradingdomain.ZeroMoney("IDR")}
	params := url.Values{"method": {"getOrder"}, "pair": {t.convertSymbol(instrument.Symbol)}, "order_id": {orderID}}
	data, err := t.doPrivateRequestContext(ctx, params)
	if err != nil {
		return base, fmt.Errorf("failed to get order status: %w", err)
	}
	return decodeIndodaxOrder(data, base)
}

type indodaxOrderRecord struct {
	OrderID       string `json:"order_id"`
	ClientOrderID string `json:"client_order_id"`
	Price         string `json:"price"`
	Type          string `json:"type"`
	Status        string `json:"status"`
}

func decodeIndodaxOrder(data []byte, base tradingdomain.OrderReport) (tradingdomain.OrderReport, error) {
	var result struct {
		Order *indodaxOrderRecord `json:"order"`
		indodaxOrderRecord
	}
	if err := json.Unmarshal(data, &result); err != nil {
		return base, fmt.Errorf("failed to parse order: %w", err)
	}
	record := result.indodaxOrderRecord
	if result.Order != nil {
		record = *result.Order
	}
	if record.OrderID != "" {
		base.VenueOrderID = record.OrderID
	}
	if key, err := tradingdomain.NewIdempotencyKey(record.ClientOrderID); err == nil {
		base.ClientOrderID = key
	}
	base.Side = tradingdomain.OrderSide(strings.ToUpper(record.Type))
	base.State = tradingdomain.ParseOrderState(record.Status)
	if price, err := decimal.NewFromString(record.Price); err == nil && price.IsPositive() {
		base.LimitPrice, _ = tradingdomain.NewPrice(price)
		if base.State == tradingdomain.OrderFilled {
			base.AverageFillPrice = base.LimitPrice
		}
	}
	base.ObservedAt = time.Now().UTC()
	return base, nil
}

// OrderBook 使用 Indodax 官方公共深度接口。买盘映射为 Bids，卖盘映射为 Asks。
func (t *IndodaxTrader) OrderBook(ctx context.Context, instrument tradingdomain.InstrumentID, depth int) (tradingdomain.OrderBook, error) {
	pairID := strings.ToLower(strings.ReplaceAll(t.convertSymbol(instrument.Symbol), "_", ""))
	data, err := t.doPublicRequestContext(ctx, "/depth/"+pairID)
	if err != nil {
		return tradingdomain.OrderBook{}, fmt.Errorf("failed to get Indodax order book: %w", err)
	}
	var result struct {
		Buy  [][2]json.RawMessage `json:"buy"`
		Sell [][2]json.RawMessage `json:"sell"`
	}
	if err := json.Unmarshal(data, &result); err != nil {
		return tradingdomain.OrderBook{}, fmt.Errorf("failed to parse Indodax order book: %w", err)
	}
	convert := func(rows [][2]json.RawMessage) ([]tradingdomain.PriceLevel, error) {
		if depth > 0 && len(rows) > depth {
			rows = rows[:depth]
		}
		levels := make([]tradingdomain.PriceLevel, 0, len(rows))
		for _, row := range rows {
			price, err := tradingdomain.NewPrice(decodeJSONDecimal(row[0]))
			if err != nil || !price.IsPositive() {
				return nil, fmt.Errorf("invalid Indodax order book price")
			}
			quantity, err := tradingdomain.NewQuantity(decodeJSONDecimal(row[1]))
			if err != nil || quantity.IsZero() {
				return nil, fmt.Errorf("invalid Indodax order book quantity")
			}
			levels = append(levels, tradingdomain.PriceLevel{Price: price, Quantity: quantity})
		}
		return levels, nil
	}
	bids, err := convert(result.Buy)
	if err != nil {
		return tradingdomain.OrderBook{}, err
	}
	asks, err := convert(result.Sell)
	if err != nil {
		return tradingdomain.OrderBook{}, err
	}
	return tradingdomain.OrderBook{Instrument: instrument, Bids: bids, Asks: asks}, nil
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

func (t *IndodaxTrader) CancelOrders(ctx context.Context, request tradingdomain.CancelOrderRequest) error {
	pair := t.convertSymbol(request.Instrument.Symbol)
	if request.Scope == tradingdomain.CancelStopLoss || request.Scope == tradingdomain.CancelTakeProfit || request.Scope == tradingdomain.CancelAllProtection {
		return tradingdomain.UnsupportedCapability("indodax", tradingdomain.CapabilityProtection, "spot orders have no protective conditional orders")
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

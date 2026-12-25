package gate

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"time"

	tradingdomain "nofx/domain/trading"
	"nofx/trader/types"

	"github.com/antihax/optional"
	"github.com/gateio/gateapi-go/v6"
	"github.com/shopspring/decimal"
)

func (t *GateTrader) authContext(ctx context.Context) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	if ctx.Value(gateapi.ContextGateAPIV4) != nil {
		return ctx
	}
	return context.WithValue(ctx, gateapi.ContextGateAPIV4, t.ctx.Value(gateapi.ContextGateAPIV4))
}

func (t *GateTrader) contractContext(ctx context.Context, symbol string) (*gateapi.Contract, error) {
	symbol = t.convertSymbol(symbol)
	t.contractsCacheMutex.RLock()
	if contract, ok := t.contractsCache[symbol]; ok {
		t.contractsCacheMutex.RUnlock()
		return contract, nil
	}
	t.contractsCacheMutex.RUnlock()
	contract, _, err := t.client.FuturesApi.GetFuturesContract(t.authContext(ctx), "usdt", symbol)
	if err != nil {
		return nil, fmt.Errorf("failed to get contract info: %w", err)
	}
	t.contractsCacheMutex.Lock()
	t.contractsCache[symbol] = &contract
	t.contractsCacheMutex.Unlock()
	return &contract, nil
}

func (t *GateTrader) multipliers(ctx context.Context, symbol string) (decimal.Decimal, error) {
	contract, err := t.contractContext(ctx, symbol)
	if err != nil {
		return decimal.Zero, err
	}
	multiplier, err := decimal.NewFromString(contract.QuantoMultiplier)
	if err != nil || !multiplier.IsPositive() {
		return decimal.Zero, fmt.Errorf("invalid contract multiplier %q", contract.QuantoMultiplier)
	}
	return multiplier, nil
}

func (t *GateTrader) AccountSnapshot(ctx context.Context) (tradingdomain.AccountSnapshot, error) {
	t.balanceCacheMutex.RLock()
	if t.cachedAccount != nil && time.Since(t.balanceCacheTime) < t.cacheDuration {
		cached := *t.cachedAccount
		t.balanceCacheMutex.RUnlock()
		return cached, nil
	}
	t.balanceCacheMutex.RUnlock()
	return t.FreshAccountSnapshot(ctx)
}

func (t *GateTrader) FreshAccountSnapshot(ctx context.Context) (tradingdomain.AccountSnapshot, error) {
	accounts, _, err := t.client.FuturesApi.ListFuturesAccounts(t.authContext(ctx), "usdt")
	if err != nil {
		return tradingdomain.AccountSnapshot{}, fmt.Errorf("failed to get balance: %w", err)
	}
	total, okTotal := decimalFromString(accounts.Total)
	available, okAvailable := decimalFromString(accounts.Available)
	unrealized, okPnL := decimalFromString(accounts.UnrealisedPnl)
	if !okTotal || !okAvailable || !okPnL {
		return tradingdomain.AccountSnapshot{}, fmt.Errorf("failed to parse Gate account balance")
	}
	marginUsed, marginKnown := futuresAccountMargin(accounts, total.Add(unrealized))
	snapshot := tradingdomain.AccountSnapshot{
		MarginUsedKnown: marginKnown,
		Currency:        "USDT", TotalEquity: tradingdomain.NewMoney(total.Add(unrealized), "USDT"),
		WalletBalance: tradingdomain.NewMoney(total, "USDT"), AvailableBalance: tradingdomain.NewMoney(available, "USDT"),
		UnrealizedPnL: tradingdomain.NewMoney(unrealized, "USDT"), MarginUsed: tradingdomain.NewMoney(marginUsed, "USDT"), ObservedAt: time.Now().UTC(),
	}
	t.balanceCacheMutex.Lock()
	t.cachedAccount = &snapshot
	t.balanceCacheTime = time.Now()
	t.balanceCacheMutex.Unlock()
	return snapshot, nil
}

func (t *GateTrader) Positions(ctx context.Context) ([]tradingdomain.PositionSnapshot, error) {
	positions, _, err := t.client.FuturesApi.ListPositions(t.authContext(ctx), "usdt", nil)
	if err != nil {
		return nil, fmt.Errorf("failed to get positions: %w", err)
	}
	result := make([]tradingdomain.PositionSnapshot, 0, len(positions))
	observedAt := time.Now().UTC()
	for _, pos := range positions {
		if pos.Size == 0 {
			continue
		}
		multiplier := decimal.NewFromInt(1)
		if contract, err := t.contractContext(ctx, pos.Contract); err == nil {
			if parsed, parseErr := decimal.NewFromString(contract.QuantoMultiplier); parseErr == nil && parsed.IsPositive() {
				multiplier = parsed
			}
		}
		size := decimal.NewFromInt(pos.Size)
		side := tradingdomain.PositionLong
		if size.IsNegative() {
			side = tradingdomain.PositionShort
			size = size.Abs()
		}
		quantityDecimal := size.Mul(multiplier)
		quantity, err := tradingdomain.NewQuantity(quantityDecimal)
		if err != nil {
			return nil, err
		}
		instrument, err := tradingdomain.NewInstrumentID("gate", pos.Contract)
		if err != nil {
			return nil, err
		}
		entry, _ := decimalFromString(pos.EntryPrice)
		mark, _ := decimalFromString(pos.MarkPrice)
		liq, _ := decimalFromString(pos.LiqPrice)
		pnl, _ := decimalFromString(pos.UnrealisedPnl)
		leverage, _ := strconv.ParseFloat(pos.Leverage, 64)
		result = append(result, tradingdomain.PositionSnapshot{
			Instrument: instrument, Side: side, Quantity: quantity,
			EntryPrice: mustPrice(entry), MarkPrice: mustPrice(mark), Leverage: int(leverage),
			UnrealizedPnL: tradingdomain.NewMoney(pnl, "USDT"), LiquidationPrice: mustPrice(liq),
			MarginUsed: tradingdomain.ZeroMoney("USDT"), ObservedAt: observedAt,
		})
	}
	t.positionsCacheMutex.Lock()
	t.cachedPositions = append([]tradingdomain.PositionSnapshot(nil), result...)
	t.positionsCacheTime = time.Now()
	t.positionsCacheMutex.Unlock()
	return result, nil
}

func futuresAccountMargin(account gateapi.FuturesAccount, equity decimal.Decimal) (decimal.Decimal, bool) {
	if account.EnableCredit || account.MarginMode != 0 || account.PositionInitialMargin != "" ||
		!strings.EqualFold(account.Currency, "USDT") || strings.TrimSpace(account.Total) == "" ||
		strings.TrimSpace(account.UnrealisedPnl) == "" || strings.TrimSpace(account.Available) == "" {
		return decimal.Zero, false
	}
	positions := []string{account.PositionMargin}
	if account.EnableEvolvedClassic || account.CrossInitialMargin != "" || account.IsolatedPositionMargin != "" {
		positions = []string{account.CrossInitialMargin, account.IsolatedPositionMargin}
	}
	_, used, known := types.ParseMarginAmounts(equity.String(), append(positions, account.OrderMargin)...)
	return used, known
}

func decimalFromString(value string) (decimal.Decimal, bool) {
	value = strings.TrimSpace(value)
	if value == "" {
		return decimal.Zero, true
	}
	parsed, err := decimal.NewFromString(value)
	return parsed, err == nil
}

func mustPrice(value decimal.Decimal) tradingdomain.Price {
	price, _ := tradingdomain.NewPrice(value)
	return price
}

func (t *GateTrader) MarketPrice(ctx context.Context, instrument tradingdomain.InstrumentID) (tradingdomain.Price, error) {
	symbol := t.convertSymbol(instrument.Symbol)
	tickers, _, err := t.client.FuturesApi.ListFuturesTickers(t.authContext(ctx), "usdt", &gateapi.ListFuturesTickersOpts{Contract: optional.NewString(symbol)})
	if err != nil {
		return tradingdomain.Price{}, fmt.Errorf("failed to get market price: %w", err)
	}
	if len(tickers) == 0 {
		return tradingdomain.Price{}, fmt.Errorf("no ticker data for %s", symbol)
	}
	price, ok := decimalFromString(tickers[0].Last)
	if !ok {
		return tradingdomain.Price{}, fmt.Errorf("invalid ticker price %q", tickers[0].Last)
	}
	return tradingdomain.NewPrice(price)
}

// ApplyContractSettings maps Gate's single leverage endpoint to the requested
// margin mode. Cross leverage is sent as leverage=0 with cross_leverage_limit;
// isolated leverage is sent as the leverage value itself.
func (t *GateTrader) ApplyContractSettings(ctx context.Context, instrument tradingdomain.InstrumentID, settings tradingdomain.ContractSettings) error {
	if err := settings.Validate(); err != nil {
		return err
	}
	symbol := t.convertSymbol(instrument.Symbol)
	mode, leverage := settings.MarginMode, settings.Leverage
	var current gateapi.Position
	if mode == "" || leverage == 0 {
		var err error
		current, _, err = t.client.FuturesApi.GetPosition(t.authContext(ctx), "usdt", symbol)
		if err != nil {
			return tradingdomain.CapabilityUnavailable("gate", tradingdomain.CapabilityContractSettings, "read current position settings failed", err)
		}
	}
	if mode == "" {
		crossLimit, crossOK := decimalFromString(current.CrossLeverageLimit)
		isolatedLeverage, isolatedOK := decimalFromString(current.Leverage)
		if (crossOK && crossLimit.IsPositive()) || strings.TrimSpace(current.Leverage) == "0" {
			mode = tradingdomain.MarginCross
		} else if isolatedOK && isolatedLeverage.IsPositive() {
			mode = tradingdomain.MarginIsolated
		} else {
			return tradingdomain.CapabilityUnavailable("gate", tradingdomain.CapabilityContractSettings, "cannot determine current Gate margin mode", nil)
		}
	}
	if leverage == 0 {
		raw := current.Leverage
		if mode == tradingdomain.MarginCross {
			raw = current.CrossLeverageLimit
		}
		parsed, err := strconv.Atoi(strings.TrimSpace(raw))
		if err != nil || parsed <= 0 {
			return tradingdomain.CapabilityUnavailable("gate", tradingdomain.CapabilityContractSettings, "cannot determine current Gate leverage", err)
		}
		leverage = parsed
	}
	leverageArg := strconv.Itoa(leverage)
	var opts *gateapi.UpdatePositionLeverageOpts
	if mode == tradingdomain.MarginCross {
		leverageArg = "0"
		opts = &gateapi.UpdatePositionLeverageOpts{CrossLeverageLimit: optional.NewString(strconv.Itoa(leverage))}
	}
	if _, _, err := t.client.FuturesApi.UpdatePositionLeverage(t.authContext(ctx), "usdt", symbol, leverageArg, opts); err != nil {
		return tradingdomain.CapabilityUnavailable("gate", tradingdomain.CapabilityContractSettings, "Gate contract settings update failed", err)
	}
	t.clearCache()
	return nil
}

func gateOrderPrice(price tradingdomain.Price, tick string) (string, error) {
	if !price.IsPositive() {
		return "", fmt.Errorf("limit order requires a positive price")
	}
	step, ok := decimalFromString(tick)
	if !ok || !step.IsPositive() {
		return price.Decimal().String(), nil
	}
	precision, err := tradingdomain.NewPrecisionFromStep(step)
	if err != nil {
		return "", fmt.Errorf("invalid Gate price tick %q: %w", tick, err)
	}
	aligned := precision.Align(price.Decimal(), tradingdomain.RoundNearest)
	if !aligned.IsPositive() {
		return "", fmt.Errorf("limit price rounds below one tick")
	}
	return precision.Format(aligned), nil
}

func gateTimeInForce(intent tradingdomain.OrderIntent) (string, error) {
	if intent.PostOnly {
		return "poc", nil
	}
	switch intent.TimeInForce {
	case "", tradingdomain.TimeInForceGTC:
		return "gtc", nil
	case tradingdomain.TimeInForceIOC:
		return "ioc", nil
	case tradingdomain.TimeInForceFOK:
		return "fok", nil
	default:
		return "", tradingdomain.UnsupportedCapability("gate", tradingdomain.CapabilityDerivativeOrder, fmt.Sprintf("unsupported time in force %s", intent.TimeInForce))
	}
}

func (t *GateTrader) FormatQuantity(ctx context.Context, instrument tradingdomain.InstrumentID, quantity tradingdomain.Quantity) (tradingdomain.FormattedQuantity, error) {
	contract, err := t.contractContext(ctx, instrument.Symbol)
	if err != nil {
		precision, _ := tradingdomain.NewPrecisionFromDecimals(4)
		aligned := precision.Align(quantity.Decimal(), tradingdomain.RoundNearest)
		return tradingdomain.FormattedQuantity{Text: precision.Format(aligned), Value: aligned}, nil
	}
	multiplier, err := decimal.NewFromString(contract.QuantoMultiplier)
	if err != nil || !multiplier.IsPositive() {
		return tradingdomain.FormattedQuantity{}, fmt.Errorf("invalid contract multiplier %q", contract.QuantoMultiplier)
	}
	precision, _ := tradingdomain.NewPrecisionFromDecimals(0)
	contracts := precision.Align(quantity.Decimal().Div(multiplier), tradingdomain.RoundDown)
	return tradingdomain.FormattedQuantity{Text: precision.Format(contracts), Value: contracts}, nil
}

func (t *GateTrader) SubmitOrder(ctx context.Context, intent tradingdomain.OrderIntent) (tradingdomain.OrderReport, error) {
	base := tradingdomain.OrderReport{
		ClientOrderID: intent.ClientOrderID, Instrument: intent.Instrument, Effect: intent.Effect,
		PositionSide: intent.PositionSide, Side: intent.Side, State: tradingdomain.OrderUnknown,
		RequestedQuantity: intent.Quantity, LimitPrice: intent.Price, Commission: tradingdomain.ZeroMoney("USDT"), ObservedAt: time.Now().UTC(),
	}
	caps, capsErr := t.OrderCapabilities(ctx, intent.Instrument)
	if capsErr != nil {
		return base, capsErr
	}
	if err := caps.Validate(intent); err != nil {
		return base, err
	}
	quantity := intent.Quantity.Decimal()
	if intent.CloseAll || quantity.IsZero() {
		positions, err := t.Positions(ctx)
		if err != nil {
			return base, err
		}
		for _, pos := range positions {
			if strings.EqualFold(t.revertSymbol(pos.Instrument.Symbol), t.revertSymbol(t.convertSymbol(intent.Instrument.Symbol))) && pos.Side == intent.PositionSide {
				quantity = pos.Quantity.Decimal()
				break
			}
		}
		if !quantity.IsPositive() {
			return base, fmt.Errorf("%s position not found for %s", intent.PositionSide, intent.Instrument.Symbol)
		}
	}
	if intent.Effect == tradingdomain.EffectOpen && intent.Type == tradingdomain.OrderTypeMarket {
		_ = t.CancelOrders(ctx, tradingdomain.CancelOrderRequest{Scope: tradingdomain.CancelAll, Instrument: intent.Instrument})
	}
	contract, err := t.contractContext(ctx, intent.Instrument.Symbol)
	if err != nil {
		return base, fmt.Errorf("failed to get Gate contract: %w", err)
	}
	multiplier, err := t.multipliers(ctx, intent.Instrument.Symbol)
	if err != nil {
		return base, err
	}
	contractsDecimal := quantity.Div(multiplier).Truncate(0)
	if intent.Effect == tradingdomain.EffectClose && !contractsDecimal.IsPositive() {
		contractsDecimal = decimal.NewFromInt(1)
	}
	contracts := contractsDecimal.IntPart()
	if contracts <= 0 {
		return base, fmt.Errorf("quantity %s is below one %s contract", quantity, intent.Instrument.Symbol)
	}
	signedSize := contracts
	if intent.Side == tradingdomain.OrderSell {
		signedSize = -contracts
	}
	order := gateapi.FuturesOrder{Contract: t.convertSymbol(intent.Instrument.Symbol), Size: signedSize, Price: "0", Tif: "ioc", ReduceOnly: intent.ReduceOnly, Text: gateClientText(intent.ClientOrderID)}
	if intent.Type == tradingdomain.OrderTypeLimit {
		order.Price, err = gateOrderPrice(intent.Price, contract.OrderPriceRound)
		if err != nil {
			return base, err
		}
		order.Tif, err = gateTimeInForce(intent)
		if err != nil {
			return base, err
		}
	}
	result, _, err := t.client.FuturesApi.CreateFuturesOrder(t.authContext(ctx), "usdt", order, nil)
	if err != nil {
		return base, fmt.Errorf("failed to submit Gate order: %w", err)
	}
	t.clearCache()
	report, err := gateOrderReport(result, base, multiplier)
	if err != nil {
		return report, fmt.Errorf("failed to confirm Gate order: %w", err)
	}
	return report, nil
}

func gateClientText(key tradingdomain.IdempotencyKey) string {
	text := string(key)
	if len(text) > 26 {
		text = text[len(text)-26:]
	}
	return "t-" + text
}

func gateOrderReport(order gateapi.FuturesOrder, base tradingdomain.OrderReport, multiplier decimal.Decimal) (tradingdomain.OrderReport, error) {
	report := base
	report.VenueOrderID = strconv.FormatInt(order.Id, 10)
	requested := decimal.NewFromInt(absInt64(order.Size)).Mul(multiplier)
	report.RequestedQuantity, _ = tradingdomain.NewQuantity(requested)
	report.Side = tradingdomain.OrderSide("BUY")
	if order.Size < 0 {
		report.Side = tradingdomain.OrderSell
	}
	if order.Status == "open" {
		report.State = tradingdomain.OrderOpen
		return report, nil
	}
	executedContracts := absInt64(order.Size) - absInt64(order.Left)
	if executedContracts <= 0 {
		return report, fmt.Errorf("order finished without a fill")
	}
	executed := decimal.NewFromInt(executedContracts).Mul(multiplier)
	report.FilledQuantity, _ = tradingdomain.NewQuantity(executed)
	if fillPrice, ok := decimalFromString(order.FillPrice); ok && fillPrice.IsPositive() {
		report.AverageFillPrice = mustPrice(fillPrice)
	}
	report.State = tradingdomain.OrderFilled
	return report, nil
}

func absInt64(value int64) int64 {
	if value < 0 {
		return -value
	}
	return value
}

func (t *GateTrader) Order(ctx context.Context, instrument tradingdomain.InstrumentID, orderID string) (tradingdomain.OrderReport, error) {
	order, _, err := t.client.FuturesApi.GetFuturesOrder(t.authContext(ctx), "usdt", orderID)
	if err != nil {
		return tradingdomain.OrderReport{}, fmt.Errorf("failed to get order status: %w", err)
	}
	multiplier, _ := t.multipliers(ctx, instrument.Symbol)
	if !multiplier.IsPositive() {
		multiplier = decimal.NewFromInt(1)
	}
	base := tradingdomain.OrderReport{VenueOrderID: orderID, Instrument: instrument, State: tradingdomain.OrderUnknown, Commission: tradingdomain.ZeroMoney("USDT"), ObservedAt: time.Now().UTC()}
	report, err := gateOrderReport(order, base, multiplier)
	if err != nil || report.State == tradingdomain.OrderFilled {
		return report, nil
	}
	return report, nil
}

func (t *GateTrader) OpenOrders(ctx context.Context, instrument tradingdomain.InstrumentID) ([]tradingdomain.RestingOrder, error) {
	symbol := t.convertSymbol(instrument.Symbol)
	multiplier, _ := t.multipliers(ctx, instrument.Symbol)
	if !multiplier.IsPositive() {
		multiplier = decimal.NewFromInt(1)
	}
	orderList, _, err := t.client.FuturesApi.ListFuturesOrders(t.authContext(ctx), "usdt", "open", &gateapi.ListFuturesOrdersOpts{Contract: optional.NewString(symbol)})
	if err != nil {
		return nil, fmt.Errorf("failed to get open orders: %w", err)
	}
	result := make([]tradingdomain.RestingOrder, 0, len(orderList))
	for _, order := range orderList {
		price, _ := decimalFromString(order.Price)
		side := tradingdomain.OrderBuy
		if order.Size < 0 {
			side = tradingdomain.OrderSell
		}
		quantity, _ := tradingdomain.NewQuantity(decimal.NewFromInt(absInt64(order.Size)).Mul(multiplier))
		result = append(result, tradingdomain.RestingOrder{
			OrderID: strconv.FormatInt(order.Id, 10), Instrument: instrument, Side: side, PositionSide: tradingdomain.PositionLong,
			Type: tradingdomain.OrderTypeLimit, Price: mustPrice(price), Quantity: quantity, State: tradingdomain.OrderOpen,
		})
	}
	triggers, _, err := t.client.FuturesApi.ListPriceTriggeredOrders(t.authContext(ctx), "usdt", "open", &gateapi.ListPriceTriggeredOrdersOpts{Contract: optional.NewString(symbol)})
	if err == nil {
		for _, order := range triggers {
			triggerPrice, _ := decimalFromString(order.Trigger.Price)
			side := tradingdomain.OrderBuy
			if order.Initial.Size < 0 {
				side = tradingdomain.OrderSell
			}
			orderType := tradingdomain.OrderTypeStopMarket
			if order.Trigger.Rule == 2 {
				orderType = tradingdomain.OrderTypeTakeProfitMarket
			}
			quantity, _ := tradingdomain.NewQuantity(decimal.NewFromInt(absInt64(order.Initial.Size)).Mul(multiplier))
			result = append(result, tradingdomain.RestingOrder{
				OrderID: strconv.FormatInt(order.Id, 10), Instrument: instrument, Side: side, PositionSide: tradingdomain.PositionLong,
				Type: orderType, TriggerPrice: mustPrice(triggerPrice), Quantity: quantity, State: tradingdomain.OrderOpen,
			})
		}
	}
	return result, nil
}

// OrderBook 查询 Gate 合约盘口，并把以合约张数表示的挂单量转换为基础资产数量。
func (t *GateTrader) OrderBook(ctx context.Context, instrument tradingdomain.InstrumentID, depth int) (tradingdomain.OrderBook, error) {
	contractSymbol := t.convertSymbol(instrument.Symbol)
	contract, err := t.contractContext(ctx, instrument.Symbol)
	if err != nil {
		return tradingdomain.OrderBook{}, fmt.Errorf("failed to get Gate contract: %w", err)
	}
	multiplier, ok := decimalFromString(contract.QuantoMultiplier)
	if !ok || !multiplier.IsPositive() {
		return tradingdomain.OrderBook{}, fmt.Errorf("invalid Gate contract multiplier %q", contract.QuantoMultiplier)
	}
	var opts *gateapi.ListFuturesOrderBookOpts
	if depth > 0 {
		if depth > 100 {
			depth = 100
		}
		opts = &gateapi.ListFuturesOrderBookOpts{Limit: optional.NewInt32(int32(depth))}
	}
	book, _, err := t.client.FuturesApi.ListFuturesOrderBook(t.authContext(ctx), "usdt", contractSymbol, opts)
	if err != nil {
		return tradingdomain.OrderBook{}, fmt.Errorf("failed to get Gate order book: %w", err)
	}
	convert := func(rows []gateapi.FuturesOrderBookItem) ([]tradingdomain.PriceLevel, error) {
		levels := make([]tradingdomain.PriceLevel, 0, len(rows))
		for _, row := range rows {
			price, ok := decimalFromString(row.P)
			if !ok || !price.IsPositive() || row.S <= 0 {
				return nil, fmt.Errorf("invalid Gate order book level price=%q size=%d", row.P, row.S)
			}
			quantity := decimal.NewFromInt(row.S).Mul(multiplier)
			priceValue, _ := tradingdomain.NewPrice(price)
			quantityValue, err := tradingdomain.NewQuantity(quantity)
			if err != nil {
				return nil, err
			}
			levels = append(levels, tradingdomain.PriceLevel{Price: priceValue, Quantity: quantityValue})
		}
		return levels, nil
	}
	bids, err := convert(book.Bids)
	if err != nil {
		return tradingdomain.OrderBook{}, err
	}
	asks, err := convert(book.Asks)
	if err != nil {
		return tradingdomain.OrderBook{}, err
	}
	return tradingdomain.OrderBook{Instrument: instrument, Bids: bids, Asks: asks}, nil
}

func (t *GateTrader) SubmitProtection(ctx context.Context, intent tradingdomain.ProtectionIntent) (tradingdomain.OrderReport, error) {
	base := tradingdomain.OrderReport{ClientOrderID: intent.ClientOrderID, Instrument: intent.Instrument, Effect: tradingdomain.EffectProtect, PositionSide: intent.PositionSide, State: tradingdomain.OrderSubmitted, RequestedQuantity: intent.Quantity, Commission: tradingdomain.ZeroMoney("USDT")}
	symbol := t.convertSymbol(intent.Instrument.Symbol)
	multiplier, err := t.multipliers(ctx, intent.Instrument.Symbol)
	if err != nil {
		return base, err
	}
	contracts := intent.Quantity.Decimal().Div(multiplier).Truncate(0).IntPart()
	if contracts <= 0 {
		contracts = 1
	}
	if intent.PositionSide == tradingdomain.PositionLong {
		contracts = -contracts
	}
	rule := int32(1)
	if intent.Kind == tradingdomain.ProtectionTakeProfit {
		rule = 2
	}
	if intent.PositionSide == tradingdomain.PositionShort {
		if intent.Kind == tradingdomain.ProtectionStopLoss {
			rule = 2
		} else {
			rule = 1
		}
	}
	trigger := gateapi.FuturesPriceTriggeredOrder{
		Initial: gateapi.FuturesInitialOrder{Contract: symbol, Size: contracts, Price: "0", Tif: "ioc", ReduceOnly: true, Close: true},
		Trigger: gateapi.FuturesPriceTrigger{StrategyType: 0, PriceType: 0, Price: intent.TriggerPrice.Decimal().StringFixed(8), Rule: rule},
	}
	result, _, err := t.client.FuturesApi.CreatePriceTriggeredOrder(t.authContext(ctx), "usdt", trigger)
	if err != nil {
		return base, fmt.Errorf("failed to set Gate protection: %w", err)
	}
	base.VenueOrderID = strconv.FormatInt(result.Id, 10)
	base.State = tradingdomain.OrderOpen
	return base, nil
}

func (t *GateTrader) cancelTriggerOrdersContext(ctx context.Context, symbol string) error {
	symbol = t.convertSymbol(symbol)
	orders, _, err := t.client.FuturesApi.ListPriceTriggeredOrders(t.authContext(ctx), "usdt", "open", &gateapi.ListPriceTriggeredOrdersOpts{Contract: optional.NewString(symbol)})
	if err != nil {
		return err
	}
	for _, order := range orders {
		if _, _, err := t.client.FuturesApi.CancelPriceTriggeredOrder(t.authContext(ctx), "usdt", strconv.FormatInt(order.Id, 10)); err != nil {
			return fmt.Errorf("cancel trigger order %d: %w", order.Id, err)
		}
	}
	return nil
}

func (t *GateTrader) CancelOrders(ctx context.Context, request tradingdomain.CancelOrderRequest) error {
	symbol := t.convertSymbol(request.Instrument.Symbol)
	switch request.Scope {
	case tradingdomain.CancelSingle:
		_, _, err := t.client.FuturesApi.CancelFuturesOrder(t.authContext(ctx), "usdt", request.OrderID, nil)
		if err != nil {
			return fmt.Errorf("cancel Gate order %s: %w", request.OrderID, err)
		}
		return nil
	case tradingdomain.CancelAll:
		_, _, err := t.client.FuturesApi.CancelFuturesOrders(t.authContext(ctx), "usdt", symbol, nil)
		if err != nil && !strings.Contains(err.Error(), "ORDER_NOT_FOUND") {
			return fmt.Errorf("cancel Gate orders: %w", err)
		}
		if err := t.cancelTriggerOrdersContext(ctx, symbol); err != nil {
			return err
		}
		return nil
	case tradingdomain.CancelStopLoss, tradingdomain.CancelTakeProfit, tradingdomain.CancelAllProtection:
		return t.cancelTriggerOrdersContext(ctx, symbol)
	default:
		return fmt.Errorf("invalid cancel scope %q", request.Scope)
	}
}

func (t *GateTrader) ClosedPnL(ctx context.Context, query tradingdomain.ClosedPnLQuery) ([]tradingdomain.ClosedPnL, error) {
	limit := query.Limit
	if limit <= 0 || limit > 100 {
		limit = 100
	}
	closed, _, err := t.client.FuturesApi.ListPositionClose(t.authContext(ctx), "usdt", &gateapi.ListPositionCloseOpts{Limit: optional.NewInt32(int32(limit)), From: optional.NewInt64(query.Since.Unix())})
	if err != nil {
		return nil, fmt.Errorf("failed to get closed positions: %w", err)
	}
	records := make([]tradingdomain.ClosedPnL, 0, len(closed))
	for _, pos := range closed {
		instrument, err := tradingdomain.NewInstrumentID("gate", t.revertSymbol(pos.Contract))
		if err != nil {
			return nil, err
		}
		side, err := tradingdomain.ParsePositionSide(pos.Side)
		if err != nil {
			return nil, err
		}
		pnl, _ := decimalFromString(pos.Pnl)
		entry, exit := decimal.Zero, decimal.Zero
		if side == tradingdomain.PositionLong {
			entry, _ = decimalFromString(pos.LongPrice)
			exit, _ = decimalFromString(pos.ShortPrice)
		} else {
			entry, _ = decimalFromString(pos.ShortPrice)
			exit, _ = decimalFromString(pos.LongPrice)
		}
		records = append(records, tradingdomain.ClosedPnL{
			Instrument: instrument, PositionSide: side, EntryPrice: mustPrice(entry), ExitPrice: mustPrice(exit),
			RealizedPnL: tradingdomain.NewMoney(pnl, "USDT"), Commission: tradingdomain.ZeroMoney("USDT"),
			ClosedAt: time.Unix(int64(pos.Time), 0).UTC(), CloseType: "unknown",
		})
	}
	return records, nil
}

package trading

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/shopspring/decimal"
)

// Currency is an uppercase asset or settlement code such as USDT or USDC.
type Currency string

const CurrencyUnknown Currency = "UNKNOWN"

func ParseCurrency(value string) Currency {
	v := strings.ToUpper(strings.TrimSpace(value))
	if v == "" {
		return CurrencyUnknown
	}
	return Currency(v)
}

// Money is an exact decimal amount tagged with its currency. Exchange adapters
// populate the actual settlement currency; UNKNOWN is reserved for legacy
// snapshots whose source format did not expose one.
type Money struct {
	amount   decimal.Decimal
	currency Currency
}

func NewMoney(amount decimal.Decimal, currency Currency) Money {
	if currency == "" {
		currency = CurrencyUnknown
	}
	return Money{amount: amount, currency: currency}
}

func ZeroMoney(currency Currency) Money { return NewMoney(decimal.Zero, currency) }
func (m Money) Amount() decimal.Decimal { return m.amount }
func (m Money) Currency() Currency      { return m.currency }
func (m Money) String() string          { return m.amount.String() + " " + string(m.currency) }

func (m Money) Add(other Money) (Money, error) {
	if m.currency != other.currency {
		return Money{}, fmt.Errorf("cannot add %s and %s", m.currency, other.currency)
	}
	return NewMoney(m.amount.Add(other.amount), m.currency), nil
}

// Quantity is a non-negative base-asset amount. Sign is represented by
// PositionSide, not by a negative quantity.
type Quantity struct {
	value decimal.Decimal
}

func NewQuantity(value decimal.Decimal) (Quantity, error) {
	if value.IsNegative() {
		return Quantity{}, fmt.Errorf("quantity cannot be negative: %s", value)
	}
	return Quantity{value: value}, nil
}

func ZeroQuantity() Quantity                   { return Quantity{value: decimal.Zero} }
func (q Quantity) Decimal() decimal.Decimal    { return q.value }
func (q Quantity) IsZero() bool                { return q.value.IsZero() }
func (q Quantity) String() string              { return q.value.String() }
func (q Quantity) Add(other Quantity) Quantity { return Quantity{value: q.value.Add(other.value)} }
func (q Quantity) Sub(other Quantity) Quantity { return Quantity{value: q.value.Sub(other.value)} }

// Price is a non-negative quote-currency price. Missing optional prices use
// zero; callers decide whether zero is acceptable for the field.
type Price struct {
	value decimal.Decimal
}

func NewPrice(value decimal.Decimal) (Price, error) {
	if value.IsNegative() {
		return Price{}, fmt.Errorf("price cannot be negative: %s", value)
	}
	return Price{value: value}, nil
}

func ZeroPrice() Price                   { return Price{value: decimal.Zero} }
func (p Price) Decimal() decimal.Decimal { return p.value }
func (p Price) IsPositive() bool         { return p.value.IsPositive() }
func (p Price) String() string           { return p.value.String() }

// InstrumentID identifies the venue-local symbol used by execution. It keeps
// venue and symbol together so two exchanges cannot silently share state.
type InstrumentID struct {
	Venue  string
	Symbol string
}

func NewInstrumentID(venue, symbol string) (InstrumentID, error) {
	venue = strings.ToLower(strings.TrimSpace(venue))
	symbol = strings.TrimSpace(symbol)
	if venue == "" || symbol == "" {
		return InstrumentID{}, fmt.Errorf("instrument requires venue and symbol")
	}
	return InstrumentID{Venue: venue, Symbol: symbol}, nil
}

func (i InstrumentID) Key() string { return i.Venue + ":" + strings.ToUpper(i.Symbol) }

// AccountSnapshot is venue-observed account state. It is a snapshot, not an
// aggregate whose values should be edited in place.
type AccountSnapshot struct {
	Currency         Currency
	TotalEquity      decimal.Decimal
	WalletBalance    decimal.Decimal
	AvailableBalance decimal.Decimal
	UnrealizedPnL    decimal.Decimal
	MarginUsed       decimal.Decimal
	ObservedAt       time.Time
}

// PositionSnapshot is venue-observed exposure. Quantity is always positive;
// direction is explicit in Side.
type PositionSnapshot struct {
	Instrument       InstrumentID
	Side             PositionSide
	Quantity         Quantity
	EntryPrice       Price
	MarkPrice        Price
	Leverage         int
	UnrealizedPnL    Money
	LiquidationPrice Price
	MarginUsed       Money
	OpenedAt         time.Time
	ObservedAt       time.Time
}

// OrderSide is the exchange order instruction. It is deliberately separate
// from PositionSide.
type OrderSide string

const (
	OrderBuy  OrderSide = "BUY"
	OrderSell OrderSide = "SELL"
)

func (s OrderSide) Valid() bool { return s == OrderBuy || s == OrderSell }

type OrderEffect string

const (
	EffectOpen  OrderEffect = "open"
	EffectClose OrderEffect = "close"
)

type OrderType string

const (
	OrderTypeMarket           OrderType = "MARKET"
	OrderTypeLimit            OrderType = "LIMIT"
	OrderTypeStopMarket       OrderType = "STOP_MARKET"
	OrderTypeTakeProfitMarket OrderType = "TAKE_PROFIT_MARKET"
)

type TimeInForce string

const (
	TimeInForceIOC TimeInForce = "IOC"
	TimeInForceGTC TimeInForce = "GTC"
	TimeInForceFOK TimeInForce = "FOK"
)

// OrderIntent is the canonical instruction sent to an execution venue. It is
// immutable from the caller's perspective and carries an idempotency key.
type OrderIntent struct {
	ClientOrderID string
	Instrument    InstrumentID
	Effect        OrderEffect
	PositionSide  PositionSide
	Side          OrderSide
	Type          OrderType
	TimeInForce   TimeInForce
	Quantity      Quantity
	Leverage      int
	Price         Price
	TriggerPrice  Price
	ReduceOnly    bool
	PostOnly      bool
	CloseAll      bool
}

func NewMarketOpenIntent(venue, symbol, clientOrderID string, side PositionSide, quantity Quantity, leverage int) (OrderIntent, error) {
	instrument, err := NewInstrumentID(venue, symbol)
	if err != nil {
		return OrderIntent{}, err
	}
	if !side.Valid() || quantity.IsZero() || quantity.Decimal().IsNegative() || leverage <= 0 {
		return OrderIntent{}, fmt.Errorf("invalid market open intent")
	}
	orderSide := OrderBuy
	if side == PositionShort {
		orderSide = OrderSell
	}
	return OrderIntent{
		ClientOrderID: strings.TrimSpace(clientOrderID), Instrument: instrument,
		Effect: EffectOpen, PositionSide: side, Side: orderSide,
		Type: OrderTypeMarket, TimeInForce: TimeInForceIOC,
		Quantity: quantity, Leverage: leverage,
	}, nil
}

func NewMarketCloseIntent(venue, symbol, clientOrderID string, side PositionSide, quantity Quantity) (OrderIntent, error) {
	instrument, err := NewInstrumentID(venue, symbol)
	if err != nil {
		return OrderIntent{}, err
	}
	if !side.Valid() || quantity.Decimal().IsNegative() {
		return OrderIntent{}, fmt.Errorf("invalid market close intent")
	}
	orderSide := OrderSell
	if side == PositionShort {
		orderSide = OrderBuy
	}
	return OrderIntent{
		ClientOrderID: strings.TrimSpace(clientOrderID), Instrument: instrument,
		Effect: EffectClose, PositionSide: side, Side: orderSide,
		Type: OrderTypeMarket, TimeInForce: TimeInForceIOC,
		Quantity: quantity, ReduceOnly: true, CloseAll: quantity.IsZero(),
	}, nil
}

// OrderState is a total, venue-independent lifecycle. Unknown is an explicit
// state: a timeout or lost acknowledgement must not be mistaken for rejection.
type OrderState string

const (
	OrderUnknown             OrderState = "UNKNOWN"
	OrderPendingConfirmation OrderState = "PENDING_CONFIRMATION"
	OrderSubmitted           OrderState = "SUBMITTED"
	OrderOpen                OrderState = "OPEN"
	OrderPartiallyFilled     OrderState = "PARTIALLY_FILLED"
	OrderFilled              OrderState = "FILLED"
	OrderCanceled            OrderState = "CANCELED"
	OrderRejected            OrderState = "REJECTED"
	OrderExpired             OrderState = "EXPIRED"
)

func (s OrderState) String() string { return string(s) }

func ParseOrderState(value string) OrderState {
	v := strings.ToUpper(strings.TrimSpace(value))
	switch v {
	case "PENDING_CONFIRMATION", "PENDING", "SUBMITTED":
		return OrderPendingConfirmation
	case "NEW", "OPEN", "LIVE", "ACCEPTED":
		return OrderOpen
	case "PARTIALLY_FILLED", "PARTIAL_FILLED":
		return OrderPartiallyFilled
	case "FILLED", "CLOSED":
		return OrderFilled
	case "CANCELED", "CANCELLED":
		return OrderCanceled
	case "REJECTED":
		return OrderRejected
	case "EXPIRED":
		return OrderExpired
	default:
		return OrderUnknown
	}
}

func (s OrderState) IsTerminal() bool {
	switch s {
	case OrderFilled, OrderCanceled, OrderRejected, OrderExpired:
		return true
	default:
		return false
	}
}

// OrderReport is a cumulative order snapshot returned by submit/query. A
// partially filled terminal order can be FILLED or CANCELED/EXPIRED with a
// nonzero cumulative fill; consumers must inspect both State and FilledQuantity.
type OrderReport struct {
	VenueOrderID      string
	ClientOrderID     string
	ClientOrderIndex  int64
	Instrument        InstrumentID
	Effect            OrderEffect
	PositionSide      PositionSide
	Side              OrderSide
	State             OrderState
	RequestedQuantity Quantity
	FilledQuantity    Quantity
	AverageFillPrice  Price
	Commission        Money
	Reason            string
	ObservedAt        time.Time
}

func (r OrderReport) HasFill() bool    { return r.FilledQuantity.Decimal().IsPositive() }
func (r OrderReport) IsTerminal() bool { return r.State.IsTerminal() }
func (r OrderReport) HasVenueReference() bool {
	return strings.TrimSpace(r.VenueOrderID) != "" || strings.TrimSpace(r.ClientOrderID) != "" || r.ClientOrderIndex > 0
}

// Fill is an incremental execution. ExchangeTradeID is the idempotency key for
// persisting fills; cumulative quantities belong on OrderReport, not here.
type Fill struct {
	ExchangeTradeID string
	OrderID         string
	ClientOrderID   string
	Instrument      InstrumentID
	Side            OrderSide
	PositionSide    PositionSide
	Price           Price
	Quantity        Quantity
	QuoteQuantity   Money
	Commission      Money
	RealizedPnL     Money
	IsMaker         bool
	ExecutedAt      time.Time
}

// ExecutionVenue is the typed port used by the AI trading path. Existing
// exchange implementations are adapted behind it while their native SDK/map
// format remains private to the adapter.
type ExecutionVenue interface {
	AccountSnapshot(context.Context) (AccountSnapshot, error)
	Positions(context.Context) ([]PositionSnapshot, error)
	SubmitOrder(context.Context, OrderIntent) (OrderReport, error)
	Order(context.Context, InstrumentID, string) (OrderReport, error)
}

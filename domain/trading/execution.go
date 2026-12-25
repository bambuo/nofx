package trading

import (
	"crypto/sha256"
	"fmt"
	"strings"
	"time"

	"github.com/shopspring/decimal"
)

// Currency 是大写的资产或结算代码，例如 USDT、USDC。
type Currency string

const CurrencyUnknown Currency = "UNKNOWN"

func ParseCurrency(value string) Currency {
	v := strings.ToUpper(strings.TrimSpace(value))
	if v == "" {
		return CurrencyUnknown
	}
	return Currency(v)
}

// Money 是带有币种标记的精确十进制金额。交易所适配器负责填写实际结算币种；
// 旧格式快照未暴露币种时使用 UNKNOWN。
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
func (m Money) InexactFloat64() float64 { return m.amount.InexactFloat64() }

func (m Money) Add(other Money) (Money, error) {
	if m.currency != other.currency {
		return Money{}, fmt.Errorf("cannot add %s and %s", m.currency, other.currency)
	}
	return NewMoney(m.amount.Add(other.amount), m.currency), nil
}

// Quantity 是非负的基础资产数量，方向由 PositionSide 表示，不使用负数表示。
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

// Price 是非负的计价币价格。可选价格缺失时为零，由调用方判断该字段是否允许为零。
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

// InstrumentID 标识执行使用的交易所本地符号。场所与符号成对保存，
// 避免不同交易所的错误共享状态。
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

// IdempotencyKey 是提交订单时使用的稳定幂等键。交易所通常将其作为客户端订单号，
// 因此限制为不超过 32 个 ASCII 字母、数字、连字符或下划线，避免 OKX 等场所截断后碰撞。
type IdempotencyKey string

const MaxIdempotencyKeyLength = 32

func NewIdempotencyKey(value string) (IdempotencyKey, error) {
	value = strings.TrimSpace(value)
	if value == "" {
		return "", fmt.Errorf("idempotency key is required")
	}
	if len(value) > MaxIdempotencyKeyLength {
		return "", fmt.Errorf("idempotency key exceeds %d characters", MaxIdempotencyKeyLength)
	}
	for _, r := range value {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '-' || r == '_' {
			continue
		}
		return "", fmt.Errorf("idempotency key contains unsupported character %q", r)
	}
	return IdempotencyKey(value), nil
}

func (k IdempotencyKey) String() string { return string(k) }

// DeriveIdempotencyKey 根据稳定业务输入生成确定性键。哈希输入带长度前缀，
// 避免类似 ("ab", "c") 与 ("a", "bc") 的拼接歧义。
func DeriveIdempotencyKey(namespace string, parts ...string) IdempotencyKey {
	h := sha256.New()
	writePart := func(part string) {
		fmt.Fprintf(h, "%d:%s|", len(part), part)
	}
	writePart(namespace)
	for _, part := range parts {
		writePart(part)
	}
	sum := h.Sum(nil)
	prefix := "nfx"
	if namespace == "grid" {
		prefix = "grid"
	}
	return IdempotencyKey(fmt.Sprintf("%s-%x", prefix, sum[:12]))
}

// AccountSnapshot 是交易所观测到的账户状态，属于只读快照，不应被原地修改。
// 所有金额都携带相同结算币种，禁止把不同币种的数值直接相加。
type AccountSnapshot struct {
	Currency         Currency
	TotalEquity      Money
	WalletBalance    Money
	AvailableBalance Money
	UnrealizedPnL    Money
	MarginUsed       Money
	// MarginUsedKnown 表示交易所适配器提供了可用于强制风控的保证金数据。
	MarginUsedKnown bool
	ObservedAt      time.Time
}

// PositionSnapshot 是交易所观测到的仓位敞口。数量始终非负，方向由 Side 明确表示。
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

// OrderSide 是发送给交易所的订单方向，与表示仓位方向的 PositionSide 严格区分。
type OrderSide string

const (
	OrderBuy  OrderSide = "BUY"
	OrderSell OrderSide = "SELL"
)

func (s OrderSide) Valid() bool    { return s == OrderBuy || s == OrderSell }
func (s OrderSide) String() string { return string(s) }

type OrderEffect string

const (
	EffectOpen    OrderEffect = "open"
	EffectClose   OrderEffect = "close"
	EffectProtect OrderEffect = "protect"
	EffectSpot    OrderEffect = "spot"
)

func (e OrderEffect) String() string { return string(e) }

type OrderType string

const (
	OrderTypeMarket           OrderType = "MARKET"
	OrderTypeLimit            OrderType = "LIMIT"
	OrderTypeStopMarket       OrderType = "STOP_MARKET"
	OrderTypeTakeProfitMarket OrderType = "TAKE_PROFIT_MARKET"
)

func (t OrderType) String() string { return string(t) }

type TimeInForce string

const (
	TimeInForceIOC TimeInForce = "IOC"
	TimeInForceGTC TimeInForce = "GTC"
	TimeInForceFOK TimeInForce = "FOK"
)

func (t TimeInForce) String() string { return string(t) }

// OrderIntent 是发送到执行场所的规范指令，对调用方保持不可变，并携带幂等键。
type OrderIntent struct {
	ClientOrderID IdempotencyKey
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
	key, err := NewIdempotencyKey(clientOrderID)
	if err != nil {
		return OrderIntent{}, fmt.Errorf("invalid market open intent: %w", err)
	}
	orderSide := OrderBuy
	if side == PositionShort {
		orderSide = OrderSell
	}
	return OrderIntent{
		ClientOrderID: key, Instrument: instrument,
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
	key, err := NewIdempotencyKey(clientOrderID)
	if err != nil {
		return OrderIntent{}, fmt.Errorf("invalid market close intent: %w", err)
	}
	orderSide := OrderSell
	if side == PositionShort {
		orderSide = OrderBuy
	}
	return OrderIntent{
		ClientOrderID: key, Instrument: instrument,
		Effect: EffectClose, PositionSide: side, Side: orderSide,
		Type: OrderTypeMarket, TimeInForce: TimeInForceIOC,
		Quantity: quantity, ReduceOnly: true, CloseAll: quantity.IsZero(),
	}, nil
}

// OrderState 是与交易所无关的完整生命周期。UNKNOWN 是显式状态，
// 超时或丢失确认不能被误判为拒单。
type OrderState string

const (
	OrderUnknown             OrderState = "UNKNOWN"
	OrderPendingSubmission   OrderState = "PENDING_SUBMISSION"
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
	case "PENDING_SUBMISSION":
		return OrderPendingSubmission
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

// OrderReport 是提交或查询返回的累计订单快照。已有部分成交的终态订单可能处于
// FILLED、CANCELED 或 EXPIRED，并携带非零累计成交量；调用方必须同时检查 State 和 FilledQuantity。
type OrderReport struct {
	VenueOrderID      string
	ClientOrderID     IdempotencyKey
	ClientOrderIndex  int64
	Instrument        InstrumentID
	Effect            OrderEffect
	PositionSide      PositionSide
	Side              OrderSide
	State             OrderState
	RequestedQuantity Quantity
	FilledQuantity    Quantity
	AverageFillPrice  Price
	LimitPrice        Price
	Commission        Money
	Reason            string
	ObservedAt        time.Time
}

func (r OrderReport) HasFill() bool    { return r.FilledQuantity.Decimal().IsPositive() }
func (r OrderReport) IsTerminal() bool { return r.State.IsTerminal() }
func (r OrderReport) HasVenueReference() bool {
	return strings.TrimSpace(r.VenueOrderID) != "" || strings.TrimSpace(string(r.ClientOrderID)) != "" || r.ClientOrderIndex > 0
}

// Fill 是一次增量成交。ExchangeTradeID 是成交落库的幂等键；
// 累计成交量属于 OrderReport，不属于 Fill。
type Fill struct {
	ExchangeTradeID string
	OrderID         string
	ClientOrderID   IdempotencyKey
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

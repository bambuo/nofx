package trading

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
)

// Capability 标识可独立声明的交易能力，用于错误分类和诊断。
type Capability string

const (
	CapabilityAccountSnapshot     Capability = "account_snapshot"
	CapabilityDerivativePositions Capability = "derivative_positions"
	CapabilitySpotBalances        Capability = "spot_balances"
	CapabilityMarketQuote         Capability = "market_quote"
	CapabilityDerivativeOrder     Capability = "derivative_order"
	CapabilitySpotOrder           Capability = "spot_order"
	CapabilityOrderResolution     Capability = "order_resolution"
	CapabilityOpenOrders          Capability = "open_orders"
	CapabilityOrderCancellation   Capability = "order_cancellation"
	CapabilityProtection          Capability = "protection"
	CapabilityContractSettings    Capability = "contract_settings"
	CapabilityLeverageSettings    Capability = "leverage_settings"
	CapabilityOpenMarginReview    Capability = "open_margin_review"
	CapabilityOrderBook           Capability = "order_book"
	CapabilityTradeHistory        Capability = "trade_history"
	CapabilityOrderSync           Capability = "order_sync"
	CapabilityInstruments         Capability = "instruments"
)

var (
	ErrUnsupportedCapability = errors.New("trading capability is not supported")
	ErrCapabilityUnavailable = errors.New("trading capability data is unavailable")
)

// CapabilityError 区分静态不支持与当前无法取得可信数据，适配器内部错误仍可通过 errors.Is 判断。
type CapabilityError struct {
	Venue       string
	Capability  Capability
	Reason      string
	Cause       error
	unavailable bool
}

func (e *CapabilityError) Error() string {
	parts := make([]string, 0, 3)
	if e.Venue != "" {
		parts = append(parts, e.Venue)
	}
	parts = append(parts, string(e.Capability))
	if e.Reason != "" {
		parts = append(parts, e.Reason)
	} else if e.unavailable {
		parts = append(parts, ErrCapabilityUnavailable.Error())
	} else {
		parts = append(parts, ErrUnsupportedCapability.Error())
	}
	return strings.Join(parts, ": ")
}

func (e *CapabilityError) Unwrap() []error {
	if e.unavailable {
		if e.Cause != nil {
			return []error{ErrCapabilityUnavailable, e.Cause}
		}
		return []error{ErrCapabilityUnavailable}
	}
	if e.Cause != nil {
		return []error{ErrUnsupportedCapability, e.Cause}
	}
	return []error{ErrUnsupportedCapability}
}

// UnsupportedCapability 表示该场所或账户模式不提供所请求的能力。
func UnsupportedCapability(venue string, capability Capability, reason string) error {
	return &CapabilityError{Venue: venue, Capability: capability, Reason: reason}
}

// CapabilityUnavailable 表示能力存在，但当前不能取得满足契约的数据或确认结果。
func CapabilityUnavailable(venue string, capability Capability, reason string, cause error) error {
	return &CapabilityError{Venue: venue, Capability: capability, Reason: reason, Cause: cause, unavailable: true}
}

// AccountReader 提供用于展示、探测和一般风控输入的账户视图。
// 强制执行最大保证金利用率必须使用 OpenMarginReviewer。
type AccountReader interface {
	AccountSnapshot(context.Context) (AccountSnapshot, error)
}

// DerivativePositionReader 只返回合约仓位。现货持有量使用 SpotBalanceReader。
type DerivativePositionReader interface {
	Positions(context.Context) ([]PositionSnapshot, error)
}

// SpotBalance 是现货账户中的一种资产，可用数量和冻结数量分别保存。
type SpotBalance struct {
	Asset      Currency
	Available  Quantity
	Held       Quantity
	ObservedAt time.Time
}

type SpotBalanceReader interface {
	SpotBalances(context.Context) ([]SpotBalance, error)
}

type MarketQuoteReader interface {
	MarketPrice(context.Context, InstrumentID) (Price, error)
}

type DerivativeOrderExecutor interface {
	SubmitOrder(context.Context, OrderIntent) (OrderReport, error)
}

// OrderCapabilities 描述执行器支持的订单类型和仓位效果。时间有效期及账户模式
// 仍须结合具体请求由适配器校验。
type OrderCapabilities struct {
	OrderTypes []OrderType
	Effects    []OrderEffect
}

func (c OrderCapabilities) Supports(orderType OrderType, effect OrderEffect) bool {
	return slices.Contains(c.OrderTypes, orderType) && slices.Contains(c.Effects, effect)
}

// Validate 检查合约订单组合，并返回可识别的能力错误。
func (c OrderCapabilities) Validate(intent OrderIntent) error {
	if c.Supports(intent.Type, intent.Effect) {
		return nil
	}
	return UnsupportedCapability(intent.Instrument.Venue, CapabilityDerivativeOrder, fmt.Sprintf("order %s %s is not supported", intent.Type, intent.Effect))
}

// OrderCapabilityReporter 让组装层在启动工作流前校验所需订单组合。
// 合约执行器和现货执行器分别报告各自支持的组合。
type OrderCapabilityReporter interface {
	OrderCapabilities(context.Context, InstrumentID) (OrderCapabilities, error)
}

// SpotOrderIntent 表达现货买卖，不携带杠杆、仓位方向或只减仓字段。
type SpotOrderIntent struct {
	ClientOrderID IdempotencyKey
	Instrument    InstrumentID
	Side          OrderSide
	Type          OrderType
	TimeInForce   TimeInForce
	Quantity      Quantity
	Price         Price
	// QuoteAmount 用于按计价币金额买入的现货市价单。
	QuoteAmount Money
}

func NewSpotMarketSellIntent(venue, symbol, clientOrderID string, quantity Quantity) (SpotOrderIntent, error) {
	instrument, err := NewInstrumentID(venue, symbol)
	if err != nil {
		return SpotOrderIntent{}, err
	}
	key, err := NewIdempotencyKey(clientOrderID)
	if err != nil {
		return SpotOrderIntent{}, fmt.Errorf("invalid spot market sell intent: %w", err)
	}
	if quantity.IsZero() {
		return SpotOrderIntent{}, fmt.Errorf("spot market sell requires positive quantity")
	}
	return SpotOrderIntent{ClientOrderID: key, Instrument: instrument, Side: OrderSell, Type: OrderTypeMarket, Quantity: quantity}, nil
}

func NewSpotMarketBuyIntent(venue, symbol, clientOrderID string, quoteAmount Money) (SpotOrderIntent, error) {
	instrument, err := NewInstrumentID(venue, symbol)
	if err != nil {
		return SpotOrderIntent{}, err
	}
	key, err := NewIdempotencyKey(clientOrderID)
	if err != nil {
		return SpotOrderIntent{}, fmt.Errorf("invalid spot market buy intent: %w", err)
	}
	if quoteAmount.Currency() == CurrencyUnknown || !quoteAmount.Amount().IsPositive() {
		return SpotOrderIntent{}, fmt.Errorf("spot market buy requires positive quote amount with a currency")
	}
	return SpotOrderIntent{ClientOrderID: key, Instrument: instrument, Side: OrderBuy, Type: OrderTypeMarket, QuoteAmount: quoteAmount}, nil
}

func NewSpotLimitIntent(venue, symbol, clientOrderID string, side OrderSide, quantity Quantity, price Price) (SpotOrderIntent, error) {
	instrument, err := NewInstrumentID(venue, symbol)
	if err != nil {
		return SpotOrderIntent{}, err
	}
	key, err := NewIdempotencyKey(clientOrderID)
	if err != nil {
		return SpotOrderIntent{}, fmt.Errorf("invalid spot order intent: %w", err)
	}
	if !side.Valid() || quantity.IsZero() || !price.IsPositive() {
		return SpotOrderIntent{}, fmt.Errorf("spot limit order requires valid side, positive quantity and price")
	}
	return SpotOrderIntent{ClientOrderID: key, Instrument: instrument, Side: side, Type: OrderTypeLimit, TimeInForce: TimeInForceGTC, Quantity: quantity, Price: price}, nil
}

type SpotOrderExecutor interface {
	SubmitSpotOrder(context.Context, SpotOrderIntent) (OrderReport, error)
}

// OrderReference 保存交易所实际返回且能够用于后续查询的订单引用。
// 不同场所使用订单号或客户端数字索引，由适配器决定自己支持哪一种。
type OrderReference struct {
	VenueOrderID     string
	ClientOrderIndex int64
	ClientOrderID    IdempotencyKey
}

func NewVenueOrderReference(orderID string) (OrderReference, error) {
	value := strings.TrimSpace(orderID)
	if value == "" {
		return OrderReference{}, fmt.Errorf("venue order ID is required")
	}
	return OrderReference{VenueOrderID: value}, nil
}

func NewClientIndexReference(index int64) (OrderReference, error) {
	if index <= 0 {
		return OrderReference{}, fmt.Errorf("client order index must be positive")
	}
	return OrderReference{ClientOrderIndex: index}, nil
}

func NewClientOrderReference(clientOrderID string) (OrderReference, error) {
	key, err := NewIdempotencyKey(clientOrderID)
	if err != nil {
		return OrderReference{}, err
	}
	return OrderReference{ClientOrderID: key}, nil
}

func (r OrderReference) Validate() error {
	if strings.TrimSpace(r.VenueOrderID) == "" && r.ClientOrderIndex <= 0 && r.ClientOrderID == "" {
		return fmt.Errorf("order reference requires a venue order ID, positive client order index or client order ID")
	}
	return nil
}

func OrderReferenceFromReport(report OrderReport) OrderReference {
	return OrderReference{VenueOrderID: strings.TrimSpace(report.VenueOrderID), ClientOrderIndex: report.ClientOrderIndex, ClientOrderID: report.ClientOrderID}
}

// OrderResolver 按适配器产生的订单引用查询交易所回执。
type OrderResolver interface {
	ResolveOrder(context.Context, InstrumentID, OrderReference) (OrderReport, error)
}

type OpenOrderReader interface {
	OpenOrders(context.Context, InstrumentID) ([]RestingOrder, error)
}

// OrderCanceler 撤销普通订单。保护订单的撤销归 ProtectionManager。
type OrderCanceler interface {
	CancelOrders(context.Context, CancelOrderRequest) error
}

// ProtectionManager 是交易场所侧保护性条件单能力。调用前应检查适配器是否实现本接口。
type ProtectionManager interface {
	SubmitProtection(context.Context, ProtectionIntent) (OrderReport, error)
	CancelProtection(context.Context, ProtectionCancelRequest) error
}

type ProtectionCancelRequest struct {
	Instrument InstrumentID
	Kind       ProtectionKind
}

func NewProtectionCancelRequest(instrument InstrumentID, kind ProtectionKind) (ProtectionCancelRequest, error) {
	if instrument.Venue == "" || strings.TrimSpace(instrument.Symbol) == "" {
		return ProtectionCancelRequest{}, fmt.Errorf("protection cancellation requires an instrument")
	}
	if kind != "" && kind != ProtectionStopLoss && kind != ProtectionTakeProfit {
		return ProtectionCancelRequest{}, fmt.Errorf("invalid protection kind %q", kind)
	}
	return ProtectionCancelRequest{Instrument: instrument, Kind: kind}, nil
}

// CancelOrderRequest 转换为传统撤销范围，供适配器复用已有请求编码。
func (r ProtectionCancelRequest) CancelOrderRequest() CancelOrderRequest {
	scope := CancelAllProtection
	if r.Kind == ProtectionStopLoss {
		scope = CancelStopLoss
	} else if r.Kind == ProtectionTakeProfit {
		scope = CancelTakeProfit
	}
	return CancelOrderRequest{Scope: scope, Instrument: r.Instrument}
}

// ContractSettings 描述对指定产品期望生效的合约设置。零值字段表示不修改该项。
type ContractSettings struct {
	Leverage   int
	MarginMode MarginMode
}

func (s ContractSettings) Validate() error {
	if s.Leverage < 0 {
		return fmt.Errorf("leverage cannot be negative")
	}
	if s.MarginMode != "" && s.MarginMode != MarginCross && s.MarginMode != MarginIsolated {
		return fmt.Errorf("invalid margin mode %q", s.MarginMode)
	}
	if s.Leverage == 0 && s.MarginMode == "" {
		return fmt.Errorf("contract settings require leverage or margin mode")
	}
	return nil
}

// ContractSettingsWriter 将杠杆和模式作为同一目标提交，成功后两项请求设置均已生效。
// 交易所将两者绑定在同一次写入时，只实现本接口。
type ContractSettingsWriter interface {
	ApplyContractSettings(context.Context, InstrumentID, ContractSettings) error
}

// LeverageConfigurator 仅用于交易所确实能独立设置杠杆的场景。
type LeverageConfigurator interface {
	SetLeverage(context.Context, InstrumentID, int) error
}

// OpenMarginBasis 是通过 OpenMarginReviewer 取得的、用于强制开仓风控的核算数据。
type OpenMarginBasis struct {
	TotalEquity      Money
	MarginUsed       Money
	AvailableBalance Money
	ObservedAt       time.Time
}

func NewOpenMarginBasis(snapshot AccountSnapshot) (OpenMarginBasis, error) {
	if !snapshot.MarginUsedKnown || !snapshot.TotalEquity.Amount().IsPositive() {
		return OpenMarginBasis{}, CapabilityUnavailable("", CapabilityOpenMarginReview, "account snapshot does not provide reliable equity and margin", nil)
	}
	if snapshot.TotalEquity.Currency() == CurrencyUnknown || snapshot.TotalEquity.Currency() != snapshot.MarginUsed.Currency() {
		return OpenMarginBasis{}, CapabilityUnavailable("", CapabilityOpenMarginReview, "equity and used margin currencies are missing or differ", nil)
	}
	if snapshot.MarginUsed.Amount().IsNegative() || snapshot.AvailableBalance.Amount().IsNegative() {
		return OpenMarginBasis{}, CapabilityUnavailable("", CapabilityOpenMarginReview, "used margin or available balance is negative", nil)
	}
	return OpenMarginBasis{TotalEquity: snapshot.TotalEquity, MarginUsed: snapshot.MarginUsed, AvailableBalance: snapshot.AvailableBalance, ObservedAt: snapshot.ObservedAt}, nil
}

// OpenMarginReviewer 在提交开仓前读取同一保证金口径的新鲜数据。
// 支持的产品、保证金模式和账户类型由具体适配器判断，不满足时返回 CapabilityError。
type OpenMarginReviewer interface {
	ReviewOpenMargin(context.Context, InstrumentID, MarginMode) (OpenMarginBasis, error)
}

type OrderBookReader interface {
	OrderBook(context.Context, InstrumentID, int) (OrderBook, error)
}

type TradeHistoryReader interface {
	ClosedPnL(context.Context, ClosedPnLQuery) ([]ClosedPnL, error)
}

// SpotTradeQuery 查询现货成交。时间范围和 Limit 使用官方接口允许的范围。
type SpotTradeQuery struct {
	Instrument    InstrumentID
	OrderID       string
	ClientOrderID IdempotencyKey
	StartTime     time.Time
	EndTime       time.Time
	Limit         int
}

// SpotTrade 是交易所确认的现货成交，不代表仓位已实现盈亏。
type SpotTrade struct {
	TradeID       string
	OrderID       string
	ClientOrderID IdempotencyKey
	Instrument    InstrumentID
	Side          OrderSide
	Price         Price
	Quantity      Quantity
	QuoteQuantity Money
	Commission    Money
	IsMaker       bool
	ExecutedAt    time.Time
}

// SpotTradeHistoryReader 是现货成交历史能力，需要场所提供相应的只读凭证。
type SpotTradeHistoryReader interface {
	SpotTrades(context.Context, SpotTradeQuery) ([]SpotTrade, error)
}

// DerivativeVenue 是自动合约交易需要的完整核心角色。可选保护单、合约设置
// 和强制保证金校验由独立接口声明。
type DerivativeVenue interface {
	AccountReader
	DerivativePositionReader
	MarketQuoteReader
	DerivativeOrderExecutor
	OrderCapabilityReporter
	OrderResolver
	OpenOrderReader
	OrderCanceler
}

// SpotVenue 是现货查询和交易角色，不要求杠杆、仓位或保护单能力。
type SpotVenue interface {
	AccountReader
	SpotBalanceReader
	MarketQuoteReader
	SpotOrderExecutor
	OrderCapabilityReporter
	OrderResolver
	OpenOrderReader
	OrderCanceler
}

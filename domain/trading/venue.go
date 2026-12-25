package trading

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/shopspring/decimal"
)

// ErrProtectionUnsupported 标记交易所不支持交易所侧保护性条件单。
var ErrProtectionUnsupported = errors.New("exchange does not support protective orders")

// MarginMode 是保证金模式，替代跨层传递的 bool 开关。
type MarginMode string

const (
	MarginCross    MarginMode = "cross"
	MarginIsolated MarginMode = "isolated"
)

func ParseMarginMode(value string) (MarginMode, error) {
	switch strings.ToLower(strings.TrimSpace(value)) {
	case "cross", "crossed", "full":
		return MarginCross, nil
	case "isolated", "isolate":
		return MarginIsolated, nil
	default:
		return "", fmt.Errorf("invalid margin mode %q", value)
	}
}

func (m MarginMode) IsCross() bool { return m == MarginCross }

type ProtectionKind string

const (
	ProtectionStopLoss   ProtectionKind = "STOP_LOSS"
	ProtectionTakeProfit ProtectionKind = "TAKE_PROFIT"
)

// ProtectionIntent 是保护性条件单的规范指令。数量必须来自实际成交，不能预填未成交部分。
type ProtectionIntent struct {
	ClientOrderID IdempotencyKey
	Instrument    InstrumentID
	Kind          ProtectionKind
	PositionSide  PositionSide
	Quantity      Quantity
	TriggerPrice  Price
	ReduceOnly    bool
}

func NewProtectionIntent(venue, symbol, clientOrderID string, side PositionSide, kind ProtectionKind, quantity Quantity, trigger Price) (ProtectionIntent, error) {
	instrument, err := NewInstrumentID(venue, symbol)
	if err != nil {
		return ProtectionIntent{}, err
	}
	key, err := NewIdempotencyKey(clientOrderID)
	if err != nil {
		return ProtectionIntent{}, fmt.Errorf("invalid protection intent: %w", err)
	}
	if !side.Valid() {
		return ProtectionIntent{}, fmt.Errorf("invalid protection position side: %q", side)
	}
	if kind != ProtectionStopLoss && kind != ProtectionTakeProfit {
		return ProtectionIntent{}, fmt.Errorf("invalid protection kind: %q", kind)
	}
	if quantity.IsZero() || quantity.Decimal().IsNegative() {
		return ProtectionIntent{}, fmt.Errorf("protection quantity must be greater than zero")
	}
	if !trigger.IsPositive() {
		return ProtectionIntent{}, fmt.Errorf("protection trigger price must be greater than zero")
	}
	return ProtectionIntent{
		ClientOrderID: key, Instrument: instrument, Kind: kind, PositionSide: side,
		Quantity: quantity, TriggerPrice: trigger, ReduceOnly: true,
	}, nil
}

type CancelScope string

const (
	CancelSingle        CancelScope = "single"
	CancelAll           CancelScope = "all"
	CancelStopLoss      CancelScope = "stop_loss"
	CancelTakeProfit    CancelScope = "take_profit"
	CancelAllProtection CancelScope = "protection"
)

type CancelOrderRequest struct {
	Scope      CancelScope
	Instrument InstrumentID
	OrderID    string
}

func NewCancelOrderRequest(scope CancelScope, instrument InstrumentID, orderID string) (CancelOrderRequest, error) {
	if instrument.Venue == "" || strings.TrimSpace(instrument.Symbol) == "" {
		return CancelOrderRequest{}, fmt.Errorf("cancel request requires an instrument")
	}
	if scope == CancelSingle && strings.TrimSpace(orderID) == "" {
		return CancelOrderRequest{}, fmt.Errorf("single order cancellation requires an order ID")
	}
	switch scope {
	case CancelSingle, CancelAll, CancelStopLoss, CancelTakeProfit, CancelAllProtection:
	default:
		return CancelOrderRequest{}, fmt.Errorf("invalid cancel scope %q", scope)
	}
	return CancelOrderRequest{Scope: scope, Instrument: instrument, OrderID: strings.TrimSpace(orderID)}, nil
}

// RestingOrder 是交易所当前挂单的规范化视图。
type RestingOrder struct {
	OrderID       string
	ClientOrderID IdempotencyKey
	Instrument    InstrumentID
	Side          OrderSide
	PositionSide  PositionSide
	Type          OrderType
	Price         Price
	TriggerPrice  Price
	Quantity      Quantity
	State         OrderState
}

// PriceLevel 是订单簿中的一档报价。
type PriceLevel struct {
	Price    Price
	Quantity Quantity
}

type OrderBook struct {
	Instrument InstrumentID
	Bids       []PriceLevel
	Asks       []PriceLevel
}

// ClosedPnL 是交易所确认的已实现盈亏记录。金额携带结算币种，数量与价格保持十进制。
type ClosedPnL struct {
	Instrument   InstrumentID
	PositionSide PositionSide
	EntryPrice   Price
	ExitPrice    Price
	Quantity     Quantity
	RealizedPnL  Money
	Commission   Money
	Leverage     int
	OpenedAt     time.Time
	ClosedAt     time.Time
	OrderID      string
	CloseType    string
}

type ClosedPnLQuery struct {
	Since time.Time
	Limit int
}

// FormattedQuantity 保留交易所规则格式化后的精确文本与数值。
type FormattedQuantity struct {
	Text  string
	Value decimal.Decimal
}

// ExecutionVenue 是交易核心访问交易所的全部类型化端口。原生 SDK、字符串状态和
// map 载荷只能存在于适配器内部；调用方可依赖的账户、仓位、订单、精度及回执均使用
// 本包的规范模型。所有方法都接受 context，允许交易循环和同步循环及时取消并等待。
type ExecutionVenue interface {
	AccountSnapshot(context.Context) (AccountSnapshot, error)
	Positions(context.Context) ([]PositionSnapshot, error)
	MarketPrice(context.Context, InstrumentID) (Price, error)
	SetLeverage(context.Context, InstrumentID, int) error
	SetMarginMode(context.Context, InstrumentID, MarginMode) error
	FormatQuantity(context.Context, InstrumentID, Quantity) (FormattedQuantity, error)
	SubmitOrder(context.Context, OrderIntent) (OrderReport, error)
	Order(context.Context, InstrumentID, string) (OrderReport, error)
	OrderByClientIndex(context.Context, InstrumentID, int64) (OrderReport, error)
	OpenOrders(context.Context, InstrumentID) ([]RestingOrder, error)
	SubmitProtection(context.Context, ProtectionIntent) (OrderReport, error)
	CancelOrders(context.Context, CancelOrderRequest) error
	OrderBook(context.Context, InstrumentID, int) (OrderBook, error)
	ClosedPnL(context.Context, ClosedPnLQuery) ([]ClosedPnL, error)
}

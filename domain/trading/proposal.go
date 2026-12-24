// Package trading contains canonical trading semantics that are independent of
// LLM wire formats, exchange SDKs and persistence models.
package trading

import (
	"fmt"
	"math"
	"strings"
)

// Action is the stable serialized name used at prompt, API and audit
// boundaries. Domain execution switches on concrete proposal types instead of
// branching on these strings.
type Action string

const (
	ActionOpenLong   Action = "open_long"
	ActionOpenShort  Action = "open_short"
	ActionCloseLong  Action = "close_long"
	ActionCloseShort Action = "close_short"
	ActionHold       Action = "hold"
	ActionWait       Action = "wait"
)

func (a Action) String() string { return string(a) }

func (a Action) IsOpen() bool {
	return a == ActionOpenLong || a == ActionOpenShort
}

func (a Action) IsClose() bool {
	return a == ActionCloseLong || a == ActionCloseShort
}

func ParseAction(value string) (Action, error) {
	a := Action(strings.ToLower(strings.TrimSpace(value)))
	if !a.IsOpen() && !a.IsClose() && a != ActionHold && a != ActionWait {
		return "", fmt.Errorf("invalid action: %s", value)
	}
	return a, nil
}

// PositionSide describes exposure direction. It is deliberately distinct from
// order side (BUY/SELL), which belongs to an exchange order instruction.
type PositionSide string

const (
	PositionLong  PositionSide = "long"
	PositionShort PositionSide = "short"
)

func (s PositionSide) Valid() bool {
	return s == PositionLong || s == PositionShort
}

func (s PositionSide) String() string { return string(s) }

// Proposal is the sealed set of executable AI trading intents. The unexported
// method prevents unrelated packages from adding unknown variants.
type Proposal interface {
	Action() Action
	Symbol() string
	Confidence() int
	Reasoning() string
	proposal()
}

// OpenPositionInput is the protocol-neutral input used to construct an entry
// proposal. Constructors reject invalid combinations before execution sees it.
type OpenPositionInput struct {
	Symbol      string
	Side        PositionSide
	Leverage    int
	NotionalUSD float64
	StopLoss    float64
	TakeProfit  float64
	Confidence  int
	Reasoning   string
}

// OpenPosition is a validated request to establish or add directional
// exposure with an explicit risk boundary.
type OpenPosition struct {
	symbol      string
	side        PositionSide
	leverage    int
	notionalUSD float64
	stopLoss    float64
	takeProfit  float64
	confidence  int
	reasoning   string
}

func NewOpenPosition(in OpenPositionInput) (OpenPosition, error) {
	symbol := strings.TrimSpace(in.Symbol)
	if symbol == "" || strings.EqualFold(symbol, "ALL") {
		return OpenPosition{}, fmt.Errorf("open position requires a concrete symbol")
	}
	if !in.Side.Valid() {
		return OpenPosition{}, fmt.Errorf("invalid position side: %s", in.Side)
	}
	if in.Leverage <= 0 {
		return OpenPosition{}, fmt.Errorf("leverage must be greater than 0: %d", in.Leverage)
	}
	if !positiveFinite(in.NotionalUSD) {
		return OpenPosition{}, fmt.Errorf("position size must be greater than 0: %.2f", in.NotionalUSD)
	}
	if !positiveFinite(in.StopLoss) || !positiveFinite(in.TakeProfit) {
		return OpenPosition{}, fmt.Errorf("stop loss and take profit must be greater than 0")
	}
	if in.Side == PositionLong && in.StopLoss >= in.TakeProfit {
		return OpenPosition{}, fmt.Errorf("for long positions, stop loss price must be less than take profit price")
	}
	if in.Side == PositionShort && in.StopLoss <= in.TakeProfit {
		return OpenPosition{}, fmt.Errorf("for short positions, stop loss price must be greater than take profit price")
	}
	if in.Confidence < 0 || in.Confidence > 100 {
		return OpenPosition{}, fmt.Errorf("confidence must be between 0 and 100: %d", in.Confidence)
	}
	return OpenPosition{
		symbol: symbol, side: in.Side, leverage: in.Leverage, notionalUSD: in.NotionalUSD,
		stopLoss: in.StopLoss, takeProfit: in.TakeProfit, confidence: in.Confidence,
		reasoning: strings.TrimSpace(in.Reasoning),
	}, nil
}

func (p OpenPosition) Action() Action {
	if p.side == PositionShort {
		return ActionOpenShort
	}
	return ActionOpenLong
}

func (p OpenPosition) Symbol() string       { return p.symbol }
func (p OpenPosition) Side() PositionSide   { return p.side }
func (p OpenPosition) Leverage() int        { return p.leverage }
func (p OpenPosition) NotionalUSD() float64 { return p.notionalUSD }
func (p OpenPosition) StopLoss() float64    { return p.stopLoss }
func (p OpenPosition) TakeProfit() float64  { return p.takeProfit }
func (p OpenPosition) Confidence() int      { return p.confidence }
func (p OpenPosition) Reasoning() string    { return p.reasoning }
func (OpenPosition) proposal()              {}

func (p OpenPosition) WithSymbol(symbol string) OpenPosition {
	p.symbol = strings.TrimSpace(symbol)
	return p
}

// WithSizing returns a policy-adjusted copy. It is intentionally the only
// way execution sizing changes a proposal after construction.
func (p OpenPosition) WithSizing(leverage int, notionalUSD float64) OpenPosition {
	p.leverage = leverage
	p.notionalUSD = notionalUSD
	return p
}

type ClosePositionInput struct {
	Symbol     string
	Side       PositionSide
	Confidence int
	Reasoning  string
}

// ClosePosition requests closing all exposure in one instrument and direction.
// Quantity is deliberately absent: the authoritative position amount comes
// from the exchange/local ledger at execution time.
type ClosePosition struct {
	symbol     string
	side       PositionSide
	confidence int
	reasoning  string
}

func NewClosePosition(in ClosePositionInput) (ClosePosition, error) {
	symbol := strings.TrimSpace(in.Symbol)
	if symbol == "" || strings.EqualFold(symbol, "ALL") {
		return ClosePosition{}, fmt.Errorf("close position requires a concrete symbol")
	}
	if !in.Side.Valid() {
		return ClosePosition{}, fmt.Errorf("invalid position side: %s", in.Side)
	}
	if in.Confidence < 0 || in.Confidence > 100 {
		return ClosePosition{}, fmt.Errorf("confidence must be between 0 and 100: %d", in.Confidence)
	}
	return ClosePosition{symbol: symbol, side: in.Side, confidence: in.Confidence, reasoning: strings.TrimSpace(in.Reasoning)}, nil
}

func (p ClosePosition) Action() Action {
	if p.side == PositionShort {
		return ActionCloseShort
	}
	return ActionCloseLong
}

func (p ClosePosition) Symbol() string     { return p.symbol }
func (p ClosePosition) Side() PositionSide { return p.side }
func (p ClosePosition) Confidence() int    { return p.confidence }
func (p ClosePosition) Reasoning() string  { return p.reasoning }
func (ClosePosition) proposal()            {}

func (p ClosePosition) WithSymbol(symbol string) ClosePosition {
	p.symbol = strings.TrimSpace(symbol)
	return p
}

type HoldInput struct {
	Symbol     string
	Wait       bool
	Confidence int
	Reasoning  string
}

// Hold is a non-executable observation. Wait remains distinct in the wire/audit
// contract, while both have no order effect.
type Hold struct {
	symbol     string
	wait       bool
	confidence int
	reasoning  string
}

func NewHold(in HoldInput) (Hold, error) {
	symbol := strings.TrimSpace(in.Symbol)
	if symbol == "" {
		return Hold{}, fmt.Errorf("hold/wait requires a symbol or ALL")
	}
	if in.Confidence < 0 || in.Confidence > 100 {
		return Hold{}, fmt.Errorf("confidence must be between 0 and 100: %d", in.Confidence)
	}
	return Hold{symbol: symbol, wait: in.Wait, confidence: in.Confidence, reasoning: strings.TrimSpace(in.Reasoning)}, nil
}

func (p Hold) Action() Action {
	if p.wait {
		return ActionWait
	}
	return ActionHold
}

func (p Hold) Symbol() string    { return p.symbol }
func (p Hold) Confidence() int   { return p.confidence }
func (p Hold) Reasoning() string { return p.reasoning }
func (Hold) proposal()           {}

func (p Hold) WithSymbol(symbol string) Hold {
	p.symbol = strings.TrimSpace(symbol)
	return p
}

// RewriteSymbol canonicalizes a proposal symbol after strategy-universe
// resolution without converting it back through a map or wire DTO.
func RewriteSymbol(p Proposal, symbol string) Proposal {
	switch v := p.(type) {
	case OpenPosition:
		return v.WithSymbol(symbol)
	case ClosePosition:
		return v.WithSymbol(symbol)
	case Hold:
		return v.WithSymbol(symbol)
	default:
		return p
	}
}

func positiveFinite(v float64) bool {
	return v > 0 && !math.IsNaN(v) && !math.IsInf(v, 0)
}

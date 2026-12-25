// trading 包包含独立于大模型协议格式、交易所 SDK 和持久化模型的规范交易语义。
package trading

import (
	"fmt"
	"math"
	"strings"
)

// Action 是提示词、API 与审计边界使用的稳定序列化名称。
// 领域执行按具体提议类型分派，不再根据这些字符串分支。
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

// PositionSide 描述仓位敞口方向，与属于交易所订单指令的 BUY/SELL 严格区分。
type PositionSide string

const (
	PositionLong  PositionSide = "long"
	PositionShort PositionSide = "short"
)

func (s PositionSide) Valid() bool {
	return s == PositionLong || s == PositionShort
}

func (s PositionSide) String() string { return string(s) }

func ParsePositionSide(value string) (PositionSide, error) {
	switch strings.ToLower(strings.TrimSpace(value)) {
	case "long", "buy", "open_long":
		return PositionLong, nil
	case "short", "sell", "open_short":
		return PositionShort, nil
	default:
		return "", fmt.Errorf("invalid position side %q", value)
	}
}

// Proposal 是封闭的可执行 AI 交易意图集合，未导出方法可防止外部包添加未知变体。
type Proposal interface {
	Action() Action
	Symbol() string
	Confidence() int
	Reasoning() string
	proposal()
}

// OpenPositionInput 是构造开仓提议时使用的协议无关输入，构造器会在进入执行层前拒绝非法组合。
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

// OpenPosition 是已校验的开仓或加仓请求，必须携带明确的风险边界。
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

// WithSizing 返回经风控策略调整的副本，是构造后修改执行杠杆和名义价值的唯一受控方式。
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

// ClosePosition 请求平掉单个交易对象和方向上的全部敞口。该类型刻意不携带数量，
// 权威仓位数量在运行时从交易所或本地账本读取。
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

// Hold 是不产生订单的观察动作。Wait 在协议与审计中仍单独保留，两者均不会触发下单。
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

// RewriteSymbol 在解析策略候选范围后规范化提议符号，无需重新经过 map 或协议 DTO。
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

// SortProposals 按平仓、开仓、持有/等待排序，并在各优先级内部保留原始顺序。
func SortProposals(proposals []Proposal) []Proposal {
	if len(proposals) <= 1 {
		return proposals
	}
	priority := func(p Proposal) int {
		if p == nil {
			return 999
		}
		switch {
		case p.Action().IsClose():
			return 1
		case p.Action().IsOpen():
			return 2
		default:
			return 3
		}
	}
	out := append([]Proposal(nil), proposals...)
	for i := 0; i < len(out)-1; i++ {
		for j := i + 1; j < len(out); j++ {
			if priority(out[i]) > priority(out[j]) {
				out[i], out[j] = out[j], out[i]
			}
		}
	}
	return out
}

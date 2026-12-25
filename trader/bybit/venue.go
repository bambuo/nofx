package bybit

import (
	"context"
	"encoding/json"
	"fmt"
	"math"

	tradingdomain "nofx/domain/trading"

	"github.com/shopspring/decimal"
)

var _ tradingdomain.ExecutionVenue = (*BybitTrader)(nil)

// Bybit SDK 的通用入口要求动态参数表；这里把强类型请求结构集中转换为 SDK 参数。
func bybitParams(request any) map[string]interface{} {
	raw, err := json.Marshal(request)
	if err != nil {
		return map[string]interface{}{}
	}
	params := make(map[string]interface{})
	if err := json.Unmarshal(raw, &params); err != nil {
		return map[string]interface{}{}
	}
	return params
}

type bybitAccountParams struct {
	AccountType string `json:"accountType"`
}

type bybitPositionParams struct {
	Category   string `json:"category"`
	SettleCoin string `json:"settleCoin"`
}

type bybitOrderParams struct {
	Category         string `json:"category"`
	Symbol           string `json:"symbol"`
	Side             string `json:"side"`
	OrderType        string `json:"orderType"`
	Qty              string `json:"qty"`
	PositionIdx      int    `json:"positionIdx"`
	OrderLinkID      string `json:"orderLinkId,omitempty"`
	Price            string `json:"price,omitempty"`
	TimeInForce      string `json:"timeInForce,omitempty"`
	ReduceOnly       bool   `json:"reduceOnly,omitempty"`
	TriggerPrice     string `json:"triggerPrice,omitempty"`
	TriggerDirection int    `json:"triggerDirection,omitempty"`
	TriggerBy        string `json:"triggerBy,omitempty"`
}

type bybitOrderQueryParams struct {
	Category string `json:"category"`
	Symbol   string `json:"symbol"`
	OrderID  string `json:"orderId"`
}

type bybitTickerParams struct {
	Category string `json:"category"`
	Symbol   string `json:"symbol"`
}

type bybitLeverageParams struct {
	Category     string `json:"category"`
	Symbol       string `json:"symbol"`
	BuyLeverage  string `json:"buyLeverage"`
	SellLeverage string `json:"sellLeverage"`
}

type bybitMarginParams struct {
	Category  string `json:"category"`
	Symbol    string `json:"symbol"`
	TradeMode int    `json:"tradeMode"`
}

type bybitOpenOrderParams struct {
	Category    string `json:"category"`
	Symbol      string `json:"symbol"`
	OrderFilter string `json:"orderFilter,omitempty"`
}

type bybitCancelOrderParams struct {
	Category string `json:"category"`
	Symbol   string `json:"symbol"`
	OrderID  string `json:"orderId,omitempty"`
}

// FormatQuantity 按交易所数量步长向下格式化数量。
func (t *BybitTrader) FormatQuantity(_ context.Context, instrument tradingdomain.InstrumentID, quantity tradingdomain.Quantity) (tradingdomain.FormattedQuantity, error) {
	step := t.getQtyStep(instrument.Symbol)
	if !(step > 0) || math.IsNaN(step) || math.IsInf(step, 0) {
		step = 1
	}
	precision, err := tradingdomain.NewPrecisionFromStep(decimal.NewFromFloat(step))
	if err != nil {
		return tradingdomain.FormattedQuantity{}, fmt.Errorf("invalid Bybit qty step: %w", err)
	}
	aligned := precision.Align(quantity.Decimal(), tradingdomain.RoundDown)
	return tradingdomain.FormattedQuantity{Text: precision.Format(aligned), Value: aligned}, nil
}

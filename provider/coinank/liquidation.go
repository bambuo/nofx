package coinank

import (
	"context"
	"encoding/json"
	"nofx/provider/coinank/coinank_enum"
	"strconv"
)

// LiquidationExchangeStatistics 当前交易所强平统计
func (c *CoinankClient) LiquidationExchangeStatistics(ctx context.Context, baseCoin string) (*LiquidationExchangeStatisticsResponse, error) {
	paramsMap := make(map[string]string, 3)
	paramsMap["baseCoin"] = baseCoin
	resp, err := c.Get(ctx, "/api/liquidation/allExchange/intervals", paramsMap)
	if err != nil {
		return nil, err
	}
	var result CoinankResponse[LiquidationExchangeStatisticsResponse]
	err = json.Unmarshal([]byte(resp), &result)
	if err != nil {
		return nil, err
	}
	if !result.Success {
		return nil, HttpError
	}
	return &result.Data, nil
}

// LiquidationCoinAggHistory 币种强平聚合历史
func (c *CoinankClient) LiquidationCoinAggHistory(ctx context.Context, baseCoin string, interval coinank_enum.Interval,
	endTime int64, size int) ([]LiquidationStatistic, error) {
	paramsMap := make(map[string]string, 4)
	paramsMap["baseCoin"] = baseCoin
	paramsMap["interval"] = string(interval)
	paramsMap["endTime"] = strconv.FormatInt(endTime, 10)
	paramsMap["size"] = strconv.Itoa(size)
	resp, err := c.Get(ctx, "/api/liquidation/aggregated-history", paramsMap)
	if err != nil {
		return nil, err
	}
	var result CoinankResponse[[]LiquidationStatistic]
	err = json.Unmarshal([]byte(resp), &result)
	if err != nil {
		return nil, err
	}
	if !result.Success {
		return nil, HttpError
	}
	return result.Data, nil
}

// LiquidationHistory 交易对强平统计
func (c *CoinankClient) LiquidationHistory(ctx context.Context, exchange coinank_enum.Exchange, symbol string,
	interval coinank_enum.Interval, endTime int64, size int) ([]LiquidationSymbol, error) {
	paramsMap := make(map[string]string, 5)
	paramsMap["exchange"] = string(exchange)
	paramsMap["symbol"] = symbol
	paramsMap["interval"] = string(interval)
	paramsMap["endTime"] = strconv.FormatInt(endTime, 10)
	paramsMap["size"] = strconv.Itoa(size)
	resp, err := c.Get(ctx, "/api/liquidation/history", paramsMap)
	if err != nil {
		return nil, err
	}
	var result CoinankResponse[[]LiquidationSymbol]
	err = json.Unmarshal([]byte(resp), &result)
	if err != nil {
		return nil, err
	}
	if !result.Success {
		return nil, HttpError
	}
	return result.Data, nil
}

// LiquidationOrders 强平订单；side:`long` 或 `short`；amount：筛选订单金额大于该值的订单
func (c *CoinankClient) LiquidationOrders(ctx context.Context, baseCoin string, exchange coinank_enum.Exchange,
	side string, amount int, endTime int64) ([]LiquidationOrdersResponse, error) {
	paramsMap := make(map[string]string, 5)
	if baseCoin != "" {
		paramsMap["baseCoin"] = baseCoin
	}
	if exchange != "" {
		paramsMap["exchange"] = string(exchange)
	}
	if side != "" {
		paramsMap["side"] = string(side)
	}
	if amount != 0 {
		paramsMap["amount"] = strconv.Itoa(amount)
	}
	if endTime != 0 {
		paramsMap["endTime"] = strconv.FormatInt(endTime, 10)
	}
	resp, err := c.Get(ctx, "/api/liquidation/orders", paramsMap)
	if err != nil {
		return nil, err
	}
	var result CoinankResponse[[]LiquidationOrdersResponse]
	err = json.Unmarshal([]byte(resp), &result)
	if err != nil {
		return nil, err
	}
	if !result.Success {
		return nil, HttpError
	}
	return result.Data, nil
}

type LiquidationOrdersResponse struct {
	ExchangeName  string  `json:"exchangeName"`
	BaseCoin      string  `json:"baseCoin"`
	ContractCode  string  `json:"contractCode"` // 合约代码
	PosSide       string  `json:"posSide"`      // `long`：多头；`short`：空头
	Amount        float64 `json:"amount"`       // 强平数量
	Price         float64 `json:"price"`        // 强平价格
	AvgPrice      float64 `json:"avgPrice"`
	TradeTurnover float64 `json:"tradeTurnover"` // 强平成交额
	Ts            int64   `json:"ts"`
}

type LiquidationSymbol struct {
	Symbol        string  `json:"symbol"`
	ExchangeName  string  `json:"exchangeName"`
	Ts            int64   `json:"ts"`            // timestamp
	LongTurnover  float64 `json:"longTurnover"`  // 多头成交额
	ShortTurnover float64 `json:"shortTurnover"` // 空头成交额
	ShortAmount   float64 `json:"shortAmount"`   // 空头数量
	LongAmount    float64 `json:"longAmount"`    // 多头数量
}

type LiquidationStatistic struct {
	All struct {
		LongTurnover  float64 `json:"longTurnover"`
		ShortTurnover float64 `json:"shortTurnover"`
		ShortAmount   float64 `json:"shortAmount"`
		LongAmount    float64 `json:"longAmount"`
	} `json:"all"` // 所有交易所的币种强平汇总
	Ts int64 `json:"ts"` // timestamp
}

type LiquidationExchangeStatisticsResponse struct {
	TopOrder struct {
		Symbol        string  `json:"symbol"`
		PosSide       string  `json:"posSide"`       //side
		ExchangeName  string  `json:"exchangeName"`  //exchangeName
		TradeTurnover float64 `json:"tradeTurnover"` //turnover
		BaseCoin      string  `json:"baseCoin"`
		Ts            int64   `json:"ts"`
	} `json:"topOrder"` // 24 小时强平最大订单
	Total int      `json:"total"` // 24 小时强平总笔数
	Two4H struct { // 24 小时强平数据
		BaseCoin      string  `json:"baseCoin"`
		TotalTurnover float64 `json:"totalTurnover"`
		LongTurnover  float64 `json:"longTurnover"`
		ShortTurnover float64 `json:"shortTurnover"`
		Percentage    float64 `json:"percentage"`
		LongRatio     float64 `json:"longRatio"`
		ShortRatio    float64 `json:"shortRatio"`
		Interval      string  `json:"interval"`
	} `json:"24h"`
	OneH struct { // 1 小时强平数据
		BaseCoin      string  `json:"baseCoin"`
		TotalTurnover float64 `json:"totalTurnover"`
		LongTurnover  float64 `json:"longTurnover"`
		ShortTurnover float64 `json:"shortTurnover"`
		Percentage    float64 `json:"percentage"`
		LongRatio     float64 `json:"longRatio"`
		ShortRatio    float64 `json:"shortRatio"`
		Interval      string  `json:"interval"`
	} `json:"1h"`
}

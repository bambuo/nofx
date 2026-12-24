package coinank

import (
	"context"
	"encoding/json"
	"nofx/provider/coinank/coinank_enum"
	"strconv"
)

// OpenInterestAll 币种持仓列表（按交易所排序）
func (c *CoinankClient) OpenInterestAll(ctx context.Context, baseCoin string) ([]OpenInterestAllResponse, error) {
	paramsMap := make(map[string]string, 1)
	paramsMap["baseCoin"] = baseCoin
	resp, err := c.Get(ctx, "/api/openInterest/all", paramsMap)
	if err != nil {
		return nil, err
	}
	var result CoinankResponse[[]OpenInterestAllResponse]
	err = json.Unmarshal([]byte(resp), &result)
	if err != nil {
		return nil, err
	}
	if !result.Success {
		return nil, HttpError
	}
	return result.Data, nil
}

// OpenInterestChartV2 交易所历史图表
func (c *CoinankClient) OpenInterestChartV2(ctx context.Context,
	baseCoin string, exchange coinank_enum.Exchange,
	interval coinank_enum.Interval, size int) (*OpenInterestChartV2Response, error) {
	paramsMap := make(map[string]string, 4)
	paramsMap["baseCoin"] = baseCoin
	paramsMap["interval"] = string(interval)
	if exchange != "" {
		paramsMap["exchange"] = string(exchange)
	}
	if size > 0 {
		paramsMap["size"] = strconv.Itoa(size)
	}
	resp, err := c.Get(ctx, "/api/openInterest/v2/chart", paramsMap)
	if err != nil {
		return nil, err
	}
	var result CoinankResponse[OpenInterestChartV2Response]
	err = json.Unmarshal([]byte(resp), &result)
	if err != nil {
		return nil, err
	}
	if !result.Success {
		return nil, HttpError
	}
	return &result.Data, nil
}

// OpenInterestSymbolChart 交易对未平仓合约量；endTime：返回此毫秒时间戳之前的数据
func (c *CoinankClient) OpenInterestSymbolChart(ctx context.Context,
	exchange coinank_enum.Exchange, symbol string, interval coinank_enum.Interval,
	endTime int64, size int) ([]OpenInterestSymbolChartResponse, error) {
	paramsMap := make(map[string]string, 5)
	paramsMap["exchange"] = string(exchange)
	paramsMap["symbol"] = symbol
	paramsMap["interval"] = string(interval)
	paramsMap["endTime"] = strconv.FormatInt(endTime, 10)
	if size > 0 {
		paramsMap["size"] = strconv.Itoa(size)
	}
	resp, err := c.Get(ctx, "/api/openInterest/symbol/Chart", paramsMap)
	if err != nil {
		return nil, err
	}
	var result CoinankResponse[[]OpenInterestSymbolChartResponse]
	err = json.Unmarshal([]byte(resp), &result)
	if err != nil {
		return nil, err
	}
	if !result.Success {
		return nil, HttpError
	}
	return result.Data, nil
}

// OpenInterestKline 交易对未平仓合约量 K 线
func (c *CoinankClient) OpenInterestKline(ctx context.Context,
	exchange coinank_enum.Exchange, symbol string, interval coinank_enum.Interval,
	endTime int64, size int) ([]OpenInterestKlineResponse, error) {
	paramsMap := make(map[string]string, 5)
	paramsMap["exchange"] = string(exchange)
	paramsMap["symbol"] = symbol
	paramsMap["interval"] = string(interval)
	paramsMap["endTime"] = strconv.FormatInt(endTime, 10)
	if size > 0 {
		paramsMap["size"] = strconv.Itoa(size)
	}
	resp, err := c.Get(ctx, "/api/openInterest/kline", paramsMap)
	if err != nil {
		return nil, err
	}
	var result CoinankResponse[[]OpenInterestKlineResponse]
	err = json.Unmarshal([]byte(resp), &result)
	if err != nil {
		return nil, err
	}
	if !result.Success {
		return nil, HttpError
	}
	return result.Data, nil
}

// OpenInterestAggKline 聚合未平仓合约量 K 线
func (c *CoinankClient) OpenInterestAggKline(ctx context.Context,
	baseCoin string, interval coinank_enum.Interval,
	endTime int64, size int) ([]OpenInterestAggKlineResponse, error) {
	paramsMap := make(map[string]string, 4)
	paramsMap["baseCoin"] = baseCoin
	paramsMap["interval"] = string(interval)
	paramsMap["endTime"] = strconv.FormatInt(endTime, 10)
	if size > 0 {
		paramsMap["size"] = strconv.Itoa(size)
	}
	resp, err := c.Get(ctx, "/api/openInterest/aggKline", paramsMap)
	if err != nil {
		return nil, err
	}
	var result CoinankResponse[[]OpenInterestAggKlineResponse]
	err = json.Unmarshal([]byte(resp), &result)
	if err != nil {
		return nil, err
	}
	if !result.Success {
		return nil, HttpError
	}
	return result.Data, nil
}

// TickersTopOIByEx 实时未平仓合约量
func (c *CoinankClient) TickersTopOIByEx(ctx context.Context, baseCoin string) (*TickersTopOIByExResponse, error) {
	paramsMap := make(map[string]string, 1)
	paramsMap["baseCoin"] = baseCoin
	resp, err := c.Get(ctx, "/api/tickers/topOIByEx", paramsMap)
	if err != nil {
		return nil, err
	}
	var result CoinankResponse[TickersTopOIByExResponse]
	err = json.Unmarshal([]byte(resp), &result)
	if err != nil {
		return nil, err
	}
	if !result.Success {
		return nil, HttpError
	}
	return &result.Data, nil
}

// InstrumentsOiVsMc 未平仓合约量与市值比率历史
func (c *CoinankClient) InstrumentsOiVsMc(ctx context.Context,
	baseCoin string, interval coinank_enum.Interval, endTime int64, size int) ([]InstrumentsOiVsMcResponse, error) {
	paramsMap := make(map[string]string, 4)
	paramsMap["baseCoin"] = baseCoin
	paramsMap["interval"] = string(interval)
	paramsMap["endTime"] = strconv.FormatInt(endTime, 10)
	if size > 0 {
		paramsMap["size"] = strconv.Itoa(size)
	}
	resp, err := c.Get(ctx, "/api/instruments/oiVsMc", paramsMap)
	if err != nil {
		return nil, err
	}
	var result CoinankResponse[[]InstrumentsOiVsMcResponse]
	err = json.Unmarshal([]byte(resp), &result)
	if err != nil {
		return nil, err
	}
	if !result.Success {
		return nil, HttpError
	}
	return result.Data, nil
}

type OpenInterestAllResponse struct {
	CoinCount    float64 `json:"coinCount"`    // 持有币种的总数量
	CoinValue    float64 `json:"coinValue"`    // 持有币种的总价值
	ExchangeName string  `json:"exchangeName"` // 数据来自哪个交易所；返回 `ALL` 表示所有交易所的统计信息
	Rate         float64 `json:"rate"`         // 占总量的比例
	Change15M    float64 `json:"change15M"`    // 15 分钟价格变化
	Change5M     float64 `json:"change5M"`     // 5 分钟价格变化
	Change30M    float64 `json:"change30M"`    // 30 分钟价格变化
	Change1H     float64 `json:"change1H"`     // 1 小时价格变化
	Change4H     float64 `json:"change4H"`     // 4 小时价格变化
	Change6H     float64 `json:"change6H"`     // 6 小时价格变化
	Change8H     float64 `json:"change8H"`     // 8 小时价格变化
	Change12H    float64 `json:"change12H"`    // 12 小时价格变化
	Change24H    float64 `json:"change24H"`    // 24 小时价格变化
	Change2D     float64 `json:"change2D"`     // 2 天价格变化
	Change3D     float64 `json:"change3D"`     // 3 天价格变化
	Change7D     float64 `json:"change7D"`     // 7 天价格变化
	Turnover24H  float64 `json:"turnover24h"`  // 24 小时成交额
	Ts           int     `json:"ts"`
}

type OpenInterestChartV2Response struct {
	Tss        []int64              `json:"tss"`        // 图表横轴，毫秒时间戳
	Prices     []float64            `json:"prices"`     // 图表纵轴，币种价格
	DataValues map[string][]float64 `json:"dataValues"` // 图表值：键为 exchangeName，值为交易所持有数量
}

type OpenInterestSymbolChartResponse struct {
	ExchangeName  string   `json:"exchangeName"` // 例如 `Binance`
	BaseCoin      string   `json:"baseCoin"`     // 例如 `BTC`
	Symbol        string   `json:"symbol"`       // 例如 `BTCUSDT`
	ExchangeType  string   `json:"exchangeType"` // 交易所类型：`USDT` 为 USDT 本位，`COIN` 为币本位
	ContractType  string   `json:"contractType"` // `SWAP`：永续合约；`FUTURES`：交割合约
	DeliveryType  string   `json:"deliveryType"` // 交割类型：`PERPETUAL` 为永续合约
	Ts            int64    `json:"ts"`
	UtcIntervals  []string `json:"utcIntervals"`  // symbol 包含 UTC 周期
	Utc8Intervals []string `json:"utc8Intervals"` // symbol 包含 UTC+8 周期
	AtUtc         bool     `json:"atUtc"`         // symbol 位于 UTC 周期
	AtUtc8        bool     `json:"atUtc8"`        // symbol 位于 UTC+8 周期
	CreateAt      string   `json:"createAt"`
	Volume        float64  `json:"volume"`    // 币种成交量
	CoinCount     float64  `json:"coinCount"` // 币种数量
	CoinValue     float64  `json:"coinValue"` // 币种总价值
}

type OpenInterestKlineResponse struct {
	Begin int64   `json:"begin"` // 开始时间
	Open  float64 `json:"open"`  // 开盘价
	Close float64 `json:"close"` // 收盘价
	Low   float64 `json:"low"`   // 最低价
	High  float64 `json:"high"`  // 最高价
	O     float64 `json:"o"`     // 开盘价
	C     float64 `json:"c"`     // 收盘价
	L     float64 `json:"l"`     // 最低价
	H     float64 `json:"h"`     // 最高价
}

type OpenInterestAggKlineResponse struct {
	Begin int64   `json:"begin"` // 开始时间
	Open  float64 `json:"open"`  // 开盘价
	Close float64 `json:"close"` // 收盘价
	Low   float64 `json:"low"`   // 最低价
	High  float64 `json:"high"`  // 最高价
}

type TickersTopOIByExResponse struct {
	Coins     []float64 `json:"coins"`     // 各交易所的币种数量
	Exchanges []string  `json:"exchanges"` // 按交易所持仓量排序（降序）
	Oi        []float64 `json:"oi"`        // 各交易所的币种价值
}

type InstrumentsOiVsMcResponse struct {
	OiVsMar  float64 `json:"oiVsMar"`
	VolVsMar float64 `json:"volVsMar"`
	OiVsVol  float64 `json:"oiVsVol"`
	Ts       int64   `json:"ts"`
}

package coinank

import (
	"context"
	"encoding/json"
	"nofx/provider/coinank/coinank_enum"
)

// GetLastPrice 获取 symbol 最新信息，参数示例：symbol:`BTCUSDT`,exchange:`Binance`,productType:`SWAP`
func (c *CoinankClient) GetLastPrice(ctx context.Context,
	symbol string, exchange coinank_enum.Exchange, productType coinank_enum.ProductType) (*GetLastPriceResponse, error) {
	paramsMap := make(map[string]string, 3)
	paramsMap["symbol"] = symbol
	paramsMap["exchange"] = string(exchange)
	paramsMap["productType"] = string(productType)
	resp, err := c.Get(ctx, "/api/instruments/getLastPrice", paramsMap)
	if err != nil {
		return nil, err
	}
	var result CoinankResponse[GetLastPriceResponse]
	err = json.Unmarshal([]byte(resp), &result)
	if err != nil {
		return nil, err
	}
	if !result.Success {
		return nil, HttpError
	}
	return &result.Data, nil
}

// GetCoinMarketCap 获取币种市值信息，示例：baseCoin:`BTC`
func (c *CoinankClient) GetCoinMarketCap(ctx context.Context,
	baseCoin string) (*GetCoinMarketResponse, error) {
	paramsMap := make(map[string]string, 1)
	paramsMap["baseCoin"] = baseCoin
	resp, err := c.Get(ctx, "/api/instruments/getCoinMarketCap", paramsMap)
	if err != nil {
		return nil, err
	}
	var result CoinankResponse[GetCoinMarketResponse]
	err = json.Unmarshal([]byte(resp), &result)
	if err != nil {
		return nil, err
	}
	if !result.Success {
		return nil, HttpError
	}
	return &result.Data, nil
}

type GetLastPriceResponse struct {
	BaseCoin       string  `json:"baseCoin"`       // symbol 的基础币种
	QuoteCoin      string  `json:"quoteCoin"`      // symbol 的计价币种
	Symbol         string  `json:"symbol"`         // symbol 名称
	ExchangeName   string  `json:"exchangeName"`   // symbol 来源交易所
	ContractType   string  `json:"contractType"`   // `SWAP`：永续合约；`FUTURES`：交割合约
	LastPrice      float64 `json:"lastPrice"`      // 最新成交价
	Open24H        float64 `json:"open24h"`        // 24 小时开盘价
	High24H        float64 `json:"high24h"`        // 24 小时最高价
	Low24H         float64 `json:"low24h"`         // 24 小时最低价
	PriceChange24H float64 `json:"priceChange24h"` // 24 小时价格变化
	VolCcy24H      float64 `json:"volCcy24h"`      // 24 小时成交量
	Turnover24H    float64 `json:"turnover24h"`    // 24 小时成交额
	TradeTimes     int     `json:"tradeTimes"`     // 成交笔数
	OiUSD          float64 `json:"oiUSD"`          // 未平仓合约量（USD）
	OiCcy          float64 `json:"oiCcy"`          // 未平仓合约量（币数）
	OiVol          float64 `json:"oiVol"`          // 未平仓合约量（合约张数）
	FundingRate    float64 `json:"fundingRate"`    // 实时资金费率
	MarkPrice      float64 `json:"markPrice"`      // 标记价格
	LiqLong24H     float64 `json:"liqLong24h"`     // 24 小时内多头强平
	LiqShort24H    float64 `json:"liqShort24h"`    // 24 小时内空头强平
	Liq24H         float64 `json:"liq24h"`         // 24 小时内强平
	OiChg24H       float64 `json:"oiChg24h"`       // 24 小时持仓变化
	BuyTurnover    float64 `json:"buyTurnover"`    // 买入成交额
	SellTurnover   float64 `json:"sellTurnover"`   // 卖出成交额
	Basis          float64 `json:"basis"`
	BasisRate      float64 `json:"basisRate"`
	ExpireAt       int64   `json:"expireAt"` // 到期时间
	Ts             int     `json:"ts"`
}

type GetCoinMarketResponse struct {
	BaseCoin          string  `json:"baseCoin"`  // 币种符号，例如 `BTC`
	Price             float64 `json:"price"`     // 当前价格
	MarketCap         float64 `json:"marketCap"` // 当前市值
	CirculatingSupply float64 `json:"circulatingSupply"`
	TotalSupply       float64 `json:"totalSupply"`
	SupportContract   bool    `json:"supportContract"`
}

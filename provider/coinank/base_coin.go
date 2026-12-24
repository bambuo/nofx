package coinank

import (
	"context"
	"encoding/json"
	"nofx/provider/coinank/coinank_enum"
)

// ListCoin 列出 coinank 支持的所有币种，响应为币种符号列表
func (c *CoinankClient) ListCoin(ctx context.Context, productType coinank_enum.ProductType) (*[]string, error) {
	paramsMap := make(map[string]string, 1)
	paramsMap["productType"] = string(productType)
	resp, err := c.Get(ctx, "/api/baseCoin/list", paramsMap)
	if err != nil {
		return nil, err
	}
	var result CoinankResponse[[]string]
	err = json.Unmarshal([]byte(resp), &result)
	if err != nil {
		return nil, err
	}
	err = json.Unmarshal([]byte(resp), &result)
	if err != nil {
		return nil, err
	}
	if !result.Success {
		return nil, HttpError
	}
	return &result.Data, nil
}

// ListSymbols 列出 coinank 支持的所有 symbol
func (c *CoinankClient) ListSymbols(ctx context.Context, exchange coinank_enum.Exchange, productType coinank_enum.ProductType) (*[]SymbolResp, error) {
	paramsMap := make(map[string]string, 2)
	paramsMap["exchange"] = string(exchange)
	paramsMap["productType"] = string(productType)
	resp, err := c.Get(ctx, "/api/baseCoin/symbols", paramsMap)
	if err != nil {
		return nil, err
	}
	var result CoinankResponse[[]SymbolResp]
	err = json.Unmarshal([]byte(resp), &result)
	if err != nil {
		return nil, err
	}
	err = json.Unmarshal([]byte(resp), &result)
	if err != nil {
		return nil, err
	}
	if !result.Success {
		return nil, HttpError
	}
	return &result.Data, nil
}

type SymbolResp struct {
	Symbol       string `json:"symbol"`       // symbol，例如 `BTCUSDT`
	BaseCoin     string `json:"baseCoin"`     // 由 symbol 得到的基础币种，例如 `BTC`
	ExchangeName string `json:"exchangeName"` // symbol 来源，例如 `Binance`
	ExpireAt     int    `json:"expireAt"`
	UpdateAt     int    `json:"updateAt"`
}

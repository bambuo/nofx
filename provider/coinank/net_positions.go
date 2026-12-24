package coinank

import (
	"context"
	"encoding/json"
	"nofx/provider/coinank/coinank_enum"
	"strconv"
)

// NetPositions 净多头与净空头
func (c *CoinankClient) NetPositions(ctx context.Context, exchange coinank_enum.Exchange,
	symbol string, interval coinank_enum.Interval, endTime int64, size int) ([]NetPositionsResponse, error) {
	paramsMap := make(map[string]string, 5)
	paramsMap["exchange"] = string(exchange)
	paramsMap["symbol"] = symbol
	paramsMap["interval"] = string(interval)
	paramsMap["endTime"] = strconv.FormatInt(endTime, 10)
	if size < 1 {
		size = 10
	}
	paramsMap["size"] = strconv.Itoa(size)
	resp, err := c.Get(ctx, "/api/netPositions/getNetPositions", paramsMap)
	if err != nil {
		return nil, err
	}
	var result CoinankResponse[[]NetPositionsResponse]
	err = json.Unmarshal([]byte(resp), &result)
	if err != nil {
		return nil, err
	}
	if !result.Success {
		return nil, HttpError
	}
	return result.Data, nil
}

type NetPositionsResponse struct {
	Begin          int64  `json:"begin"` // 开始时间戳
	Interval       string `json:"interval"`
	NetLongsHigh   int    `json:"netLongsHigh"`   // 净多头最高值
	NetLongsClose  int    `json:"netLongsClose"`  // 净多头收盘值
	NetLongsLow    int    `json:"netLongsLow"`    // 净多头收盘值
	NetShortsClose int    `json:"netShortsClose"` // 净空头收盘值
	NetShortsHigh  int    `json:"netShortsHigh"`  // 净空头最高值
	NetShortsLow   int    `json:"netShortsLow"`   // 净空头最低值
}

package market

import (
	"context"
	"fmt"
	"strings"

	"nofx/logger"
	"nofx/provider/alpaca"
	"nofx/provider/twelvedata"
)

// GetKlines 按 exchange 路由到对应行情数据源获取 K 线（最旧在前）。
//
// 这是 HTTP 层（/api/klines）与行情内核共用的统一入口：
//   - alpaca：美股（Alpaca）
//   - forex / metals：外汇与金属（Twelve Data）
//   - hyperliquid / hyperliquid-xyz / xyz：Hyperliquid 原生 API
//     （同时支持加密永续与股票永续 xyz dex）
//   - 其他：加密交易所，走 CoinAnk（OKX 合约 symbol 转换；交易所专用数据
//     不可用时回退 Binance 参考数据）
func GetKlines(ctx context.Context, symbol, interval, exchange string, limit int) ([]Kline, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	switch strings.ToLower(strings.TrimSpace(exchange)) {
	case "alpaca":
		return getKlinesFromAlpaca(ctx, symbol, interval, limit)
	case "forex", "metals":
		return getKlinesFromTwelveData(ctx, symbol, interval, limit)
	case "hyperliquid", "hyperliquid-xyz", "xyz":
		return getKlinesFromHyperliquidContext(ctx, symbol, interval, limit)
	default:
		return fetchCoinAnkKlines(ctx, Normalize(symbol), interval, exchange, limit, coinAnkKlineOptions{
			convertOKXSymbol:    true,
			warnUnknownExchange: true,
		})
	}
}

// getKlinesFromAlpaca 从 Alpaca API 获取美股 K 线数据。
func getKlinesFromAlpaca(ctx context.Context, symbol, interval string, limit int) ([]Kline, error) {
	client := alpaca.NewClient()
	timeframe := alpaca.MapTimeframe(interval)

	bars, err := client.GetBars(ctx, symbol, timeframe, limit)
	if err != nil {
		return nil, fmt.Errorf("alpaca API error: %w", err)
	}

	klines := make([]Kline, len(bars))
	for i, bar := range bars {
		klines[i] = Kline{
			OpenTime:    bar.Timestamp.UnixMilli(),
			Open:        bar.Open,
			High:        bar.High,
			Low:         bar.Low,
			Close:       bar.Close,
			Volume:      float64(bar.Volume),             // 股票数量
			QuoteVolume: float64(bar.Volume) * bar.Close, // 成交额 = 股数 * 收盘价（USD）
			CloseTime:   bar.Timestamp.UnixMilli(),
		}
	}
	return klines, nil
}

// getKlinesFromTwelveData 从 Twelve Data API 获取外汇和金属 K 线数据。
func getKlinesFromTwelveData(ctx context.Context, symbol, interval string, limit int) ([]Kline, error) {
	client := twelvedata.NewClient()
	timeframe := twelvedata.MapTimeframe(interval)

	result, err := client.GetTimeSeries(ctx, symbol, timeframe, limit)
	if err != nil {
		return nil, fmt.Errorf("twelvedata API error: %w", err)
	}

	// Twelve Data 返回的 K 线为倒序（最新在前），转换为最旧在前。
	klines := make([]Kline, len(result.Values))
	for i, bar := range result.Values {
		open, high, low, closePrice, volume, timestamp, err := twelvedata.ParseBar(bar)
		if err != nil {
			logger.Warnf("⚠️ 解析 TwelveData K 线失败：%v", err)
			continue
		}
		idx := len(result.Values) - 1 - i
		klines[idx] = Kline{
			OpenTime:  timestamp,
			Open:      open,
			High:      high,
			Low:       low,
			Close:     closePrice,
			Volume:    volume,
			CloseTime: timestamp,
		}
	}
	return klines, nil
}

package market

import (
	"context"
	"fmt"
	"nofx/logger"
	"nofx/provider/coinank/coinank_api"
	"nofx/provider/coinank/coinank_enum"
	"nofx/provider/hyperliquid"
	"strconv"
	"strings"
	"time"
)

// 注意：K 线数据现使用免费/开放 API（coinank_api.Kline），无需身份验证

// getKlinesFromCoinAnk 从 CoinAnk API 获取 K 线数据（替代 WSMonitorCli）
func getKlinesFromCoinAnk(symbol, interval, exchange string, limit int) ([]Kline, error) {
	return getKlinesFromCoinAnkContext(context.Background(), symbol, interval, exchange, limit)
}

// getKlinesFromCoinAnkContext 从 CoinAnk API 获取 K 线数据（内部行情路径）。
// 与 HTTP 查询路径共用 fetchCoinAnkKlines 核心实现，差异仅在选项：
// 内部路径不做 OKX 合约 symbol 转换且空结果也回退 Binance。
func getKlinesFromCoinAnkContext(ctx context.Context, symbol, interval, exchange string, limit int) ([]Kline, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	return fetchCoinAnkKlines(ctx, symbol, interval, exchange, limit, coinAnkKlineOptions{
		fallbackOnEmpty: true,
	})
}

// coinAnkKlineOptions 控制 CoinAnk K 线取数的行为差异。
type coinAnkKlineOptions struct {
	// convertOKXSymbol 将 BTCUSDT 转为 OKX 合约格式 BTC-USDT-SWAP。
	convertOKXSymbol bool
	// fallbackOnEmpty 交易所专用数据为空时也回退 Binance（内部行情路径需要）。
	fallbackOnEmpty bool
	// warnUnknownExchange 未知交易所回退 Binance 时记录告警。
	warnUnknownExchange bool
}

// fetchCoinAnkKlines 是 CoinAnk K 线取数的唯一实现（路由 + 回退 + 格式转换）。
func fetchCoinAnkKlines(ctx context.Context, symbol, interval, exchange string, limit int, opts coinAnkKlineOptions) ([]Kline, error) {
	coinankInterval, err := parseCoinAnkInterval(interval)
	if err != nil {
		return nil, err
	}
	coinankExchange := coinAnkExchange(exchange, opts.warnUnknownExchange)

	apiSymbol := symbol
	if opts.convertOKXSymbol {
		apiSymbol = coinAnkAPIKlineSymbol(symbol, coinankExchange)
	}

	// 调用 CoinAnk 免费/开放 API（无需身份验证）
	ts := time.Now().UnixMilli()
	// 使用 "To" 侧从当前时间向前查找（获取历史 K 线）
	coinankKlines, err := coinank_api.Kline(ctx, apiSymbol, coinankExchange, ts, coinank_enum.To, limit, coinankInterval)
	if err != nil || (opts.fallbackOnEmpty && len(coinankKlines) == 0) {
		// 交易所专用数据失败或为空时，回退到 Binance
		if coinankExchange != coinank_enum.Binance {
			if err != nil {
				logger.Warnf("⚠️ CoinAnk %s 数据获取失败，回退到 Binance：%v", exchange, err)
			} else {
				logger.Warnf("⚠️ CoinAnk %s %s 的 %s 数据为空，回退到 Binance", exchange, interval, symbol)
			}
			coinankKlines, err = coinank_api.Kline(ctx, symbol, coinank_enum.Binance, ts, coinank_enum.To, limit, coinankInterval)
			if err != nil {
				return nil, fmt.Errorf("CoinAnk API error (fallback): %w", err)
			}
		} else if err != nil {
			return nil, fmt.Errorf("CoinAnk API error: %w", err)
		}
	}

	// 将 coinank K 线格式转换为 market.Kline 格式
	// Coinank：Volume = BTC 数量，Quantity = USDT 成交额
	klines := make([]Kline, len(coinankKlines))
	for i, ck := range coinankKlines {
		klines[i] = Kline{
			OpenTime:    ck.StartTime,
			Open:        ck.Open,
			High:        ck.High,
			Low:         ck.Low,
			Close:       ck.Close,
			Volume:      ck.Volume,
			QuoteVolume: ck.Quantity,
			CloseTime:   ck.EndTime,
		}
	}

	return klines, nil
}

// parseCoinAnkInterval 将 interval 字符串映射为 CoinAnk 枚举（覆盖全部受支持周期）。
func parseCoinAnkInterval(interval string) (coinank_enum.Interval, error) {
	switch interval {
	case "1s":
		return coinank_enum.Second1, nil
	case "5s":
		return coinank_enum.Second5, nil
	case "10s":
		return coinank_enum.Second10, nil
	case "30s":
		return coinank_enum.Second30, nil
	case "1m":
		return coinank_enum.Minute1, nil
	case "3m":
		return coinank_enum.Minute3, nil
	case "5m":
		return coinank_enum.Minute5, nil
	case "10m":
		return coinank_enum.Minute10, nil
	case "15m":
		return coinank_enum.Minute15, nil
	case "30m":
		return coinank_enum.Minute30, nil
	case "1h":
		return coinank_enum.Hour1, nil
	case "2h":
		return coinank_enum.Hour2, nil
	case "4h":
		return coinank_enum.Hour4, nil
	case "6h":
		return coinank_enum.Hour6, nil
	case "8h":
		return coinank_enum.Hour8, nil
	case "12h":
		return coinank_enum.Hour12, nil
	case "1d":
		return coinank_enum.Day1, nil
	case "3d":
		return coinank_enum.Day3, nil
	case "1w":
		return coinank_enum.Week1, nil
	case "1M":
		return coinank_enum.Month1, nil
	default:
		return "", fmt.Errorf("unsupported interval for coinank: %s", interval)
	}
}

// coinAnkExchange 将 exchange 字符串映射为 CoinAnk 枚举。
// lighter/kucoin 无直接 CoinAnk 支持，使用 Binance 数据回退；
// 未知交易所默认 Binance（warnUnknown 时记录告警）。
func coinAnkExchange(exchange string, warnUnknown bool) coinank_enum.Exchange {
	switch strings.ToLower(exchange) {
	case "binance":
		return coinank_enum.Binance
	case "bybit":
		return coinank_enum.Bybit
	case "okx":
		return coinank_enum.Okex
	case "bitget":
		return coinank_enum.Bitget
	case "gate":
		return coinank_enum.Gate
	case "hyperliquid":
		return coinank_enum.Hyperliquid
	case "aster":
		return coinank_enum.Aster
	case "lighter", "kucoin":
		// 无直接 CoinAnk 支持，使用 Binance 数据回退
		return coinank_enum.Binance
	default:
		if warnUnknown {
			logger.Warnf("⚠️ 未知交易所 '%s'，CoinAnk 默认使用 Binance", exchange)
		}
		return coinank_enum.Binance
	}
}

// coinAnkAPIKlineSymbol 返回请求 CoinAnk 时使用的 symbol。
// OKX 使用合约格式（BTC-USDT-SWAP）而非现货格式（BTCUSDT）。
func coinAnkAPIKlineSymbol(symbol string, exchange coinank_enum.Exchange) string {
	if exchange == coinank_enum.Okex {
		if before, ok := strings.CutSuffix(symbol, "USDT"); ok {
			return fmt.Sprintf("%s-USDT-SWAP", before)
		}
	}
	return symbol
}

// getKlinesFromHyperliquid 从 Hyperliquid API 获取 xyz dex 资产的 K 线数据
func getKlinesFromHyperliquid(symbol, interval string, limit int) ([]Kline, error) {
	return getKlinesFromHyperliquidContext(context.Background(), symbol, interval, limit)
}

func getKlinesFromHyperliquidContext(ctx context.Context, symbol, interval string, limit int) ([]Kline, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	// 将 symbol 原样传给 GetCandles。它内部会调用 FormatCoinForAPI，
	// 以正确处理 xyz: 前缀。此前在此处去掉前缀是一个
	// 缺陷：如果基础 symbol（例如 "QNT"）不在硬编码的
	// StockPerpsSymbols 列表中，FormatCoinForAPI 无法判断它是 xyz
	// 资产，请求会错误地发往加密永续合约端点，而该端点对
	// Hyperliquid 上没有加密永续合约的股票 symbol 会返回 500。
	hlInterval := hyperliquid.MapTimeframe(interval)

	client := hyperliquid.NewClient()
	candles, err := client.GetCandles(ctx, symbol, hlInterval, limit)
	if err != nil {
		return nil, fmt.Errorf("Hyperliquid API error: %w", err)
	}

	// 转换为 market.Kline 格式
	klines := make([]Kline, len(candles))
	for i, c := range candles {
		open, _ := strconv.ParseFloat(c.Open, 64)
		high, _ := strconv.ParseFloat(c.High, 64)
		low, _ := strconv.ParseFloat(c.Low, 64)
		closePrice, _ := strconv.ParseFloat(c.Close, 64)
		volume, _ := strconv.ParseFloat(c.Volume, 64)

		klines[i] = Kline{
			OpenTime:    c.OpenTime,
			Open:        open,
			High:        high,
			Low:         low,
			Close:       closePrice,
			Volume:      volume,
			QuoteVolume: volume * closePrice,
			CloseTime:   c.CloseTime,
		}
	}

	return klines, nil
}

// calculateTimeframeSeries 计算单个时间周期的序列数据
func calculateTimeframeSeries(klines []Kline, timeframe string, count int) *TimeframeSeriesData {
	if count <= 0 {
		count = 10 // default
	}

	data := &TimeframeSeriesData{
		Timeframe:   timeframe,
		Klines:      make([]KlineBar, 0, count),
		MidPrices:   make([]float64, 0, count),
		EMA20Values: make([]float64, 0, count),
		EMA50Values: make([]float64, 0, count),
		MACDValues:  make([]float64, 0, count),
		RSI7Values:  make([]float64, 0, count),
		RSI14Values: make([]float64, 0, count),
		Volume:      make([]float64, 0, count),
		BOLLUpper:   make([]float64, 0, count),
		BOLLMiddle:  make([]float64, 0, count),
		BOLLLower:   make([]float64, 0, count),
	}

	// 根据配置中的 count 获取最新 N 个数据点
	start := max(len(klines)-count, 0)

	for i := start; i < len(klines); i++ {
		// 存储完整 OHLCV K 线数据
		data.Klines = append(data.Klines, KlineBar{
			Time:   klines[i].OpenTime,
			Open:   klines[i].Open,
			High:   klines[i].High,
			Low:    klines[i].Low,
			Close:  klines[i].Close,
			Volume: klines[i].Volume,
		})

		// 保留 MidPrices 和 Volume 以向后兼容
		data.MidPrices = append(data.MidPrices, klines[i].Close)
		data.Volume = append(data.Volume, klines[i].Volume)

		// 计算每个点的 EMA20
		if i >= 19 {
			ema20 := calculateEMA(klines[:i+1], 20)
			data.EMA20Values = append(data.EMA20Values, ema20)
		}

		// 计算每个点的 EMA50
		if i >= 49 {
			ema50 := calculateEMA(klines[:i+1], 50)
			data.EMA50Values = append(data.EMA50Values, ema50)
		}

		// 计算每个点的 MACD
		if i >= 25 {
			macd := calculateMACD(klines[:i+1])
			data.MACDValues = append(data.MACDValues, macd)
		}

		// 计算每个点的 RSI
		if i >= 7 {
			rsi7 := calculateRSI(klines[:i+1], 7)
			data.RSI7Values = append(data.RSI7Values, rsi7)
		}
		if i >= 14 {
			rsi14 := calculateRSI(klines[:i+1], 14)
			data.RSI14Values = append(data.RSI14Values, rsi14)
		}

		// 计算布林带（周期 20，标准差倍数 2）
		if i >= 19 {
			upper, middle, lower := calculateBOLL(klines[:i+1], 20, 2.0)
			data.BOLLUpper = append(data.BOLLUpper, upper)
			data.BOLLMiddle = append(data.BOLLMiddle, middle)
			data.BOLLLower = append(data.BOLLLower, lower)
		}
	}

	// 计算 ATR14
	data.ATR14 = calculateATR(klines, 14)

	return data
}

// calculatePriceChangeByBars 根据时间周期计算价格变化需要回看多少根 K 线
func calculatePriceChangeByBars(klines []Kline, timeframe string, targetMinutes int) float64 {
	if len(klines) < 2 {
		return 0
	}

	// 将时间周期解析为分钟数
	tfMinutes := parseTimeframeToMinutes(timeframe)
	if tfMinutes <= 0 {
		return 0
	}

	// 计算需要回看的 K 线数量
	barsBack := max(targetMinutes/tfMinutes, 1)

	currentPrice := klines[len(klines)-1].Close
	idx := max(len(klines)-1-barsBack, 0)

	oldPrice := klines[idx].Close
	if oldPrice > 0 {
		return ((currentPrice - oldPrice) / oldPrice) * 100
	}
	return 0
}

// parseTimeframeToMinutes 将时间周期字符串解析为分钟数
func parseTimeframeToMinutes(tf string) int {
	switch tf {
	case "1m":
		return 1
	case "3m":
		return 3
	case "5m":
		return 5
	case "15m":
		return 15
	case "30m":
		return 30
	case "1h":
		return 60
	case "2h":
		return 120
	case "4h":
		return 240
	case "6h":
		return 360
	case "8h":
		return 480
	case "12h":
		return 720
	case "1d":
		return 1440
	case "3d":
		return 4320
	case "1w":
		return 10080
	default:
		return 0
	}
}

// calculateIntradaySeries 计算日内序列数据
func calculateIntradaySeries(klines []Kline) *IntradayData {
	data := &IntradayData{
		MidPrices:   make([]float64, 0, 10),
		EMA20Values: make([]float64, 0, 10),
		MACDValues:  make([]float64, 0, 10),
		RSI7Values:  make([]float64, 0, 10),
		RSI14Values: make([]float64, 0, 10),
		Volume:      make([]float64, 0, 10),
	}

	// 获取最新 10 个数据点
	start := max(len(klines)-10, 0)

	for i := start; i < len(klines); i++ {
		data.MidPrices = append(data.MidPrices, klines[i].Close)
		data.Volume = append(data.Volume, klines[i].Volume)

		// 计算每个点的 EMA20
		if i >= 19 {
			ema20 := calculateEMA(klines[:i+1], 20)
			data.EMA20Values = append(data.EMA20Values, ema20)
		}

		// 计算每个点的 MACD
		if i >= 25 {
			macd := calculateMACD(klines[:i+1])
			data.MACDValues = append(data.MACDValues, macd)
		}

		// 计算每个点的 RSI
		if i >= 7 {
			rsi7 := calculateRSI(klines[:i+1], 7)
			data.RSI7Values = append(data.RSI7Values, rsi7)
		}
		if i >= 14 {
			rsi14 := calculateRSI(klines[:i+1], 14)
			data.RSI14Values = append(data.RSI14Values, rsi14)
		}
	}

	// 计算 3 分钟 ATR14
	data.ATR14 = calculateATR(klines, 14)

	return data
}

// calculateLongerTermData 计算较长期数据
func calculateLongerTermData(klines []Kline) *LongerTermData {
	data := &LongerTermData{
		MACDValues:  make([]float64, 0, 10),
		RSI14Values: make([]float64, 0, 10),
	}

	// 计算 EMA
	data.EMA20 = calculateEMA(klines, 20)
	data.EMA50 = calculateEMA(klines, 50)

	// 计算 ATR
	data.ATR3 = calculateATR(klines, 3)
	data.ATR14 = calculateATR(klines, 14)

	// 计算成交量
	if len(klines) > 0 {
		data.CurrentVolume = klines[len(klines)-1].Volume
		// 计算平均成交量
		sum := 0.0
		for _, k := range klines {
			sum += k.Volume
		}
		data.AverageVolume = sum / float64(len(klines))
	}

	// 计算 MACD 和 RSI 序列
	start := max(len(klines)-10, 0)

	for i := start; i < len(klines); i++ {
		if i >= 25 {
			macd := calculateMACD(klines[:i+1])
			data.MACDValues = append(data.MACDValues, macd)
		}
		if i >= 14 {
			rsi14 := calculateRSI(klines[:i+1], 14)
			data.RSI14Values = append(data.RSI14Values, rsi14)
		}
	}

	return data
}

// GetBoxData 获取 1 小时 K 线并计算 symbol 的箱体数据
func GetBoxData(symbol string) (*BoxData, error) {
	symbol = Normalize(symbol)

	// 获取 500 根 1 小时 K 线
	var klines []Kline
	var err error

	if IsXyzDexAsset(symbol) {
		klines, err = getKlinesFromHyperliquid(symbol, "1h", LongBoxPeriod)
	} else {
		klines, err = getKlinesFromCoinAnk(symbol, "1h", "binance", LongBoxPeriod)
	}

	if err != nil {
		return nil, fmt.Errorf("failed to get 1h klines: %w", err)
	}

	if len(klines) == 0 {
		return nil, fmt.Errorf("no kline data available")
	}

	currentPrice := klines[len(klines)-1].Close

	return calculateBoxData(klines, currentPrice), nil
}

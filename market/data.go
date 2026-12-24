package market

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net/http"
	"nofx/logger"
	"nofx/provider/hyperliquid"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

// FundingRateCache 是资金费率缓存结构
// Binance 资金费率每 8 小时才更新一次，使用 1 小时缓存可显著减少 API 调用
type FundingRateCache struct {
	Rate      float64
	UpdatedAt time.Time
}

var (
	fundingRateMap sync.Map // 映射类型：map[string]*FundingRateCache
	frCacheTTL     = 1 * time.Hour
)

// Get 获取指定代币的市场数据（默认使用 Binance 数据）
func Get(symbol string) (*Data, error) {
	return GetWithExchange(symbol, "binance")
}

// GetWithExchange 使用交易所专用数据获取指定代币的市场数据
func GetWithExchange(symbol, exchange string) (*Data, error) {
	return GetWithExchangeContext(context.Background(), symbol, exchange)
}

func GetWithExchangeContext(ctx context.Context, symbol, exchange string) (*Data, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	var klines3m, klines4h []Kline
	var err error
	// 规范化交易符号
	symbol = Normalize(symbol)

	// 检查是否为 xyz dex 资产（使用 Hyperliquid API）
	isXyzAsset := IsXyzDexAsset(symbol)

	// 对于 hyperliquid 交易所，也使用 Hyperliquid API
	useHyperliquidAPI := isXyzAsset || strings.ToLower(exchange) == "hyperliquid"

	// 获取 3 分钟 K 线数据（xyz 资产可能没有 3 分钟周期，改用 5 分钟）
	if useHyperliquidAPI {
		// 对 xyz dex 资产使用 Hyperliquid API（因 3 分钟可能不可用而使用 5 分钟）
		klines3m, err = getKlinesFromHyperliquidContext(ctx, symbol, "5m", 100)
		if err != nil {
			return nil, fmt.Errorf("Failed to get 5-minute K-line from Hyperliquid: %v", err)
		}
	} else {
		// 普通加密资产使用 CoinAnk，并按交易所获取数据
		klines3m, err = getKlinesFromCoinAnkContext(ctx, symbol, "3m", exchange, 100)
		if err != nil {
			return nil, fmt.Errorf("Failed to get 3-minute K-line from CoinAnk (%s): %v", exchange, err)
		}
	}

	// 数据陈旧检测：防止 DOGEUSDT 式价格冻结问题
	if isStaleData(klines3m, symbol) {
		logger.Infof("⚠️  警告：%s 检测到陈旧数据（价格连续冻结），跳过该 symbol", symbol)
		return nil, fmt.Errorf("%s data is stale, possible cache failure", symbol)
	}

	// 获取 4 小时 K 线数据
	if useHyperliquidAPI {
		klines4h, err = getKlinesFromHyperliquidContext(ctx, symbol, "4h", 100)
		if err != nil {
			return nil, fmt.Errorf("Failed to get 4-hour K-line from Hyperliquid: %v", err)
		}
	} else {
		klines4h, err = getKlinesFromCoinAnkContext(ctx, symbol, "4h", exchange, 100)
		if err != nil {
			return nil, fmt.Errorf("Failed to get 4-hour K-line from CoinAnk (%s): %v", exchange, err)
		}
	}

	// 检查数据是否为空
	if len(klines3m) == 0 {
		return nil, fmt.Errorf("3-minute K-line data is empty")
	}
	if len(klines4h) == 0 {
		return nil, fmt.Errorf("4-hour K-line data is empty")
	}

	// 计算当前指标（基于最新 3 分钟数据）
	currentPrice := klines3m[len(klines3m)-1].Close
	currentEMA20 := calculateEMA(klines3m, 20)
	currentMACD := calculateMACD(klines3m)
	currentRSI7 := calculateRSI(klines3m, 7)

	// 计算价格变化百分比
	// 1 小时涨跌幅 = 20 根 3 分钟 K 线前的价格
	priceChange1h := 0.0
	if len(klines3m) >= 21 { // 至少需要 21 根 K 线（当前 + 之前 20 根）
		price1hAgo := klines3m[len(klines3m)-21].Close
		if price1hAgo > 0 {
			priceChange1h = ((currentPrice - price1hAgo) / price1hAgo) * 100
		}
	}

	// 4 小时涨跌幅 = 1 根 4 小时 K 线前的价格
	priceChange4h := 0.0
	if len(klines4h) >= 2 {
		price4hAgo := klines4h[len(klines4h)-2].Close
		if price4hAgo > 0 {
			priceChange4h = ((currentPrice - price4hAgo) / price4hAgo) * 100
		}
	}

	// 获取 OI 数据
	oiData, err := getOpenInterestDataContext(ctx, symbol)
	if err != nil {
		// OI 获取失败不影响整体结果，使用默认值
		oiData = &OIData{Latest: 0, Average: 0}
	}

	// 获取资金费率
	fundingRate, _ := getFundingRateContext(ctx, symbol)
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	// 计算日内序列数据
	intradayData := calculateIntradaySeries(klines3m)

	// 计算较长期数据
	longerTermData := calculateLongerTermData(klines4h)

	return &Data{
		Symbol:            symbol,
		CurrentPrice:      currentPrice,
		PriceChange1h:     priceChange1h,
		PriceChange4h:     priceChange4h,
		CurrentEMA20:      currentEMA20,
		CurrentMACD:       currentMACD,
		CurrentRSI7:       currentRSI7,
		OpenInterest:      oiData,
		FundingRate:       fundingRate,
		IntradaySeries:    intradayData,
		LongerTermContext: longerTermData,
	}, nil
}

// GetWithTimeframes 获取指定多个时间周期的市场数据
// timeframes：时间周期列表，例如 ["5m", "15m", "1h", "4h"]
// primaryTimeframe：主时间周期（用于计算当前指标），默认为 timeframes[0]
// count：每个时间周期的 K 线数量
func GetWithTimeframes(symbol string, timeframes []string, primaryTimeframe string, count int) (*Data, error) {
	return GetWithTimeframesContext(context.Background(), symbol, timeframes, primaryTimeframe, count)
}

// GetWithTimeframesContext 在 K 线、持仓量和资金费率请求间传播取消信号。
func GetWithTimeframesContext(ctx context.Context, symbol string, timeframes []string, primaryTimeframe string, count int) (*Data, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	symbol = Normalize(symbol)

	if len(timeframes) == 0 {
		return nil, fmt.Errorf("at least one timeframe is required")
	}

	// 如果未指定主时间周期，则使用第一个
	if primaryTimeframe == "" {
		primaryTimeframe = timeframes[0]
	}

	// 确保主时间周期位于列表中
	hasPrimary := slices.Contains(timeframes, primaryTimeframe)
	if !hasPrimary {
		timeframes = append([]string{primaryTimeframe}, timeframes...)
	}

	// 存储所有时间周期的数据
	timeframeData := make(map[string]*TimeframeSeriesData)
	var primaryKlines []Kline

	// 检查是否为 xyz dex 资产（使用 Hyperliquid API）
	isXyzAsset := IsXyzDexAsset(symbol)

	// 获取每个时间周期的 K 线数据
	for _, tf := range timeframes {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		var klines []Kline
		var err error

		if isXyzAsset {
			// 对 xyz dex 资产使用 Hyperliquid API
			klines, err = getKlinesFromHyperliquidContext(ctx, symbol, tf, 200)
			if err != nil {
				logger.Infof("⚠️ 从 Hyperliquid 获取 %s %s K 线失败：%v", symbol, tf, err)
				continue
			}
		} else {
			// 普通加密资产使用 CoinAnk（默认 Binance）
			klines, err = getKlinesFromCoinAnkContext(ctx, symbol, tf, "binance", 200)
			if err != nil {
				logger.Infof("⚠️ 从 CoinAnk 获取 %s %s K 线失败：%v", symbol, tf, err)
				continue
			}
		}

		if len(klines) == 0 {
			logger.Infof("⚠️ %s %s K 线数据为空", symbol, tf)
			continue
		}

		// 保存主时间周期 K 线以计算基础指标
		if tf == primaryTimeframe {
			primaryKlines = klines
		}

		// 计算此时间周期的序列数据（使用配置中的 count）
		seriesData := calculateTimeframeSeries(klines, tf, count)
		timeframeData[tf] = seriesData
	}

	// 如果主时间周期数据为空，返回错误
	if len(primaryKlines) == 0 {
		return nil, fmt.Errorf("Primary timeframe %s K-line data is empty", primaryTimeframe)
	}

	// 数据陈旧检测
	if isStaleData(primaryKlines, symbol) {
		logger.Infof("⚠️  警告：%s 检测到陈旧数据（价格连续冻结），跳过该 symbol", symbol)
		return nil, fmt.Errorf("%s data is stale, possible cache failure", symbol)
	}

	// 计算当前指标（基于主时间周期最新数据）
	currentPrice := primaryKlines[len(primaryKlines)-1].Close
	currentEMA20 := calculateEMA(primaryKlines, 20)
	currentMACD := calculateMACD(primaryKlines)
	currentRSI7 := calculateRSI(primaryKlines, 7)

	// 计算价格变化
	priceChange1h := calculatePriceChangeByBars(primaryKlines, primaryTimeframe, 60)  // 1 小时
	priceChange4h := calculatePriceChangeByBars(primaryKlines, primaryTimeframe, 240) // 4 小时

	// 获取 OI 数据
	oiData, err := getOpenInterestDataContext(ctx, symbol)
	if err != nil {
		oiData = &OIData{Latest: 0, Average: 0}
	}

	// 获取资金费率
	fundingRate, _ := getFundingRateContext(ctx, symbol)
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	return &Data{
		Symbol:        symbol,
		CurrentPrice:  currentPrice,
		PriceChange1h: priceChange1h,
		PriceChange4h: priceChange4h,
		CurrentEMA20:  currentEMA20,
		CurrentMACD:   currentMACD,
		CurrentRSI7:   currentRSI7,
		OpenInterest:  oiData,
		FundingRate:   fundingRate,
		TimeframeData: timeframeData,
	}, nil
}

// getOpenInterestData 获取 OI 数据
func getOpenInterestData(symbol string) (*OIData, error) {
	return getOpenInterestDataContext(context.Background(), symbol)
}

func getOpenInterestDataContext(ctx context.Context, symbol string) (*OIData, error) {
	url := fmt.Sprintf("https://fapi.binance.com/fapi/v1/openInterest?symbol=%s", symbol)

	apiClient := NewAPIClient()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	resp, err := apiClient.client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, err
	}

	var result struct {
		OpenInterest string `json:"openInterest"`
		Symbol       string `json:"symbol"`
		Time         int64  `json:"time"`
	}

	if err := json.Unmarshal(body, &result); err != nil {
		return nil, err
	}

	oi, _ := strconv.ParseFloat(result.OpenInterest, 64)

	return &OIData{
		Latest:  oi,
		Average: oi * 0.999, // 近似平均值
	}, nil
}

// getFundingRate 获取资金费率（优化：使用 1 小时缓存）
func getFundingRate(symbol string) (float64, error) {
	return getFundingRateContext(context.Background(), symbol)
}

func getFundingRateContext(ctx context.Context, symbol string) (float64, error) {
	// 检查缓存（有效期 1 小时）
	// 资金费率每 8 小时才更新一次，1 小时缓存非常合理
	if cached, ok := fundingRateMap.Load(symbol); ok {
		cache := cached.(*FundingRateCache)
		if time.Since(cache.UpdatedAt) < frCacheTTL {
			// 缓存命中，直接返回
			return cache.Rate, nil
		}
	}

	// 缓存已过期或不存在时调用 API
	url := fmt.Sprintf("https://fapi.binance.com/fapi/v1/premiumIndex?symbol=%s", symbol)

	apiClient := NewAPIClient()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return 0, err
	}
	resp, err := apiClient.client.Do(req)
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return 0, err
	}

	var result struct {
		Symbol          string `json:"symbol"`
		MarkPrice       string `json:"markPrice"`
		IndexPrice      string `json:"indexPrice"`
		LastFundingRate string `json:"lastFundingRate"`
		NextFundingTime int64  `json:"nextFundingTime"`
		InterestRate    string `json:"interestRate"`
		Time            int64  `json:"time"`
	}

	if err := json.Unmarshal(body, &result); err != nil {
		return 0, err
	}

	rate, _ := strconv.ParseFloat(result.LastFundingRate, 64)

	// 更新缓存
	fundingRateMap.Store(symbol, &FundingRateCache{
		Rate:      rate,
		UpdatedAt: time.Now(),
	})

	return rate, nil
}

// Format 格式化并输出市场数据
func Format(data *Data) string {
	var sb strings.Builder

	// 按动态精度格式化价格
	priceStr := formatPriceWithDynamicPrecision(data.CurrentPrice)
	sb.WriteString(fmt.Sprintf("current_price = %s, current_ema20 = %.3f, current_macd = %.3f, current_rsi (7 period) = %.3f\n\n",
		priceStr, data.CurrentEMA20, data.CurrentMACD, data.CurrentRSI7))

	sb.WriteString(fmt.Sprintf("In addition, here is the latest %s open interest and funding rate for perps:\n\n",
		data.Symbol))

	if data.OpenInterest != nil {
		// 按动态精度格式化 OI 数据
		oiLatestStr := formatPriceWithDynamicPrecision(data.OpenInterest.Latest)
		oiAverageStr := formatPriceWithDynamicPrecision(data.OpenInterest.Average)
		sb.WriteString(fmt.Sprintf("Open Interest: Latest: %s Average: %s\n\n",
			oiLatestStr, oiAverageStr))
	}

	sb.WriteString(fmt.Sprintf("Funding Rate: %.2e\n\n", data.FundingRate))

	if data.IntradaySeries != nil {
		sb.WriteString("Intraday series (3‑minute intervals, oldest → latest):\n\n")

		if len(data.IntradaySeries.MidPrices) > 0 {
			sb.WriteString(fmt.Sprintf("Mid prices: %s\n\n", formatFloatSlice(data.IntradaySeries.MidPrices)))
		}

		if len(data.IntradaySeries.EMA20Values) > 0 {
			sb.WriteString(fmt.Sprintf("EMA indicators (20‑period): %s\n\n", formatFloatSlice(data.IntradaySeries.EMA20Values)))
		}

		if len(data.IntradaySeries.MACDValues) > 0 {
			sb.WriteString(fmt.Sprintf("MACD indicators: %s\n\n", formatFloatSlice(data.IntradaySeries.MACDValues)))
		}

		if len(data.IntradaySeries.RSI7Values) > 0 {
			sb.WriteString(fmt.Sprintf("RSI indicators (7‑Period): %s\n\n", formatFloatSlice(data.IntradaySeries.RSI7Values)))
		}

		if len(data.IntradaySeries.RSI14Values) > 0 {
			sb.WriteString(fmt.Sprintf("RSI indicators (14‑Period): %s\n\n", formatFloatSlice(data.IntradaySeries.RSI14Values)))
		}

		if len(data.IntradaySeries.Volume) > 0 {
			sb.WriteString(fmt.Sprintf("Volume: %s\n\n", formatFloatSlice(data.IntradaySeries.Volume)))
		}

		sb.WriteString(fmt.Sprintf("3m ATR (14‑period): %.3f\n\n", data.IntradaySeries.ATR14))
	}

	if data.LongerTermContext != nil {
		sb.WriteString("Longer‑term context (4‑hour timeframe):\n\n")

		sb.WriteString(fmt.Sprintf("20‑Period EMA: %.3f vs. 50‑Period EMA: %.3f\n\n",
			data.LongerTermContext.EMA20, data.LongerTermContext.EMA50))

		sb.WriteString(fmt.Sprintf("3‑Period ATR: %.3f vs. 14‑Period ATR: %.3f\n\n",
			data.LongerTermContext.ATR3, data.LongerTermContext.ATR14))

		sb.WriteString(fmt.Sprintf("Current Volume: %.3f vs. Average Volume: %.3f\n\n",
			data.LongerTermContext.CurrentVolume, data.LongerTermContext.AverageVolume))

		if len(data.LongerTermContext.MACDValues) > 0 {
			sb.WriteString(fmt.Sprintf("MACD indicators: %s\n\n", formatFloatSlice(data.LongerTermContext.MACDValues)))
		}

		if len(data.LongerTermContext.RSI14Values) > 0 {
			sb.WriteString(fmt.Sprintf("RSI indicators (14‑Period): %s\n\n", formatFloatSlice(data.LongerTermContext.RSI14Values)))
		}
	}

	// 多时间周期数据（新增）
	if len(data.TimeframeData) > 0 {
		// 按时间周期排序输出
		timeframeOrder := []string{"1m", "3m", "5m", "15m", "30m", "1h", "2h", "4h", "6h", "8h", "12h", "1d", "3d", "1w"}
		for _, tf := range timeframeOrder {
			if tfData, ok := data.TimeframeData[tf]; ok {
				sb.WriteString(fmt.Sprintf("=== %s Timeframe ===\n\n", strings.ToUpper(tf)))
				formatTimeframeData(&sb, tfData)
			}
		}
	}

	return sb.String()
}

// formatTimeframeData 格式化单个时间周期的数据
func formatTimeframeData(sb *strings.Builder, data *TimeframeSeriesData) {
	// 如果 K 线数据可用，使用 OHLCV 表格格式
	if len(data.Klines) > 0 {
		sb.WriteString("Time(UTC)      Open      High      Low       Close     Volume\n")
		for i, k := range data.Klines {
			t := time.Unix(k.Time/1000, 0).UTC()
			timeStr := t.Format("01-02 15:04")
			marker := ""
			if i == len(data.Klines)-1 {
				marker = "  <- current"
			}
			sb.WriteString(fmt.Sprintf("%-14s %-9.4f %-9.4f %-9.4f %-9.4f %-12.2f%s\n",
				timeStr, k.Open, k.High, k.Low, k.Close, k.Volume, marker))
		}
		sb.WriteString("\n")
	} else if len(data.MidPrices) > 0 {
		// 回退到旧格式以保持向后兼容
		sb.WriteString(fmt.Sprintf("Mid prices: %s\n\n", formatFloatSlice(data.MidPrices)))
		if len(data.Volume) > 0 {
			sb.WriteString(fmt.Sprintf("Volume: %s\n\n", formatFloatSlice(data.Volume)))
		}
	}

	// 技术指标
	if len(data.EMA20Values) > 0 {
		sb.WriteString(fmt.Sprintf("EMA20: %s\n", formatFloatSlice(data.EMA20Values)))
	}

	if len(data.EMA50Values) > 0 {
		sb.WriteString(fmt.Sprintf("EMA50: %s\n", formatFloatSlice(data.EMA50Values)))
	}

	if len(data.MACDValues) > 0 {
		sb.WriteString(fmt.Sprintf("MACD: %s\n", formatFloatSlice(data.MACDValues)))
	}

	if len(data.RSI7Values) > 0 {
		sb.WriteString(fmt.Sprintf("RSI7: %s\n", formatFloatSlice(data.RSI7Values)))
	}

	if len(data.RSI14Values) > 0 {
		sb.WriteString(fmt.Sprintf("RSI14: %s\n", formatFloatSlice(data.RSI14Values)))
	}

	if data.ATR14 > 0 {
		sb.WriteString(fmt.Sprintf("ATR14: %.4f\n", data.ATR14))
	}

	sb.WriteString("\n")
}

// formatPriceWithDynamicPrecision 根据价格区间动态选择精度
// 这完美支持从超低价 meme 币（< 0.0001）到 BTC/ETH 的所有币种
func formatPriceWithDynamicPrecision(price float64) string {
	switch {
	case price < 0.0001:
		// 超低价 meme 币：1000SATS、1000WHY、DOGS
		// 0.00002070 → "0.00002070"（8 位小数）
		return fmt.Sprintf("%.8f", price)
	case price < 0.001:
		// 低价 meme 币：NEIRO、HMSTR、HOT、NOT
		// 0.00015060 → "0.000151"（6 位小数）
		return fmt.Sprintf("%.6f", price)
	case price < 0.01:
		// 中低价币种：PEPE、SHIB、MEME
		// 0.00556800 → "0.005568"（6 位小数）
		return fmt.Sprintf("%.6f", price)
	case price < 1.0:
		// 低价币种：ASTER、DOGE、ADA、TRX
		// 0.9954 → "0.9954"（4 位小数）
		return fmt.Sprintf("%.4f", price)
	case price < 100:
		// 中价币种：SOL、AVAX、LINK、MATIC
		// 23.4567 → "23.4567"（4 位小数）
		return fmt.Sprintf("%.4f", price)
	default:
		// 高价币种：BTC、ETH（节省 token）
		// 45678.9123 → "45678.91"（2 位小数）
		return fmt.Sprintf("%.2f", price)
	}
}

// formatFloatSlice 将 float64 切片格式化为字符串（使用动态精度）
func formatFloatSlice(values []float64) string {
	strValues := make([]string, len(values))
	for i, v := range values {
		strValues[i] = formatPriceWithDynamicPrecision(v)
	}
	return "[" + strings.Join(strValues, ", ") + "]"
}

// 不应添加 USDT 后缀的 xyz dex 资产
var xyzDexAssets = map[string]bool{
	// Stocks
	"TSLA": true, "NVDA": true, "AAPL": true, "MSFT": true, "META": true,
	"AMZN": true, "GOOGL": true, "AMD": true, "COIN": true, "NFLX": true,
	"PLTR": true, "HOOD": true, "INTC": true, "MSTR": true, "TSM": true,
	"ORCL": true, "MU": true, "RIVN": true, "COST": true, "LLY": true,
	"CRCL": true, "SKHX": true, "SNDK": true,
	// Forex
	"EUR": true, "JPY": true,
	// Commodities
	"GOLD": true, "SILVER": true,
	// Index
	"XYZ100": true,
}

// IsXyzDexAsset 检查 symbol 是否为 xyz dex 资产
func IsXyzDexAsset(symbol string) bool {
	base := strings.ToUpper(symbol)
	if strings.HasSuffix(base, "-USDC") || strings.HasPrefix(strings.ToLower(base), "xyz:") {
		return hyperliquid.IsXYZAsset(base)
	}
	// 移除任意前缀/后缀
	base = strings.TrimPrefix(base, "XYZ:")
	for _, suffix := range []string{"USDT", "USD", "-USDC"} {
		if before, ok := strings.CutSuffix(base, suffix); ok {
			base = before
			break
		}
	}
	return xyzDexAssets[base] || hyperliquid.IsXYZAsset(base)
}

// Normalize 规范化 symbol
// 对于加密货币：确保其为 USDT 交易对
// 对于 xyz dex 资产（股票、外汇、商品）：使用 xyz: 前缀，不添加 USDT 后缀
func Normalize(symbol string) string {
	symbol = strings.ToUpper(symbol)
	if strings.HasSuffix(symbol, "-USDC") {
		return hyperliquid.FormatCoinForAPI(symbol)
	}

	// 检查是否为 xyz DEX 资产
	if IsXyzDexAsset(symbol) {
		return hyperliquid.FormatCoinForAPI(symbol)
	}

	// 移除交易所专用分隔符（Gate 使用 BTC_USDT，OKX 使用 BTC-USDT-SWAP）
	symbol = strings.ReplaceAll(symbol, "_", "")
	symbol = strings.ReplaceAll(symbol, "-SWAP", "")
	symbol = strings.ReplaceAll(symbol, "-", "")

	// 对于普通加密资产
	if strings.HasSuffix(symbol, "USDT") {
		return symbol
	}
	return symbol + "USDT"
}

// parseFloat 解析浮点数值
func parseFloat(v any) (float64, error) {
	switch val := v.(type) {
	case string:
		return strconv.ParseFloat(val, 64)
	case float64:
		return val, nil
	case int:
		return float64(val), nil
	case int64:
		return float64(val), nil
	default:
		return 0, fmt.Errorf("unsupported type: %T", v)
	}
}

// BuildDataFromKlines 根据预加载的 K 线序列构建市场数据快照。
func BuildDataFromKlines(symbol string, primary []Kline, longer []Kline) (*Data, error) {
	if len(primary) == 0 {
		return nil, fmt.Errorf("primary series is empty")
	}

	symbol = Normalize(symbol)
	current := primary[len(primary)-1]
	currentPrice := current.Close

	data := &Data{
		Symbol:            symbol,
		CurrentPrice:      currentPrice,
		CurrentEMA20:      calculateEMA(primary, 20),
		CurrentMACD:       calculateMACD(primary),
		CurrentRSI7:       calculateRSI(primary, 7),
		PriceChange1h:     priceChangeFromSeries(primary, time.Hour),
		PriceChange4h:     priceChangeFromSeries(primary, 4*time.Hour),
		OpenInterest:      &OIData{Latest: 0, Average: 0},
		FundingRate:       0,
		IntradaySeries:    calculateIntradaySeries(primary),
		LongerTermContext: nil,
	}

	if len(longer) > 0 {
		data.LongerTermContext = calculateLongerTermData(longer)
	}

	return data, nil
}

func priceChangeFromSeries(series []Kline, duration time.Duration) float64 {
	if len(series) == 0 || duration <= 0 {
		return 0
	}
	last := series[len(series)-1]
	target := last.CloseTime - duration.Milliseconds()
	for _, serie := range slices.Backward(series) {
		if serie.CloseTime <= target {
			price := serie.Close
			if price > 0 {
				return ((last.Close - price) / price) * 100
			}
			break
		}
	}
	return 0
}

// isStaleData 检测陈旧数据（连续价格冻结）
// 修复 DOGEUSDT 式问题：连续 N 个周期价格完全不变表明数据源异常
func isStaleData(klines []Kline, symbol string) bool {
	if len(klines) < 5 {
		return false // 数据不足，无法判断
	}

	// 检测阈值：连续 5 个 3 分钟周期价格不变（15 分钟无波动）
	const stalePriceThreshold = 5
	const priceTolerancePct = 0.0001 // 0.01% 波动容差（避免误报）

	// 取最后 stalePriceThreshold 根 K 线
	recentKlines := klines[len(klines)-stalePriceThreshold:]
	firstPrice := recentKlines[0].Close

	// 检查所有价格是否都在容差内
	for i := 1; i < len(recentKlines); i++ {
		priceDiff := math.Abs(recentKlines[i].Close-firstPrice) / firstPrice
		if priceDiff > priceTolerancePct {
			return false // 存在价格波动，数据正常
		}
	}

	// 额外检查：MACD 与成交量
	// 如果价格未变但 MACD/成交量显示正常波动，可能是真实市场行情（波动率极低）
	// 检查成交量是否也为 0（数据完全冻结）
	allVolumeZero := true
	for _, k := range recentKlines {
		if k.Volume > 0 {
			allVolumeZero = false
			break
		}
	}

	if allVolumeZero {
		logger.Infof("⚠️  %s 确认为陈旧数据：价格冻结且成交量为零", symbol)
		return true
	}

	// 价格冻结但有成交量：可能是波动率极低的市场，予以放行但记录警告
	logger.Infof("⚠️  %s 检测到价格极度稳定（连续 %d 个周期无波动），但成交量正常", symbol, stalePriceThreshold)
	return false
}

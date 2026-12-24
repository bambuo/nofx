package api

import (
	"context"
	"fmt"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"

	"nofx/logger"
	"nofx/market"
	"nofx/provider/alpaca"
	"nofx/provider/coinank/coinank_api"
	"nofx/provider/coinank/coinank_enum"
	"nofx/provider/hyperliquid"
	"nofx/provider/twelvedata"

	"github.com/gin-gonic/gin"
)

// handleKlines K 线数据（通过 coinank 支持多个交易所）
func (s *Server) handleKlines(c *gin.Context) {
	// 获取查询参数
	symbol := c.Query("symbol")
	if symbol == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "symbol parameter is required"})
		return
	}

	interval := c.DefaultQuery("interval", "5m")
	exchange := c.DefaultQuery("exchange", "binance") // 为向后兼容默认使用 binance
	limitStr := c.DefaultQuery("limit", "1000")
	limit, err := strconv.Atoi(limitStr)
	if err != nil || limit <= 0 {
		limit = 1000
	}

	// Coinank API 每次请求最多返回 1500 根 K 线
	if limit > 1500 {
		limit = 1500
	}

	var klines []market.Kline
	exchangeLower := strings.ToLower(exchange)

	// 根据交易所类型路由到相应数据源
	switch exchangeLower {
	case "alpaca":
		// 美股通过 Alpaca
		klines, err = s.getKlinesFromAlpaca(symbol, interval, limit)
		if err != nil {
			SafeInternalError(c, "Get klines from Alpaca", err)
			return
		}
	case "forex", "metals":
		// 外汇和金属通过 Twelve Data
		klines, err = s.getKlinesFromTwelveData(symbol, interval, limit)
		if err != nil {
			SafeInternalError(c, "Get klines from TwelveData", err)
			return
		}
	case "hyperliquid", "hyperliquid-xyz", "xyz":
		// Hyperliquid 原生 API —— 同时支持加密永续合约和股票永续合约（xyz dex）
		klines, err = s.getKlinesFromHyperliquid(symbol, interval, limit)
		if err != nil {
			SafeInternalError(c, "Get klines from Hyperliquid", err)
			return
		}
	default:
		// 加密交易所通过 CoinAnk
		symbol = market.Normalize(symbol)
		klines, err = s.getKlinesFromCoinank(symbol, interval, exchange, limit)
		if err != nil {
			SafeInternalError(c, "Get klines from CoinAnk", err)
			return
		}
	}

	c.JSON(http.StatusOK, klines)
}

// getKlinesFromCoinank 通过 coinank 免费/开放 API 获取多个交易所的 K 线数据
func (s *Server) getKlinesFromCoinank(symbol, interval, exchange string, limit int) ([]market.Kline, error) {
	// 将 exchange 字符串映射到 coinank 枚举
	var coinankExchange coinank_enum.Exchange
	switch strings.ToLower(exchange) {
	case "binance":
		coinankExchange = coinank_enum.Binance
	case "bybit":
		coinankExchange = coinank_enum.Bybit
	case "okx":
		coinankExchange = coinank_enum.Okex
	case "bitget":
		coinankExchange = coinank_enum.Bitget
	case "gate":
		coinankExchange = coinank_enum.Gate
	case "aster":
		coinankExchange = coinank_enum.Aster
	case "lighter":
		// Lighter 没有直接的 CoinAnk 支持，使用 Binance 数据回退
		coinankExchange = coinank_enum.Binance
	case "kucoin":
		// KuCoin 没有直接的 CoinAnk 支持，使用 Binance 数据回退
		coinankExchange = coinank_enum.Binance
	default:
		// 任何未知交易所默认使用 Binance
		logger.Warnf("⚠️ Unknown exchange '%s', defaulting to Binance for CoinAnk", exchange)
		coinankExchange = coinank_enum.Binance
	}

	// 将 interval 字符串映射到 coinank 枚举
	var coinankInterval coinank_enum.Interval
	switch interval {
	case "1s":
		coinankInterval = coinank_enum.Second1
	case "5s":
		coinankInterval = coinank_enum.Second5
	case "10s":
		coinankInterval = coinank_enum.Second10
	case "30s":
		coinankInterval = coinank_enum.Second30
	case "1m":
		coinankInterval = coinank_enum.Minute1
	case "3m":
		coinankInterval = coinank_enum.Minute3
	case "5m":
		coinankInterval = coinank_enum.Minute5
	case "10m":
		coinankInterval = coinank_enum.Minute10
	case "15m":
		coinankInterval = coinank_enum.Minute15
	case "30m":
		coinankInterval = coinank_enum.Minute30
	case "1h":
		coinankInterval = coinank_enum.Hour1
	case "2h":
		coinankInterval = coinank_enum.Hour2
	case "4h":
		coinankInterval = coinank_enum.Hour4
	case "6h":
		coinankInterval = coinank_enum.Hour6
	case "8h":
		coinankInterval = coinank_enum.Hour8
	case "12h":
		coinankInterval = coinank_enum.Hour12
	case "1d":
		coinankInterval = coinank_enum.Day1
	case "3d":
		coinankInterval = coinank_enum.Day3
	case "1w":
		coinankInterval = coinank_enum.Week1
	case "1M":
		coinankInterval = coinank_enum.Month1
	default:
		return nil, fmt.Errorf("unsupported interval for coinank: %s", interval)
	}

	// 为不同交易所转换 symbol 格式
	// OKX 使用 "BTC-USDT-SWAP" 格式而非 "BTCUSDT"
	apiSymbol := symbol
	if coinankExchange == coinank_enum.Okex {
		// 将 BTCUSDT 转换为 BTC-USDT-SWAP
		if before, ok := strings.CutSuffix(symbol, "USDT"); ok {
			base := before
			apiSymbol = fmt.Sprintf("%s-USDT-SWAP", base)
		}
	}

	// 调用 coinank 免费/开放 API（无需身份验证）
	ctx := context.Background()
	ts := time.Now().UnixMilli()
	// 使用 "To" 侧从当前时间向前查找（获取历史 K 线）
	coinankKlines, err := coinank_api.Kline(ctx, apiSymbol, coinankExchange, ts, coinank_enum.To, limit, coinankInterval)
	if err != nil {
		// 免费 API 不支持所有交易所（例如 OKX、Bitget）
		// 回退到 Binance 数据作为参考
		if coinankExchange != coinank_enum.Binance {
			logger.Warnf("⚠️ CoinAnk free API doesn't support %s, falling back to Binance data", coinankExchange)
			coinankKlines, err = coinank_api.Kline(ctx, symbol, coinank_enum.Binance, ts, coinank_enum.To, limit, coinankInterval)
			if err != nil {
				return nil, fmt.Errorf("coinank API error (fallback): %w", err)
			}
		} else {
			return nil, fmt.Errorf("coinank API error: %w", err)
		}
	}

	// 将 coinank K 线格式转换为 market.Kline 格式
	// Coinank：Volume = BTC 数量，Quantity = USDT 成交额
	klines := make([]market.Kline, len(coinankKlines))
	for i, ck := range coinankKlines {
		klines[i] = market.Kline{
			OpenTime:    ck.StartTime,
			Open:        ck.Open,
			High:        ck.High,
			Low:         ck.Low,
			Close:       ck.Close,
			Volume:      ck.Volume,   // BTC 数量
			QuoteVolume: ck.Quantity, // USDT 成交额
			CloseTime:   ck.EndTime,
		}
	}

	return klines, nil
}

// getKlinesFromAlpaca 从 Alpaca API 获取美股 K 线数据
func (s *Server) getKlinesFromAlpaca(symbol, interval string, limit int) ([]market.Kline, error) {
	// 创建 Alpaca 客户端
	client := alpaca.NewClient()

	// 将 interval 映射为 Alpaca 时间周期格式
	timeframe := alpaca.MapTimeframe(interval)

	// 从 Alpaca 获取 K 线
	ctx := context.Background()
	bars, err := client.GetBars(ctx, symbol, timeframe, limit)
	if err != nil {
		return nil, fmt.Errorf("alpaca API error: %w", err)
	}

	// 将 Alpaca K 线转换为 market.Kline 格式
	klines := make([]market.Kline, len(bars))
	for i, bar := range bars {
		klines[i] = market.Kline{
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

// getKlinesFromTwelveData 从 Twelve Data API 获取外汇和金属 K 线数据
func (s *Server) getKlinesFromTwelveData(symbol, interval string, limit int) ([]market.Kline, error) {
	// 创建 Twelve Data 客户端
	client := twelvedata.NewClient()

	// 将 interval 映射为 Twelve Data 时间周期格式
	timeframe := twelvedata.MapTimeframe(interval)

	// 从 Twelve Data 获取时间序列
	ctx := context.Background()
	result, err := client.GetTimeSeries(ctx, symbol, timeframe, limit)
	if err != nil {
		return nil, fmt.Errorf("twelvedata API error: %w", err)
	}

	// 将 Twelve Data K 线转换为 market.Kline 格式
	// 注意：Twelve Data 返回的 K 线为倒序（最新在前）
	klines := make([]market.Kline, len(result.Values))
	for i, bar := range result.Values {
		open, high, low, close, volume, timestamp, err := twelvedata.ParseBar(bar)
		if err != nil {
			logger.Warnf("⚠️ Failed to parse TwelveData bar: %v", err)
			continue
		}

		// 反转顺序：最旧在前
		idx := len(result.Values) - 1 - i
		klines[idx] = market.Kline{
			OpenTime:  timestamp,
			Open:      open,
			High:      high,
			Low:       low,
			Close:     close,
			Volume:    volume,
			CloseTime: timestamp,
		}
	}

	return klines, nil
}

// getKlinesFromHyperliquid 从 Hyperliquid API 获取 K 线数据
// 同时支持加密永续合约（默认 dex）和股票永续合约/外汇/商品（xyz dex）
func (s *Server) getKlinesFromHyperliquid(symbol, interval string, limit int) ([]market.Kline, error) {
	// 创建 Hyperliquid 客户端
	client := hyperliquid.NewClient()

	// 将 interval 映射为 Hyperliquid 格式
	timeframe := hyperliquid.MapTimeframe(interval)

	// 从 Hyperliquid 获取 K 线
	// FormatCoinForAPI 会自动为股票永续合约添加 xyz: 前缀
	ctx := context.Background()
	candles, err := client.GetCandles(ctx, symbol, timeframe, limit)
	if err != nil {
		return nil, fmt.Errorf("hyperliquid API error: %w", err)
	}

	// 将 Hyperliquid K 线转换为 market.Kline 格式
	klines := make([]market.Kline, len(candles))
	for i, candle := range candles {
		open, _ := strconv.ParseFloat(candle.Open, 64)
		high, _ := strconv.ParseFloat(candle.High, 64)
		low, _ := strconv.ParseFloat(candle.Low, 64)
		close, _ := strconv.ParseFloat(candle.Close, 64)
		volume, _ := strconv.ParseFloat(candle.Volume, 64)

		klines[i] = market.Kline{
			OpenTime:    candle.OpenTime,
			Open:        open,
			High:        high,
			Low:         low,
			Close:       close,
			Volume:      volume,         // 合约数量
			QuoteVolume: volume * close, // 成交额（USD）
			CloseTime:   candle.CloseTime,
		}
	}

	return klines, nil
}

func hyperliquidXYZDisplayBase(baseSymbol string) string {
	baseSymbol = strings.ToUpper(strings.TrimSpace(baseSymbol))
	// 面向用户的名称应为产品名称，而非交易所缩写代码。
	// 将内部 symbol 单独保留，因为 Hyperliquid 的 xyz dex 仍按
	// 短币种名称路由订单/K 线（例如 xyz:SMSN）。
	fullNames := map[string]string{
		"XYZ100":    "XYZ100",
		"TSLA":      "TESLA",
		"NVDA":      "NVIDIA",
		"GOLD":      "GOLD",
		"HOOD":      "ROBINHOOD",
		"INTC":      "INTEL",
		"PLTR":      "PALANTIR",
		"COIN":      "COINBASE",
		"META":      "META",
		"AAPL":      "APPLE",
		"MSFT":      "MICROSOFT",
		"ORCL":      "ORACLE",
		"GOOGL":     "GOOGLE",
		"AMZN":      "AMAZON",
		"AMD":       "AMD",
		"MU":        "MICRON",
		"SNDK":      "SANDISK",
		"MSTR":      "MICROSTRATEGY",
		"CRCL":      "CIRCLE",
		"NFLX":      "NETFLIX",
		"COST":      "COSTCO",
		"LLY":       "ELI-LILLY",
		"SKHX":      "SK-HYNIX",
		"TSM":       "TSMC",
		"JPY":       "JPY",
		"EUR":       "EUR",
		"SILVER":    "SILVER",
		"RIVN":      "RIVIAN",
		"BABA":      "ALIBABA",
		"CL":        "CRUDE-OIL",
		"COPPER":    "COPPER",
		"NATGAS":    "NATURAL-GAS",
		"URANIUM":   "URANIUM",
		"ALUMINIUM": "ALUMINIUM",
		"SMSN":      "SAMSUNG",
		"PLATINUM":  "PLATINUM",
		"USAR":      "USA-RARE-EARTH",
		"CRWV":      "COREWEAVE",
		"URNM":      "URNM",
		"PALLADIUM": "PALLADIUM",
		"DXY":       "DOLLAR-INDEX",
		"GME":       "GAMESTOP",
		"KR200":     "KOREA-200",
		"SOFTBANK":  "SOFTBANK",
		"JP225":     "JAPAN-225",
		"HYUNDAI":   "HYUNDAI",
		"KIOXIA":    "KIOXIA",
		"EWY":       "SOUTH-KOREA-ETF",
		"EWJ":       "JAPAN-ETF",
		"BRENTOIL":  "BRENT-OIL",
		"VIX":       "VIX",
		"HIMS":      "HIMS-HERS",
		"SP500":     "S&P-500",
		"DKNG":      "DRAFTKINGS",
		"LITE":      "LITECOIN",
		"CORN":      "CORN",
		"XLE":       "ENERGY-SECTOR-ETF",
		"WHEAT":     "WHEAT",
		"TTF":       "TTF-GAS",
		"BX":        "BLACKSTONE",
		"PURRDAT":   "PURRDAT",
		"MRVL":      "MARVELL",
		"RKLB":      "ROCKET-LAB",
		"BIRD":      "BIRD",
		"VOL":       "VOLATILITY",
		"DRAM":      "DRAM",
		"CBRS":      "COINBASE-PRE-IPO",
		"EWZ":       "BRAZIL-ETF",
		"KRW":       "KRW",
		"ZM":        "ZOOM",
		"EBAY":      "EBAY",
		"H100":      "H100",
		"NIFTY":     "NIFTY-50",
		"ARM":       "ARM",
		"EWT":       "TAIWAN-ETF",
		"GBP":       "GBP",
		"SPCX":      "SPACEX-PRE-IPO",
		"IBOV":      "IBOVESPA",
		"ASML":      "ASML",
	}
	if fullName, ok := fullNames[baseSymbol]; ok {
		return fullName
	}
	return baseSymbol
}

func hyperliquidXYZCategory(baseSymbol string) string {
	baseSymbol = strings.ToUpper(strings.TrimSpace(baseSymbol))
	switch baseSymbol {
	case "GOLD", "SILVER", "CL", "COPPER", "NATGAS", "URANIUM", "ALUMINIUM", "PLATINUM", "PALLADIUM", "BRENTOIL", "CORN", "WHEAT", "TTF":
		return "commodity"
	case "XYZ100", "SP500", "JP225", "KR200", "DXY", "VIX", "XLE", "EWY", "EWJ", "EWZ", "EWT", "NIFTY", "IBOV":
		return "index"
	case "EUR", "JPY", "GBP", "KRW":
		return "forex"
	case "SPCX", "BIRD", "PURRDAT", "H100", "CBRS":
		return "pre_ipo"
	default:
		return "stock"
	}
}

func hyperliquidCategoryOrder(category string) int {
	switch category {
	case "stock":
		return 0
	case "commodity":
		return 1
	case "index":
		return 2
	case "forex":
		return 3
	case "pre_ipo":
		return 4
	case "crypto":
		return 5
	default:
		return 99
	}
}

// handleSymbols 返回指定交易所的可用 symbol
func (s *Server) handleSymbols(c *gin.Context) {
	exchange := c.DefaultQuery("exchange", "hyperliquid")

	type SymbolInfo struct {
		Symbol       string  `json:"symbol"`
		Display      string  `json:"display"`
		Name         string  `json:"name"`
		Category     string  `json:"category"` // 资产类别：crypto、stock、forex、commodity、index
		Exchange     string  `json:"exchange"`
		Volume24h    float64 `json:"volume_24h"`
		MarkPrice    float64 `json:"mark_price"`
		PrevDayPrice float64 `json:"prev_day_price,omitempty"`
		Change24hPct float64 `json:"change_24h_pct,omitempty"`
		MaxLeverage  int     `json:"maxLeverage,omitempty"`
		SzDecimals   int     `json:"sz_decimals,omitempty"`
	}

	var symbols []SymbolInfo

	exchangeLower := strings.ToLower(exchange)
	switch exchangeLower {
	case "hyperliquid", "hyperliquid-xyz", "xyz":
		ctx := context.Background()

		// hyperliquid-xyz 按产品顺序返回完整 USDC 交易列表：
		// 股票 → 商品 → 指数 → 外汇 → Pre-IPO → 加密货币。
		if exchangeLower == "hyperliquid-xyz" || exchangeLower == "xyz" {
			xyzCoins, err := hyperliquid.GetPerpDexCoins(ctx, hyperliquid.XYZDex)
			if err != nil {
				SafeInternalError(c, "Get Hyperliquid XYZ symbols", err)
				return
			}
			for _, coin := range xyzCoins {
				baseSymbol := strings.TrimPrefix(coin.Symbol, "xyz:")
				displayBase := hyperliquidXYZDisplayBase(baseSymbol)
				displaySymbol := displayBase + "-USDC"
				tradeSymbol := baseSymbol + "-USDC"
				symbols = append(symbols, SymbolInfo{
					Symbol:       tradeSymbol,
					Display:      displaySymbol,
					Name:         displayBase,
					Category:     hyperliquidXYZCategory(baseSymbol),
					Exchange:     "hyperliquid-xyz",
					Volume24h:    coin.Volume24h,
					MarkPrice:    coin.MarkPrice,
					PrevDayPrice: coin.PrevDayPrice,
					Change24hPct: coin.Change24hPct,
					MaxLeverage:  coin.MaxLeverage,
					SzDecimals:   coin.SzDecimals,
				})
			}
		}

		// 加密永续合约排在最后；仅在合并的 Hyperliquid 列表中包含它们。
		if exchangeLower == "hyperliquid" || exchangeLower == "hyperliquid-xyz" {
			coins, err := hyperliquid.GetProvider().GetAllCoins(ctx)
			if err != nil {
				SafeInternalError(c, "Get Hyperliquid symbols", err)
				return
			}
			for _, coin := range coins {
				symbols = append(symbols, SymbolInfo{
					Symbol:       coin.Symbol,
					Display:      coin.Symbol,
					Name:         coin.Symbol,
					Category:     "crypto",
					Exchange:     "hyperliquid",
					Volume24h:    coin.Volume24h,
					MarkPrice:    coin.MarkPrice,
					PrevDayPrice: coin.PrevDayPrice,
					Change24hPct: coin.Change24hPct,
					MaxLeverage:  coin.MaxLeverage,
					SzDecimals:   coin.SzDecimals,
				})
			}
		}

	default:
		c.JSON(http.StatusBadRequest, gin.H{"error": "Unsupported exchange for symbol listing"})
		return
	}

	sort.SliceStable(symbols, func(i, j int) bool {
		ci := hyperliquidCategoryOrder(symbols[i].Category)
		cj := hyperliquidCategoryOrder(symbols[j].Category)
		if ci != cj {
			return ci < cj
		}
		return symbols[i].Volume24h > symbols[j].Volume24h
	})

	c.JSON(http.StatusOK, gin.H{
		"exchange": exchange,
		"symbols":  symbols,
		"count":    len(symbols),
	})
}

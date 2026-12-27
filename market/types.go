package market

import "time"

// Data 市场数据结构
type Data struct {
	Symbol            string
	CurrentPrice      float64
	PriceChange1h     float64 // 1 小时价格变化百分比
	PriceChange4h     float64 // 4 小时价格变化百分比
	CurrentEMA20      float64
	CurrentMACD       float64
	CurrentRSI7       float64
	OpenInterest      *OIData
	FundingRate       float64
	IntradaySeries    *IntradayData
	LongerTermContext *LongerTermData
	// 多时间周期数据（新增）
	TimeframeData map[string]*TimeframeSeriesData `json:"timeframe_data,omitempty"`
}

// LatestCandleTime 返回数据集中最新的 K 线时间（UTC）。
// 没有 K 线时返回零值。
func (d *Data) LatestCandleTime() time.Time {
	if d == nil {
		return time.Time{}
	}
	var latest int64
	for _, series := range d.TimeframeData {
		if series == nil {
			continue
		}
		for _, k := range series.Klines {
			if k.Time > latest {
				latest = k.Time
			}
		}
	}
	if latest == 0 {
		return time.Time{}
	}
	return time.UnixMilli(latest).UTC()
}

// Age 返回行情年龄：距最新 K 线的时间。
// 没有 K 线时返回 0（未知，不参与陈旧判定）。
func (d *Data) Age(now time.Time) time.Duration {
	if d == nil {
		return 0
	}
	latest := d.LatestCandleTime()
	if latest.IsZero() {
		return 0
	}
	age := now.Sub(latest)
	if age < 0 {
		return 0
	}
	return age
}

// KlineBar 单根带 OHLCV 数据的 K 线
type KlineBar struct {
	Time   int64   `json:"time"`   // Unix 毫秒时间戳
	Open   float64 `json:"open"`   // 开盘价
	High   float64 `json:"high"`   // 最高价
	Low    float64 `json:"low"`    // 最低价
	Close  float64 `json:"close"`  // 收盘价
	Volume float64 `json:"volume"` // Volume
}

// TimeframeSeriesData 单个时间周期的序列数据
type TimeframeSeriesData struct {
	Timeframe   string     `json:"timeframe"`    // 时间周期标识，例如 "5m"、"15m"、"1h"
	Klines      []KlineBar `json:"klines"`       // 完整 OHLCV K 线数据
	MidPrices   []float64  `json:"mid_prices"`   // 价格序列（已弃用，保留以兼容）
	EMA20Values []float64  `json:"ema20_values"` // EMA20 序列
	EMA50Values []float64  `json:"ema50_values"` // EMA50 序列
	MACDValues  []float64  `json:"macd_values"`  // MACD 序列
	RSI7Values  []float64  `json:"rsi7_values"`  // RSI7 序列
	RSI14Values []float64  `json:"rsi14_values"` // RSI14 序列
	Volume      []float64  `json:"volume"`       // 成交量序列（已弃用，请使用 Klines）
	ATR14       float64    `json:"atr14"`        // ATR14
	// 布林带（周期 20，标准差倍数 2）
	BOLLUpper  []float64 `json:"boll_upper"`  // 上轨
	BOLLMiddle []float64 `json:"boll_middle"` // 中轨（SMA）
	BOLLLower  []float64 `json:"boll_lower"`  // 下轨
}

// OIData 未平仓合约量数据
type OIData struct {
	Latest  float64
	Average float64
}

// IntradayData 日内数据（3 分钟间隔）
type IntradayData struct {
	MidPrices   []float64
	EMA20Values []float64
	MACDValues  []float64
	RSI7Values  []float64
	RSI14Values []float64
	Volume      []float64
	ATR14       float64
}

// LongerTermData 较长期数据（4 小时时间周期）
type LongerTermData struct {
	EMA20         float64
	EMA50         float64
	ATR3          float64
	ATR14         float64
	CurrentVolume float64
	AverageVolume float64
	MACDValues    []float64
	RSI14Values   []float64
}

// Binance API 响应结构
type ExchangeInfo struct {
	Symbols []SymbolInfo `json:"symbols"`
}

type SymbolInfo struct {
	Symbol            string `json:"symbol"`
	Status            string `json:"status"`
	BaseAsset         string `json:"baseAsset"`
	QuoteAsset        string `json:"quoteAsset"`
	ContractType      string `json:"contractType"`
	PricePrecision    int    `json:"pricePrecision"`
	QuantityPrecision int    `json:"quantityPrecision"`
}

type Kline struct {
	OpenTime            int64   `json:"openTime"`
	Open                float64 `json:"open"`
	High                float64 `json:"high"`
	Low                 float64 `json:"low"`
	Close               float64 `json:"close"`
	Volume              float64 `json:"volume"`
	CloseTime           int64   `json:"closeTime"`
	QuoteVolume         float64 `json:"quoteVolume"`
	Trades              int     `json:"trades"`
	TakerBuyBaseVolume  float64 `json:"takerBuyBaseVolume"`
	TakerBuyQuoteVolume float64 `json:"takerBuyQuoteVolume"`
}

type KlineResponse []any

type PriceTicker struct {
	Symbol string `json:"symbol"`
	Price  string `json:"price"`
}

type Ticker24hr struct {
	Symbol             string `json:"symbol"`
	PriceChange        string `json:"priceChange"`
	PriceChangePercent string `json:"priceChangePercent"`
	Volume             string `json:"volume"`
	QuoteVolume        string `json:"quoteVolume"`
}

// SymbolFeatures 特征数据结构
type SymbolFeatures struct {
	Symbol           string    `json:"symbol"`
	Timestamp        time.Time `json:"timestamp"`
	Price            float64   `json:"price"`
	PriceChange15Min float64   `json:"price_change_15min"`
	PriceChange1H    float64   `json:"price_change_1h"`
	PriceChange4H    float64   `json:"price_change_4h"`
	Volume           float64   `json:"volume"`
	VolumeRatio5     float64   `json:"volume_ratio_5"`
	VolumeRatio20    float64   `json:"volume_ratio_20"`
	VolumeTrend      float64   `json:"volume_trend"`
	RSI14            float64   `json:"rsi_14"`
	SMA5             float64   `json:"sma_5"`
	SMA10            float64   `json:"sma_10"`
	SMA20            float64   `json:"sma_20"`
	HighLowRatio     float64   `json:"high_low_ratio"`
	Volatility20     float64   `json:"volatility_20"`
	PositionInRange  float64   `json:"position_in_range"`
}

// Alert 提醒数据结构
type Alert struct {
	Type      string    `json:"type"`
	Symbol    string    `json:"symbol"`
	Value     float64   `json:"value"`
	Threshold float64   `json:"threshold"`
	Message   string    `json:"message"`
	Timestamp time.Time `json:"timestamp"`
}

type Config struct {
	AlertThresholds AlertThresholds `json:"alert_thresholds"`
	UpdateInterval  int             `json:"update_interval"` // seconds
	CleanupConfig   CleanupConfig   `json:"cleanup_config"`
}

type AlertThresholds struct {
	VolumeSpike      float64 `json:"volume_spike"`
	PriceChange15Min float64 `json:"price_change_15min"`
	VolumeTrend      float64 `json:"volume_trend"`
	RSIOverbought    float64 `json:"rsi_overbought"`
	RSIOversold      float64 `json:"rsi_oversold"`
}
type CleanupConfig struct {
	InactiveTimeout   time.Duration `json:"inactive_timeout"`    // 不活跃超时时长
	MinScoreThreshold float64       `json:"min_score_threshold"` // 最低分数阈值
	NoAlertTimeout    time.Duration `json:"no_alert_timeout"`    // 无提醒超时时长
	CheckInterval     time.Duration `json:"check_interval"`      // 检查间隔
}

var config = Config{
	AlertThresholds: AlertThresholds{
		VolumeSpike:      3.0,
		PriceChange15Min: 0.05,
		VolumeTrend:      2.0,
		RSIOverbought:    70,
		RSIOversold:      30,
	},
	CleanupConfig: CleanupConfig{
		InactiveTimeout:   30 * time.Minute,
		MinScoreThreshold: 15.0,
		NoAlertTimeout:    20 * time.Minute,
		CheckInterval:     5 * time.Minute,
	},
	UpdateInterval: 60, // 1 分钟
}

// BoxData 表示多周期唐奇安通道（箱体）数据
type BoxData struct {
	// 短期箱体（72 根 1 小时 K 线 = 3 天）
	ShortUpper float64 `json:"short_upper"`
	ShortLower float64 `json:"short_lower"`

	// 中期箱体（240 根 1 小时 K 线 = 10 天）
	MidUpper float64 `json:"mid_upper"`
	MidLower float64 `json:"mid_lower"`

	// 长期箱体（500 根 1 小时 K 线 = 约 21 天）
	LongUpper float64 `json:"long_upper"`
	LongLower float64 `json:"long_lower"`

	// 当前价格相对于各箱体的位置
	CurrentPrice float64 `json:"current_price"`
}

// RegimeLevel 表示震荡分类等级
type RegimeLevel string

const (
	RegimeLevelNarrow   RegimeLevel = "narrow"   // 窄幅震荡
	RegimeLevelStandard RegimeLevel = "standard" // 标准震荡
	RegimeLevelWide     RegimeLevel = "wide"     // 宽幅震荡
	RegimeLevelVolatile RegimeLevel = "volatile" // 极端波动
	RegimeLevelTrending RegimeLevel = "trending" // trending
)

// BreakoutLevel 表示已突破哪个箱体级别
type BreakoutLevel string

const (
	BreakoutNone  BreakoutLevel = "none"
	BreakoutShort BreakoutLevel = "short"
	BreakoutMid   BreakoutLevel = "mid"
	BreakoutLong  BreakoutLevel = "long"
)

// GridDirection 表示当前网格交易的方向偏置
type GridDirection string

const (
	GridDirectionNeutral   GridDirection = "neutral"    // 50% 买入 + 50% 卖出
	GridDirectionLong      GridDirection = "long"       // 100% 买入
	GridDirectionShort     GridDirection = "short"      // 100% 卖出
	GridDirectionLongBias  GridDirection = "long_bias"  // 70% 买入 + 30% 卖出（默认）
	GridDirectionShortBias GridDirection = "short_bias" // 30% 买入 + 70% 卖出（默认）
)

// GetBuySellRatio 返回该方向对应的买卖比例
// biasRatio 是偏置方向的比例（默认 0.7 表示 70%/30%）
func (d GridDirection) GetBuySellRatio(biasRatio float64) (buyRatio, sellRatio float64) {
	if biasRatio <= 0 || biasRatio > 1 {
		biasRatio = 0.7 // 默认 70%/30%
	}

	switch d {
	case GridDirectionNeutral:
		return 0.5, 0.5
	case GridDirectionLong:
		return 1.0, 0.0
	case GridDirectionShort:
		return 0.0, 1.0
	case GridDirectionLongBias:
		return biasRatio, 1.0 - biasRatio
	case GridDirectionShortBias:
		return 1.0 - biasRatio, biasRatio
	default:
		return 0.5, 0.5
	}
}

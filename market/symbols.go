package market

import (
	"context"
	"errors"
	"sort"
	"strings"

	"nofx/provider/hyperliquid"
)

// ErrUnsupportedSymbolExchange 表示请求的交易所不支持 symbol 列表查询。
var ErrUnsupportedSymbolExchange = errors.New("unsupported exchange for symbol listing")

// SymbolListing 是交易所可用标的的展示信息。
type SymbolListing struct {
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

// ListSymbols 返回指定交易所的可用标的列表。
// 目前支持 Hyperliquid 系列（hyperliquid / hyperliquid-xyz / xyz）：
//   - hyperliquid-xyz / xyz：完整 USDC 交易列表，股票 → 商品 → 指数 → 外汇 → Pre-IPO → 加密；
//   - hyperliquid：仅加密永续（排在最后）。
//
// 其它交易所返回 ErrUnsupportedSymbolExchange。
func ListSymbols(ctx context.Context, exchange string) ([]SymbolListing, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	exchangeLower := strings.ToLower(exchange)
	var symbols []SymbolListing

	switch exchangeLower {
	case "hyperliquid", "hyperliquid-xyz", "xyz":
		// hyperliquid-xyz 按产品顺序返回完整 USDC 交易列表
		if exchangeLower == "hyperliquid-xyz" || exchangeLower == "xyz" {
			xyzCoins, err := hyperliquid.GetPerpDexCoins(ctx, hyperliquid.XYZDex)
			if err != nil {
				return nil, err
			}
			for _, coin := range xyzCoins {
				baseSymbol := strings.TrimPrefix(coin.Symbol, "xyz:")
				displayBase := hyperliquidXYZDisplayBase(baseSymbol)
				displaySymbol := displayBase + "-USDC"
				tradeSymbol := baseSymbol + "-USDC"
				symbols = append(symbols, SymbolListing{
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
				return nil, err
			}
			for _, coin := range coins {
				symbols = append(symbols, SymbolListing{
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
		return nil, ErrUnsupportedSymbolExchange
	}

	sort.SliceStable(symbols, func(i, j int) bool {
		ci := hyperliquidCategoryOrder(symbols[i].Category)
		cj := hyperliquidCategoryOrder(symbols[j].Category)
		if ci != cj {
			return ci < cj
		}
		return symbols[i].Volume24h > symbols[j].Volume24h
	})

	return symbols, nil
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

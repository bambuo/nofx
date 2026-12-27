package strategy

import "context"

// CoinListing 是候选币种发现返回的单个标的（含排名所需指标与资产类别）。
type CoinListing struct {
	// Symbol 是交易所原始符号（如 "BTC"、"xyz:TSLA"），由调用方按 market 规则规范化。
	Symbol string
	// Category 是资产类别：crypto / stock / commodity / index / forex / pre_ipo。
	Category string
	// Volume24h 是 24 小时成交额。
	Volume24h float64
	// Change24hPct 是 24 小时涨跌幅（百分比）。
	Change24hPct float64
}

// CoinUniverse 是候选币种发现的端口；实现位于数据源/provider 层（如 Hyperliquid）。
type CoinUniverse interface {
	// AllSymbols 返回市场全部可交易标的（hyper_all）。
	AllSymbols(ctx context.Context) ([]string, error)
	// MainSymbols 返回按 24 小时成交量排序的前 limit 个标的（hyper_main）。
	MainSymbols(ctx context.Context, limit int) ([]string, error)
	// Listings 返回按类别筛选的标的列表（hyper_rank）：
	// category 取值 "crypto" | "all" | "stock" | "commodity" | "index" | "forex" | "pre_ipo"。
	Listings(ctx context.Context, category string) ([]CoinListing, error)
}

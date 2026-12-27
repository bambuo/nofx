package hyperliquid

import (
	"context"
	"fmt"
	"strings"

	strategyDomain "nofx/domain/strategy"
)

// coinUniverse 实现 strategy.CoinUniverse 端口：基于 Hyperliquid 币种目录
// 提供候选币种发现（主市场永续 + xyz dex 股票/商品/指数/外汇）。
type coinUniverse struct{}

// NewCoinUniverse 返回基于 Hyperliquid 币种目录的候选币种发现实现。
func NewCoinUniverse() strategyDomain.CoinUniverse {
	return coinUniverse{}
}

var _ strategyDomain.CoinUniverse = coinUniverse{}

func (coinUniverse) AllSymbols(ctx context.Context) ([]string, error) {
	symbols, err := GetAllCoinSymbols(ctx)
	if err != nil {
		return nil, fmt.Errorf("failed to get Hyperliquid coins: %w", err)
	}
	return symbols, nil
}

func (coinUniverse) MainSymbols(ctx context.Context, limit int) ([]string, error) {
	symbols, err := GetMainCoinSymbols(ctx, limit)
	if err != nil {
		return nil, fmt.Errorf("failed to get Hyperliquid main coins: %w", err)
	}
	return symbols, nil
}

func (coinUniverse) Listings(ctx context.Context, category string) ([]strategyDomain.CoinListing, error) {
	category = strings.ToLower(strings.TrimSpace(category))
	var listings []strategyDomain.CoinListing

	if category == "crypto" || category == "all" {
		coins, err := GetPerpDexCoins(ctx, "")
		if err != nil {
			return nil, fmt.Errorf("failed to get Hyperliquid crypto ranking: %w", err)
		}
		for _, coin := range coins {
			listings = append(listings, strategyDomain.CoinListing{
				Symbol:       coin.Symbol,
				Category:     "crypto",
				Volume24h:    coin.Volume24h,
				Change24hPct: coin.Change24hPct,
			})
		}
	}

	if category != "crypto" {
		coins, err := GetPerpDexCoins(ctx, XYZDex)
		if err != nil {
			return nil, fmt.Errorf("failed to get Hyperliquid XYZ ranking: %w", err)
		}
		for _, coin := range coins {
			base := strings.TrimPrefix(coin.Symbol, "xyz:")
			cat := XYZCategory(base)
			if category != "all" && cat != category {
				continue
			}
			listings = append(listings, strategyDomain.CoinListing{
				Symbol:       FormatCoinForAPI("xyz:" + base),
				Category:     cat,
				Volume24h:    coin.Volume24h,
				Change24hPct: coin.Change24hPct,
			})
		}
	}

	return listings, nil
}

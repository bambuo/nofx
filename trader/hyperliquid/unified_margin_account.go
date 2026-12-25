package hyperliquid

import (
	"context"
	"fmt"
	"strings"
	"time"

	tradingdomain "nofx/domain/trading"

	"github.com/shopspring/decimal"
	"github.com/sonirico/go-hyperliquid"
)

type unifiedMarginInfo interface {
	marginInfo
	QueryUserAbstractionState(context.Context, string) (string, error)
	PerpDexs(context.Context) (hyperliquid.MixedArray, error)
	AllPerpMetas(context.Context) ([]*hyperliquid.Meta, error)
	SpotUserState(context.Context, string) (*hyperliquid.SpotUserState, error)
	UserActiveAssetData(context.Context, string, string) (*hyperliquid.UserActiveAssetData, error)
}

// A flat USDC pool has no perpetual PnL to reconcile. The spot collateral
// balance and zero open exposure can then be used without combining DEX equity.
func unifiedFlatMarginSnapshot(ctx context.Context, info unifiedMarginInfo, wallet, coin string, mode tradingdomain.MarginMode) (tradingdomain.AccountSnapshot, error) {
	if mode != tradingdomain.MarginCross || strings.Contains(coin, ":") {
		return tradingdomain.AccountSnapshot{}, fmt.Errorf("Hyperliquid 统一账户强制风控仅支持主 DEX 的 USDC 全仓开仓")
	}
	spotMeta, err := info.SpotMeta(ctx)
	if err != nil {
		return tradingdomain.AccountSnapshot{}, fmt.Errorf("查询 Hyperliquid 抵押品标识：%w", err)
	}
	token, err := canonicalUSDCToken(spotMeta)
	if err != nil {
		return tradingdomain.AccountSnapshot{}, err
	}
	pool, err := unifiedUSDCDexs(ctx, info, token, coin)
	if err != nil {
		return tradingdomain.AccountSnapshot{}, err
	}

	before, err := flatUSDCBalance(ctx, info, wallet, token)
	if err != nil {
		return tradingdomain.AccountSnapshot{}, err
	}
	for _, dex := range pool {
		orders, err := info.FrontendOpenOrders(ctx, wallet, dex)
		if err != nil {
			return tradingdomain.AccountSnapshot{}, fmt.Errorf("查询 Hyperliquid DEX %q 挂单：%w", dex, err)
		}
		// Spot buy orders may reserve the same USDC used as perpetual collateral.
		if orders == nil || hasMarginIncreasingOrders(orders, false) {
			return tradingdomain.AccountSnapshot{}, fmt.Errorf("Hyperliquid 统一账户存在未核实的挂单占用")
		}
		state, err := info.UserState(ctx, wallet, dex)
		if err != nil {
			return tradingdomain.AccountSnapshot{}, fmt.Errorf("查询 Hyperliquid DEX %q 仓位：%w", dex, err)
		}
		if state == nil || state.AssetPositions == nil || len(state.AssetPositions) != 0 {
			return tradingdomain.AccountSnapshot{}, fmt.Errorf("Hyperliquid 统一账户的共享 USDC 池存在仓位或仓位数据缺失，无法核实权益")
		}
		maintenance, err := decimal.NewFromString(state.CrossMaintenanceMarginUsed)
		if err != nil || !maintenance.IsZero() {
			return tradingdomain.AccountSnapshot{}, fmt.Errorf("Hyperliquid DEX %q 的空仓状态与维持保证金无法相互验证", dex)
		}
	}
	available, err := unifiedCrossAvailable(ctx, info, wallet, coin)
	if err != nil {
		return tradingdomain.AccountSnapshot{}, err
	}
	after, err := flatUSDCBalance(ctx, info, wallet, token)
	if err != nil {
		return tradingdomain.AccountSnapshot{}, err
	}
	if !after.Equal(before) {
		return tradingdomain.AccountSnapshot{}, fmt.Errorf("Hyperliquid 统一账户在复核期间余额发生变化")
	}
	return tradingdomain.AccountSnapshot{
		Currency: "USDC", TotalEquity: tradingdomain.NewMoney(after, "USDC"),
		AvailableBalance: tradingdomain.NewMoney(decimal.Min(after, available), "USDC"),
		MarginUsed:       tradingdomain.ZeroMoney("USDC"), MarginUsedKnown: true, ObservedAt: time.Now().UTC(),
	}, nil
}

func canonicalUSDCToken(meta *hyperliquid.SpotMeta) (int, error) {
	if meta != nil {
		for _, t := range meta.Tokens {
			if t.Name == "USDC" && t.IsCanonical && t.Index == 0 {
				return t.Index, nil
			}
		}
	}
	return 0, fmt.Errorf("Hyperliquid 未确认原生 USDC 抵押品")
}

func unifiedUSDCDexs(ctx context.Context, info unifiedMarginInfo, token int, coin string) ([]string, error) {
	dexs, err := info.PerpDexs(ctx)
	if err != nil {
		return nil, fmt.Errorf("查询 Hyperliquid DEX 列表：%w", err)
	}
	metas, err := info.AllPerpMetas(ctx)
	if err != nil {
		return nil, fmt.Errorf("查询 Hyperliquid 全部 DEX 资产：%w", err)
	}
	if len(dexs) == 0 || dexs[0].Type() != "null" || len(metas) != len(dexs) {
		return nil, fmt.Errorf("Hyperliquid DEX 列表与抵押品元数据不一致")
	}
	seen := make(map[string]bool, len(dexs))
	pool := make([]string, 0, len(dexs))
	targetKnown := false
	for i, entry := range dexs {
		name := ""
		if i != 0 {
			var dex hyperliquid.PerpDex
			if err := entry.Parse(&dex); err != nil || dex.Name == "" {
				return nil, fmt.Errorf("Hyperliquid 缺少 DEX %d 的名称", i)
			}
			name = dex.Name
		}
		meta := metas[i]
		if seen[name] || meta == nil || len(meta.Universe) == 0 || meta.CollateralToken < 0 {
			return nil, fmt.Errorf("Hyperliquid DEX %q 的抵押品范围无法核实", name)
		}
		seen[name] = true
		// Verify the order of the two lists before trusting collateral ownership.
		for _, asset := range meta.Universe {
			prefix, _, scoped := strings.Cut(asset.Name, ":")
			if asset.Name == "" || (i == 0 && scoped) || (i != 0 && (!scoped || prefix != name)) {
				return nil, fmt.Errorf("Hyperliquid DEX %q 的标的与元数据不匹配", name)
			}
			if i == 0 && asset.Name == coin && meta.CollateralToken == token && !asset.OnlyIsolated && !asset.IsDelisted {
				targetKnown = true
			}
		}
		if meta.CollateralToken == token {
			pool = append(pool, name)
		}
	}
	if !targetKnown {
		return nil, fmt.Errorf("Hyperliquid 标的 %s 未确认支持 USDC 全仓", coin)
	}
	return pool, nil
}

func flatUSDCBalance(ctx context.Context, info unifiedMarginInfo, wallet string, token int) (decimal.Decimal, error) {
	spot, err := info.SpotUserState(ctx, wallet)
	if err != nil {
		return decimal.Zero, fmt.Errorf("查询 Hyperliquid 统一抵押品余额：%w", err)
	}
	if spot == nil || spot.PortfolioMarginEnabled {
		return decimal.Zero, fmt.Errorf("Hyperliquid 统一抵押品状态不可用")
	}
	var balance *hyperliquid.SpotBalance
	for _, b := range spot.Balances {
		if b.Token != token {
			continue
		}
		if balance != nil || b.Coin != "USDC" {
			return decimal.Zero, fmt.Errorf("Hyperliquid USDC 抵押品余额无法唯一识别")
		}
		balance = &b
	}
	if balance == nil {
		return decimal.Zero, fmt.Errorf("Hyperliquid 缺少 USDC 抵押品余额")
	}
	total, err := decimal.NewFromString(balance.Total)
	hold, holdErr := decimal.NewFromString(balance.Hold)
	if err != nil || holdErr != nil || !total.IsPositive() || !hold.IsZero() {
		return decimal.Zero, fmt.Errorf("Hyperliquid USDC 余额无效或存在冻结")
	}
	for _, raw := range []string{balance.Borrowed, balance.Supplied, balance.SpotHold} {
		if raw == "" {
			continue
		}
		n, err := decimal.NewFromString(raw)
		if err != nil || !n.IsZero() {
			return decimal.Zero, fmt.Errorf("Hyperliquid 存在未核实的 USDC 借贷或现货冻结")
		}
	}
	return total, nil
}

func unifiedCrossAvailable(ctx context.Context, info unifiedMarginInfo, wallet, coin string) (decimal.Decimal, error) {
	asset, err := info.UserActiveAssetData(ctx, wallet, coin)
	if err != nil {
		return decimal.Zero, fmt.Errorf("查询 Hyperliquid 标的可用保证金：%w", err)
	}
	if asset == nil || !strings.EqualFold(asset.User, wallet) || asset.Coin != coin || asset.Leverage.Type != "cross" || len(asset.AvailableToTrade) != 2 {
		return decimal.Zero, fmt.Errorf("Hyperliquid 未确认目标标的的全仓可用保证金")
	}
	buy, buyErr := decimal.NewFromString(asset.AvailableToTrade[0])
	sell, sellErr := decimal.NewFromString(asset.AvailableToTrade[1])
	if buyErr != nil || sellErr != nil || buy.IsNegative() || sell.IsNegative() {
		return decimal.Zero, fmt.Errorf("Hyperliquid 全仓可用保证金无效")
	}
	return decimal.Min(buy, sell), nil
}

package hyperliquid

import (
	"context"
	"fmt"
	"strings"
	"time"

	tradingdomain "nofx/domain/trading"
	"nofx/trader/types"

	"github.com/shopspring/decimal"
	"github.com/sonirico/go-hyperliquid"
)

type marginInfo interface {
	QueryUserAbstractionState(context.Context, string) (string, error)
	UserState(context.Context, string, ...string) (*hyperliquid.UserState, error)
	FrontendOpenOrders(context.Context, string, ...string) ([]hyperliquid.FrontendOpenOrder, error)
	Meta(context.Context, ...string) (*hyperliquid.Meta, error)
	SpotMeta(context.Context) (*hyperliquid.SpotMeta, error)
}

// FreshAccountSnapshotForOpen queries the clearinghouse that will fund this order.
func (t *HyperliquidTrader) FreshAccountSnapshotForOpen(ctx context.Context, instrument tradingdomain.InstrumentID, _ tradingdomain.MarginMode) (tradingdomain.AccountSnapshot, error) {
	return standardMarginSnapshot(ctx, t.exchange.Info(), t.walletAddr, convertSymbolToHyperliquid(instrument.Symbol))
}

func standardMarginSnapshot(ctx context.Context, info marginInfo, wallet, coin string) (tradingdomain.AccountSnapshot, error) {
	mode, err := info.QueryUserAbstractionState(ctx, wallet)
	if err != nil {
		return tradingdomain.AccountSnapshot{}, fmt.Errorf("查询 Hyperliquid 账户模式：%w", err)
	}
	// “disabled” 是交易所明确关闭账户抽象的模式。缺省状态无法证明抵押品分账。
	if mode != "disabled" {
		return tradingdomain.AccountSnapshot{}, fmt.Errorf("Hyperliquid 保证金强制风控需要明确的标准账户模式，当前为 %q", mode)
	}

	dex := ""
	if prefix, _, ok := strings.Cut(coin, ":"); ok {
		if prefix != "xyz" {
			return tradingdomain.AccountSnapshot{}, fmt.Errorf("Hyperliquid DEX %q 的抵押品口径未核实", prefix)
		}
		dex = prefix
		meta, err := info.Meta(ctx, dex)
		if err != nil {
			return tradingdomain.AccountSnapshot{}, fmt.Errorf("查询 %s 抵押品：%w", dex, err)
		}
		spot, err := info.SpotMeta(ctx)
		if err != nil {
			return tradingdomain.AccountSnapshot{}, fmt.Errorf("查询 Hyperliquid 抵押品标识：%w", err)
		}
		usdc := meta != nil && spot != nil
		if usdc {
			usdc = false
			for _, token := range spot.Tokens {
				if token.Index == meta.CollateralToken && token.Name == "USDC" && token.IsCanonical {
					usdc = true
					break
				}
			}
		}
		if !usdc {
			return tradingdomain.AccountSnapshot{}, fmt.Errorf("Hyperliquid %s 未确认使用 USDC 抵押品", dex)
		}
	}
	orders, err := info.FrontendOpenOrders(ctx, wallet, dex)
	if err != nil {
		return tradingdomain.AccountSnapshot{}, fmt.Errorf("查询 Hyperliquid 挂单：%w", err)
	}
	if orders == nil || hasMarginIncreasingOrders(orders, dex == "") {
		return tradingdomain.AccountSnapshot{}, fmt.Errorf("Hyperliquid 无法核实新增敞口挂单的保证金占用")
	}
	state, err := info.UserState(ctx, wallet, dex)
	if err != nil {
		return tradingdomain.AccountSnapshot{}, fmt.Errorf("查询 Hyperliquid 清算账户：%w", err)
	}
	if state == nil {
		return tradingdomain.AccountSnapshot{}, fmt.Errorf("Hyperliquid 清算账户快照为空")
	}
	equity, used, known := types.ParseMarginAmounts(state.MarginSummary.AccountValue, state.MarginSummary.TotalMarginUsed)
	available, err := decimal.NewFromString(strings.TrimSpace(state.Withdrawable))
	if !known || err != nil || available.IsNegative() {
		return tradingdomain.AccountSnapshot{}, fmt.Errorf("Hyperliquid 缺少有效的清算账户权益、已用保证金或可用余额")
	}
	return tradingdomain.AccountSnapshot{
		Currency: "USDC", TotalEquity: tradingdomain.NewMoney(equity, "USDC"), AvailableBalance: tradingdomain.NewMoney(available, "USDC"),
		MarginUsed: tradingdomain.NewMoney(used, "USDC"), MarginUsedKnown: true, ObservedAt: time.Now().UTC(),
	}, nil
}

func hasMarginIncreasingOrders(orders []hyperliquid.FrontendOpenOrder, allowSpot bool) bool {
	for _, o := range orders {
		// The first perpetual DEX also returns spot orders, whose collateral in
		// Standard mode belongs to a separate spot account.
		spot := allowSpot && (strings.HasPrefix(o.Coin, "@") || strings.Contains(o.Coin, "/"))
		if (!spot && !o.ReduceOnly) || hasMarginIncreasingOrders(o.Children, allowSpot) {
			return true
		}
	}
	return false
}

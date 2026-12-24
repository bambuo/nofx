package trader

import (
	"context"
	"fmt"
	"time"

	tradingdomain "nofx/domain/trading"
	"nofx/store"
	"nofx/trader/aster"
	"nofx/trader/binance"
	"nofx/trader/bitget"
	"nofx/trader/bybit"
	"nofx/trader/gate"
	"nofx/trader/hyperliquid"
	"nofx/trader/kucoin"
	"nofx/trader/lighter"
	"nofx/trader/okx"
)

// ExchangeClient 是应用层访问交易所的唯一对象。它只公开 domain/trading 中的
// 类型化执行端口以及受 context 管理的订单同步，原始 Trader 实现和 map 载荷
// 被封装在包内适配器中。
type ExchangeClient struct {
	tradingdomain.ExecutionVenue
	raw          LegacyTrader
	exchangeType string
}

func NewExchangeClient(raw LegacyTrader, exchangeType string) *ExchangeClient {
	return &ExchangeClient{
		ExecutionVenue: newLegacyVenue(raw, exchangeType),
		raw:            raw,
		exchangeType:   normalizedVenueName(exchangeType),
	}
}

type orderSyncRunner interface {
	RunOrderSync(context.Context, string, string, string, *store.Store, time.Duration) error
}

func (c *ExchangeClient) SupportsOrderSync() bool {
	if c == nil || c.raw == nil {
		return false
	}
	_, ok := c.raw.(orderSyncRunner)
	return ok
}

// RunOrderSync 阻塞运行交易所同步器，调用方使用 WaitGroup 跟踪并等待退出。
func (c *ExchangeClient) RunOrderSync(ctx context.Context, traderID, exchangeID, exchangeType string, st *store.Store, interval time.Duration) error {
	if c == nil || c.raw == nil {
		return fmt.Errorf("exchange client is nil")
	}
	runner, ok := c.raw.(orderSyncRunner)
	if !ok {
		return fmt.Errorf("order sync is not supported by %s", c.exchangeType)
	}
	return runner.RunOrderSync(ctx, traderID, exchangeID, exchangeType, st, interval)
}

// SyncOrdersOnce 运行一次同步，供手动平仓等需要立即落账的调用者使用。
func (c *ExchangeClient) SyncOrdersOnce(ctx context.Context, traderID, exchangeID, exchangeType string, st *store.Store) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if c == nil || c.raw == nil {
		return fmt.Errorf("exchange client is nil")
	}
	switch t := c.raw.(type) {
	case *binance.FuturesTrader:
		return t.SyncOrdersFromBinanceContext(ctx, traderID, exchangeID, exchangeType, st)
	case *hyperliquid.HyperliquidTrader:
		return t.SyncOrdersFromHyperliquidContext(ctx, traderID, exchangeID, exchangeType, st)
	case *aster.AsterTrader:
		return t.SyncOrdersFromAsterContext(ctx, traderID, exchangeID, exchangeType, st)
	case *bybit.BybitTrader:
		return t.SyncOrdersFromBybitContext(ctx, traderID, exchangeID, exchangeType, st)
	case *okx.OKXTrader:
		return t.SyncOrdersFromOKXContext(ctx, traderID, exchangeID, exchangeType, st)
	case *bitget.BitgetTrader:
		return t.SyncOrdersFromBitgetContext(ctx, traderID, exchangeID, exchangeType, st)
	case *gate.GateTrader:
		return t.SyncOrdersFromGateContext(ctx, traderID, exchangeID, exchangeType, st)
	case *kucoin.KuCoinTrader:
		return t.SyncOrdersFromKuCoinContext(ctx, traderID, exchangeID, exchangeType, st)
	case *lighter.LighterTraderV2:
		return t.SyncOrdersFromLighterContext(ctx, traderID, exchangeID, exchangeType, st)
	default:
		return fmt.Errorf("order sync is not available for exchange type %s", exchangeType)
	}
}

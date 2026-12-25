package trader

import (
	"context"
	"fmt"
	"time"

	tradingdomain "nofx/domain/trading"
	"nofx/store"
)

// ExchangeClient 是应用层访问交易所的唯一对象。它只公开 domain/trading 中的
// 类型化执行端口以及受 context 管理的订单同步。
type ExchangeClient struct {
	tradingdomain.ExecutionVenue
	exchangeType string
}

func NewExchangeClient(venue tradingdomain.ExecutionVenue, exchangeType string) *ExchangeClient {
	return &ExchangeClient{ExecutionVenue: venue, exchangeType: normalizedVenueName(exchangeType)}
}

type orderSyncRunner interface {
	RunOrderSync(context.Context, string, string, string, *store.Store, time.Duration) error
}

type orderSyncOnce interface {
	SyncOrdersOnce(context.Context, string, string, string, *store.Store) error
}

func (c *ExchangeClient) SupportsOrderSync() bool {
	if c == nil || c.ExecutionVenue == nil {
		return false
	}
	_, ok := c.ExecutionVenue.(orderSyncRunner)
	return ok
}

// RunOrderSync 阻塞运行交易所同步器，调用方使用 WaitGroup 跟踪并等待退出。
func (c *ExchangeClient) RunOrderSync(ctx context.Context, traderID, exchangeID, exchangeType string, st *store.Store, interval time.Duration) error {
	if c == nil || c.ExecutionVenue == nil {
		return fmt.Errorf("exchange client is nil")
	}
	runner, ok := c.ExecutionVenue.(orderSyncRunner)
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
	if c == nil || c.ExecutionVenue == nil {
		return fmt.Errorf("exchange client is nil")
	}
	runner, ok := c.ExecutionVenue.(orderSyncOnce)
	if !ok {
		return fmt.Errorf("order sync is not available for exchange type %s", exchangeType)
	}
	return runner.SyncOrdersOnce(ctx, traderID, exchangeID, exchangeType, st)
}

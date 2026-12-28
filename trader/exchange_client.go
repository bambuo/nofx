package trader

import (
	"context"
	"fmt"
	"time"

	tradingdomain "nofx/domain/trading"
	"nofx/store"
	"nofx/trader/types"
)

// ExchangeClient 是应用层访问交易所账户、仓位和订单的组合入口。
// 它只暴露各角色实际支持的操作，不把整个能力集合压成一个接口。
type ExchangeClient struct {
	venue        any
	exchangeType string
	observer     types.RuntimeObserver
}

func NewExchangeClient(venue any, exchangeType string) *ExchangeClient {
	return &ExchangeClient{venue: venue, exchangeType: normalizedVenueName(exchangeType)}
}

func (c *ExchangeClient) AccountSnapshot(ctx context.Context) (tradingdomain.AccountSnapshot, error) {
	if c == nil {
		return tradingdomain.AccountSnapshot{}, fmt.Errorf("exchange client is nil")
	}
	reader, ok := c.venue.(tradingdomain.AccountReader)
	if !ok {
		return tradingdomain.AccountSnapshot{}, tradingdomain.UnsupportedCapability(c.exchangeType, tradingdomain.CapabilityAccountSnapshot, "venue cannot read accounts")
	}
	return reader.AccountSnapshot(ctx)
}

// Positions 查询合约仓位。现货资产请使用 SpotBalances。
func (c *ExchangeClient) Positions(ctx context.Context) ([]tradingdomain.PositionSnapshot, error) {
	if c == nil {
		return nil, fmt.Errorf("exchange client is nil")
	}
	reader, ok := c.venue.(tradingdomain.DerivativePositionReader)
	if !ok {
		return nil, tradingdomain.UnsupportedCapability(c.exchangeType, tradingdomain.CapabilityDerivativePositions, "venue has no derivative positions")
	}
	return reader.Positions(ctx)
}

func (c *ExchangeClient) MarketPrice(ctx context.Context, instrument tradingdomain.InstrumentID) (tradingdomain.Price, error) {
	if c == nil {
		return tradingdomain.Price{}, fmt.Errorf("exchange client is nil")
	}
	reader, ok := c.venue.(tradingdomain.MarketQuoteReader)
	if !ok {
		return tradingdomain.Price{}, tradingdomain.UnsupportedCapability(c.exchangeType, tradingdomain.CapabilityMarketQuote, "venue cannot read market quotes")
	}
	return reader.MarketPrice(ctx, instrument)
}

func (c *ExchangeClient) SpotBalances(ctx context.Context) ([]tradingdomain.SpotBalance, error) {
	if c == nil {
		return nil, fmt.Errorf("exchange client is nil")
	}
	reader, ok := c.venue.(tradingdomain.SpotBalanceReader)
	if !ok {
		return nil, tradingdomain.UnsupportedCapability(c.exchangeType, tradingdomain.CapabilitySpotBalances, "venue has no spot balances")
	}
	return reader.SpotBalances(ctx)
}

// SubmitOrder 提交合约开平仓订单。
func (c *ExchangeClient) SubmitOrder(ctx context.Context, intent tradingdomain.OrderIntent) (tradingdomain.OrderReport, error) {
	if c == nil {
		return tradingdomain.OrderReport{}, fmt.Errorf("exchange client is nil")
	}
	executor, ok := c.venue.(tradingdomain.DerivativeOrderExecutor)
	if !ok {
		return tradingdomain.OrderReport{}, tradingdomain.UnsupportedCapability(c.exchangeType, tradingdomain.CapabilityDerivativeOrder, "venue cannot execute derivative orders")
	}
	return executor.SubmitOrder(ctx, intent)
}

// SpotTrades reads spot fills through a separately authenticated history role.
func (c *ExchangeClient) SpotTrades(ctx context.Context, query tradingdomain.SpotTradeQuery) ([]tradingdomain.SpotTrade, error) {
	if c == nil {
		return nil, fmt.Errorf("exchange client is nil")
	}
	reader, ok := c.venue.(tradingdomain.SpotTradeHistoryReader)
	if !ok {
		return nil, tradingdomain.UnsupportedCapability(c.exchangeType, tradingdomain.CapabilityTradeHistory, "venue cannot read spot trade history")
	}
	return reader.SpotTrades(ctx, query)
}

func (c *ExchangeClient) SubmitSpotOrder(ctx context.Context, intent tradingdomain.SpotOrderIntent) (tradingdomain.OrderReport, error) {
	if c == nil {
		return tradingdomain.OrderReport{}, fmt.Errorf("exchange client is nil")
	}
	executor, ok := c.venue.(tradingdomain.SpotOrderExecutor)
	if !ok {
		return tradingdomain.OrderReport{}, tradingdomain.UnsupportedCapability(c.exchangeType, tradingdomain.CapabilitySpotOrder, "venue cannot execute spot orders")
	}
	return executor.SubmitSpotOrder(ctx, intent)
}

type orderSyncRunner interface {
	RunOrderSync(context.Context, string, string, string, *store.Store, time.Duration) error
}

type orderSyncOnce interface {
	SyncOrdersOnce(context.Context, string, string, string, *store.Store) error
}

func (c *ExchangeClient) SupportsOrderSync() bool {
	if c == nil || c.venue == nil {
		return false
	}
	if _, ok := c.venue.(orderSyncRunner); ok {
		return true
	}
	_, ok := c.venue.(orderSyncOnce)
	return ok
}

func (c *ExchangeClient) RunOrderSync(ctx context.Context, traderID, exchangeID, exchangeType string, st *store.Store, interval time.Duration) error {
	if c == nil || c.venue == nil {
		return fmt.Errorf("exchange client is nil")
	}
	runner, ok := c.venue.(orderSyncRunner)
	if !ok {
		return tradingdomain.UnsupportedCapability(c.exchangeType, tradingdomain.CapabilityOrderSync, "order sync is not supported")
	}
	if observer := c.observerOrNil(); observer != nil {
		ctx = types.WithRuntimeObserver(ctx, observer)
	}
	err := runner.RunOrderSync(ctx, traderID, exchangeID, exchangeType, st, interval)
	if err == nil {
		c.emitSyncDone(traderID)
	}
	return err
}

func (c *ExchangeClient) SyncOrdersOnce(ctx context.Context, traderID, exchangeID, exchangeType string, st *store.Store) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if c == nil || c.venue == nil {
		return fmt.Errorf("exchange client is nil")
	}
	runner, ok := c.venue.(orderSyncOnce)
	if !ok {
		return tradingdomain.UnsupportedCapability(c.exchangeType, tradingdomain.CapabilityOrderSync, "order sync is not available")
	}
	start := time.Now()
	err := runner.SyncOrdersOnce(ctx, traderID, exchangeID, exchangeType, st)
	// 单次同步（手动平仓后、持仓历史刷新等）也计入同步延迟指标。
	if observer := c.observerOrNil(); observer != nil {
		observer.RecordOrderSync(traderID, time.Since(start).Milliseconds(), err)
	}
	if err == nil {
		c.emitSyncDone(traderID)
	}
	return err
}

// emitSyncDone 在一轮订单/仓位同步完成后发出变化信号；
// 这是全部交易所适配器同步的统一收口，未注入观察者时为无操作。
func (c *ExchangeClient) emitSyncDone(traderID string) {
	if observer := c.observerOrNil(); observer != nil {
		observer.EmitOrders(traderID)
		observer.EmitPositions(traderID)
	}
}

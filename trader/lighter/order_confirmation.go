package lighter

import (
	"context"
	"fmt"
	"math/rand/v2"
	"net/url"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	tradingdomain "nofx/domain/trading"

	"github.com/elliottech/lighter-go/types/txtypes"
	"github.com/shopspring/decimal"
)

// 跨进程使用随机起始偏移，并为所有市场使用单一序列。
var clientOrderSequence = rand.Int64N(txtypes.MaxClientOrderIndex)

func nextClientOrderIndex() int64 {
	return atomic.AddInt64(&clientOrderSequence, 1)%txtypes.MaxClientOrderIndex + 1
}

// accountOrders 包含非活跃订单，包括首次读取前已成交的限价单。
func (t *LighterTraderV2) awaitOrder(ctx context.Context, market uint16, clientID int64, terminal bool) (OrderResponse, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	params := url.Values{"client_order_indexes": {strconv.FormatInt(clientID, 10)}}
	for attempt := range 5 {
		if attempt > 0 {
			timer := time.NewTimer(time.Duration(attempt) * 150 * time.Millisecond)
			select {
			case <-ctx.Done():
				timer.Stop()
				return OrderResponse{}, ctx.Err()
			case <-timer.C:
			}
		}
		orders, err := t.queryOrdersContext(ctx, "accountOrders", params)
		if err != nil {
			return OrderResponse{}, err
		}
		var match OrderResponse
		for _, o := range orders {
			if o.ClientOrderIndex != clientID || o.MarketIndex != int(market) {
				continue
			}
			if match.OrderIndex != 0 || o.OrderIndex <= 0 {
				return OrderResponse{}, fmt.Errorf("ambiguous or invalid order index")
			}
			match = o
		}
		switch {
		case match.Status == "filled":
			match.Status = "FILLED"
		case strings.HasPrefix(match.Status, "canceled") || match.Status == "cancelled":
			match.Status = "CANCELED"
		case match.Status == "open" && !terminal:
			match.Status = "NEW"
			if filled, _ := strconv.ParseFloat(match.FilledBaseAmount, 64); filled > 0 {
				match.Status = "PARTIALLY_FILLED"
			}
		default:
			continue
		}
		return match, nil
	}
	return OrderResponse{}, fmt.Errorf("order not confirmed")
}

// closePositionIntent 在成交和账户空仓都确认前，保持已观察到的只减仓保护单有效。
func (t *LighterTraderV2) closePositionIntent(ctx context.Context, intent tradingdomain.OrderIntent, base tradingdomain.OrderReport) (tradingdomain.OrderReport, error) {
	if t.txClient == nil {
		return base, fmt.Errorf("TxClient not initialized")
	}
	symbol := intent.Instrument.Symbol
	before, err := t.getPositionContext(ctx, symbol)
	if err != nil {
		return base, err
	}
	if before == nil {
		return base, fmt.Errorf("no %s position found for %s", intent.PositionSide, symbol)
	}
	side := intent.PositionSide.String()
	if before.Side != side {
		return base, fmt.Errorf("%s position is %s, cannot close %s", symbol, before.Side, side)
	}
	quantity := intent.Quantity.Decimal()
	if quantity.IsNegative() {
		return base, fmt.Errorf("invalid close quantity")
	}
	beforeSize := decimal.NewFromFloat(before.Size)
	if quantity.IsZero() || quantity.GreaterThan(beforeSize) {
		quantity = beforeSize
	}
	fullClose := quantity.Equal(beforeSize)
	var snapshot []OrderResponse
	var snapshotErr error
	if fullClose {
		snapshot, snapshotErr = t.GetActiveOrders(symbol)
	}
	closeIntent := intent
	closeIntent.Quantity, err = tradingdomain.NewQuantity(quantity)
	if err != nil {
		return base, err
	}
	closeIntent.CloseAll = false
	closeIntent.ReduceOnly = true
	base.RequestedQuantity = closeIntent.Quantity
	report, err := t.createOrderIntent(ctx, closeIntent, base)
	if err != nil {
		return report, fmt.Errorf("close %s: %w", side, err)
	}
	after, err := t.getPositionContext(ctx, symbol)
	if err != nil {
		return report, fmt.Errorf("close order %s status %s, verify remaining position before retry: %w", report.VenueOrderID, report.State, err)
	}
	if after != nil {
		if report.State != tradingdomain.OrderFilled {
			return report, fmt.Errorf("close order %s %s, remaining quantity %s", report.VenueOrderID, report.State, decimal.NewFromFloat(after.Size))
		}
		if after.Side != side || fullClose || after.Size >= before.Size {
			return report, fmt.Errorf("close order %s filled but position is %s %v; reconcile before retrying", report.VenueOrderID, after.Side, after.Size)
		}
		return report, nil
	}
	if report.State != tradingdomain.OrderFilled {
		return report, fmt.Errorf("close order %s %s, remaining quantity 0", report.VenueOrderID, report.State)
	}
	if !fullClose {
		return report, fmt.Errorf("position unexpectedly flat after partial close; verify protective orders")
	}
	if snapshotErr != nil {
		return report, fmt.Errorf("position closed, protective order snapshot unavailable: %w", snapshotErr)
	}
	isAsk := side == "long"
	protected := func(o OrderResponse) bool {
		return o.ReduceOnly && o.IsAsk == isAsk && protectiveType(o.Type) != ""
	}
	previous := make(map[int64]bool)
	for _, o := range snapshot {
		if protected(o) {
			previous[o.OrderIndex] = true
		}
	}
	if len(previous) == 0 {
		return report, nil
	}
	if err := t.cancelMatchingContext(ctx, symbol, func(o OrderResponse) bool {
		return previous[o.OrderIndex] && protected(o)
	}); err != nil {
		return report, fmt.Errorf("position closed, only protective order cleanup failed: %w", err)
	}
	return report, nil
}

// OrderByClientIndex 即使在网格订单离开活跃订单簿后仍能解析该订单。
func (t *LighterTraderV2) OrderByClientIndex(ctx context.Context, instrument tradingdomain.InstrumentID, index int64) (tradingdomain.OrderReport, error) {
	market, err := t.getMarketInfo(instrument.Symbol)
	if err != nil {
		return tradingdomain.OrderReport{}, err
	}
	order, err := t.awaitOrder(ctx, market.MarketID, index, false)
	if err != nil {
		return tradingdomain.OrderReport{}, err
	}
	base := tradingdomain.OrderReport{
		Instrument: instrument, ClientOrderIndex: index, State: tradingdomain.OrderUnknown,
		Commission: tradingdomain.ZeroMoney("USDC"), ObservedAt: time.Now().UTC(),
	}
	return lighterOrderResponseReport(order, base)
}

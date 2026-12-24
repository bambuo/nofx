package lighter

import (
	"fmt"
	"math"
	"math/rand/v2"
	"net/url"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/elliottech/lighter-go/types/txtypes"
	"nofx/trader/types"
)

// Use a random starting offset across processes and a single sequence for all markets.
var clientOrderSequence = rand.Int64N(txtypes.MaxClientOrderIndex)

func nextClientOrderIndex() int64 {
	return atomic.AddInt64(&clientOrderSequence, 1)%txtypes.MaxClientOrderIndex + 1
}

// accountOrders includes inactive orders, including limits filled before the first read.
func (t *LighterTraderV2) awaitOrder(market uint16, clientID int64, terminal bool) (OrderResponse, error) {
	params := url.Values{"client_order_indexes": {strconv.FormatInt(clientID, 10)}}
	for attempt := range 5 {
		if attempt > 0 {
			time.Sleep(time.Duration(attempt) * 150 * time.Millisecond)
		}
		orders, err := t.queryOrders("accountOrders", params)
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

// Keep reduce-only protection live until both the fill and a flat account are confirmed.
func (t *LighterTraderV2) closePosition(symbol string, quantity float64, side string) (map[string]any, error) {
	if t.txClient == nil {
		return nil, fmt.Errorf("TxClient not initialized")
	}
	before, err := t.GetPosition(symbol)
	if err != nil {
		return nil, err
	}
	if before == nil {
		return map[string]any{"symbol": symbol, "status": "NO_POSITION"}, nil
	}
	if before.Side != side {
		return nil, fmt.Errorf("%s position is %s, cannot close %s", symbol, before.Side, side)
	}
	if quantity < 0 || math.IsNaN(quantity) || math.IsInf(quantity, 0) {
		return nil, fmt.Errorf("invalid close quantity")
	}
	if quantity == 0 || quantity > before.Size {
		quantity = before.Size
	}
	isAsk := side == "long"
	// A concurrent strategy may add new protection during the close. Only
	// clean up orders observed before submission and still active afterwards.
	// Snapshot failure must not prevent a reduce-only exit.
	var snapshot []OrderResponse
	var snapshotErr error
	if quantity == before.Size {
		snapshot, snapshotErr = t.GetActiveOrders(symbol)
	}
	result, err := t.CreateOrder(symbol, isAsk, quantity, 0, "market", true)
	if err != nil {
		return result, fmt.Errorf("close %s: %w", side, err)
	}
	result["symbol"] = symbol
	after, err := t.GetPosition(symbol)
	if err != nil {
		return result, fmt.Errorf("close order %v status %v, verify remaining position before retry: %w", result["orderId"], result["status"], err)
	}
	if after != nil {
		result["remainingQty"] = after.Size
	} else {
		result["remainingQty"] = float64(0)
	}
	if result["status"] != "FILLED" {
		return result, fmt.Errorf("close order %v %v, remaining quantity %v", result["orderId"], result["status"], result["remainingQty"])
	}
	if after != nil {
		if after.Side != side || quantity == before.Size || after.Size >= before.Size {
			return result, fmt.Errorf("close order %v filled but position is %s %v; reconcile before retrying", result["orderId"], after.Side, after.Size)
		}
		return result, nil
	}
	if quantity != before.Size {
		return result, fmt.Errorf("position unexpectedly flat after partial close; verify protective orders")
	}
	if snapshotErr != nil {
		return result, fmt.Errorf("position closed, protective order snapshot unavailable: %w", snapshotErr)
	}
	protected := func(o OrderResponse) bool { return o.ReduceOnly && o.IsAsk == isAsk && protectiveType(o.Type) != "" }
	previous := make(map[int64]bool)
	for _, o := range snapshot {
		if protected(o) {
			previous[o.OrderIndex] = true
		}
	}
	if len(previous) == 0 {
		return result, nil
	}
	if err := t.cancelMatching(symbol, func(o OrderResponse) bool {
		return previous[o.OrderIndex] && protected(o)
	}); err != nil {
		return result, fmt.Errorf("position closed, only protective order cleanup failed: %w", err)
	}
	return result, nil
}

// OrderByClientIndex resolves a grid order even after it leaves the active book.
func (t *LighterTraderV2) OrderByClientIndex(symbol string, index int64) (*types.LimitOrderResult, error) {
	market, err := t.getMarketInfo(symbol)
	if err != nil {
		return nil, err
	}
	order, err := t.awaitOrder(market.MarketID, index, false)
	if err != nil {
		return nil, err
	}
	return order.fillDetails()
}

func (o OrderResponse) fillDetails() (*types.LimitOrderResult, error) {
	fill := &types.LimitOrderResult{OrderID: strconv.FormatInt(o.OrderIndex, 10), ClientOrderIndex: o.ClientOrderIndex, Status: o.Status}
	if o.FilledBaseAmount == "" && o.Status != "FILLED" && o.Status != "PARTIALLY_FILLED" {
		return fill, nil
	}
	base, err := strconv.ParseFloat(o.FilledBaseAmount, 64)
	if err != nil || base < 0 || math.IsNaN(base) || math.IsInf(base, 0) || (base == 0 && o.Status == "FILLED") {
		return nil, fmt.Errorf("invalid fill quantity %q", o.FilledBaseAmount)
	}
	fill.ExecutedQty = base
	if base > 0 {
		quote, err := strconv.ParseFloat(o.FilledQuoteAmount, 64)
		if err == nil && quote > 0 && !math.IsInf(quote/base, 0) {
			fill.AvgPrice = quote / base
		}
	}
	return fill, nil
}

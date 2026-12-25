package lighter

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	tradingdomain "nofx/domain/trading"
	"nofx/trader/types"

	"github.com/shopspring/decimal"
)

type crossMarginAccount struct {
	Index              *int64 `json:"account_index"`
	TradingMode        *int   `json:"account_trading_mode"`
	CrossEquity        string `json:"cross_asset_value"`
	CrossInitialMargin string `json:"cross_initial_margin_requirement"`
	Available          string `json:"available_balance"`
	OrderCount         *int   `json:"total_order_count"`
	PendingOrders      *int   `json:"pending_order_count"`
	IsolatedOrders     *int   `json:"total_isolated_order_count"`
	Positions          []struct {
		Quantity        string `json:"position"`
		Mode            *int   `json:"margin_mode"`
		AllocatedMargin string `json:"allocated_margin"`
	} `json:"positions"`
}

func (t *LighterTraderV2) FreshAccountSnapshotForOpen(ctx context.Context, _ tradingdomain.InstrumentID, mode tradingdomain.MarginMode) (tradingdomain.AccountSnapshot, error) {
	if mode != tradingdomain.MarginCross {
		return tradingdomain.AccountSnapshot{}, tradingdomain.UnsupportedCapability("lighter", tradingdomain.CapabilityOpenMarginReview, "isolated margin requires verifiable equity and initial margin data")
	}
	t.accountMutex.RLock()
	index := t.accountIndex
	t.accountMutex.RUnlock()
	query := url.Values{"by": {"index"}, "value": {strconv.FormatInt(index, 10)}}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, t.baseURL+"/api/v1/account?"+query.Encode(), nil)
	if err != nil {
		return tradingdomain.AccountSnapshot{}, err
	}
	resp, err := t.client.Do(req)
	if err != nil {
		return tradingdomain.AccountSnapshot{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return tradingdomain.AccountSnapshot{}, fmt.Errorf("Lighter 账户查询返回 HTTP %d", resp.StatusCode)
	}
	var data struct {
		Code       int                  `json:"code"`
		Accounts   []crossMarginAccount `json:"accounts"`
		NextCursor string               `json:"next_cursor"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&data); err != nil {
		return tradingdomain.AccountSnapshot{}, err
	}
	if data.Code != 200 || len(data.Accounts) != 1 || data.NextCursor != "" || data.Accounts[0].Index == nil || *data.Accounts[0].Index != index {
		return tradingdomain.AccountSnapshot{}, fmt.Errorf("Lighter 未返回当前交易账户的完整保证金快照")
	}
	account := data.Accounts[0]
	snapshot, err := account.snapshot()
	if err != nil {
		return tradingdomain.AccountSnapshot{}, err
	}
	if *account.OrderCount > 0 {
		orders, err := t.queryOrdersContext(ctx, "accountActiveOrders", url.Values{"market_type": {"all"}})
		if err != nil {
			return tradingdomain.AccountSnapshot{}, fmt.Errorf("查询 Lighter 全账户挂单：%w", err)
		}
		if err := validateMarginOrders(orders, *account.OrderCount, index); err != nil {
			return tradingdomain.AccountSnapshot{}, err
		}
	}
	return snapshot, nil
}

func (a crossMarginAccount) snapshot() (tradingdomain.AccountSnapshot, error) {
	if a.TradingMode == nil || *a.TradingMode != 0 || a.Positions == nil {
		return tradingdomain.AccountSnapshot{}, fmt.Errorf("Lighter 需要可核验的经典合约账户仓位数据")
	}
	if a.OrderCount == nil || a.PendingOrders == nil || a.IsolatedOrders == nil || *a.OrderCount < 0 || *a.PendingOrders < 0 || *a.PendingOrders > *a.OrderCount || *a.IsolatedOrders != 0 {
		return tradingdomain.AccountSnapshot{}, fmt.Errorf("Lighter 挂单统计不完整或包含逐仓挂单")
	}
	for _, p := range a.Positions {
		qty, err := decimal.NewFromString(strings.TrimSpace(p.Quantity))
		if err != nil || p.Mode == nil || (*p.Mode != 0 && *p.Mode != 1) || (!qty.IsZero() && *p.Mode == 1) {
			return tradingdomain.AccountSnapshot{}, fmt.Errorf("Lighter 仓位保证金模式未知或有逐仓敞口")
		}
		if *p.Mode == 1 {
			allocated, err := decimal.NewFromString(strings.TrimSpace(p.AllocatedMargin))
			if err != nil || !allocated.IsZero() {
				return tradingdomain.AccountSnapshot{}, fmt.Errorf("Lighter 无法确认逐仓资金已释放")
			}
		}
	}
	equity, used, known := types.ParseMarginAmounts(a.CrossEquity, a.CrossInitialMargin)
	available, err := decimal.NewFromString(strings.TrimSpace(a.Available))
	if !known || err != nil || available.IsNegative() {
		return tradingdomain.AccountSnapshot{}, fmt.Errorf("Lighter 缺少有效的全仓权益、初始保证金或可用余额")
	}
	return tradingdomain.AccountSnapshot{
		Currency: "USDC", TotalEquity: tradingdomain.NewMoney(equity, "USDC"), AvailableBalance: tradingdomain.NewMoney(available, "USDC"),
		MarginUsed: tradingdomain.NewMoney(used, "USDC"), MarginUsedKnown: true, ObservedAt: time.Now().UTC(),
	}, nil
}

func validateMarginOrders(orders []OrderResponse, count int, index int64) error {
	if len(orders) != count {
		return fmt.Errorf("Lighter 挂单快照与账户统计不一致")
	}
	seen := make(map[int64]bool, len(orders))
	for _, o := range orders {
		if o.OwnerAccountIndex != index || o.OrderIndex <= 0 || seen[o.OrderIndex] || !o.ReduceOnly {
			return fmt.Errorf("Lighter 无法核实新增敞口挂单的保证金占用")
		}
		seen[o.OrderIndex] = true
	}
	return nil
}

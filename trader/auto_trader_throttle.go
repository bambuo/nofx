package trader

import (
	"nofx/domain/risk"
	tradingdomain "nofx/domain/trading"
	"nofx/kernel"
	"nofx/market"
	"nofx/store"
	"strings"
	"time"
)

func normalizedDecisionSymbol(symbol string) string {
	return market.Normalize(strings.TrimSpace(symbol))
}

func (at *AutoTrader) tradeThrottleReason(decision kernel.Decision, ctx *kernel.Context, opensQueuedThisCycle int) string {
	action, err := tradingdomain.ParseAction(decision.Action)
	if err != nil {
		return ""
	}
	return at.throttleChecks(decision.Symbol, action, ctx, opensQueuedThisCycle).Rejection()
}

func (at *AutoTrader) proposalThrottleReason(proposal tradingdomain.Proposal, ctx *kernel.Context, opensQueuedThisCycle int) string {
	if proposal == nil {
		return ""
	}
	return at.throttleChecks(proposal.Symbol(), proposal.Action(), ctx, opensQueuedThisCycle).Rejection()
}

// 一次读取订单历史，按同一时间点构造节流快照。历史查询异常沿用原有放行行为并记录警告。
func (at *AutoTrader) throttleChecks(raw string, action tradingdomain.Action, ctx *kernel.Context, queued int) risk.Trace {
	symbol := normalizedDecisionSymbol(raw)
	if ctx == nil || symbol == "" || (!action.IsOpen() && !action.IsClose()) {
		return nil
	}
	now := time.Now()
	if action.IsOpen() {
		a := risk.Activity{Symbol: symbol, Now: now, Queued: queued}
		if pos := findAnyContextPosition(ctx, symbol); pos != nil {
			side, err := tradingdomain.ParsePositionSide(pos.Side)
			if err != nil {
				side = tradingdomain.PositionSide("unknown")
			}
			a.ExistingSide = &side
		}
		if a.ExistingSide == nil && queued < risk.MaxOpensPerCycle {
			orders, err := at.recentOrders(100)
			if err != nil {
				at.logWarnf("⚠️ 交易节流无法读取近期订单：%v", err)
				a.HistoryUnavailable = true
			}
			for _, order := range orders {
				if order == nil || isCanceledOrder(order) || order.CreatedAt < now.Add(-time.Hour).UnixMilli() {
					continue
				}
				act, _ := tradingdomain.ParseAction(order.OrderAction)
				if act.IsOpen() {
					a.HourlyOpens++
				}
				if act.IsClose() && normalizedDecisionSymbol(order.Symbol) == symbol && a.LastClose.IsZero() {
					a.LastClose = time.UnixMilli(order.CreatedAt)
				}
			}
		}
		return risk.CheckOpenActivity(a)
	}
	side := tradingdomain.PositionLong
	open := tradingdomain.ActionOpenLong
	if action == tradingdomain.ActionCloseShort {
		side = tradingdomain.PositionShort
		open = tradingdomain.ActionOpenShort
	}
	h := risk.Holding{Symbol: symbol, Side: side, Now: now}
	if pos := findContextPosition(ctx, symbol, side.String()); pos != nil {
		h.PnLPct = pos.UnrealizedPnLPct
		if pos.UpdateTime > 0 {
			h.Entry = time.UnixMilli(pos.UpdateTime)
		}
	}
	orders, err := at.recentOrders(100)
	if err != nil {
		at.logWarnf("⚠️ 交易节流无法读取近期开仓订单：%v", err)
		h.HistoryUnavailable = true
	}
	for _, order := range orders {
		if order == nil || isCanceledOrder(order) || order.CreatedAt < now.Add(-risk.NoiseWindow).UnixMilli() {
			continue
		}
		act, _ := tradingdomain.ParseAction(order.OrderAction)
		if act == open && normalizedDecisionSymbol(order.Symbol) == symbol {
			entry := time.UnixMilli(order.CreatedAt)
			if entry.After(h.Entry) {
				h.Entry = entry
			}
			break
		}
	}
	return risk.CheckHolding(h)
}

func findContextPosition(ctx *kernel.Context, symbol string, side string) *kernel.PositionInfo {
	if ctx == nil {
		return nil
	}
	for i := range ctx.Positions {
		pos := &ctx.Positions[i]
		if normalizedDecisionSymbol(pos.Symbol) == symbol && strings.EqualFold(pos.Side, side) {
			return pos
		}
	}
	return nil
}

func findAnyContextPosition(ctx *kernel.Context, symbol string) *kernel.PositionInfo {
	if ctx == nil {
		return nil
	}
	for i := range ctx.Positions {
		pos := &ctx.Positions[i]
		if normalizedDecisionSymbol(pos.Symbol) == symbol {
			return pos
		}
	}
	return nil
}

func (at *AutoTrader) recentOrders(limit int) ([]*store.TraderOrder, error) {
	if at == nil || at.store == nil {
		return nil, nil
	}
	return at.store.Order().GetTraderOrders(at.id, limit)
}

func isCanceledOrder(order *store.TraderOrder) bool {
	status := strings.ToUpper(strings.TrimSpace(order.Status))
	return status == "CANCELED" || status == "CANCELLED" || status == "REJECTED" || status == "EXPIRED"
}

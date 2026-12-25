package risk

import "nofx/domain/trading"

// Protection 仅建议动作，撤单、锁、幂等键和成交确认仍由交易执行层管理。
type Action uint8

const (
	NoAction Action = iota
	ClosePosition
	PauseEntries
	ExitGrid
)

type Protection struct {
	ID      RuleID
	Action  Action
	Percent float64
}

type TrailingDrawdown struct {
	ActivationPct, LimitPct float64
}

func (r TrailingDrawdown) Evaluate(peak, current float64) Protection {
	result := Protection{ID: "trailing_drawdown"}
	if peak > 0 && current < peak {
		result.Percent = (peak - current) / peak * 100
	}
	if current > r.ActivationPct && result.Percent >= r.LimitPct && r.LimitPct > 0 {
		result.Action = ClosePosition
	}
	return result
}

func EquityDrawdown(peak, current, limit float64) Protection {
	r := Protection{ID: "equity_drawdown"}
	if positive(peak) && positive(current) && peak > current {
		r.Percent = (peak - current) / peak * 100
	}
	if limit > 0 && r.Percent >= limit {
		r.Action = ExitGrid
	}
	return r
}

func DailyLoss(pnl, investment, limit float64) Protection {
	r := Protection{ID: "daily_loss"}
	if positive(investment) && pnl < 0 {
		r.Percent = -pnl / investment * 100
	}
	if limit > 0 && r.Percent >= limit {
		r.Action = PauseEntries
	}
	return r
}

func StopLoss(side trading.PositionSide, entry, price, limit float64) Protection {
	r := Protection{ID: "stop_loss"}
	if !positive(entry) || !positive(price) || !side.Valid() {
		return r
	}
	r.Percent = (entry - price) / entry * 100
	if side == trading.PositionShort {
		r.Percent = -r.Percent
	}
	if limit > 0 && r.Percent >= limit {
		r.Action = ClosePosition
	}
	return r
}

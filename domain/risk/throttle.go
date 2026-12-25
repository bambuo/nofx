package risk

import (
	"time"

	"nofx/domain/trading"
)

const (
	MaxOpensPerCycle = 6
	MaxOpensPerHour  = 30
	ReentryCooldown  = 30 * time.Minute
	MinimumHold      = 45 * time.Minute
	NoiseWindow      = 90 * time.Minute
)

type Activity struct {
	Symbol              string
	Now                 time.Time
	Queued, HourlyOpens int
	ExistingSide        *trading.PositionSide
	LastClose           time.Time
	HistoryUnavailable  bool
}

func CheckOpenActivity(a Activity) Trace {
	rules := Pipeline[Activity]{
		{"cycle_frequency", cycleFrequency},
		{"existing_position", existingPosition},
		{"hourly_frequency", hourlyFrequency},
		{"reentry_cooldown", reentryCooldown},
	}
	_, trace, _ := rules.Run(a)
	return trace
}

func cycleFrequency(a *Activity) Check {
	if a.Queued >= MaxOpensPerCycle {
		return reject("trade throttle: only %d new position may be opened per cycle", MaxOpensPerCycle)
	}
	return pass()
}

func existingPosition(a *Activity) Check {
	if a.ExistingSide != nil {
		return reject("trade throttle: %s already has an open %s position; manage or close it before opening another side", a.Symbol, *a.ExistingSide)
	}
	return pass()
}

func hourlyFrequency(a *Activity) Check {
	if a.HistoryUnavailable {
		return warning("订单历史不可用，未检查每小时开仓次数")
	}
	if a.HourlyOpens >= MaxOpensPerHour {
		return reject("trade throttle: %d open order already executed in the last hour; max is %d", a.HourlyOpens, MaxOpensPerHour)
	}
	return pass()
}

func reentryCooldown(a *Activity) Check {
	if a.HistoryUnavailable {
		return warning("订单历史不可用，未检查再入场冷却时间")
	}
	if !a.LastClose.IsZero() && a.LastClose.UnixMilli() >= a.Now.Add(-ReentryCooldown).UnixMilli() {
		age := a.Now.Sub(a.LastClose)
		return reject("trade throttle: %s was closed %s ago; wait %s before re-entry", a.Symbol, roundDuration(age), roundDuration(max(ReentryCooldown-age, 0)))
	}
	return pass()
}

// SameSidePosition 使用交易所实时快照。与决策周期中限制任意方向持仓的规则分开。
func SameSidePosition(open trading.OpenPosition, exists bool) Check {
	c := pass()
	if exists {
		c = reject("❌ %s already has %s position, close it first", open.Symbol(), open.Side())
	}
	c.ID = "same_side_position"
	return c
}

type Holding struct {
	Symbol             string
	Side               trading.PositionSide
	Now, Entry         time.Time
	PnLPct             float64
	HistoryUnavailable bool
}

func CheckHolding(h Holding) Trace {
	rules := Pipeline[Holding]{
		{"holding_history", func(h *Holding) Check {
			if h.HistoryUnavailable {
				return warning("订单历史不可用，仅按持仓快照判断持有时间")
			}
			return pass()
		}},
		{"minimum_hold", minimumHold},
		{"noise_window", noiseWindow},
	}
	_, trace, _ := rules.Run(h)
	return trace
}

func minimumHold(h *Holding) Check {
	const loss, profit = -2.5, 5.0
	held := max(h.Now.Sub(h.Entry), 0)
	if h.Entry.IsZero() || held >= MinimumHold || h.PnLPct <= loss || h.PnLPct >= profit {
		return pass()
	}
	return reject("trade throttle: %s %s has only been held for %s with PnL %.2f%%; min AI-managed hold is %s unless loss <= %.1f%% or profit >= %.1f%%; wait about %s", h.Symbol, h.Side, roundDuration(held), h.PnLPct, roundDuration(MinimumHold), loss, profit, roundDuration(MinimumHold-held))
}

func noiseWindow(h *Holding) Check {
	const loss, profit = -1.0, 2.0
	held := h.Now.Sub(h.Entry)
	if h.Entry.IsZero() || held < MinimumHold || held >= NoiseWindow || h.PnLPct <= loss || h.PnLPct >= profit {
		return pass()
	}
	return reject("trade throttle: %s %s has been held for %s with PnL %.2f%%; it is still inside the noise band %.1f%% to %.1f%%, so wait about %s before a flat/small close", h.Symbol, h.Side, roundDuration(held), h.PnLPct, loss, profit, roundDuration(NoiseWindow-held))
}

func roundDuration(d time.Duration) string {
	if d < time.Minute {
		return "0m"
	}
	return d.Round(time.Minute).String()
}

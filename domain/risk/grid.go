package risk

import "fmt"

type GridEntry struct {
	Quantity, Price, Investment, AllocatedUSD float64
	Levels, Leverage                          int
}

func SizeGridEntry(input GridEntry) (GridEntry, Trace, error) {
	rules := Pipeline[GridEntry]{
		{"grid_entry", validGridEntry},
		{"grid_level_size", capGridLevel},
		{"grid_safety_limit", gridSafetyLimit},
	}
	return rules.Run(input)
}

func validGridEntry(g *GridEntry) Check {
	if !positive(g.Quantity) || !positive(g.Price) || !positive(g.Investment) || g.Levels <= 0 || g.Leverage <= 0 {
		return unavailable("invalid grid order quantity, price or budget")
	}
	return pass()
}

func capGridLevel(g *GridEntry) Check {
	margin := g.Investment / float64(g.Levels)
	if g.AllocatedUSD > 0 {
		margin = min(margin, g.AllocatedUSD)
	}
	limit := margin * float64(g.Leverage) / g.Price
	if g.Quantity <= limit {
		return pass()
	}
	before := g.Quantity
	g.Quantity = limit
	return adjusted(before, limit, fmt.Sprintf("网格数量从 %.8g 限制到 %.8g", before, limit))
}

func gridSafetyLimit(g *GridEntry) Check {
	value, limit := g.Quantity*g.Price, g.Investment*float64(g.Leverage)*2
	if !positive(value) || value > limit {
		return reject("position value $%.2f exceeds safety limit $%.2f", value, limit)
	}
	return pass()
}

// GridBudget 的所有金额必须在同一预留临界区内读取并检查。
type GridBudget struct{ Exposure, Pending, Requested, Limit float64 }

func (b GridBudget) Check() Check {
	total := b.Exposure + b.Pending + b.Requested
	c := pass()
	if !positive(b.Limit) || !positive(b.Requested) || b.Exposure < 0 || b.Pending < 0 || !(total <= b.Limit) {
		c = reject("total position value $%.2f would exceed limit $%.2f", total, b.Limit)
	}
	c.ID = "grid_exposure"
	return c
}

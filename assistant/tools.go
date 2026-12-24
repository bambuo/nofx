package assistant

import (
	"fmt"
	"math"
	"strings"

	"google.golang.org/adk/v2/agent"
	"google.golang.org/adk/v2/tool"
	"google.golang.org/adk/v2/tool/functiontool"
)

type ListResourcesArgs struct{}

type ModelSummary struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	Provider string `json:"provider"`
	Enabled  bool   `json:"enabled"`
}

type ExchangeSummary struct {
	ID           string `json:"id"`
	ExchangeType string `json:"exchange_type"`
	AccountName  string `json:"account_name"`
	Enabled      bool   `json:"enabled"`
}

type StrategySummary struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	IsActive bool   `json:"is_active"`
	IsPublic bool   `json:"is_public"`
}

type TraderSummary struct {
	TraderID            string `json:"trader_id"`
	Name                string `json:"name"`
	Running             bool   `json:"running"`
	AIModelID           string `json:"ai_model_id"`
	ExchangeID          string `json:"exchange_id"`
	StrategyID          string `json:"strategy_id"`
	ScanIntervalMinutes int    `json:"scan_interval_minutes"`
}

type ResourceOverview struct {
	Models     []ModelSummary    `json:"models"`
	Exchanges  []ExchangeSummary `json:"exchanges"`
	Strategies []StrategySummary `json:"strategies"`
	Traders    []TraderSummary   `json:"traders"`
}

type InspectTraderArgs struct {
	TraderID string `json:"trader_id" jsonschema:"Exact trader_id returned by list_resources; never invent or abbreviate it."`
}

type PositionSummary struct {
	Symbol           string  `json:"symbol"`
	Side             string  `json:"side"`
	Quantity         float64 `json:"quantity"`
	EntryPrice       float64 `json:"entry_price"`
	MarkPrice        float64 `json:"mark_price"`
	Leverage         int     `json:"leverage"`
	UnrealizedPnL    float64 `json:"unrealized_pnl"`
	UnrealizedPnLPct float64 `json:"unrealized_pnl_pct,omitempty"`
	LiquidationPrice float64 `json:"liquidation_price,omitempty"`
	MarginUsed       float64 `json:"margin_used,omitempty"`
}

type AccountSummary struct {
	TotalEquity      float64 `json:"total_equity"`
	AvailableBalance float64 `json:"available_balance"`
	UnrealizedPnL    float64 `json:"unrealized_pnl"`
	TotalPnL         float64 `json:"total_pnl"`
	MarginUsedPct    float64 `json:"margin_used_pct"`
	PositionCount    int     `json:"position_count"`
}

type InspectTraderResult struct {
	TraderID         string            `json:"trader_id"`
	Name             string            `json:"name"`
	Running          bool              `json:"running"`
	ExchangeType     string            `json:"exchange_type"`
	ExchangeAccount  string            `json:"exchange_account"`
	AIModelProvider  string            `json:"ai_model_provider"`
	StrategyID       string            `json:"strategy_id"`
	StrategyName     string            `json:"strategy_name"`
	StrategyType     string            `json:"strategy_type"`
	ScanIntervalMins int               `json:"scan_interval_minutes"`
	Account          AccountSummary    `json:"account"`
	AccountError     string            `json:"account_error,omitempty"`
	Positions        []PositionSummary `json:"positions"`
	PositionsNote    string            `json:"positions_note,omitempty"`
}

type ProposeStopTraderArgs struct {
	TraderID string `json:"trader_id" jsonschema:"Exact trader_id returned by list_resources."`
}

func (s *Service) assistantTools() ([]tool.Tool, error) {
	var tools []tool.Tool
	listTool, err := functiontool.New(functiontool.Config{
		Name:        "list_resources",
		Description: "List the current user's configured models, exchanges, strategies and traders with their exact IDs and running flags. Call this before asking for IDs or when the user refers to an object by name.",
	}, s.toolListResources)
	if err != nil {
		return nil, err
	}
	tools = append(tools, listTool)

	inspectTool, err := functiontool.New(functiontool.Config{
		Name:        "inspect_trader",
		Description: "Inspect one trader owned by the current user. Returns its configuration summary, running state and, when available, live account and open-position data. Use exact IDs from list_resources.",
	}, s.toolInspectTrader)
	if err != nil {
		return nil, err
	}
	tools = append(tools, inspectTool)

	stopTool, err := functiontool.New(functiontool.Config{
		Name:        "propose_stop_trader",
		Description: "Create a short-lived action preview to stop a running trader. This does NOT stop the trader. After calling it, tell the user to confirm or cancel the action card in the UI. Never claim the trader has stopped unless the conversation already contains a confirmed execution result.",
	}, s.toolProposeStopTrader)
	if err != nil {
		return nil, err
	}
	tools = append(tools, stopTool)
	return tools, nil
}

func (s *Service) toolListResources(ctx agent.Context, _ ListResourcesArgs) (ResourceOverview, error) {
	userID := ctx.UserID()
	out := ResourceOverview{
		Models:     []ModelSummary{},
		Exchanges:  []ExchangeSummary{},
		Strategies: []StrategySummary{},
		Traders:    []TraderSummary{},
	}
	if models, err := s.store.AIModel().List(userID); err == nil {
		for _, m := range models {
			out.Models = append(out.Models, ModelSummary{ID: m.ID, Name: m.Name, Provider: m.Provider, Enabled: m.Enabled})
		}
	}
	if exchanges, err := s.store.Exchange().List(userID); err == nil {
		for _, e := range exchanges {
			out.Exchanges = append(out.Exchanges, ExchangeSummary{ID: e.ID, ExchangeType: e.ExchangeType, AccountName: e.AccountName, Enabled: e.Enabled})
		}
	}
	if strategies, err := s.store.Strategy().List(userID); err == nil {
		for _, st := range strategies {
			out.Strategies = append(out.Strategies, StrategySummary{ID: st.ID, Name: st.Name, IsActive: st.IsActive, IsPublic: st.IsPublic})
		}
	}
	if traders, err := s.store.Trader().List(userID); err == nil {
		for _, tr := range traders {
			out.Traders = append(out.Traders, TraderSummary{
				TraderID: tr.ID, Name: tr.Name, Running: s.isTraderRunning(userID, tr.ID),
				AIModelID: tr.AIModelID, ExchangeID: tr.ExchangeID, StrategyID: tr.StrategyID,
				ScanIntervalMinutes: tr.ScanIntervalMinutes,
			})
		}
	}
	return out, nil
}

func (s *Service) toolInspectTrader(ctx agent.Context, args InspectTraderArgs) (InspectTraderResult, error) {
	userID := ctx.UserID()
	traderID := strings.TrimSpace(args.TraderID)
	full, err := s.store.Trader().GetFullConfig(userID, traderID)
	if err != nil || full == nil || full.Trader == nil {
		return InspectTraderResult{}, ErrTraderNotFound
	}
	result := InspectTraderResult{
		TraderID:         full.Trader.ID,
		Name:             full.Trader.Name,
		Running:          s.isTraderRunning(userID, full.Trader.ID),
		StrategyID:       full.Trader.StrategyID,
		ScanIntervalMins: full.Trader.ScanIntervalMinutes,
		Positions:        []PositionSummary{},
	}
	if full.Exchange != nil {
		result.ExchangeType = full.Exchange.ExchangeType
		result.ExchangeAccount = full.Exchange.AccountName
	}
	if full.AIModel != nil {
		result.AIModelProvider = full.AIModel.Provider
	}
	if full.Strategy != nil {
		result.StrategyName = full.Strategy.Name
		if cfg, err := full.Strategy.ParseConfig(); err == nil {
			result.StrategyType = cfg.StrategyType
		}
	}
	if s.traderManager != nil {
		if live, err := s.traderManager.GetTrader(full.Trader.ID); err == nil {
			result.Running = live.GetStatus()["is_running"] == true
			if result.Running {
				if account, err := live.GetAccountInfo(); err != nil {
					result.AccountError = "live account data is temporarily unavailable"
				} else {
					result.Account = AccountSummary{
						TotalEquity:      number(account["total_equity"]),
						AvailableBalance: number(account["available_balance"]),
						UnrealizedPnL:    number(account["unrealized_profit"]),
						TotalPnL:         number(account["total_pnl"]),
						MarginUsedPct:    number(account["margin_used_pct"]),
						PositionCount:    int(number(account["position_count"])),
					}
				}
				if livePositions, err := live.GetPositions(); err != nil {
					result.PositionsNote = "live positions are temporarily unavailable"
				} else {
					for _, p := range livePositions {
						result.Positions = append(result.Positions, PositionSummary{
							Symbol: stringValue(p["symbol"]), Side: stringValue(p["side"]),
							Quantity: number(p["quantity"]), EntryPrice: number(p["entry_price"]),
							MarkPrice: number(p["mark_price"]), Leverage: int(number(p["leverage"])),
							UnrealizedPnL: number(p["unrealized_pnl"]), UnrealizedPnLPct: number(p["unrealized_pnl_pct"]),
							LiquidationPrice: number(p["liquidation_price"]), MarginUsed: number(p["margin_used"]),
						})
					}
				}
			}
		}
	}
	if !result.Running {
		if positions, err := s.store.Position().GetOpenPositions(full.Trader.ID); err == nil {
			for _, p := range positions {
				result.Positions = append(result.Positions, PositionSummary{
					Symbol: p.Symbol, Side: strings.ToLower(p.Side), Quantity: math.Abs(p.Quantity),
					EntryPrice: p.EntryPrice, Leverage: p.Leverage, UnrealizedPnL: p.RealizedPnL,
				})
			}
			if len(positions) > 0 {
				result.PositionsNote = "Trader is stopped; positions come from the local position ledger. Verify them on the exchange before acting."
			}
		}
	}
	return result, nil
}

func (s *Service) toolProposeStopTrader(ctx agent.Context, args ProposeStopTraderArgs) (PendingActionView, error) {
	return s.CreateStopProposal(ctx, ctx.UserID(), ctx.SessionID(), args.TraderID)
}

func number(v any) float64 {
	switch n := v.(type) {
	case float64:
		return n
	case float32:
		return float64(n)
	case int:
		return float64(n)
	case int64:
		return float64(n)
	default:
		return 0
	}
}

func stringValue(v any) string {
	if s, ok := v.(string); ok {
		return s
	}
	return fmt.Sprint(v)
}

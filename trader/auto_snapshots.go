package trader

// TraderStatus 是交易员运行状态的强类型快照，供 API 与运营界面序列化。
type TraderStatus struct {
	TraderID       string  `json:"trader_id"`
	TraderName     string  `json:"trader_name"`
	AIModel        string  `json:"ai_model"`
	Exchange       string  `json:"exchange"`
	IsRunning      bool    `json:"is_running"`
	StartTime      string  `json:"start_time"`
	RuntimeMinutes int     `json:"runtime_minutes"`
	CallCount      int     `json:"call_count"`
	InitialBalance float64 `json:"initial_balance"`
	ScanInterval   string  `json:"scan_interval"`
	StopUntil      string  `json:"stop_until"`
	LastResetTime  string  `json:"last_reset_time"`
	AIProvider     string  `json:"ai_provider"`
	StrategyType   string  `json:"strategy_type,omitempty"`
	GridSymbol     string  `json:"grid_symbol,omitempty"`
}

// AccountInfo 是交易员账户聚合快照的强类型 API 模型。
type AccountInfo struct {
	TotalEquity      float64 `json:"total_equity"`
	WalletBalance    float64 `json:"wallet_balance"`
	UnrealizedProfit float64 `json:"unrealized_profit"`
	AvailableBalance float64 `json:"available_balance"`
	TotalPnL         float64 `json:"total_pnl"`
	TotalPnLPct      float64 `json:"total_pnl_pct"`
	InitialBalance   float64 `json:"initial_balance"`
	DailyPnL         float64 `json:"daily_pnl"`
	PositionCount    int     `json:"position_count"`
	MarginUsed       float64 `json:"margin_used"`
	MarginUsedPct    float64 `json:"margin_used_pct"`
}

// PositionInfo 是交易员当前仓位的强类型 API 模型。
type PositionInfo struct {
	Symbol           string  `json:"symbol"`
	Side             string  `json:"side"`
	EntryPrice       float64 `json:"entry_price"`
	MarkPrice        float64 `json:"mark_price"`
	Quantity         float64 `json:"quantity"`
	Leverage         int     `json:"leverage"`
	UnrealizedPnL    float64 `json:"unrealized_pnl"`
	UnrealizedPnLPct float64 `json:"unrealized_pnl_pct"`
	LiquidationPrice float64 `json:"liquidation_price"`
	MarginUsed       float64 `json:"margin_used"`
}

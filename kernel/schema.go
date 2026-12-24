package kernel

// ============================================================================
// 交易数据 Schema
// ============================================================================
// 支持中英文的双语数据字典。
// 确保 AI 无论使用何种语言都能充分理解数据格式。
// ============================================================================

import "strings"

const (
	SchemaVersion = "1.0.0"
)

// Language 表示语言类型
type Language string

const (
	LangChinese Language = "zh-CN"
	LangEnglish Language = "en-US"
)

// ========== 双语字段定义 ==========

// BilingualFieldDef 定义带双语名称、公式和描述的字段
type BilingualFieldDef struct {
	NameZH    string // 中文名称
	NameEN    string // 英文名称
	Unit      string // 计量单位
	FormulaZH string // 中文公式
	FormulaEN string // 英文公式
	DescZH    string // 中文描述
	DescEN    string // 英文描述
}

// GetName 根据语言返回字段名称
func (d BilingualFieldDef) GetName(lang Language) string {
	if lang == LangChinese {
		return d.NameZH
	}
	return d.NameEN
}

// GetFormula 根据语言返回公式
func (d BilingualFieldDef) GetFormula(lang Language) string {
	if lang == LangChinese {
		return d.FormulaZH
	}
	return d.FormulaEN
}

// GetDesc 根据语言返回描述
func (d BilingualFieldDef) GetDesc(lang Language) string {
	if lang == LangChinese {
		return d.DescZH
	}
	return d.DescEN
}

// ========== 数据字典 ==========

// DataDictionary 定义所有字段的含义
var DataDictionary = map[string]map[string]BilingualFieldDef{
	"AccountMetrics": {
		"Equity": {
			NameZH:    "Total Equity",
			NameEN:    "Total Equity",
			Unit:      "USDT",
			FormulaZH: "Available Balance + Unrealized PnL",
			FormulaEN: "Available Balance + Unrealized PnL",
			DescZH:    "Actual net value of the account, including unrealized P&L of all positions",
			DescEN:    "Actual account value including all unrealized P&L from positions",
		},
		"Balance": {
			NameZH:    "Available Balance",
			NameEN:    "Available Balance",
			Unit:      "USDT",
			FormulaZH: "Initial Capital + Realized PnL",
			FormulaEN: "Initial Capital + Realized PnL",
			DescZH:    "Funds available for opening new positions, excluding used margin",
			DescEN:    "Available funds for opening new positions, excluding used margin",
		},
		"PnL": {
			NameZH:    "Total PnL Percentage",
			NameEN:    "Total PnL Percentage",
			Unit:      "%",
			FormulaZH: "(Total Equity - Initial Capital) / Initial Capital × 100",
			FormulaEN: "(Total Equity - Initial Capital) / Initial Capital × 100",
			DescZH:    "Total return since system startup, +15.87% means 15.87% profit",
			DescEN:    "Total return since inception, +15.87% means 15.87% profit",
		},
		"Margin": {
			NameZH:    "Margin Usage Rate",
			NameEN:    "Margin Usage Rate",
			Unit:      "%",
			FormulaZH: "Total Used Margin / Total Equity × 100",
			FormulaEN: "Total Used Margin / Total Equity × 100",
			DescZH:    "The higher this value, the greater the account risk. Safe <30%, Dangerous >70%",
			DescEN:    "Higher value = higher risk. Safe <30%, Dangerous >70%",
		},
	},

	"TradeMetrics": {
		"Entry": {
			NameZH: "Entry Price",
			NameEN: "Entry Price",
			Unit:   "USDT",
			DescZH: "Average price when opening the position",
			DescEN: "Average price when opening position",
		},
		"Exit": {
			NameZH: "Exit Price",
			NameEN: "Exit Price",
			Unit:   "USDT",
			DescZH: "Average price when closing the position",
			DescEN: "Average price when closing position",
		},
		"Profit": {
			NameZH:    "Realized PnL",
			NameEN:    "Realized PnL",
			Unit:      "USDT",
			FormulaZH: "(Exit Price - Entry Price) / Entry Price × Leverage × Position Value",
			FormulaEN: "(Exit Price - Entry Price) / Entry Price × Leverage × Position Value",
			DescZH:    "Actual P&L of closed trades, including fees. Positive=profit, Negative=loss",
			DescEN:    "Actual profit/loss of closed trades including fees. Positive=profit, Negative=loss",
		},
		"PnL%": {
			NameZH:    "PnL Percentage",
			NameEN:    "PnL Percentage",
			Unit:      "%",
			FormulaZH: "(Exit - Entry) / Entry × Leverage × 100",
			FormulaEN: "(Exit - Entry) / Entry × Leverage × 100",
			DescZH:    "Return on a closed trade, +6.71% means 6.71% profit",
			DescEN:    "Return on closed trade, +6.71% means 6.71% profit",
		},
		"HoldDuration": {
			NameZH: "Holding Duration",
			NameEN: "Holding Duration",
			Unit:   "minutes",
			DescZH: "Time from open to close. <15min=scalping, 15min-4h=intraday, >4h=swing",
			DescEN: "Time from open to close. <15min=scalping, 15min-4h=intraday, >4h=swing",
		},
	},

	"PositionMetrics": {
		"UnrealizedPnL%": {
			NameZH:    "Unrealized PnL Percentage",
			NameEN:    "Unrealized PnL Percentage",
			Unit:      "%",
			FormulaZH: "(Current Price - Entry Price) / Entry Price × Leverage × 100",
			FormulaEN: "(Current Price - Entry Price) / Entry Price × Leverage × 100",
			DescZH:    "Floating P&L of the current position, fluctuating until closed",
			DescEN:    "Floating P&L of current position, not realized until closed",
		},
		"PeakPnL%": {
			NameZH: "Peak PnL Percentage",
			NameEN: "Peak PnL Percentage",
			Unit:   "%",
			DescZH: "Highest unrealized P&L this position has reached. Used to decide whether to take profit",
			DescEN: "Historical max unrealized PnL for this position. Used for take-profit decisions",
		},
		"Drawdown": {
			NameZH:    "Drawdown from Peak",
			NameEN:    "Drawdown from Peak",
			Unit:      "%",
			FormulaZH: "Current PnL% - Peak PnL%",
			FormulaEN: "Current PnL% - Peak PnL%",
			DescZH:    "Negative value means pulling back. E.g., Peak +5%, Current +3%, Drawdown = -2%",
			DescEN:    "Negative = pulling back. E.g., Peak +5%, Current +3%, Drawdown = -2%",
		},
		"Leverage": {
			NameZH: "Leverage",
			NameEN: "Leverage",
			Unit:   "x",
			DescZH: "3x means a 1% price move = 3% position PnL. Higher leverage = higher risk",
			DescEN: "3x means 1% price move = 3% position PnL. Higher leverage = higher risk",
		},
		"Margin": {
			NameZH:    "Margin Used",
			NameEN:    "Margin Used",
			Unit:      "USDT",
			FormulaZH: "Position Value / Leverage",
			FormulaEN: "Position Value / Leverage",
			DescZH:    "Amount of margin locked for this position",
			DescEN:    "Collateral locked for this position",
		},
		"LiqPrice": {
			NameZH: "Liquidation Price",
			NameEN: "Liquidation Price",
			Unit:   "USDT",
			DescZH: "Position will be force-closed when price reaches this value. 0.0000 = no liquidation risk",
			DescEN: "Price at which position will be force-closed. 0.0000 = no liquidation risk",
		},
	},

	"MarketData": {
		"Volume": {
			NameZH: "Volume",
			NameEN: "Volume",
			Unit:   "base asset",
			DescZH: "Trading volume in this period",
			DescEN: "Trading volume in this period",
		},
		"OI": {
			NameZH: "Open Interest",
			NameEN: "Open Interest",
			Unit:   "USDT",
			DescZH: "Total value of open contracts. Increasing OI = capital inflow, decreasing = outflow",
			DescEN: "Total value of open contracts. Increasing OI = capital inflow, decreasing = outflow",
		},
		"OIChange": {
			NameZH: "OI Change",
			NameEN: "OI Change",
			Unit:   "USDT & %",
			DescZH: "OI change within 1 hour. Used to judge the real market capital flow direction",
			DescEN: "OI change in 1 hour. Used to determine real capital flow direction",
		},
	},
}

// ========== 双语规则定义 ==========

// BilingualRuleDef 定义带双语描述和理由的交易规则
type BilingualRuleDef struct {
	Value    any    // 规则值
	DescZH   string // 中文描述
	DescEN   string // 英文描述
	ReasonZH string // 中文理由
	ReasonEN string // 英文理由
}

// GetDesc 根据语言返回描述
func (d BilingualRuleDef) GetDesc(lang Language) string {
	if lang == LangChinese {
		return d.DescZH
	}
	return d.DescEN
}

// GetReason 根据语言返回理由
func (d BilingualRuleDef) GetReason(lang Language) string {
	if lang == LangChinese {
		return d.ReasonZH
	}
	return d.ReasonEN
}

// ========== 交易规则 ==========

// TradingRules 定义交易规则
var TradingRules = struct {
	RiskManagement  map[string]BilingualRuleDef
	EntrySignals    map[string]BilingualRuleDef
	ExitSignals     map[string]BilingualRuleDef
	PositionControl map[string]BilingualRuleDef
}{
	RiskManagement: map[string]BilingualRuleDef{
		"MaxMarginUsage": {
			Value:    0.30,
			DescZH:   "Margin usage must not exceed 30%",
			DescEN:   "Margin usage must not exceed 30%",
			ReasonZH: "Reserve 70% capital for extreme market conditions and margin calls",
			ReasonEN: "Reserve 70% capital for extreme market conditions and margin calls",
		},
		"MaxPositionLoss": {
			Value:    -0.05,
			DescZH:   "Must stop-loss when single position loss reaches -5%",
			DescEN:   "Must stop-loss when single position loss reaches -5%",
			ReasonZH: "Prevent excessive loss from single trade",
			ReasonEN: "Prevent excessive loss from single trade",
		},
		"MaxDailyLoss": {
			Value:    -0.10,
			DescZH:   "Stop trading when daily loss reaches -10%",
			DescEN:   "Stop trading when daily loss reaches -10%",
			ReasonZH: "Prevent emotional trading leading to consecutive losses",
			ReasonEN: "Prevent emotional trading leading to consecutive losses",
		},
		"PositionSizeLimit": {
			Value:    0.15,
			DescZH:   "Single position must not exceed 15% of total equity",
			DescEN:   "Single position must not exceed 15% of total equity",
			ReasonZH: "Avoid excessive risk concentration",
			ReasonEN: "Avoid excessive risk concentration",
		},
	},

	EntrySignals: map[string]BilingualRuleDef{
		"VolumeSpike": {
			Value:    2.0,
			DescZH:   "Consider entry when volume is 2x above average",
			DescEN:   "Consider entry when volume is 2x above average",
			ReasonZH: "Volume breakout usually indicates strong trend",
			ReasonEN: "Volume breakout usually indicates strong trend",
		},
		"OIChangeThreshold": {
			Value:    0.02,
			DescZH:   "OI change >2% in 1 hour is considered significant",
			DescEN:   "OI change >2% in 1 hour is considered significant",
			ReasonZH: "Large capital flows cause significant OI changes",
			ReasonEN: "Large capital flows cause significant OI changes",
		},
	},

	ExitSignals: map[string]BilingualRuleDef{
		"TrailingStop": {
			Value:    0.30,
			DescZH:   "Close position when PnL pulls back 30% from peak",
			DescEN:   "Close position when PnL pulls back 30% from peak",
			ReasonZH: "Lock in most profits, avoid profit giveback. E.g., Peak +5%, close at +3.5%",
			ReasonEN: "Lock in most profits, avoid profit giveback. E.g., Peak +5%, close at +3.5%",
		},
		"StopLoss": {
			Value:    -0.05,
			DescZH:   "Hard stop-loss at -5%",
			DescEN:   "Hard stop-loss at -5%",
			ReasonZH: "Strictly control maximum single-trade loss",
			ReasonEN: "Strictly control maximum single-trade loss",
		},
	},

	PositionControl: map[string]BilingualRuleDef{
		"ScaleIn": {
			Value:    map[string]any{"enabled": true, "max_additions": 2, "price_requirement": 0.01},
			DescZH:   "Only add to winning positions, max 2 additions, price must be 1% above avg cost",
			DescEN:   "Only add to winning positions, max 2 additions, price must be 1% above avg cost",
			ReasonZH: "Add to winners, never average down losers",
			ReasonEN: "Add to winners, never average down losers",
		},
		"ScaleOut": {
			Value: []map[string]any{
				{"pnl": 0.03, "close_pct": 0.33},
				{"pnl": 0.05, "close_pct": 0.50},
				{"pnl": 0.08, "close_pct": 1.00},
			},
			DescZH:   "Scale-out: Close 33% at +3%, 50% at +5%, 100% at +8%",
			DescEN:   "Scale-out: Close 33% at +3%, 50% at +5%, 100% at +8%",
			ReasonZH: "Lock profits while letting winners run",
			ReasonEN: "Lock profits while letting winners run",
		},
	},
}

// ========== OI 解读 ==========

// OIInterpretation 定义 OI 变化的中英双语市场解读
type OIInterpretationType struct {
	OIUp_PriceUp struct {
		ZH string
		EN string
	}
	OIUp_PriceDown struct {
		ZH string
		EN string
	}
	OIDown_PriceUp struct {
		ZH string
		EN string
	}
	OIDown_PriceDown struct {
		ZH string
		EN string
	}
}

var OIInterpretation = OIInterpretationType{
	OIUp_PriceUp: struct {
		ZH string
		EN string
	}{
		ZH: "Strong bullish trend (new longs opening, capital flowing into long positions)",
		EN: "Strong bullish trend (new longs opening, capital flowing into long positions)",
	},
	OIUp_PriceDown: struct {
		ZH string
		EN string
	}{
		ZH: "Strong bearish trend (new shorts opening, capital flowing into short positions)",
		EN: "Strong bearish trend (new shorts opening, capital flowing into short positions)",
	},
	OIDown_PriceUp: struct {
		ZH string
		EN string
	}{
		ZH: "Shorts covering (shorts stopped out, potential reversal)",
		EN: "Shorts covering (shorts stopped out, potential reversal)",
	},
	OIDown_PriceDown: struct {
		ZH string
		EN string
	}{
		ZH: "Longs closing (longs stopped out, potential reversal)",
		EN: "Longs closing (longs stopped out, potential reversal)",
	},
}

// ========== 常见错误 ==========

// CommonMistake 定义带双语字段的常见错误
type CommonMistake struct {
	ErrorZH   string
	ErrorEN   string
	ExampleZH string
	ExampleEN string
	CorrectZH string
	CorrectEN string
}

var CommonMistakes = []CommonMistake{
	{
		ErrorZH:   "Confusing realized and unrealized P&L",
		ErrorEN:   "Confusing realized and unrealized P&L",
		ExampleZH: "Adding historical trade P&L with current position P&L",
		ExampleEN: "Adding historical trade P&L with current position P&L",
		CorrectZH: "Realized P&L is already included in account balance, don't double count",
		CorrectEN: "Realized P&L is already included in account balance, don't double count",
	},
	{
		ErrorZH:   "Ignoring leverage's impact on P&L",
		ErrorEN:   "Ignoring leverage's impact on P&L",
		ExampleZH: "Price up 1%, thinking profit is 1%",
		ExampleEN: "Price up 1%, thinking profit is 1%",
		CorrectZH: "With 3x leverage, 1% price move = ~3% P&L",
		CorrectEN: "With 3x leverage, 1% price move = ~3% P&L",
	},
	{
		ErrorZH:   "Not understanding Peak PnL's importance",
		ErrorEN:   "Not understanding Peak PnL's importance",
		ExampleZH: "Only watching current PnL, ignoring drawdown",
		ExampleEN: "Only watching current PnL, ignoring drawdown",
		CorrectZH: "When current PnL near Peak PnL, consider taking profit to lock in gains",
		CorrectEN: "When current PnL near Peak PnL, consider taking profit to lock in gains",
	},
	{
		ErrorZH:   "Ignoring Open Interest changes",
		ErrorEN:   "Ignoring Open Interest changes",
		ExampleZH: "Only watching price candles, not capital flows",
		ExampleEN: "Only watching price candles, not capital flows",
		CorrectZH: "Use OI changes to validate trend authenticity and sustainability",
		CorrectEN: "Use OI changes to validate trend authenticity and sustainability",
	},
}

// ========== 提示词生成函数 ==========

// GetSchemaPrompt 生成用于 AI 提示词的 schema 描述文本
func GetSchemaPrompt(lang Language) string {
	if lang == LangChinese {
		return getSchemaPromptZH()
	}
	return getSchemaPromptEN()
}

// getSchemaPromptZH 生成中文提示词
func getSchemaPromptZH() string {
	var prompt strings.Builder
	prompt.WriteString("# 📖 Data Dictionary & Trading Rules\n\n")
	prompt.WriteString("## 📊 Field Definitions\n\n")

	// 账户指标
	prompt.WriteString("### Account Metrics\n")
	for key, field := range DataDictionary["AccountMetrics"] {
		prompt.WriteString(formatFieldDefZH(key, field))
	}

	// 交易指标
	prompt.WriteString("\n### Trade Metrics\n")
	for key, field := range DataDictionary["TradeMetrics"] {
		prompt.WriteString(formatFieldDefZH(key, field))
	}

	// 仓位指标
	prompt.WriteString("\n### Position Metrics\n")
	for key, field := range DataDictionary["PositionMetrics"] {
		prompt.WriteString(formatFieldDefZH(key, field))
	}

	// 行情数据
	prompt.WriteString("\n### Market Data\n")
	for key, field := range DataDictionary["MarketData"] {
		prompt.WriteString(formatFieldDefZH(key, field))
	}

	// OI 解读
	prompt.WriteString("\n## 💹 Open Interest (OI) Change Interpretation\n\n")
	prompt.WriteString("- **OI Up + Price Up**: " + OIInterpretation.OIUp_PriceUp.ZH + "\n")
	prompt.WriteString("- **OI Up + Price Down**: " + OIInterpretation.OIUp_PriceDown.ZH + "\n")
	prompt.WriteString("- **OI Down + Price Up**: " + OIInterpretation.OIDown_PriceUp.ZH + "\n")
	prompt.WriteString("- **OI Down + Price Down**: " + OIInterpretation.OIDown_PriceDown.ZH + "\n")

	return prompt.String()
}

// getSchemaPromptEN 生成英文提示词
func getSchemaPromptEN() string {
	var prompt strings.Builder
	prompt.WriteString("# 📖 Data Dictionary & Trading Rules\n\n")
	prompt.WriteString("## 📊 Field Definitions\n\n")

	// 账户指标
	prompt.WriteString("### Account Metrics\n")
	for key, field := range DataDictionary["AccountMetrics"] {
		prompt.WriteString(formatFieldDefEN(key, field))
	}

	// 交易指标
	prompt.WriteString("\n### Trade Metrics\n")
	for key, field := range DataDictionary["TradeMetrics"] {
		prompt.WriteString(formatFieldDefEN(key, field))
	}

	// 仓位指标
	prompt.WriteString("\n### Position Metrics\n")
	for key, field := range DataDictionary["PositionMetrics"] {
		prompt.WriteString(formatFieldDefEN(key, field))
	}

	// 市场数据
	prompt.WriteString("\n### Market Data\n")
	for key, field := range DataDictionary["MarketData"] {
		prompt.WriteString(formatFieldDefEN(key, field))
	}

	// OI 解读
	prompt.WriteString("\n## 💹 Open Interest (OI) Change Interpretation\n\n")
	prompt.WriteString("- **OI Up + Price Up**: " + OIInterpretation.OIUp_PriceUp.EN + "\n")
	prompt.WriteString("- **OI Up + Price Down**: " + OIInterpretation.OIUp_PriceDown.EN + "\n")
	prompt.WriteString("- **OI Down + Price Up**: " + OIInterpretation.OIDown_PriceUp.EN + "\n")
	prompt.WriteString("- **OI Down + Price Down**: " + OIInterpretation.OIDown_PriceDown.EN + "\n")

	return prompt.String()
}

// formatFieldDefZH 格式化中文字段定义
func formatFieldDefZH(key string, field BilingualFieldDef) string {
	result := "- **" + key + "** (" + field.NameZH + "): " + field.DescZH
	if field.FormulaZH != "" {
		result += " | Formula: `" + field.FormulaZH + "`"
	}
	if field.Unit != "" {
		result += " | Unit: " + field.Unit
	}
	result += "\n"
	return result
}

// formatFieldDefEN 格式化英文字段定义
func formatFieldDefEN(key string, field BilingualFieldDef) string {
	result := "- **" + key + "** (" + field.NameEN + "): " + field.DescEN
	if field.FormulaEN != "" {
		result += " | Formula: `" + field.FormulaEN + "`"
	}
	if field.Unit != "" {
		result += " | Unit: " + field.Unit
	}
	result += "\n"
	return result
}

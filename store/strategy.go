package store

import (
	"bytes"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"time"

	"gorm.io/gorm"
)

// 用于防止 AI 请求中 token 数量爆炸的硬性限制
const (
	MaxCandidateCoins = 10
	MaxPositions      = 8
	MaxTimeframes     = 4
	MinKlineCount     = 10
	MaxKlineCount     = 30
	MinLeverage       = 1
	MaxBTCETHLeverage = 20
	MaxAltLeverage    = 20
	MinPositionRatio  = 0.5
	MaxPositionRatio  = 10.0
	MinRiskReward     = 1.0
	MaxRiskReward     = 10.0
	MinMarginUsage    = 0.1
	MaxMarginUsage    = 1.0
	MinPositionSize   = 10.0
	MaxPositionSize   = 1000.0
	MinConfidence     = 50
	MaxConfidence     = 100
)

// ClampLimits 对策略配置施加产品级限制，防止 token 溢出。
func (c *StrategyConfig) ClampLimits() {
	c.NormalizeProductSchema()

	// 限制静态币种数量
	if len(c.CoinSource.StaticCoins) > MaxCandidateCoins {
		c.CoinSource.StaticCoins = c.CoinSource.StaticCoins[:MaxCandidateCoins]
	}

	// 限制 K 线数量
	if c.Indicators.Klines.PrimaryCount < MinKlineCount {
		c.Indicators.Klines.PrimaryCount = MinKlineCount
	}
	if c.Indicators.Klines.PrimaryCount > MaxKlineCount {
		c.Indicators.Klines.PrimaryCount = MaxKlineCount
	}
	if c.Indicators.Klines.LongerCount > MaxKlineCount {
		c.Indicators.Klines.LongerCount = MaxKlineCount
	}

	// 限制时间周期数量
	if len(c.Indicators.Klines.SelectedTimeframes) > MaxTimeframes {
		c.Indicators.Klines.SelectedTimeframes = c.Indicators.Klines.SelectedTimeframes[:MaxTimeframes]
	}

	// 限制最大持仓数
	if c.RiskControl.MaxPositions < 1 {
		c.RiskControl.MaxPositions = 1
	}
	if c.RiskControl.MaxPositions > MaxPositions {
		c.RiskControl.MaxPositions = MaxPositions
	}

	// 将杠杆限制收紧到与手动配置界面相同的范围。
	if c.RiskControl.BTCETHMaxLeverage < MinLeverage {
		c.RiskControl.BTCETHMaxLeverage = MinLeverage
	}
	if c.RiskControl.BTCETHMaxLeverage > MaxBTCETHLeverage {
		c.RiskControl.BTCETHMaxLeverage = MaxBTCETHLeverage
	}
	if c.RiskControl.AltcoinMaxLeverage < MinLeverage {
		c.RiskControl.AltcoinMaxLeverage = MinLeverage
	}
	if c.RiskControl.AltcoinMaxLeverage > MaxAltLeverage {
		c.RiskControl.AltcoinMaxLeverage = MaxAltLeverage
	}

	// 限制仓位价值比例。
	if c.RiskControl.BTCETHMaxPositionValueRatio < MinPositionRatio {
		c.RiskControl.BTCETHMaxPositionValueRatio = MinPositionRatio
	}
	if c.RiskControl.BTCETHMaxPositionValueRatio > MaxPositionRatio {
		c.RiskControl.BTCETHMaxPositionValueRatio = MaxPositionRatio
	}
	if c.RiskControl.AltcoinMaxPositionValueRatio < MinPositionRatio {
		c.RiskControl.AltcoinMaxPositionValueRatio = MinPositionRatio
	}
	if c.RiskControl.AltcoinMaxPositionValueRatio > MaxPositionRatio {
		c.RiskControl.AltcoinMaxPositionValueRatio = MaxPositionRatio
	}

	// 限制风控参数和入场要求。
	if c.RiskControl.MinRiskRewardRatio < MinRiskReward {
		c.RiskControl.MinRiskRewardRatio = MinRiskReward
	}
	if c.RiskControl.MinRiskRewardRatio > MaxRiskReward {
		c.RiskControl.MinRiskRewardRatio = MaxRiskReward
	}
	if c.RiskControl.MaxMarginUsage < MinMarginUsage {
		c.RiskControl.MaxMarginUsage = MinMarginUsage
	}
	if c.RiskControl.MaxMarginUsage > MaxMarginUsage {
		c.RiskControl.MaxMarginUsage = MaxMarginUsage
	}
	if c.RiskControl.MinPositionSize < MinPositionSize {
		c.RiskControl.MinPositionSize = MinPositionSize
	}
	if c.RiskControl.MinPositionSize > MaxPositionSize {
		c.RiskControl.MinPositionSize = MaxPositionSize
	}
	if c.RiskControl.MinConfidence < MinConfidence {
		c.RiskControl.MinConfidence = MinConfidence
	}
	if c.RiskControl.MinConfidence > MaxConfidence {
		c.RiskControl.MinConfidence = MaxConfidence
	}
}

// NormalizeProductSchema 使保存的策略 JSON 与产品
// 编辑器 schema 保持一致。LLM 可能输出诸如 "Hyper Rank" 这样的用户可见标签；
// 持久化时必须使用前后端约定的精确枚举值。
func (c *StrategyConfig) NormalizeProductSchema() {
	c.StrategyType = normalizeStrategyType(c.StrategyType)
	c.CoinSource.StaticCoins = normalizeSymbols(c.CoinSource.StaticCoins)
	c.CoinSource.ExcludedCoins = normalizeSymbols(c.CoinSource.ExcludedCoins)
	c.CoinSource.SourceType = normalizeCoinSourceType(c.CoinSource.SourceType)
	if c.CoinSource.SourceType == "" {
		c.CoinSource.SourceType = inferCoinSourceType(c.CoinSource)
	}

	switch c.CoinSource.SourceType {
	case "static":
		c.CoinSource.UseHyperAll = false
		c.CoinSource.UseHyperMain = false
	case "hyper_all":
		c.CoinSource.UseHyperAll = true
		c.CoinSource.UseHyperMain = false
	case "hyper_main":
		c.CoinSource.UseHyperAll = false
		c.CoinSource.UseHyperMain = true
		if c.CoinSource.HyperMainLimit <= 0 {
			c.CoinSource.HyperMainLimit = 30
		}
	case "hyper_rank":
		c.CoinSource.UseHyperAll = false
		c.CoinSource.UseHyperMain = false
		if c.CoinSource.HyperRankCategory == "" {
			c.CoinSource.HyperRankCategory = "stock"
		}
		if c.CoinSource.HyperRankDirection == "" {
			c.CoinSource.HyperRankDirection = "gainers"
		}
		if c.CoinSource.HyperRankLimit <= 0 {
			c.CoinSource.HyperRankLimit = 5
		}
	default:
		c.CoinSource.SourceType = "static"
		c.CoinSource.UseHyperAll = false
		c.CoinSource.UseHyperMain = false
	}

	c.Indicators.Klines.PrimaryTimeframe = normalizeTimeframe(c.Indicators.Klines.PrimaryTimeframe)
	c.Indicators.Klines.LongerTimeframe = normalizeTimeframe(c.Indicators.Klines.LongerTimeframe)
	c.Indicators.Klines.SelectedTimeframes = normalizeTimeframes(c.Indicators.Klines.SelectedTimeframes)
	if len(c.Indicators.Klines.SelectedTimeframes) > 0 {
		c.Indicators.Klines.EnableMultiTimeframe = true
	}
}

func normalizeStrategyType(value string) string {
	value = strings.ToLower(strings.TrimSpace(value))
	switch value {
	case "grid", "grid_strategy", "grid-trading", "grid trading", "grid_trading", "grid strategy":
		return "grid_trading"
	case "", "ai", "ai_strategy", "ai-trading", "ai trading", "ai_trading", "ai strategy", "ai smart strategy":
		return "ai_trading"
	default:
		return value
	}
}

func normalizeCoinSourceType(value string) string {
	value = strings.ToLower(strings.TrimSpace(value))
	compact := strings.NewReplacer(" ", "", "_", "", "-", "", "datasource", "", "coinselection", "", "coin", "").Replace(value)
	switch {
	case compact == "":
		return ""
	case strings.Contains(compact, "hyperrank"):
		return "hyper_rank"
	case strings.Contains(compact, "hyperall"):
		return "hyper_all"
	case strings.Contains(compact, "hypermain"):
		return "hyper_main"
	case strings.Contains(value, "static") || strings.Contains(value, "fixed"):
		return "static"
	default:
		return value
	}
}

func inferCoinSourceType(source CoinSourceConfig) string {
	switch {
	case len(source.StaticCoins) > 0:
		return "static"
	case source.UseHyperAll:
		return "hyper_all"
	case source.UseHyperMain:
		return "hyper_main"
	case source.HyperRankCategory != "" || source.HyperRankDirection != "" || source.HyperRankLimit > 0:
		return "hyper_rank"
	default:
		return "static"
	}
}

func normalizeSymbols(values []string) []string {
	out := make([]string, 0, len(values))
	seen := make(map[string]bool, len(values))
	for _, value := range splitLooseStringList(values) {
		value = strings.ToUpper(strings.TrimSpace(value))
		value = strings.Trim(value, "，,;； ")
		if value == "" || seen[value] {
			continue
		}
		seen[value] = true
		out = append(out, value)
	}
	return out
}

func normalizeTimeframes(values []string) []string {
	out := make([]string, 0, len(values))
	seen := make(map[string]bool, len(values))
	for _, value := range splitLooseStringList(values) {
		tf := normalizeTimeframe(value)
		if tf == "" || seen[tf] {
			continue
		}
		seen[tf] = true
		out = append(out, tf)
	}
	return out
}

func splitLooseStringList(values []string) []string {
	if len(values) == 0 {
		return nil
	}
	joined := strings.TrimSpace(strings.Join(values, ","))
	if strings.HasPrefix(joined, "[") && strings.HasSuffix(joined, "]") {
		var parsed []string
		if err := json.Unmarshal([]byte(joined), &parsed); err == nil {
			return parsed
		}
	}
	parts := make([]string, 0, len(values))
	for _, value := range values {
		value = strings.TrimSpace(value)
		if value == "" {
			continue
		}
		if strings.HasPrefix(value, "[") && strings.HasSuffix(value, "]") {
			var parsed []string
			if err := json.Unmarshal([]byte(value), &parsed); err == nil {
				parts = append(parts, parsed...)
				continue
			}
		}
		value = strings.Trim(value, "[]")
		for _, part := range strings.FieldsFunc(value, func(r rune) bool {
			return r == ',' || r == '，' || r == ';' || r == '；' || r == '\n'
		}) {
			part = strings.Trim(strings.TrimSpace(part), "\"'")
			if part != "" {
				parts = append(parts, part)
			}
		}
	}
	return parts
}

func normalizeTimeframe(value string) string {
	value = strings.ToLower(strings.TrimSpace(value))
	value = strings.Trim(value, "\"', . ")
	if value == "" {
		return ""
	}
	aliases := map[string]string{
		"1 minute":  "1m",
		"3 minute":  "3m",
		"5 minute":  "5m",
		"15 minute": "15m",
		"30 minute": "30m",
		"1 hour":    "1h",
		"2 hour":    "2h",
		"4 hour":    "4h",
		"6 hour":    "6h",
		"8 hour":    "8h",
		"12 hour":   "12h",
		"1 day":     "1d",
		"3 day":     "3d",
		"1 week":    "1w",
	}
	if alias, ok := aliases[value]; ok {
		return alias
	}
	allowed := map[string]bool{
		"1m": true, "3m": true, "5m": true, "15m": true, "30m": true,
		"1h": true, "2h": true, "4h": true, "6h": true, "8h": true, "12h": true,
		"1d": true, "3d": true, "1w": true,
	}
	if !allowed[value] {
		return ""
	}
	return value
}

// MergeStrategyConfig 将部分 JSON 风格的补丁应用到完整策略配置上。
// 嵌套对象会递归合并，因此未提供的字段保留原有值。
func MergeStrategyConfig(base StrategyConfig, patch map[string]json.RawMessage) (StrategyConfig, error) {
	baseJSON, err := json.Marshal(base)
	if err != nil {
		return StrategyConfig{}, err
	}

	var mergedMap map[string]json.RawMessage
	if err := json.Unmarshal(baseJSON, &mergedMap); err != nil {
		return StrategyConfig{}, err
	}

	normalizeStrategyConfigPatch(patch)
	if rawJSONString(patch["strategy_type"]) == "grid_trading" {
		ensureDefaultGridConfigMap(mergedMap)
	}
	if err := mergeJSONMaps(mergedMap, patch); err != nil {
		return StrategyConfig{}, err
	}

	mergedJSON, err := json.Marshal(mergedMap)
	if err != nil {
		return StrategyConfig{}, err
	}

	var merged StrategyConfig
	if err := json.Unmarshal(mergedJSON, &merged); err != nil {
		return StrategyConfig{}, err
	}
	return merged, nil
}

func DefaultGridStrategyConfig() GridStrategyConfig {
	return GridStrategyConfig{
		Symbol:                "BTCUSDT",
		GridCount:             10,
		TotalInvestment:       1000,
		Leverage:              5,
		UpperPrice:            0,
		LowerPrice:            0,
		UseATRBounds:          true,
		ATRMultiplier:         2.0,
		Distribution:          "gaussian",
		MaxDrawdownPct:        15,
		StopLossPct:           5,
		DailyLossLimitPct:     10,
		UseMakerOnly:          true,
		EnableDirectionAdjust: false,
		DirectionBiasRatio:    0.7,
	}
}

func rawJSONString(raw json.RawMessage) string {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || string(trimmed) == "null" {
		return ""
	}
	var value string
	if err := json.Unmarshal(trimmed, &value); err == nil {
		return value
	}
	return string(trimmed)
}

func rawJSONNonNull(raw json.RawMessage) bool {
	trimmed := bytes.TrimSpace(raw)
	return len(trimmed) > 0 && string(trimmed) != "null"
}

func ensureDefaultGridConfigMap(config map[string]json.RawMessage) {
	if config == nil {
		return
	}
	if existing, ok := config["grid_config"]; ok && rawJSONNonNull(existing) {
		var grid map[string]json.RawMessage
		if json.Unmarshal(existing, &grid) == nil && len(grid) > 0 {
			return
		}
	}
	defaultGrid := DefaultGridStrategyConfig()
	raw, err := json.Marshal(defaultGrid)
	if err != nil {
		return
	}
	config["grid_config"] = json.RawMessage(raw)
}

func normalizeStrategyConfigPatch(patch map[string]json.RawMessage) {
	if patch == nil {
		return
	}

	if gridConfig, hasGrid := patch["grid_config"]; hasGrid && rawJSONNonNull(gridConfig) {
		if _, hasType := patch["strategy_type"]; !hasType {
			patch["strategy_type"] = json.RawMessage(`"grid_trading"`)
		}
	}

	aiKeys := []string{"coin_source", "indicators", "risk_control", "prompt_sections", "custom_prompt"}
	for _, key := range aiKeys {
		value, ok := patch[key]
		if !ok {
			continue
		}
		var aiConfig map[string]json.RawMessage
		if existing, ok := patch["ai_config"]; ok && rawJSONNonNull(existing) {
			_ = json.Unmarshal(existing, &aiConfig)
		}
		if aiConfig == nil {
			aiConfig = make(map[string]json.RawMessage)
		}
		aiConfig[key] = value
		encoded, err := json.Marshal(aiConfig)
		if err == nil {
			patch["ai_config"] = json.RawMessage(encoded)
		}
		delete(patch, key)
	}

	if rawJSONString(patch["strategy_type"]) == "grid_trading" {
		delete(patch, "ai_config")
	}

	if _, hasType := patch["strategy_type"]; hasType {
		return
	}
	if gridConfig, hasGrid := patch["grid_config"]; hasGrid && rawJSONNonNull(gridConfig) {
		patch["strategy_type"] = json.RawMessage(`"grid_trading"`)
	}
}

func mergeJSONMaps(dst, src map[string]json.RawMessage) error {
	for key, srcVal := range src {
		var srcMap map[string]json.RawMessage
		if !rawJSONNonNull(srcVal) || json.Unmarshal(srcVal, &srcMap) != nil || srcMap == nil {
			dst[key] = srcVal
			continue
		}
		var dstMap map[string]json.RawMessage
		if existing, ok := dst[key]; ok && rawJSONNonNull(existing) {
			_ = json.Unmarshal(existing, &dstMap)
		}
		if dstMap == nil {
			dstMap = make(map[string]json.RawMessage)
		}
		if err := mergeJSONMaps(dstMap, srcMap); err != nil {
			return err
		}
		encoded, err := json.Marshal(dstMap)
		if err != nil {
			return err
		}
		dst[key] = json.RawMessage(encoded)
	}
	return nil
}

func StrategyClampWarnings(before, after StrategyConfig, lang string) []string {
	if lang != "zh" {
		lang = "en"
	}
	warnings := make([]string, 0, 8)
	appendInt := func(labelZH, labelEN string, from, to int) {
		if from == to {
			return
		}
		if lang == "zh" {
			warnings = append(warnings, fmt.Sprintf("%s adjusted from %d to %d", labelZH, from, to))
			return
		}
		warnings = append(warnings, fmt.Sprintf("%s adjusted from %d to %d", labelEN, from, to))
	}
	appendFloat := func(labelZH, labelEN string, from, to float64) {
		if from == to {
			return
		}
		if lang == "zh" {
			warnings = append(warnings, fmt.Sprintf("%s adjusted from %.2f to %.2f", labelZH, from, to))
			return
		}
		warnings = append(warnings, fmt.Sprintf("%s adjusted from %.2f to %.2f", labelEN, from, to))
	}

	appendInt("Max Positions", "max_positions", before.RiskControl.MaxPositions, after.RiskControl.MaxPositions)
	appendInt("BTC/ETH Max Leverage", "btc_eth_max_leverage", before.RiskControl.BTCETHMaxLeverage, after.RiskControl.BTCETHMaxLeverage)
	appendInt("Altcoin Max Leverage", "altcoin_max_leverage", before.RiskControl.AltcoinMaxLeverage, after.RiskControl.AltcoinMaxLeverage)
	appendFloat("BTC/ETH Max Position Value Ratio", "btc_eth_max_position_value_ratio", before.RiskControl.BTCETHMaxPositionValueRatio, after.RiskControl.BTCETHMaxPositionValueRatio)
	appendFloat("Altcoin Max Position Value Ratio", "altcoin_max_position_value_ratio", before.RiskControl.AltcoinMaxPositionValueRatio, after.RiskControl.AltcoinMaxPositionValueRatio)
	appendFloat("Min Risk/Reward Ratio", "min_risk_reward_ratio", before.RiskControl.MinRiskRewardRatio, after.RiskControl.MinRiskRewardRatio)
	appendFloat("Max Margin Usage", "max_margin_usage", before.RiskControl.MaxMarginUsage, after.RiskControl.MaxMarginUsage)
	appendFloat("Min Position Size", "min_position_size", before.RiskControl.MinPositionSize, after.RiskControl.MinPositionSize)
	appendInt("Min Confidence", "min_confidence", before.RiskControl.MinConfidence, after.RiskControl.MinConfidence)
	return warnings
}

// StrategyStore 策略存储
type StrategyStore struct {
	db *gorm.DB
}

// Strategy 策略配置
type Strategy struct {
	ID            string    `gorm:"primaryKey" json:"id"`
	UserID        string    `gorm:"column:user_id;not null;default:'';index" json:"user_id"`
	Name          string    `gorm:"not null" json:"name"`
	Description   string    `gorm:"default:''" json:"description"`
	IsActive      bool      `gorm:"column:is_active;default:false;index" json:"is_active"`
	IsDefault     bool      `gorm:"column:is_default;default:false" json:"is_default"`
	IsPublic      bool      `gorm:"column:is_public;default:false;index" json:"is_public"`    // 是否在策略市场可见
	ConfigVisible bool      `gorm:"column:config_visible;default:true" json:"config_visible"` // 是否公开配置详情
	Config        string    `gorm:"not null;default:'{}'" json:"config"`
	CreatedAt     time.Time `json:"created_at"`
	UpdatedAt     time.Time `json:"updated_at"`
}

func (Strategy) TableName() string { return "strategies" }

// StrategyConfig 策略配置详情（JSON 结构）
type StrategyConfig struct {
	// SchemaVersion 为可执行/持久化的策略语义提供版本。未带版本的
	// 旧载荷会在解码时迁移到当前版本。
	SchemaVersion int `json:"-"`
	// 策略类型："ai_trading"（默认）或 "grid_trading"
	StrategyType string `json:"strategy_type,omitempty"`

	// 语言设置："zh" 表示中文，"en" 表示英文
	// 这决定数据格式化和提示词生成所使用的语言
	Language string `json:"language,omitempty"`
	// AI 交易配置字段保留在 Go 结构体上，供引擎
	// 兼容使用，但 JSON 持久化时会将其嵌套在 ai_config 下。
	CoinSource     CoinSourceConfig     `json:"-"`
	Indicators     IndicatorConfig      `json:"-"`
	CustomPrompt   string               `json:"-"`
	RiskControl    RiskControlConfig    `json:"-"`
	PromptSections PromptSectionsConfig `json:"-"`

	// 网格交易配置（仅在 StrategyType == "grid_trading" 时使用）
	GridConfig *GridStrategyConfig `json:"grid_config,omitempty"`

	// 发布设置由 AI 策略和网格策略共享。数据库仍
	// 将权威布尔值存储在 Strategy 上，但配置 JSON 可携带
	// 此对象，以保持 agent/前端 schema 的一致性。
	PublishConfig *PublishStrategyConfig `json:"publish_config,omitempty"`
}

// AIStrategyConfig 包含仅由 AI 交易策略使用的字段。
type AIStrategyConfig struct {
	CoinSource     CoinSourceConfig     `json:"coin_source"`
	Indicators     IndicatorConfig      `json:"indicators"`
	CustomPrompt   string               `json:"custom_prompt,omitempty"`
	RiskControl    RiskControlConfig    `json:"risk_control"`
	PromptSections PromptSectionsConfig `json:"prompt_sections"`
}

// PublishStrategyConfig 包含所有策略类型共享的设置。
type PublishStrategyConfig struct {
	IsPublic      bool `json:"is_public"`
	ConfigVisible bool `json:"config_visible"`
}

// MarshalJSON 输出面向产品的策略 schema：
// strategy_type + grid_config 或 ai_config + 共享的 publish_config。
func (c StrategyConfig) MarshalJSON() ([]byte, error) {
	strategyType := strings.TrimSpace(c.StrategyType)
	if strategyType == "" {
		strategyType = "ai_trading"
	}

	out := struct {
		SchemaVersion int                    `json:"schema_version"`
		StrategyType  string                 `json:"strategy_type"`
		Language      string                 `json:"language,omitempty"`
		AIConfig      *AIStrategyConfig      `json:"ai_config,omitempty"`
		GridConfig    *GridStrategyConfig    `json:"grid_config,omitempty"`
		PublishConfig *PublishStrategyConfig `json:"publish_config,omitempty"`
	}{
		SchemaVersion: CurrentStrategySchemaVersion,
		StrategyType:  strategyType,
		Language:      c.Language,
		PublishConfig: c.PublishConfig,
	}
	if c.SchemaVersion > 0 {
		out.SchemaVersion = c.SchemaVersion
	}

	if strategyType == "grid_trading" {
		out.GridConfig = c.GridConfig
	} else {
		out.AIConfig = &AIStrategyConfig{
			CoinSource:     c.CoinSource,
			Indicators:     c.Indicators,
			CustomPrompt:   c.CustomPrompt,
			RiskControl:    c.RiskControl,
			PromptSections: c.PromptSections,
		}
	}

	return json.Marshal(out)
}

// UnmarshalJSON 同时接受新的嵌套 schema 和旧的扁平配置。旧的
// 顶层 AI 字段会被规范化到 Go 兼容字段中。
func (c *StrategyConfig) UnmarshalJSON(data []byte) error {
	type rawStrategyConfig struct {
		SchemaVersion int                    `json:"schema_version"`
		StrategyType  string                 `json:"strategy_type"`
		Language      string                 `json:"language"`
		AIConfig      *AIStrategyConfig      `json:"ai_config"`
		GridConfig    *GridStrategyConfig    `json:"grid_config"`
		PublishConfig *PublishStrategyConfig `json:"publish_config"`

		CoinSource     *CoinSourceConfig     `json:"coin_source"`
		Indicators     *IndicatorConfig      `json:"indicators"`
		CustomPrompt   *string               `json:"custom_prompt"`
		RiskControl    *RiskControlConfig    `json:"risk_control"`
		PromptSections *PromptSectionsConfig `json:"prompt_sections"`
	}

	var raw rawStrategyConfig
	if err := json.Unmarshal(data, &raw); err != nil {
		return err
	}

	c.StrategyType = raw.StrategyType
	c.SchemaVersion = raw.SchemaVersion
	if c.SchemaVersion == 0 {
		c.SchemaVersion = CurrentStrategySchemaVersion
	}
	if c.SchemaVersion > CurrentStrategySchemaVersion {
		return fmt.Errorf("unsupported strategy schema_version %d", c.SchemaVersion)
	}
	c.Language = raw.Language
	c.GridConfig = raw.GridConfig
	c.PublishConfig = raw.PublishConfig

	if raw.AIConfig != nil {
		c.CoinSource = raw.AIConfig.CoinSource
		c.Indicators = raw.AIConfig.Indicators
		c.CustomPrompt = raw.AIConfig.CustomPrompt
		c.RiskControl = raw.AIConfig.RiskControl
		c.PromptSections = raw.AIConfig.PromptSections
	} else {
		if raw.CoinSource != nil {
			c.CoinSource = *raw.CoinSource
		}
		if raw.Indicators != nil {
			c.Indicators = *raw.Indicators
		}
		if raw.CustomPrompt != nil {
			c.CustomPrompt = *raw.CustomPrompt
		}
		if raw.RiskControl != nil {
			c.RiskControl = *raw.RiskControl
		}
		if raw.PromptSections != nil {
			c.PromptSections = *raw.PromptSections
		}
	}

	if strings.TrimSpace(c.StrategyType) == "" && c.GridConfig != nil {
		c.StrategyType = "grid_trading"
	}
	return nil
}

// GridStrategyConfig 网格交易专用配置
type GridStrategyConfig struct {
	// 交易对（例如 "BTCUSDT"）
	Symbol string `json:"symbol"`
	// 网格层数（5-50）
	GridCount int `json:"grid_count"`
	// 以 USDT 计的总投入
	TotalInvestment float64 `json:"total_investment"`
	// 杠杆倍数（1-20）
	Leverage int `json:"leverage"`
	// 价格上限（0 = 根据 ATR 自动计算）
	UpperPrice float64 `json:"upper_price"`
	// 价格下限（0 = 根据 ATR 自动计算）
	LowerPrice float64 `json:"lower_price"`
	// 使用 ATR 自动计算上下界
	UseATRBounds bool `json:"use_atr_bounds"`
	// 计算边界所用的 ATR 倍数（默认 2.0）
	ATRMultiplier float64 `json:"atr_multiplier"`
	// 仓位分布："uniform" | "gaussian" | "pyramid"
	Distribution string `json:"distribution"`
	// 触发紧急退出前的最大回撤百分比
	MaxDrawdownPct float64 `json:"max_drawdown_pct"`
	// 单个仓位的止损百分比
	StopLossPct float64 `json:"stop_loss_pct"`
	// 每日亏损限额百分比
	DailyLossLimitPct float64 `json:"daily_loss_limit_pct"`
	// 仅使用 maker 订单以降低手续费
	UseMakerOnly bool `json:"use_maker_only"`
	// 根据箱体突破自动调整网格方向
	EnableDirectionAdjust bool `json:"enable_direction_adjust"`
	// long_bias/short_bias 模式下的方向偏置比例（默认 0.7 = 70%/30%）
	DirectionBiasRatio float64 `json:"direction_bias_ratio"`
}

// PromptSectionsConfig 系统提示词的可编辑部分
type PromptSectionsConfig struct {
	// 角色定义（标题 + 描述）
	RoleDefinition string `json:"role_definition,omitempty"`
	// 交易频率意识
	TradingFrequency string `json:"trading_frequency,omitempty"`
	// 入场标准
	EntryStandards string `json:"entry_standards,omitempty"`
	// 决策流程
	DecisionProcess string `json:"decision_process,omitempty"`
}

// CoinSourceConfig 币种来源配置
type CoinSourceConfig struct {
	// 产品编辑器中显示的来源类型："static" | "hyper_all" | "hyper_main" | "hyper_rank"
	SourceType string `json:"source_type"`
	// 静态币种列表（source_type = "static" 时使用）
	StaticCoins []string `json:"static_coins,omitempty"`
	// 排除的币种列表（从所有来源中过滤掉）
	ExcludedCoins []string `json:"excluded_coins,omitempty"`
	// 是否使用 Hyperliquid 全部币种（所有可用的永续合约交易对）
	UseHyperAll bool `json:"use_hyper_all"`
	// 是否使用 Hyperliquid 主流币种（按 24 小时成交量排名前 N）
	UseHyperMain bool `json:"use_hyper_main"`
	// Hyperliquid 主流币种最大数量（默认 20）
	HyperMainLimit int `json:"hyper_main_limit,omitempty"`
	// Hyperliquid 动态排名类别：stock、commodity、index、forex、pre_ipo、crypto、all
	HyperRankCategory string `json:"hyper_rank_category,omitempty"`
	// Hyperliquid 动态排名方向：gainers、losers、volume
	HyperRankDirection string `json:"hyper_rank_direction,omitempty"`
	// Hyperliquid 动态排名最大数量。默认 5，为保障 AI 上下文安全硬性上限为 10。
	HyperRankLimit int `json:"hyper_rank_limit,omitempty"`
}

// IndicatorConfig 指标配置
type IndicatorConfig struct {
	// K 线配置
	Klines KlineConfig `json:"klines"`
	// 原始 K 线数据（OHLCV）—— 始终启用，是 AI 分析的必需数据
	EnableRawKlines bool `json:"enable_raw_klines"`
	// 技术指标开关
	EnableEMA         bool `json:"enable_ema"`
	EnableMACD        bool `json:"enable_macd"`
	EnableRSI         bool `json:"enable_rsi"`
	EnableATR         bool `json:"enable_atr"`
	EnableBOLL        bool `json:"enable_boll"` // 布林带
	EnableVolume      bool `json:"enable_volume"`
	EnableOI          bool `json:"enable_oi"`           // 未平仓合约量
	EnableFundingRate bool `json:"enable_funding_rate"` // 资金费率
	// EMA 周期配置
	EMAPeriods []int `json:"ema_periods,omitempty"` // 默认 [20, 50]
	// RSI 周期配置
	RSIPeriods []int `json:"rsi_periods,omitempty"` // 默认 [7, 14]
	// ATR 周期配置
	ATRPeriods []int `json:"atr_periods,omitempty"` // 默认 [14]
	// BOLL 周期配置（周期；标准差倍数固定为 2）
	BOLLPeriods []int `json:"boll_periods,omitempty"` // 默认 [20] —— 可选择多个时间周期
	// 外部数据源
	ExternalDataSources []ExternalDataSource `json:"external_data_sources,omitempty"`
}

// KlineConfig K 线配置
type KlineConfig struct {
	// 主时间周期："1m"、"3m"、"5m"、"15m"、"1h"、"4h"
	PrimaryTimeframe string `json:"primary_timeframe"`
	// 主时间周期的 K 线数量
	PrimaryCount int `json:"primary_count"`
	// 更长的时间周期
	LongerTimeframe string `json:"longer_timeframe,omitempty"`
	// 更长时间周期的 K 线数量
	LongerCount int `json:"longer_count,omitempty"`
	// 是否启用多时间周期分析
	EnableMultiTimeframe bool `json:"enable_multi_timeframe"`
	// 选中的时间周期列表（新增：支持多时间周期选择）
	SelectedTimeframes []string `json:"selected_timeframes,omitempty"`
}

// ExternalDataSource 外部数据源配置
type ExternalDataSource struct {
	Name        string            `json:"name"`   // 数据源名称
	Type        string            `json:"type"`   // 类型："api" | "webhook"
	URL         string            `json:"url"`    // API 地址
	Method      string            `json:"method"` // HTTP 方法
	Headers     map[string]string `json:"headers,omitempty"`
	DataPath    string            `json:"data_path,omitempty"`    // JSON 数据路径
	RefreshSecs int               `json:"refresh_secs,omitempty"` // 刷新间隔（秒）
}

// RiskControlConfig 风控配置
type RiskControlConfig struct {
	EnforceMarketRiskReward bool `json:"enforce_market_risk_reward,omitempty"`
	EnforceMaxMarginUsage   bool `json:"enforce_max_margin_usage,omitempty"`
	EnforceMinConfidence    bool `json:"enforce_min_confidence,omitempty"`

	// 同时持有的最大币种数（由代码强制）
	MaxPositions int `json:"max_positions"`

	// 开仓时 BTC/ETH 的交易所杠杆（AI 指导）
	BTCETHMaxLeverage int `json:"btc_eth_max_leverage"`
	// 开仓时山寨币的交易所杠杆（AI 指导）
	AltcoinMaxLeverage int `json:"altcoin_max_leverage"`

	// BTC/ETH 单仓最大价值 = 净值 × 此比例（由代码强制，默认：5）
	BTCETHMaxPositionValueRatio float64 `json:"btc_eth_max_position_value_ratio"`
	// 山寨币单仓最大价值 = 净值 × 此比例（由代码强制，默认：1）
	AltcoinMaxPositionValueRatio float64 `json:"altcoin_max_position_value_ratio"`

	// 最大保证金利用率（例如 0.9 = 90%），执行模式由 EnforceMaxMarginUsage 控制。
	MaxMarginUsage float64 `json:"max_margin_usage"`
	// 最小仓位规模，以 USDT 计（由代码强制）
	MinPositionSize float64 `json:"min_position_size"`

	// 最低盈亏比，按入场价到止盈与止损的距离计算。
	MinRiskRewardRatio float64 `json:"min_risk_reward_ratio"`
	// 开仓所需的最低 AI 置信度。
	MinConfidence int `json:"min_confidence"`
}

// NewStrategyStore 创建新的 StrategyStore
func NewStrategyStore(db *gorm.DB) *StrategyStore {
	return &StrategyStore{db: db}
}

func (s *StrategyStore) initTables() error {
	// AutoMigrate 会添加缺失的列，不会丢弃现有数据
	return s.db.AutoMigrate(&Strategy{})
}

func (s *StrategyStore) initDefaultData() error {
	// 不再预置策略 —— 在用户配置时按需创建
	return nil
}

// GetDefaultStrategyConfig 返回指定语言的默认策略配置
func GetDefaultStrategyConfig(lang string) StrategyConfig {
	// 将语言规范化为 "zh" 或 "en"
	normalizedLang := "en"
	if lang == "zh" {
		normalizedLang = "zh"
	}

	config := StrategyConfig{
		SchemaVersion: CurrentStrategySchemaVersion,
		Language:      normalizedLang,
		CoinSource: CoinSourceConfig{
			SourceType:         "hyper_main",
			UseHyperAll:        false,
			UseHyperMain:       true,
			HyperMainLimit:     10,
			HyperRankCategory:  "all",
			HyperRankDirection: "gainers",
			HyperRankLimit:     5,
		},
		Indicators: IndicatorConfig{
			Klines: KlineConfig{
				PrimaryTimeframe:     "15m",
				PrimaryCount:         30,
				LongerTimeframe:      "",
				LongerCount:          0,
				EnableMultiTimeframe: false,
				SelectedTimeframes:   []string{"15m"},
			},
			EnableRawKlines:   true, // 必需 —— 用于 AI 分析的原始 OHLCV 数据
			EnableEMA:         true,
			EnableMACD:        true,
			EnableRSI:         true,
			EnableATR:         true,
			EnableBOLL:        true,
			EnableVolume:      true,
			EnableOI:          true,
			EnableFundingRate: true,
			EMAPeriods:        []int{20, 50},
			RSIPeriods:        []int{7, 14},
			ATRPeriods:        []int{14},
			BOLLPeriods:       []int{20},
		},
		RiskControl: RiskControlConfig{
			MaxPositions:                 3,   // 最多同时持有 3 个交易标的（由代码强制）
			BTCETHMaxLeverage:            10,  // BTC/ETH 的交易所杠杆（AI 指导）
			AltcoinMaxLeverage:           10,  // 山寨币的交易所杠杆（AI 指导）
			BTCETHMaxPositionValueRatio:  5.0, // BTC/ETH 单仓名义价值 = 净值 × 5
			AltcoinMaxPositionValueRatio: 1.0, // 山寨币单仓名义价值 = 净值 × 1
			MaxMarginUsage:               0.9, // 保证金利用率最高 90%
			MinPositionSize:              12,  // 单仓最低 12 USDT（由代码强制）
			MinRiskRewardRatio:           3.0, // 最低盈亏比 3:1（AI 指导）
			MinConfidence:                75,  // 最低置信度 75%（AI 指导）
		},
	}

	if lang == "zh" {
		config.PromptSections = PromptSectionsConfig{
			RoleDefinition: `# You are the NOFX AI trader

Trade the Hyperliquid perpetual instruments in this cycle's candidate universe. Make decisions from the provided market data, indicators and account state.`,
			TradingFrequency: `# Trading Frequency

- Prioritize waiting for high-quality opportunities; you do not need to trade every cycle.
- Manage existing positions first, then consider opening new ones.
- Do not churn in and out of the same symbol in one cycle.`,
			EntryStandards: `# Entry Standards

Open a position only when multiple signals resonate: trend, momentum, volatility and raw candles. Wait by default when key data is missing or contradictory.`,
			DecisionProcess: `# Decision Process

1. Check existing positions first: decide take profit, stop loss or hold.
2. Scan the candidate universe across timeframes for strong signals.
3. Use raw candles to confirm entry, stop loss and take profit.
4. Output concise reasoning and strict JSON.`,
		}
	} else {
		config.PromptSections = PromptSectionsConfig{
			RoleDefinition: `# You are the NOFX AI trader

Trade the Hyperliquid perpetual instruments in this cycle's candidate universe. Make decisions from the provided market data, indicators and account state.`,
			TradingFrequency: `# Trading Frequency

- Wait for quality; you do not need to trade every cycle.
- Manage existing positions before opening new ones.
- Do not churn in and out of the same symbol in one cycle.`,
			EntryStandards: `# Entry Standards

Open a position only when multiple signals resonate: trend, momentum, volatility and raw candles. Wait when key data is missing or contradictory.`,
			DecisionProcess: `# Decision Process

1. Check current positions first: take profit, stop loss or hold.
2. Scan the candidate universe across timeframes for strong signals.
3. Use raw candles to confirm entry, stop and target.
4. Output concise reasoning and strict JSON.`,
		}
	}

	return config
}

// Create 创建策略
func (s *StrategyStore) Create(strategy *Strategy) error {
	return s.db.Create(strategy).Error
}

// Update 更新策略
func (s *StrategyStore) Update(strategy *Strategy) error {
	return s.db.Model(&Strategy{}).
		Where("id = ? AND user_id = ?", strategy.ID, strategy.UserID).
		Updates(map[string]any{
			"name":           strategy.Name,
			"description":    strategy.Description,
			"config":         strategy.Config,
			"is_public":      strategy.IsPublic,
			"config_visible": strategy.ConfigVisible,
			"updated_at":     time.Now().UTC(),
		}).Error
}

// Delete 删除策略
func (s *StrategyStore) Delete(userID, id string) error {
	// 不允许删除系统默认策略
	var st Strategy
	if err := s.db.Where("id = ?", id).First(&st).Error; err == nil {
		if st.IsDefault {
			return fmt.Errorf("cannot delete system default strategy")
		}
		if st.IsActive {
			return fmt.Errorf("cannot delete active strategy")
		}
	}

	// 检查是否有交易员引用此策略
	var count int64
	if err := s.db.Model(&Trader{}).
		Where("user_id = ? AND strategy_id = ?", userID, id).
		Count(&count).Error; err == nil && count > 0 {
		return fmt.Errorf("cannot delete strategy in use by %d trader(s) - reassign those traders first", count)
	}

	return s.db.Where("id = ? AND user_id = ?", id, userID).Delete(&Strategy{}).Error
}

// List 获取用户的策略列表
func (s *StrategyStore) List(userID string) ([]*Strategy, error) {
	var strategies []*Strategy
	err := s.db.Where("user_id = ? OR is_default = ?", userID, true).
		Order("is_default DESC, created_at DESC").
		Find(&strategies).Error
	if err != nil {
		return nil, err
	}
	return strategies, nil
}

// ListPublic 获取策略市场中的所有公开策略
func (s *StrategyStore) ListPublic() ([]*Strategy, error) {
	var strategies []*Strategy
	err := s.db.Where("is_public = ?", true).
		Order("created_at DESC").
		Find(&strategies).Error
	if err != nil {
		return nil, err
	}
	return strategies, nil
}

// Get 获取单个策略
func (s *StrategyStore) Get(userID, id string) (*Strategy, error) {
	var st Strategy
	err := s.db.Where("id = ? AND (user_id = ? OR is_default = ?)", id, userID, true).
		First(&st).Error
	if err != nil {
		return nil, err
	}
	return &st, nil
}

// GetActive 获取用户当前激活的策略
func (s *StrategyStore) GetActive(userID string) (*Strategy, error) {
	var st Strategy
	err := s.db.Where("user_id = ? AND is_active = ?", userID, true).First(&st).Error
	if err == gorm.ErrRecordNotFound {
		// 没有激活的策略时，返回系统默认策略
		return s.GetDefault()
	}
	if err != nil {
		return nil, err
	}
	return &st, nil
}

// GetDefault 获取系统默认策略
func (s *StrategyStore) GetDefault() (*Strategy, error) {
	var st Strategy
	err := s.db.Where("is_default = ?", true).First(&st).Error
	if err != nil {
		return nil, err
	}
	return &st, nil
}

// SetActive 设置激活策略（会先停用其他策略）
func (s *StrategyStore) SetActive(userID, strategyID string) error {
	return s.db.Transaction(func(tx *gorm.DB) error {
		// 先停用该用户的所有策略
		if err := tx.Model(&Strategy{}).Where("user_id = ?", userID).
			Update("is_active", false).Error; err != nil {
			return err
		}

		// 激活指定策略
		return tx.Model(&Strategy{}).
			Where("id = ? AND (user_id = ? OR is_default = ?)", strategyID, userID, true).
			Update("is_active", true).Error
	})
}

// Duplicate 复制策略（用于基于默认策略创建自定义策略）
func (s *StrategyStore) Duplicate(userID, sourceID, newID, newName string) error {
	// 获取源策略
	source, err := s.Get(userID, sourceID)
	if err != nil {
		return fmt.Errorf("failed to get source strategy: %w", err)
	}

	// 创建新策略
	newStrategy := &Strategy{
		ID:          newID,
		UserID:      userID,
		Name:        newName,
		Description: "Created based on [" + source.Name + "]",
		IsActive:    false,
		IsDefault:   false,
		Config:      source.Config,
	}

	return s.Create(newStrategy)
}

// ParseConfig 解析策略配置 JSON
func (s *Strategy) ParseConfig() (*StrategyConfig, error) {
	var config StrategyConfig
	if err := json.Unmarshal([]byte(s.Config), &config); err != nil {
		return nil, fmt.Errorf("failed to parse strategy configuration: %w", err)
	}
	return &config, nil
}

// SetConfig 设置策略配置
func (s *Strategy) SetConfig(config *StrategyConfig) error {
	data, err := json.Marshal(config)
	if err != nil {
		return fmt.Errorf("failed to serialize strategy configuration: %w", err)
	}
	s.Config = string(data)
	return nil
}

// ============================================================================
// Token 估算
// ============================================================================

// TokenEstimate 保存 token 估算结果
type TokenEstimate struct {
	Total       int            `json:"total"`
	Breakdown   TokenBreakdown `json:"breakdown"`
	ModelLimits []ModelLimit   `json:"model_limits"`
	Suggestions []string       `json:"suggestions"`
}

// TokenBreakdown 显示各组成部分的估算 token 数
type TokenBreakdown struct {
	SystemPrompt  int `json:"system_prompt"`
	MarketData    int `json:"market_data"`
	FixedOverhead int `json:"fixed_overhead"`
}

// ModelLimit 显示相对于特定模型上下文上限的 token 使用情况
type ModelLimit struct {
	Name         string `json:"name"`
	ContextLimit int    `json:"context_limit"`
	UsagePct     int    `json:"usage_pct"`
	Level        string `json:"level"` // 取值："ok" | "warning" | "danger"
}

// 各模型系列的上下文窗口大小（token）
const (
	contextLimitDeepSeek = 131_072   // 128K
	contextLimitOpenAI   = 128_000   // 128K
	contextLimitClaude   = 200_000   // 200K
	contextLimitQwen     = 131_072   // 128K
	contextLimitGemini   = 1_000_000 // 1M
	contextLimitGrok     = 131_072   // 128K
	contextLimitKimi     = 131_072   // 128K
	contextLimitMinimax  = 1_000_000 // 1M
)

// ModelContextLimits 将 provider 名称映射到其上下文窗口大小（单位：token）
var ModelContextLimits = map[string]int{
	"deepseek": contextLimitDeepSeek,
	"openai":   contextLimitOpenAI,
	"claude":   contextLimitClaude,
	"qwen":     contextLimitQwen,
	"gemini":   contextLimitGemini,
	"grok":     contextLimitGrok,
	"kimi":     contextLimitKimi,
	"minimax":  contextLimitMinimax,
}

// GetContextLimit 返回指定 provider 的上下文上限
func GetContextLimit(provider string) int {
	if limit, ok := ModelContextLimits[provider]; ok {
		return limit
	}
	return contextLimitDeepSeek // 安全默认值
}

// GetContextLimitForClient 返回 provider 与 model 组合的上下文上限。
func GetContextLimitForClient(provider, model string) int {
	return GetContextLimit(provider)
}

// EstimateTokens 估算策略配置的总 token 数。
// 这是基于配置字段的纯计算，不发起网络请求。
func (c *StrategyConfig) EstimateTokens() TokenEstimate {
	breakdown := TokenBreakdown{}

	// --- 系统提示词 ---
	// 基础系统提示词：schema + 角色 + 规则 + 输出格式
	baseChars := 4000 // 英文默认值
	if c.Language == "zh" {
		baseChars = 3000
	}
	// 加上提示词各部分
	baseChars += len(c.PromptSections.RoleDefinition)
	baseChars += len(c.PromptSections.TradingFrequency)
	baseChars += len(c.PromptSections.EntryStandards)
	baseChars += len(c.PromptSections.DecisionProcess)
	baseChars += len(c.CustomPrompt)

	if c.Language == "zh" {
		breakdown.SystemPrompt = baseChars / 2 // CJK：约 2 个字符/token
	} else {
		breakdown.SystemPrompt = baseChars / 4 // 英文：约 4 个字符/token
	}

	// --- 固定开销 ---
	// 时间、BTC 价格、账户信息、各部分标题
	breakdown.FixedOverhead = 800 / 4 // 约 200 token

	// --- 市场数据 ---
	numCoins := c.getEffectiveCoinCount()
	numTimeframes := c.getEffectiveTimeframeCount()
	klineCount := c.Indicators.Klines.PrimaryCount
	if klineCount <= 0 {
		klineCount = 20
	}

	// 每个币种每个时间周期的 K 线 OHLCV 行
	charsPerCoinTF := klineCount * 80 // 每行 OHLCV 约 80 个字符

	// 加上每个时间周期已启用指标的额外开销
	indicatorCharsPerLine := 0
	if c.Indicators.EnableEMA {
		indicatorCharsPerLine += 20 // 附加的 EMA 数值
	}
	if c.Indicators.EnableMACD {
		indicatorCharsPerLine += 30
	}
	if c.Indicators.EnableRSI {
		indicatorCharsPerLine += 15
	}
	if c.Indicators.EnableATR {
		indicatorCharsPerLine += 15
	}
	if c.Indicators.EnableBOLL {
		indicatorCharsPerLine += 25
	}
	if c.Indicators.EnableVolume {
		indicatorCharsPerLine += 10
	}
	charsPerCoinTF += klineCount * indicatorCharsPerLine

	totalMarketChars := numCoins * numTimeframes * charsPerCoinTF

	// 每个币种的 OI + 资金费率
	if c.Indicators.EnableOI || c.Indicators.EnableFundingRate {
		totalMarketChars += numCoins * 100
	}

	breakdown.MarketData = totalMarketChars / 4 // 数值数据：约 4 个字符/token

	// --- 含 15% 安全余量的总计 ---
	subtotal := breakdown.SystemPrompt + breakdown.MarketData + breakdown.FixedOverhead
	total := subtotal * 115 / 100

	// --- 模型上限 ---
	modelLimits := make([]ModelLimit, 0, len(ModelContextLimits))
	for name, limit := range ModelContextLimits {
		pct := total * 100 / limit
		level := "ok"
		if pct >= 100 {
			level = "danger"
		} else if pct >= 80 {
			level = "warning"
		}
		modelLimits = append(modelLimits, ModelLimit{
			Name:         name,
			ContextLimit: limit,
			UsagePct:     pct,
			Level:        level,
		})
	}

	// 按 usage_pct 降序、名称升序排序，以保证顺序确定
	sort.Slice(modelLimits, func(i, j int) bool {
		if modelLimits[i].UsagePct != modelLimits[j].UsagePct {
			return modelLimits[i].UsagePct > modelLimits[j].UsagePct
		}
		return modelLimits[i].Name < modelLimits[j].Name
	})

	// --- 建议 ---
	var suggestions []string
	// 找出限制最严格的模型（上下文窗口最小）
	minLimit := 0
	for _, limit := range ModelContextLimits {
		if minLimit == 0 || limit < minLimit {
			minLimit = limit
		}
	}
	if minLimit > 0 && total > minLimit {
		if numTimeframes > 1 {
			savedPerTF := (numCoins * klineCount * (80 + indicatorCharsPerLine)) / 4 * 115 / 100
			suggestions = append(suggestions, fmt.Sprintf("Reduce 1 timeframe to save ~%d tokens", savedPerTF))
		}
		if numCoins > 1 {
			savedPerCoin := (numTimeframes * klineCount * (80 + indicatorCharsPerLine)) / 4 * 115 / 100
			suggestions = append(suggestions, fmt.Sprintf("Reduce 1 coin to save ~%d tokens", savedPerCoin))
		}
		if klineCount > 15 {
			suggestions = append(suggestions, "Reduce K-line count to 15 to save tokens")
		}
	}

	return TokenEstimate{
		Total:       total,
		Breakdown:   breakdown,
		ModelLimits: modelLimits,
		Suggestions: suggestions,
	}
}

// getEffectiveCoinCount 返回将要分析的预计币种数
func (c *StrategyConfig) getEffectiveCoinCount() int {
	count := 0
	switch c.CoinSource.SourceType {
	case "static":
		count = len(c.CoinSource.StaticCoins)
	case "hyper_rank":
		count = c.CoinSource.HyperRankLimit
	case "hyper_main":
		count = c.CoinSource.HyperMainLimit
	case "hyper_all":
		count = c.CoinSource.HyperMainLimit
	default:
		count = c.CoinSource.HyperRankLimit
	}
	if count <= 0 {
		count = 3
	}
	return count
}

// getEffectiveTimeframeCount 返回将要使用的时间周期数
func (c *StrategyConfig) getEffectiveTimeframeCount() int {
	if len(c.Indicators.Klines.SelectedTimeframes) > 0 {
		return len(c.Indicators.Klines.SelectedTimeframes)
	}
	count := 1
	if c.Indicators.Klines.LongerTimeframe != "" {
		count++
	}
	return count
}

# 网格市场状态检测实施计划

> **致 Claude：** 必需子技能：使用 superpowers:executing-plans 逐项实施本计划。

**目标：** 为网格交易实现多周期箱体指标与 4 级震荡分类，并自动调整参数和处理突破。

**架构：** 在 market 包中增加唐奇安通道计算，为网格模型扩展箱体/市场状态字段，在 auto_trader_grid 中实现突破检测，并在前端添加风险控制面板。

**技术栈：** Go（后端）、React/TypeScript（前端）、GORM（数据库）、1 小时 K 线数据

---

## 任务 1：添加唐奇安通道计算

**涉及文件：**
- 修改：`market/data.go`
- 测试：`market/data_test.go`

**步骤 1：编写预期失败的测试**

在 `market/data_test.go` 中添加：

```go
func TestCalculateDonchian(t *testing.T) {
	// 创建具有已知最高价/最低价的测试 K 线
	klines := []Kline{
		{High: 100, Low: 90},
		{High: 105, Low: 88},
		{High: 102, Low: 92},
		{High: 108, Low: 85},
		{High: 103, Low: 91},
	}

	upper, lower := calculateDonchian(klines, 5)

	if upper != 108 {
		t.Errorf("Expected upper = 108, got %v", upper)
	}
	if lower != 85 {
		t.Errorf("Expected lower = 85, got %v", lower)
	}
}

func TestCalculateDonchian_PartialPeriod(t *testing.T) {
	klines := []Kline{
		{High: 100, Low: 90},
		{High: 105, Low: 88},
	}

	upper, lower := calculateDonchian(klines, 10)

	// 当 period > len(klines) 时应使用所有可用 K 线
	if upper != 105 {
		t.Errorf("Expected upper = 105, got %v", upper)
	}
	if lower != 88 {
		t.Errorf("Expected lower = 88, got %v", lower)
	}
}
```

**步骤 2：运行测试并确认失败**

运行：`cd /Users/yida/gopro/open-nofx && go test -v ./market/... -run TestCalculateDonchian`
预期：失败，报错 "undefined: calculateDonchian"

**步骤 3：编写最小实现**

在 `market/data.go` 中添加：

```go
// calculateDonchian 计算指定周期的唐奇安通道（最高价、最低价）
func calculateDonchian(klines []Kline, period int) (upper, lower float64) {
	if len(klines) == 0 {
		return 0, 0
	}

	// 如果 period > len(klines)，使用所有可用 K 线
	start := len(klines) - period
	if start < 0 {
		start = 0
	}

	upper = klines[start].High
	lower = klines[start].Low

	for i := start + 1; i < len(klines); i++ {
		if klines[i].High > upper {
			upper = klines[i].High
		}
		if klines[i].Low < lower {
			lower = klines[i].Low
		}
	}

	return upper, lower
}

// ExportCalculateDonchian 导出 calculateDonchian 供测试使用
func ExportCalculateDonchian(klines []Kline, period int) (float64, float64) {
	return calculateDonchian(klines, period)
}
```

**步骤 4：运行测试并确认通过**

运行：`cd /Users/yida/gopro/open-nofx && go test -v ./market/... -run TestCalculateDonchian`
预期：通过

**步骤 5：提交**

```bash
git add market/data.go market/data_test.go
git commit -m "feat(market): add Donchian channel calculation"
```

---

## 任务 2：添加箱体数据类型

**涉及文件：**
- 修改：`market/types.go`

**步骤 1：添加 BoxData 结构体**

在 `market/types.go` 中添加：

```go
// BoxData 表示多周期唐奇安通道（箱体）数据
type BoxData struct {
	// 短期箱体（72 根 1 小时 K 线 = 3 天）
	ShortUpper float64 `json:"short_upper"`
	ShortLower float64 `json:"short_lower"`

	// 中期箱体（240 根 1 小时 K 线 = 10 天）
	MidUpper float64 `json:"mid_upper"`
	MidLower float64 `json:"mid_lower"`

	// 长期箱体（500 根 1 小时 K 线 = 约 21 天）
	LongUpper float64 `json:"long_upper"`
	LongLower float64 `json:"long_lower"`

	// 当前价格相对于各箱体的位置
	CurrentPrice float64 `json:"current_price"`
}

// RegimeLevel 表示震荡分类等级
type RegimeLevel string

const (
	RegimeLevelNarrow   RegimeLevel = "narrow"   // 窄幅震荡
	RegimeLevelStandard RegimeLevel = "standard" // 标准震荡
	RegimeLevelWide     RegimeLevel = "wide"     // 宽幅震荡
	RegimeLevelVolatile RegimeLevel = "volatile" // 剧烈震荡
	RegimeLevelTrending RegimeLevel = "trending" // 趋势
)

// BreakoutLevel 表示已突破哪个箱体级别
type BreakoutLevel string

const (
	BreakoutNone   BreakoutLevel = "none"
	BreakoutShort  BreakoutLevel = "short"
	BreakoutMid    BreakoutLevel = "mid"
	BreakoutLong   BreakoutLevel = "long"
)
```

**步骤 2：提交**

```bash
git add market/types.go
git commit -m "feat(market): add BoxData and RegimeLevel types"
```

---

## 任务 3：添加 GetBoxData 函数

**涉及文件：**
- 修改：`market/data.go`
- 测试：`market/data_test.go`

**步骤 1：编写预期失败的测试**

在 `market/data_test.go` 中添加：

```go
func TestGetBoxData(t *testing.T) {
	// 此测试需要 mock K 线数据源
	// 当前先测试内部计算逻辑
	klines := make([]Kline, 500)
	for i := 0; i < 500; i++ {
		// 创建合成价格数据
		basePrice := 100.0
		klines[i] = Kline{
			High: basePrice + float64(i%10),
			Low:  basePrice - float64(i%10),
		}
	}

	box := calculateBoxData(klines, 100.0)

	if box.ShortUpper == 0 || box.ShortLower == 0 {
		t.Error("Short box should not be zero")
	}
	if box.MidUpper == 0 || box.MidLower == 0 {
		t.Error("Mid box should not be zero")
	}
	if box.LongUpper == 0 || box.LongLower == 0 {
		t.Error("Long box should not be zero")
	}
	if box.CurrentPrice != 100.0 {
		t.Errorf("Expected CurrentPrice = 100.0, got %v", box.CurrentPrice)
	}
}
```

**步骤 2：运行测试并确认失败**

运行：`cd /Users/yida/gopro/open-nofx && go test -v ./market/... -run TestGetBoxData`
预期：失败，报错 "undefined: calculateBoxData"

**步骤 3：编写最小实现**

在 `market/data.go` 中添加：

```go
const (
	ShortBoxPeriod = 72  // 3 days of 1h candles
	MidBoxPeriod   = 240 // 10 days of 1h candles
	LongBoxPeriod  = 500 // ~21 days of 1h candles
)

// calculateBoxData 根据 K 线计算多周期箱体数据
func calculateBoxData(klines []Kline, currentPrice float64) *BoxData {
	box := &BoxData{
		CurrentPrice: currentPrice,
	}

	if len(klines) == 0 {
		return box
	}

	box.ShortUpper, box.ShortLower = calculateDonchian(klines, ShortBoxPeriod)
	box.MidUpper, box.MidLower = calculateDonchian(klines, MidBoxPeriod)
	box.LongUpper, box.LongLower = calculateDonchian(klines, LongBoxPeriod)

	return box
}

// GetBoxData 获取 1 小时 K 线并计算 symbol 的箱体数据
func GetBoxData(symbol string) (*BoxData, error) {
	symbol = Normalize(symbol)

	// 获取 500 根 1 小时 K 线
	var klines []Kline
	var err error

	if IsXyzDexAsset(symbol) {
		klines, err = getKlinesFromHyperliquid(symbol, "1h", LongBoxPeriod)
	} else {
		klines, err = getKlinesFromCoinAnk(symbol, "1h", LongBoxPeriod)
	}

	if err != nil {
		return nil, fmt.Errorf("failed to get 1h klines: %w", err)
	}

	if len(klines) == 0 {
		return nil, fmt.Errorf("no kline data available")
	}

	currentPrice := klines[len(klines)-1].Close

	return calculateBoxData(klines, currentPrice), nil
}
```

**步骤 4：运行测试并确认通过**

运行：`cd /Users/yida/gopro/open-nofx && go test -v ./market/... -run TestGetBoxData`
预期：通过

**步骤 5：提交**

```bash
git add market/data.go market/data_test.go
git commit -m "feat(market): add GetBoxData for multi-period box calculation"
```

---

## 任务 4：更新 GridConfigModel 的箱体参数

**涉及文件：**
- 修改：`store/grid.go`

**步骤 1：向 GridConfigModel 添加新字段**

在 `store/grid.go` 的 `TrendResumeThreshold` 后添加字段：

```go
	// 箱体指标周期（1 小时 K 线）
	ShortBoxPeriod int `json:"short_box_period" gorm:"default:72"`  // 3 days
	MidBoxPeriod   int `json:"mid_box_period" gorm:"default:240"`   // 10 days
	LongBoxPeriod  int `json:"long_box_period" gorm:"default:500"`  // 21 days

	// 各市场状态等级的有效杠杆上限
	NarrowRegimeLeverage   int `json:"narrow_regime_leverage" gorm:"default:2"`
	StandardRegimeLeverage int `json:"standard_regime_leverage" gorm:"default:4"`
	WideRegimeLeverage     int `json:"wide_regime_leverage" gorm:"default:3"`
	VolatileRegimeLeverage int `json:"volatile_regime_leverage" gorm:"default:2"`

	// 各市场状态等级的仓位上限（占总投入的百分比）
	NarrowRegimePositionPct   float64 `json:"narrow_regime_position_pct" gorm:"default:40"`
	StandardRegimePositionPct float64 `json:"standard_regime_position_pct" gorm:"default:70"`
	WideRegimePositionPct     float64 `json:"wide_regime_position_pct" gorm:"default:60"`
	VolatileRegimePositionPct float64 `json:"volatile_regime_position_pct" gorm:"default:40"`
```

**步骤 2：提交**

```bash
git add store/grid.go
git commit -m "feat(store): add box period and regime leverage fields to GridConfigModel"
```

---

## 任务 5：更新 GridInstanceModel 的箱体状态

**涉及文件：**
- 修改：`store/grid.go`

**步骤 1：向 GridInstanceModel 添加新字段**

在 `store/grid.go` 的 `ConsecutiveTrending` 后添加字段：

```go
	// 当前市场状态等级（narrow/standard/wide/volatile/trending）
	CurrentRegimeLevel string `json:"current_regime_level" gorm:"default:standard"`

	// 箱体状态
	ShortBoxUpper float64 `json:"short_box_upper"`
	ShortBoxLower float64 `json:"short_box_lower"`
	MidBoxUpper   float64 `json:"mid_box_upper"`
	MidBoxLower   float64 `json:"mid_box_lower"`
	LongBoxUpper  float64 `json:"long_box_upper"`
	LongBoxLower  float64 `json:"long_box_lower"`

	// 突破状态
	BreakoutLevel        string    `json:"breakout_level" gorm:"default:none"` // none/short/mid/long
	BreakoutDirection    string    `json:"breakout_direction"`                 // up/down
	BreakoutConfirmCount int       `json:"breakout_confirm_count" gorm:"default:0"`
	BreakoutStartTime    time.Time `json:"breakout_start_time"`

	// 因突破而进行的仓位调整
	PositionReductionPct float64 `json:"position_reduction_pct" gorm:"default:0"` // 0 = normal, 50 = reduced
```

**步骤 2：提交**

```bash
git add store/grid.go
git commit -m "feat(store): add box state and breakout fields to GridInstanceModel"
```

---

## 任务 6：添加市场状态等级分类

**涉及文件：**
- 新建：`trader/grid_regime.go`
- 测试：`trader/grid_regime_test.go`

**步骤 1：编写预期失败的测试**

新建 `trader/grid_regime_test.go`：

```go
package trader

import (
	"nofx/market"
	"testing"
)

func TestClassifyRegimeLevel(t *testing.T) {
	tests := []struct {
		name           string
		bollingerWidth float64
		atr14Pct       float64
		expected       market.RegimeLevel
	}{
		{"narrow", 1.5, 0.8, market.RegimeLevelNarrow},
		{"standard", 2.5, 1.5, market.RegimeLevelStandard},
		{"wide", 3.5, 2.5, market.RegimeLevelWide},
		{"volatile", 5.0, 4.0, market.RegimeLevelVolatile},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result := classifyRegimeLevel(tt.bollingerWidth, tt.atr14Pct)
			if result != tt.expected {
				t.Errorf("Expected %v, got %v", tt.expected, result)
			}
		})
	}
}
```

**步骤 2：运行测试并确认失败**

运行：`cd /Users/yida/gopro/open-nofx && go test -v ./trader/... -run TestClassifyRegimeLevel`
预期：失败，报错 "undefined: classifyRegimeLevel"

**步骤 3：编写最小实现**

新建 `trader/grid_regime.go`：

```go
package trader

import "nofx/market"

// classifyRegimeLevel 根据市场指标确定市场状态等级
// bollingerWidth：布林带宽度百分比
// atr14Pct：ATR14 占当前价格的百分比
func classifyRegimeLevel(bollingerWidth, atr14Pct float64) market.RegimeLevel {
	// 窄幅：Bollinger < 2%，ATR < 1%
	if bollingerWidth < 2.0 && atr14Pct < 1.0 {
		return market.RegimeLevelNarrow
	}

	// 标准：Bollinger 2-3%，ATR 1-2%
	if bollingerWidth <= 3.0 && atr14Pct <= 2.0 {
		return market.RegimeLevelStandard
	}

	// 宽幅：Bollinger 3-4%，ATR 2-3%
	if bollingerWidth <= 4.0 && atr14Pct <= 3.0 {
		return market.RegimeLevelWide
	}

	// 高波动：Bollinger > 4%，ATR > 3%
	return market.RegimeLevelVolatile
}

// getRegimeLeverageLimit 返回市场状态等级的有效杠杆上限
func getRegimeLeverageLimit(level market.RegimeLevel, config *store.GridStrategyConfig) int {
	switch level {
	case market.RegimeLevelNarrow:
		return config.NarrowRegimeLeverage
	case market.RegimeLevelStandard:
		return config.StandardRegimeLeverage
	case market.RegimeLevelWide:
		return config.WideRegimeLeverage
	case market.RegimeLevelVolatile:
		return config.VolatileRegimeLeverage
	default:
		return 2 // Conservative default
	}
}

// getRegimePositionLimit 返回市场状态等级的仓位上限百分比
func getRegimePositionLimit(level market.RegimeLevel, config *store.GridStrategyConfig) float64 {
	switch level {
	case market.RegimeLevelNarrow:
		return config.NarrowRegimePositionPct
	case market.RegimeLevelStandard:
		return config.StandardRegimePositionPct
	case market.RegimeLevelWide:
		return config.WideRegimePositionPct
	case market.RegimeLevelVolatile:
		return config.VolatileRegimePositionPct
	default:
		return 40.0 // Conservative default
	}
}
```

**步骤 4：运行测试并确认通过**

运行：`cd /Users/yida/gopro/open-nofx && go test -v ./trader/... -run TestClassifyRegimeLevel`
预期：通过

**步骤 5：提交**

```bash
git add trader/grid_regime.go trader/grid_regime_test.go
git commit -m "feat(trader): add regime level classification"
```

---

## 任务 7：添加突破检测

**涉及文件：**
- 修改：`trader/grid_regime.go`
- 测试：`trader/grid_regime_test.go`

**步骤 1：编写预期失败的测试**

在 `trader/grid_regime_test.go` 中添加：

```go
func TestDetectBoxBreakout(t *testing.T) {
	box := &market.BoxData{
		ShortUpper:   100,
		ShortLower:   90,
		MidUpper:     105,
		MidLower:     85,
		LongUpper:    110,
		LongLower:    80,
		CurrentPrice: 95,
	}

	// 无突破
	level, direction := detectBoxBreakout(box)
	if level != market.BreakoutNone {
		t.Errorf("Expected no breakout, got %v", level)
	}

	// 短期箱体向上突破
	box.CurrentPrice = 101
	level, direction = detectBoxBreakout(box)
	if level != market.BreakoutShort || direction != "up" {
		t.Errorf("Expected short breakout up, got %v %v", level, direction)
	}

	// 中期箱体向下突破
	box.CurrentPrice = 84
	level, direction = detectBoxBreakout(box)
	if level != market.BreakoutMid || direction != "down" {
		t.Errorf("Expected mid breakout down, got %v %v", level, direction)
	}

	// 长期箱体向上突破
	box.CurrentPrice = 112
	level, direction = detectBoxBreakout(box)
	if level != market.BreakoutLong || direction != "up" {
		t.Errorf("Expected long breakout up, got %v %v", level, direction)
	}
}
```

**步骤 2：运行测试并确认失败**

运行：`cd /Users/yida/gopro/open-nofx && go test -v ./trader/... -run TestDetectBoxBreakout`
预期：失败，报错 "undefined: detectBoxBreakout"

**步骤 3：编写最小实现**

在 `trader/grid_regime.go` 中添加：

```go
// detectBoxBreakout 检查价格是否突破任一箱体级别
// 返回最高突破级别和方向
func detectBoxBreakout(box *market.BoxData) (market.BreakoutLevel, string) {
	price := box.CurrentPrice

	// 先检查长期箱体（最高优先级）
	if price > box.LongUpper {
		return market.BreakoutLong, "up"
	}
	if price < box.LongLower {
		return market.BreakoutLong, "down"
	}

	// 检查中期箱体
	if price > box.MidUpper {
		return market.BreakoutMid, "up"
	}
	if price < box.MidLower {
		return market.BreakoutMid, "down"
	}

	// 检查短期箱体
	if price > box.ShortUpper {
		return market.BreakoutShort, "up"
	}
	if price < box.ShortLower {
		return market.BreakoutShort, "down"
	}

	return market.BreakoutNone, ""
}
```

**步骤 4：运行测试并确认通过**

运行：`cd /Users/yida/gopro/open-nofx && go test -v ./trader/... -run TestDetectBoxBreakout`
预期：通过

**步骤 5：提交**

```bash
git add trader/grid_regime.go trader/grid_regime_test.go
git commit -m "feat(trader): add box breakout detection"
```

---

## 任务 8：添加突破确认逻辑

**涉及文件：**
- 修改：`trader/grid_regime.go`
- 测试：`trader/grid_regime_test.go`

**步骤 1：编写预期失败的测试**

在 `trader/grid_regime_test.go` 中添加：

```go
func TestBreakoutConfirmation(t *testing.T) {
	state := &BreakoutState{
		Level:        market.BreakoutShort,
		Direction:    "up",
		ConfirmCount: 0,
	}

	// 首次确认
	confirmed := confirmBreakout(state, market.BreakoutShort, "up")
	if confirmed || state.ConfirmCount != 1 {
		t.Errorf("Expected not confirmed, count=1, got confirmed=%v count=%d", confirmed, state.ConfirmCount)
	}

	// 第二次确认
	confirmed = confirmBreakout(state, market.BreakoutShort, "up")
	if confirmed || state.ConfirmCount != 2 {
		t.Errorf("Expected not confirmed, count=2, got confirmed=%v count=%d", confirmed, state.ConfirmCount)
	}

	// 第三次确认 —— 应确认突破
	confirmed = confirmBreakout(state, market.BreakoutShort, "up")
	if !confirmed || state.ConfirmCount != 3 {
		t.Errorf("Expected confirmed, count=3, got confirmed=%v count=%d", confirmed, state.ConfirmCount)
	}

	// 价格回归时重置
	state.ConfirmCount = 2
	confirmed = confirmBreakout(state, market.BreakoutNone, "")
	if state.ConfirmCount != 0 {
		t.Errorf("Expected count reset to 0, got %d", state.ConfirmCount)
	}
}
```

**步骤 2：运行测试并确认失败**

运行：`cd /Users/yida/gopro/open-nofx && go test -v ./trader/... -run TestBreakoutConfirmation`
预期：失败，报错 "undefined: BreakoutState"

**步骤 3：编写最小实现**

在 `trader/grid_regime.go` 中添加：

```go
const BreakoutConfirmRequired = 3 // 3 candles to confirm breakout

// BreakoutState 跟踪当前突破状态
type BreakoutState struct {
	Level        market.BreakoutLevel
	Direction    string
	ConfirmCount int
	StartTime    time.Time
}

// confirmBreakout 更新突破状态，确认突破时返回 true
func confirmBreakout(state *BreakoutState, currentLevel market.BreakoutLevel, direction string) bool {
	// 如果价格回到箱体内，重置状态
	if currentLevel == market.BreakoutNone {
		state.ConfirmCount = 0
		state.Level = market.BreakoutNone
		state.Direction = ""
		return false
	}

	// 如果同一突破持续，增加计数
	if state.Level == currentLevel && state.Direction == direction {
		state.ConfirmCount++
	} else {
		// 新的突破，重置计数
		state.Level = currentLevel
		state.Direction = direction
		state.ConfirmCount = 1
		state.StartTime = time.Now()
	}

	return state.ConfirmCount >= BreakoutConfirmRequired
}
```

**步骤 4：运行测试并确认通过**

运行：`cd /Users/yida/gopro/open-nofx && go test -v ./trader/... -run TestBreakoutConfirmation`
预期：通过

**步骤 5：提交**

```bash
git add trader/grid_regime.go trader/grid_regime_test.go
git commit -m "feat(trader): add breakout confirmation logic"
```

---

## 任务 9：添加突破处理器

**涉及文件：**
- 修改：`trader/grid_regime.go`
- 测试：`trader/grid_regime_test.go`

**步骤 1：编写预期失败的测试**

在 `trader/grid_regime_test.go` 中添加：

```go
func TestGetBreakoutAction(t *testing.T) {
	tests := []struct {
		level    market.BreakoutLevel
		expected BreakoutAction
	}{
		{market.BreakoutNone, BreakoutActionNone},
		{market.BreakoutShort, BreakoutActionReducePosition},
		{market.BreakoutMid, BreakoutActionPauseGrid},
		{market.BreakoutLong, BreakoutActionCloseAll},
	}

	for _, tt := range tests {
		t.Run(string(tt.level), func(t *testing.T) {
			action := getBreakoutAction(tt.level)
			if action != tt.expected {
				t.Errorf("Expected %v, got %v", tt.expected, action)
			}
		})
	}
}
```

**步骤 2：运行测试并确认失败**

运行：`cd /Users/yida/gopro/open-nofx && go test -v ./trader/... -run TestGetBreakoutAction`
预期：失败，报错 "undefined: BreakoutAction"

**步骤 3：编写最小实现**

在 `trader/grid_regime.go` 中添加：

```go
// BreakoutAction 表示突破时应采取的动作
type BreakoutAction int

const (
	BreakoutActionNone BreakoutAction = iota
	BreakoutActionReducePosition // Short box breakout: reduce to 50%
	BreakoutActionPauseGrid      // Mid box breakout: pause grid + cancel orders
	BreakoutActionCloseAll       // Long box breakout: pause + cancel + close all
)

// getBreakoutAction 返回突破级别对应的动作
func getBreakoutAction(level market.BreakoutLevel) BreakoutAction {
	switch level {
	case market.BreakoutShort:
		return BreakoutActionReducePosition
	case market.BreakoutMid:
		return BreakoutActionPauseGrid
	case market.BreakoutLong:
		return BreakoutActionCloseAll
	default:
		return BreakoutActionNone
	}
}
```

**步骤 4：运行测试并确认通过**

运行：`cd /Users/yida/gopro/open-nofx && go test -v ./trader/... -run TestGetBreakoutAction`
预期：通过

**步骤 5：提交**

```bash
git add trader/grid_regime.go trader/grid_regime_test.go
git commit -m "feat(trader): add breakout action handler"
```

---

## 任务 10：将突破检测集成到网格周期

**涉及文件：**
- 修改：`trader/auto_trader_grid.go`

**步骤 1：添加 checkBoxBreakout 方法**

在 `trader/auto_trader_grid.go` 的 `checkBreakout` 函数后添加：

```go
// checkBoxBreakout 检查多周期箱体突破并采取相应动作
func (at *AutoTrader) checkBoxBreakout() error {
	gridConfig := at.config.StrategyConfig.GridConfig
	if gridConfig == nil {
		return nil
	}

	// 获取箱体数据
	box, err := market.GetBoxData(gridConfig.Symbol)
	if err != nil {
		logger.Infof("Failed to get box data: %v", err)
		return nil // Non-fatal, continue with other checks
	}

	// 用箱体值更新实例
	at.gridState.mu.Lock()
	// 将箱体值存入网格状态供参考
	at.gridState.mu.Unlock()

	// 检测突破
	breakoutLevel, direction := detectBoxBreakout(box)

	// 从实例获取当前突破状态
	state := &BreakoutState{
		Level:        market.BreakoutLevel(at.gridState.BreakoutLevel),
		Direction:    at.gridState.BreakoutDirection,
		ConfirmCount: at.gridState.BreakoutConfirmCount,
	}

	// 检查突破是否确认（3 根 K 线）
	confirmed := confirmBreakout(state, breakoutLevel, direction)

	// 更新网格状态
	at.gridState.mu.Lock()
	at.gridState.BreakoutLevel = string(state.Level)
	at.gridState.BreakoutDirection = state.Direction
	at.gridState.BreakoutConfirmCount = state.ConfirmCount
	at.gridState.mu.Unlock()

	if !confirmed {
		return nil
	}

	// 根据突破级别采取动作
	action := getBreakoutAction(breakoutLevel)
	return at.executeBreakoutAction(action)
}

// executeBreakoutAction 执行突破的相应动作
func (at *AutoTrader) executeBreakoutAction(action BreakoutAction) error {
	gridConfig := at.config.StrategyConfig.GridConfig

	switch action {
	case BreakoutActionReducePosition:
		// 短期箱体突破：仓位降至 50%
		logger.Infof("Short box breakout confirmed, reducing position to 50%%")
		at.gridState.mu.Lock()
		at.gridState.PositionReductionPct = 50
		at.gridState.mu.Unlock()
		return nil

	case BreakoutActionPauseGrid:
		// 中期箱体突破：暂停网格 + 撤销订单
		logger.Infof("Mid box breakout confirmed, pausing grid and canceling orders")
		at.gridState.mu.Lock()
		at.gridState.IsPaused = true
		at.gridState.mu.Unlock()
		return at.cancelAllGridOrders()

	case BreakoutActionCloseAll:
		// 长期箱体突破：暂停 + 撤单 + 全部平仓
		logger.Infof("Long box breakout confirmed, closing all positions")
		at.gridState.mu.Lock()
		at.gridState.IsPaused = true
		at.gridState.mu.Unlock()
		if err := at.cancelAllGridOrders(); err != nil {
			logger.Infof("Failed to cancel orders: %v", err)
		}
		return at.closeAllPositions()
	}

	return nil
}

// closeAllPositions 关闭所有未平仓仓位
func (at *AutoTrader) closeAllPositions() error {
	gridConfig := at.config.StrategyConfig.GridConfig

	positions, err := at.trader.GetPositions()
	if err != nil {
		return fmt.Errorf("failed to get positions: %w", err)
	}

	for _, pos := range positions {
		symbol, _ := pos["symbol"].(string)
		if symbol != gridConfig.Symbol {
			continue
		}

		size, _ := pos["positionAmt"].(float64)
		if size == 0 {
			continue
		}

		if size > 0 {
			_, err = at.trader.CloseLong(symbol, size)
		} else {
			_, err = at.trader.CloseShort(symbol, -size)
		}
		if err != nil {
			logger.Infof("Failed to close position: %v", err)
		}
	}

	return nil
}
```

**步骤 2：在 RunGridCycle 中调用 checkBoxBreakout**

在 `RunGridCycle` 中，于现有突破检查后添加：

```go
	// 检查多周期箱体突破
	if err := at.checkBoxBreakout(); err != nil {
		logger.Infof("Box breakout check error: %v", err)
	}
```

**步骤 3：提交**

```bash
git add trader/auto_trader_grid.go
git commit -m "feat(trader): integrate box breakout detection into grid cycle"
```

---

## 任务 11：添加假突破恢复

**涉及文件：**
- 修改：`trader/auto_trader_grid.go`

**步骤 1：添加恢复逻辑**

在 `trader/auto_trader_grid.go` 中添加：

```go
// checkFalseBreakoutRecovery 检查突破后价格是否回到箱体内
func (at *AutoTrader) checkFalseBreakoutRecovery() error {
	gridConfig := at.config.StrategyConfig.GridConfig
	if gridConfig == nil {
		return nil
	}

	at.gridState.mu.RLock()
	breakoutLevel := at.gridState.BreakoutLevel
	isPaused := at.gridState.IsPaused
	positionReduction := at.gridState.PositionReductionPct
	at.gridState.mu.RUnlock()

	// 仅当发生过突破时检查
	if breakoutLevel == string(market.BreakoutNone) && positionReduction == 0 && !isPaused {
		return nil
	}

	// 获取当前箱体数据
	box, err := market.GetBoxData(gridConfig.Symbol)
	if err != nil {
		return nil
	}

	// 检查价格是否回到长期箱体内
	if box.CurrentPrice >= box.LongLower && box.CurrentPrice <= box.LongUpper {
		logger.Infof("Price returned to box, recovering with 50%% position")

		at.gridState.mu.Lock()
		at.gridState.BreakoutLevel = string(market.BreakoutNone)
		at.gridState.BreakoutDirection = ""
		at.gridState.BreakoutConfirmCount = 0
		at.gridState.PositionReductionPct = 50 // Recover at 50%
		at.gridState.IsPaused = false
		at.gridState.mu.Unlock()
	}

	return nil
}
```

**步骤 2：在 RunGridCycle 中添加调用**

```go
	// 检查假突破恢复
	if err := at.checkFalseBreakoutRecovery(); err != nil {
		logger.Infof("False breakout recovery check error: %v", err)
	}
```

**步骤 3：提交**

```bash
git add trader/auto_trader_grid.go
git commit -m "feat(trader): add false breakout recovery logic"
```

---

## 任务 12：更新 GridState 的箱体字段

**涉及文件：**
- 修改：`trader/auto_trader_grid.go`

**步骤 1：向 GridState 结构体添加箱体字段**

在 `trader/auto_trader_grid.go` 的 `GridState` 结构体中添加：

```go
	// 箱体状态
	ShortBoxUpper float64
	ShortBoxLower float64
	MidBoxUpper   float64
	MidBoxLower   float64
	LongBoxUpper  float64
	LongBoxLower  float64

	// 突破状态
	BreakoutLevel        string
	BreakoutDirection    string
	BreakoutConfirmCount int

	// 仓位缩减（0 = 正常，50 = 假突破后已缩减）
	PositionReductionPct float64

	// 当前市场状态等级
	CurrentRegimeLevel string
```

**步骤 2：提交**

```bash
git add trader/auto_trader_grid.go
git commit -m "feat(trader): add box and regime fields to GridState"
```

---

## 任务 13：添加前端类型

**涉及文件：**
- 修改：`web/src/types.ts`（或等价类型文件）

**步骤 1：添加网格风险信息类型**

在类型文件中添加：

```typescript
export interface GridRiskInfo {
  // 杠杆信息
  currentLeverage: number
  effectiveLeverage: number
  recommendedLeverage: number

  // 仓位信息
  currentPosition: number
  maxPosition: number
  positionPercent: number

  // 强平信息
  liquidationPrice: number
  liquidationDistance: number // percentage

  // 市场状态
  regimeLevel: 'narrow' | 'standard' | 'wide' | 'volatile' | 'trending'

  // 箱体状态
  shortBoxUpper: number
  shortBoxLower: number
  midBoxUpper: number
  midBoxLower: number
  longBoxUpper: number
  longBoxLower: number
  currentPrice: number

  // 突破状态
  breakoutLevel: 'none' | 'short' | 'mid' | 'long'
  breakoutDirection: 'up' | 'down' | ''
}
```

**步骤 2：提交**

```bash
git add web/src/types.ts
git commit -m "feat(web): add GridRiskInfo type"
```

---

## 任务 14：添加风险信息 API 端点

**涉及文件：**
- 修改：`api/server.go`

**步骤 1：添加处理函数**

在 `api/server.go` 中添加：

```go
// handleGetGridRiskInfo 返回网格交易员当前的风险信息
func (s *Server) handleGetGridRiskInfo(c *gin.Context) {
	traderID := c.Param("id")

	trader, err := s.manager.GetTrader(traderID)
	if err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "trader not found"})
		return
	}

	autoTrader, ok := trader.(*trader.AutoTrader)
	if !ok {
		c.JSON(http.StatusBadRequest, gin.H{"error": "not an auto trader"})
		return
	}

	riskInfo := autoTrader.GetGridRiskInfo()
	c.JSON(http.StatusOK, riskInfo)
}
```

**步骤 2：添加路由**

在 `setupRoutes` 中添加路由：

```go
	api.GET("/traders/:id/grid-risk", s.handleGetGridRiskInfo)
```

**步骤 3：提交**

```bash
git add api/server.go
git commit -m "feat(api): add grid risk info endpoint"
```

---

## 任务 15：为 AutoTrader 添加 GetGridRiskInfo 方法

**涉及文件：**
- 修改：`trader/auto_trader_grid.go`

**步骤 1：添加方法**

在 `trader/auto_trader_grid.go` 中添加：

```go
// GridRiskInfo 包含供前端展示的风险信息
type GridRiskInfo struct {
	CurrentLeverage     int     `json:"current_leverage"`
	EffectiveLeverage   float64 `json:"effective_leverage"`
	RecommendedLeverage int     `json:"recommended_leverage"`

	CurrentPosition  float64 `json:"current_position"`
	MaxPosition      float64 `json:"max_position"`
	PositionPercent  float64 `json:"position_percent"`

	LiquidationPrice    float64 `json:"liquidation_price"`
	LiquidationDistance float64 `json:"liquidation_distance"`

	RegimeLevel string `json:"regime_level"`

	ShortBoxUpper float64 `json:"short_box_upper"`
	ShortBoxLower float64 `json:"short_box_lower"`
	MidBoxUpper   float64 `json:"mid_box_upper"`
	MidBoxLower   float64 `json:"mid_box_lower"`
	LongBoxUpper  float64 `json:"long_box_upper"`
	LongBoxLower  float64 `json:"long_box_lower"`
	CurrentPrice  float64 `json:"current_price"`

	BreakoutLevel     string `json:"breakout_level"`
	BreakoutDirection string `json:"breakout_direction"`
}

// GetGridRiskInfo 返回当前风险信息
func (at *AutoTrader) GetGridRiskInfo() *GridRiskInfo {
	gridConfig := at.config.StrategyConfig.GridConfig
	if gridConfig == nil {
		return &GridRiskInfo{}
	}

	at.gridState.mu.RLock()
	defer at.gridState.mu.RUnlock()

	// 获取当前价格
	currentPrice, _ := at.trader.GetMarketPrice(gridConfig.Symbol)

	// 计算有效杠杆
	totalInvestment := gridConfig.TotalInvestment
	leverage := gridConfig.Leverage

	// 获取当前仓位价值
	positions, _ := at.trader.GetPositions()
	var currentPositionValue float64
	for _, pos := range positions {
		if sym, _ := pos["symbol"].(string); sym == gridConfig.Symbol {
			size, _ := pos["positionAmt"].(float64)
			entry, _ := pos["entryPrice"].(float64)
			currentPositionValue = math.Abs(size * entry)
			break
		}
	}

	effectiveLeverage := currentPositionValue / totalInvestment

	// 根据市场状态计算最大仓位
	regimeLevel := market.RegimeLevel(at.gridState.CurrentRegimeLevel)
	maxPositionPct := getRegimePositionLimit(regimeLevel, gridConfig)
	maxPosition := totalInvestment * maxPositionPct / 100 * float64(leverage)
	recommendedLeverage := getRegimeLeverageLimit(regimeLevel, gridConfig)

	// 计算强平距离
	liquidationDistance := 100.0 / float64(leverage) * 0.9 // ~90% of theoretical max

	var liquidationPrice float64
	if currentPositionValue > 0 {
		liquidationPrice = currentPrice * (1 - liquidationDistance/100)
	}

	return &GridRiskInfo{
		CurrentLeverage:     leverage,
		EffectiveLeverage:   effectiveLeverage,
		RecommendedLeverage: recommendedLeverage,

		CurrentPosition:  currentPositionValue,
		MaxPosition:      maxPosition,
		PositionPercent:  currentPositionValue / maxPosition * 100,

		LiquidationPrice:    liquidationPrice,
		LiquidationDistance: liquidationDistance,

		RegimeLevel: at.gridState.CurrentRegimeLevel,

		ShortBoxUpper: at.gridState.ShortBoxUpper,
		ShortBoxLower: at.gridState.ShortBoxLower,
		MidBoxUpper:   at.gridState.MidBoxUpper,
		MidBoxLower:   at.gridState.MidBoxLower,
		LongBoxUpper:  at.gridState.LongBoxUpper,
		LongBoxLower:  at.gridState.LongBoxLower,
		CurrentPrice:  currentPrice,

		BreakoutLevel:     at.gridState.BreakoutLevel,
		BreakoutDirection: at.gridState.BreakoutDirection,
	}
}
```

**步骤 2：提交**

```bash
git add trader/auto_trader_grid.go
git commit -m "feat(trader): add GetGridRiskInfo method"
```

---

## 任务 16：创建 GridRiskPanel 组件

**涉及文件：**
- 新建：`web/src/components/strategy/GridRiskPanel.tsx`

**步骤 1：创建组件**

新建 `web/src/components/strategy/GridRiskPanel.tsx`：

```tsx
import { useState, useEffect } from 'react'
import { AlertTriangle, TrendingUp, Shield, Box } from 'lucide-react'

interface GridRiskInfo {
  currentLeverage: number
  effectiveLeverage: number
  recommendedLeverage: number
  currentPosition: number
  maxPosition: number
  positionPercent: number
  liquidationPrice: number
  liquidationDistance: number
  regimeLevel: string
  shortBoxUpper: number
  shortBoxLower: number
  midBoxUpper: number
  midBoxLower: number
  longBoxUpper: number
  longBoxLower: number
  currentPrice: number
  breakoutLevel: string
  breakoutDirection: string
}

interface GridRiskPanelProps {
  traderId: string
  language: string
}

export function GridRiskPanel({ traderId, language }: GridRiskPanelProps) {
  const [riskInfo, setRiskInfo] = useState<GridRiskInfo | null>(null)
  const [loading, setLoading] = useState(true)

  const t = (key: string) => {
    const translations: Record<string, Record<string, string>> = {
      leverageInfo: { zh: '杠杆信息', en: 'Leverage Info' },
      currentLeverage: { zh: '当前杠杆', en: 'Current Leverage' },
      effectiveLeverage: { zh: '有效杠杆', en: 'Effective Leverage' },
      recommendedLeverage: { zh: '推荐杠杆', en: 'Recommended Leverage' },
      positionInfo: { zh: '仓位信息', en: 'Position Info' },
      currentPosition: { zh: '当前仓位', en: 'Current Position' },
      maxPosition: { zh: '最大仓位', en: 'Max Position' },
      liquidationInfo: { zh: '爆仓信息', en: 'Liquidation Info' },
      liquidationPrice: { zh: '爆仓价格', en: 'Liquidation Price' },
      liquidationDistance: { zh: '爆仓距离', en: 'Distance' },
      marketState: { zh: '市场状态', en: 'Market State' },
      regimeLevel: { zh: '震荡级别', en: 'Regime Level' },
      boxState: { zh: '箱体状态', en: 'Box State' },
      shortBox: { zh: '短期箱体', en: 'Short Box' },
      midBox: { zh: '中期箱体', en: 'Mid Box' },
      longBox: { zh: '长期箱体', en: 'Long Box' },
      narrow: { zh: '窄幅震荡', en: 'Narrow' },
      standard: { zh: '标准震荡', en: 'Standard' },
      wide: { zh: '宽幅震荡', en: 'Wide' },
      volatile: { zh: '剧烈震荡', en: 'Volatile' },
      trending: { zh: '趋势', en: 'Trending' },
      breakout: { zh: '突破', en: 'Breakout' },
      none: { zh: '无', en: 'None' },
    }
    return translations[key]?.[language] || key
  }

  useEffect(() => {
    const fetchRiskInfo = async () => {
      try {
        const res = await fetch(`/api/traders/${traderId}/grid-risk`)
        if (res.ok) {
          const data = await res.json()
          setRiskInfo(data)
        }
      } catch (err) {
        console.error('Failed to fetch risk info:', err)
      } finally {
        setLoading(false)
      }
    }

    fetchRiskInfo()
    const interval = setInterval(fetchRiskInfo, 10000) // Update every 10s
    return () => clearInterval(interval)
  }, [traderId])

  if (loading || !riskInfo) {
    return <div className="animate-pulse bg-gray-800 h-48 rounded" />
  }

  const getRegimeColor = (level: string) => {
    switch (level) {
      case 'narrow': return 'text-green-400'
      case 'standard': return 'text-blue-400'
      case 'wide': return 'text-yellow-400'
      case 'volatile': return 'text-orange-400'
      case 'trending': return 'text-red-400'
      default: return 'text-gray-400'
    }
  }

  return (
    <div className="bg-[#0B0E11] rounded-lg p-4 space-y-4">
      {/* Leverage Info */}
      <div className="border-b border-gray-700 pb-3">
        <h3 className="text-sm font-medium text-gray-400 flex items-center gap-2 mb-2">
          <TrendingUp size={14} />
          {t('leverageInfo')}
        </h3>
        <div className="grid grid-cols-3 gap-2 text-sm">
          <div>
            <div className="text-gray-500">{t('currentLeverage')}</div>
            <div className="text-white">{riskInfo.currentLeverage}x</div>
          </div>
          <div>
            <div className="text-gray-500">{t('effectiveLeverage')}</div>
            <div className="text-white">{riskInfo.effectiveLeverage.toFixed(2)}x</div>
          </div>
          <div>
            <div className="text-gray-500">{t('recommendedLeverage')}</div>
            <div className="text-green-400">{riskInfo.recommendedLeverage}x</div>
          </div>
        </div>
      </div>

      {/* Position Info */}
      <div className="border-b border-gray-700 pb-3">
        <h3 className="text-sm font-medium text-gray-400 flex items-center gap-2 mb-2">
          <Shield size={14} />
          {t('positionInfo')}
        </h3>
        <div className="grid grid-cols-2 gap-2 text-sm">
          <div>
            <div className="text-gray-500">{t('currentPosition')}</div>
            <div className="text-white">${riskInfo.currentPosition.toFixed(2)}</div>
          </div>
          <div>
            <div className="text-gray-500">{t('maxPosition')}</div>
            <div className="text-white">${riskInfo.maxPosition.toFixed(2)}</div>
          </div>
        </div>
        <div className="mt-2 bg-gray-800 rounded h-2">
          <div
            className="bg-blue-500 h-full rounded"
            style={{ width: `${Math.min(riskInfo.positionPercent, 100)}%` }}
          />
        </div>
      </div>

      {/* Liquidation Info */}
      <div className="border-b border-gray-700 pb-3">
        <h3 className="text-sm font-medium text-gray-400 flex items-center gap-2 mb-2">
          <AlertTriangle size={14} />
          {t('liquidationInfo')}
        </h3>
        <div className="grid grid-cols-2 gap-2 text-sm">
          <div>
            <div className="text-gray-500">{t('liquidationPrice')}</div>
            <div className="text-red-400">${riskInfo.liquidationPrice.toFixed(2)}</div>
          </div>
          <div>
            <div className="text-gray-500">{t('liquidationDistance')}</div>
            <div className="text-white">{riskInfo.liquidationDistance.toFixed(1)}%</div>
          </div>
        </div>
      </div>

      {/* Market State */}
      <div className="border-b border-gray-700 pb-3">
        <h3 className="text-sm font-medium text-gray-400 flex items-center gap-2 mb-2">
          <Box size={14} />
          {t('marketState')}
        </h3>
        <div className="flex items-center gap-4">
          <div>
            <div className="text-gray-500 text-sm">{t('regimeLevel')}</div>
            <div className={`font-medium ${getRegimeColor(riskInfo.regimeLevel)}`}>
              {t(riskInfo.regimeLevel)}
            </div>
          </div>
          {riskInfo.breakoutLevel !== 'none' && (
            <div className="text-red-400">
              {t('breakout')}: {riskInfo.breakoutLevel} ({riskInfo.breakoutDirection})
            </div>
          )}
        </div>
      </div>

      {/* Box State */}
      <div>
        <h3 className="text-sm font-medium text-gray-400 mb-2">{t('boxState')}</h3>
        <div className="text-xs space-y-1">
          <div className="flex justify-between">
            <span className="text-gray-500">{t('shortBox')}</span>
            <span className="text-white">{riskInfo.shortBoxLower.toFixed(2)} - {riskInfo.shortBoxUpper.toFixed(2)}</span>
          </div>
          <div className="flex justify-between">
            <span className="text-gray-500">{t('midBox')}</span>
            <span className="text-white">{riskInfo.midBoxLower.toFixed(2)} - {riskInfo.midBoxUpper.toFixed(2)}</span>
          </div>
          <div className="flex justify-between">
            <span className="text-gray-500">{t('longBox')}</span>
            <span className="text-white">{riskInfo.longBoxLower.toFixed(2)} - {riskInfo.longBoxUpper.toFixed(2)}</span>
          </div>
          <div className="flex justify-between font-medium">
            <span className="text-gray-400">Current Price</span>
            <span className="text-yellow-400">${riskInfo.currentPrice.toFixed(2)}</span>
          </div>
        </div>
      </div>
    </div>
  )
}
```

**步骤 2：提交**

```bash
git add web/src/components/strategy/GridRiskPanel.tsx
git commit -m "feat(web): add GridRiskPanel component"
```

---

## 任务 17：用箱体指标更新 AI 提示词

**涉及文件：**
- 修改：`kernel/grid_engine.go`

**步骤 1：更新 BuildGridUserPrompt 以包含箱体数据**

在 `kernel/grid_engine.go` 的提示词中添加箱体数据部分：

```go
// 在 BuildGridUserPrompt 函数中，于市场数据部分后添加：

	// 箱体指标部分
	if gridCtx.BoxData != nil {
		sb.WriteString("\n## Box Indicators (Donchian Channels)\n\n")
		sb.WriteString("| Box Level | Upper | Lower | Width |\n")
		sb.WriteString("|-----------|-------|-------|-------|\n")

		shortWidth := (gridCtx.BoxData.ShortUpper - gridCtx.BoxData.ShortLower) / gridCtx.BoxData.CurrentPrice * 100
		midWidth := (gridCtx.BoxData.MidUpper - gridCtx.BoxData.MidLower) / gridCtx.BoxData.CurrentPrice * 100
		longWidth := (gridCtx.BoxData.LongUpper - gridCtx.BoxData.LongLower) / gridCtx.BoxData.CurrentPrice * 100

		sb.WriteString(fmt.Sprintf("| Short (3d) | %.2f | %.2f | %.2f%% |\n",
			gridCtx.BoxData.ShortUpper, gridCtx.BoxData.ShortLower, shortWidth))
		sb.WriteString(fmt.Sprintf("| Mid (10d) | %.2f | %.2f | %.2f%% |\n",
			gridCtx.BoxData.MidUpper, gridCtx.BoxData.MidLower, midWidth))
		sb.WriteString(fmt.Sprintf("| Long (21d) | %.2f | %.2f | %.2f%% |\n",
			gridCtx.BoxData.LongUpper, gridCtx.BoxData.LongLower, longWidth))

		// 价格位置
		sb.WriteString(fmt.Sprintf("\nCurrent Price: %.2f\n", gridCtx.BoxData.CurrentPrice))

		// 检查仓位相对于箱体的位置
		price := gridCtx.BoxData.CurrentPrice
		if price > gridCtx.BoxData.LongUpper || price < gridCtx.BoxData.LongLower {
			sb.WriteString("⚠️ BREAKOUT: Price outside long-term box!\n")
		} else if price > gridCtx.BoxData.MidUpper || price < gridCtx.BoxData.MidLower {
			sb.WriteString("⚠️ WARNING: Price approaching long-term box boundary\n")
		}
	}
```

**步骤 2：更新 GridContext 结构体**

向 GridContext 添加 BoxData 字段：

```go
type GridContext struct {
	// ... 现有字段 ...

	// 箱体数据
	BoxData *market.BoxData
}
```

**步骤 3：提交**

```bash
git add kernel/grid_engine.go
git commit -m "feat(kernel): add box indicators to AI prompt"
```

---

## 任务 18：数据库迁移

**涉及文件：**
- 修改：`store/grid.go`

**步骤 1：更新 InitGridSchema 以迁移新字段**

GORM AutoMigrate 会处理新增列。通过运行以下命令验证：

```bash
cd /Users/yida/gopro/open-nofx && go run . migrate
```

**步骤 2：提交**

```bash
git add store/grid.go
git commit -m "chore(store): ensure new grid fields are migrated"
```

---

## 任务 19：运行所有测试

**步骤 1：运行后端测试**

```bash
cd /Users/yida/gopro/open-nofx && go test -v ./...
```

**步骤 2：运行前端测试（如果可用）**

```bash
cd /Users/yida/gopro/open-nofx/web && npm test
```

**步骤 3：修复所有失败测试并提交**

```bash
git add .
git commit -m "test: fix tests for grid regime implementation"
```

---

## 任务 20：最终集成测试

**步骤 1：启动服务器**

```bash
cd /Users/yida/gopro/open-nofx && go run .
```

**步骤 2：验证 API 端点**

```bash
curl http://localhost:8080/api/traders/<trader-id>/grid-risk
```

**步骤 3：验证前端显示风险面板**

打开浏览器，确认网格交易页面显示风险面板。

**步骤 4：最终提交**

```bash
git add .
git commit -m "feat: complete grid market regime detection implementation"
```

---

## 总结

| 任务 | 描述 | 文件 |
|------|-------------|-------|
| 1 | 唐奇安通道计算 | market/data.go |
| 2 | 箱体数据类型 | market/types.go |
| 3 | GetBoxData 函数 | market/data.go |
| 4 | GridConfigModel 字段 | store/grid.go |
| 5 | GridInstanceModel 字段 | store/grid.go |
| 6 | 市场状态分类 | trader/grid_regime.go |
| 7 | 突破检测 | trader/grid_regime.go |
| 8 | 突破确认 | trader/grid_regime.go |
| 9 | 突破处理 | trader/grid_regime.go |
| 10 | 网格周期集成 | trader/auto_trader_grid.go |
| 11 | 假突破恢复 | trader/auto_trader_grid.go |
| 12 | GridState 字段 | trader/auto_trader_grid.go |
| 13 | 前端类型 | web/src/types.ts |
| 14 | API 端点 | api/server.go |
| 15 | GetGridRiskInfo 方法 | trader/auto_trader_grid.go |
| 16 | GridRiskPanel 组件 | web/src/components/ |
| 17 | AI 提示词更新 | kernel/grid_engine.go |
| 18 | 数据库迁移 | store/grid.go |
| 19 | 运行所有测试 | - |
| 20 | 集成测试 | - |

package kernel

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	griddomain "nofx/domain/grid"
	strategyDomain "nofx/domain/strategy"
	"nofx/market"
	"nofx/mcp"
)

type gridFakeAI struct {
	resp       string
	err        error
	calls      int
	lastSystem string
	lastUser   string
}

func (f *gridFakeAI) SetAPIKey(string, string, string) {}
func (f *gridFakeAI) SetTimeout(time.Duration)         {}
func (f *gridFakeAI) CallWithMessages(systemPrompt, userPrompt string) (string, error) {
	f.calls++
	f.lastSystem, f.lastUser = systemPrompt, userPrompt
	return f.resp, f.err
}
func (f *gridFakeAI) CallWithRequest(*mcp.Request) (string, error) { return f.resp, f.err }
func (f *gridFakeAI) CallWithRequestStream(*mcp.Request, func(string)) (string, error) {
	return f.resp, f.err
}
func (f *gridFakeAI) CallWithRequestFull(*mcp.Request) (*mcp.LLMResponse, error) {
	return &mcp.LLMResponse{Content: f.resp}, f.err
}

func testGridConfig() *strategyDomain.GridStrategyConfig {
	return &strategyDomain.GridStrategyConfig{
		Symbol:          "BTCUSDT",
		GridCount:       10,
		TotalInvestment: 1000,
		Leverage:        3,
		Distribution:    "gaussian",
	}
}

func TestBuildGridSystemPrompt(t *testing.T) {
	cfg := testGridConfig()
	zh := BuildGridSystemPrompt(cfg, "zh")
	for _, want := range []string{"BTCUSDT", "Grid Levels: 10", "1000.00", "3x", "gaussian", "place_buy_limit"} {
		if !strings.Contains(zh, want) {
			t.Fatalf("中文系统提示词缺少 %q", want)
		}
	}
	en := BuildGridSystemPrompt(cfg, "en")
	if en == zh {
		t.Fatal("中文与英文系统提示词应不同")
	}
	if !strings.Contains(en, "BTCUSDT") || !strings.Contains(en, "place_sell_limit") {
		t.Fatalf("英文系统提示词内容缺失：%s", en[:min(len(en), 120)])
	}
	// 未知语言回退英文
	if BuildGridSystemPrompt(cfg, "fr") != en {
		t.Fatal("未知语言应回退英文提示词")
	}
}

func TestBuildGridUserPrompt(t *testing.T) {
	ctx := &GridContext{
		Symbol:           "BTCUSDT",
		CurrentTime:      "2026-01-01 00:00:00",
		CurrentPrice:     100,
		GridCount:        10,
		UpperPrice:       120,
		LowerPrice:       80,
		GridSpacing:      4,
		PriceChange1h:    1.5,
		PriceChange4h:    -2,
		ATR14:            3,
		BollingerUpper:   110,
		BollingerMiddle:  100,
		BollingerLower:   90,
		BollingerWidth:   20,
		EMA20:            102,
		EMA50:            100,
		EMADistance:      2,
		RSI14:            55,
		MACD:             0.5,
		MACDSignal:       0.3,
		MACDHistogram:    0.2,
		FundingRate:      0.0001,
		TotalEquity:      5000,
		TotalProfit:      12.5,
		TotalTrades:      4,
		WinningTrades:    2,
		MaxDrawdown:      5,
		DailyPnL:         1.5,
		ActiveOrderCount: 2,
		FilledLevelCount: 3,
		CurrentDirection: "long_bias",
		Levels: []GridLevelInfo{
			{Index: 0, Price: 95, State: griddomain.LevelPending, Side: griddomain.SideBuy, OrderQuantity: 0.01, PositionSize: 0, UnrealizedPnL: 0},
		},
		BoxData: &market.BoxData{
			ShortUpper: 110, ShortLower: 90,
			MidUpper: 120, MidLower: 80,
			LongUpper: 130, LongLower: 70,
			CurrentPrice: 140, // 超出长期箱体上沿 → 触发突破提示
		},
	}

	zh := BuildGridUserPrompt(ctx, "zh")
	for _, want := range []string{
		"Current Time: 2026-01-01 00:00:00",
		"Grid Level Details",
		"| 0 | $95.00 | pending | buy |",
		"⚠️ Breakout: price broke out of the long-term box!",
		"Long bias (70% buy + 30% sell)",
	} {
		if !strings.Contains(zh, want) {
			t.Fatalf("中文用户提示词缺少 %q", want)
		}
	}

	en := BuildGridUserPrompt(ctx, "en")
	if !strings.Contains(en, "Current Time: 2026-01-01 00:00:00") {
		t.Fatalf("英文用户提示词内容缺失")
	}
	if !strings.Contains(en, "Grid Levels Detail") {
		t.Fatalf("英文用户提示词缺少网格详情：%s", en[:min(len(en), 120)])
	}
	// 未知语言回退英文
	if BuildGridUserPrompt(ctx, "fr") != en {
		t.Fatal("未知语言应回退英文用户提示词")
	}

	// 无箱体、无方向：不输出突破/方向段，且不 panic
	minimal := &GridContext{CurrentTime: "t", CurrentPrice: 100, TotalTrades: 0}
	if out := BuildGridUserPrompt(minimal, "zh"); strings.Contains(out, "Breakout") || strings.Contains(out, "Grid Direction") {
		t.Fatalf("无箱体/无方向时不应输出对应段落：%s", out)
	}
}

func TestExtractJSONArray(t *testing.T) {
	cases := []struct {
		name string
		in   string
		want string
	}{
		{"fenced block", "prefix\n```json\n[{\"a\":1}]\n```\nsuffix", `[{"a":1}]`},
		{"raw array", `here [{"a":1},{"b":2}] done`, `[{"a":1},{"b":2}]`},
		{"none", "no json here", ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := extractJSONArray(tc.in); got != tc.want {
				t.Fatalf("extractJSONArray(%q) = %q，期望 %q", tc.in, got, tc.want)
			}
		})
	}
}

func TestParseGridDecisions(t *testing.T) {
	t.Run("fenced json fills default symbol", func(t *testing.T) {
		resp := "```json\n[{\"symbol\":\"\",\"action\":\"place_buy_limit\",\"price\":95000,\"quantity\":0.01,\"level_index\":2,\"confidence\":85,\"reasoning\":\"r\"}]\n```"
		decisions, err := parseGridDecisions(resp, "BTCUSDT")
		if err != nil {
			t.Fatalf("parseGridDecisions: %v", err)
		}
		if len(decisions) != 1 {
			t.Fatalf("应解析 1 条决策，实际 %d", len(decisions))
		}
		d := decisions[0]
		if d.Symbol != "BTCUSDT" || d.Action != "place_buy_limit" || d.Price != 95000 || d.Confidence != 85 || d.LevelIndex != 2 {
			t.Fatalf("决策字段错误：%+v", d)
		}
	})

	t.Run("raw array keeps explicit symbol", func(t *testing.T) {
		decisions, err := parseGridDecisions(`[{"symbol":"ETHUSDT","action":"hold","confidence":90}]`, "BTCUSDT")
		if err != nil || len(decisions) != 1 || decisions[0].Symbol != "ETHUSDT" || decisions[0].Action != "hold" {
			t.Fatalf("解析错误：decisions=%+v err=%v", decisions, err)
		}
	})

	t.Run("unknown action is tolerated", func(t *testing.T) {
		decisions, err := parseGridDecisions(`[{"action":"bogus_action"}]`, "BTCUSDT")
		if err != nil || len(decisions) != 1 || decisions[0].Action != "bogus_action" || decisions[0].Symbol != "BTCUSDT" {
			t.Fatalf("未知动作应保留并补默认 symbol：decisions=%+v err=%v", decisions, err)
		}
	})

	t.Run("no json array", func(t *testing.T) {
		if _, err := parseGridDecisions("no array here", "BTCUSDT"); err == nil {
			t.Fatal("无 JSON 数组应报错")
		}
	})

	t.Run("malformed json", func(t *testing.T) {
		if _, err := parseGridDecisions(`[{"action": bad}]`, "BTCUSDT"); err == nil {
			t.Fatal("畸形 JSON 应报错")
		}
	})
}

func TestIsValidGridAction(t *testing.T) {
	for _, a := range []string{
		"place_buy_limit", "place_sell_limit", "cancel_order", "cancel_all_orders",
		"pause_grid", "resume_grid", "adjust_grid", "hold",
		"open_long", "open_short", "close_long", "close_short",
	} {
		if !isValidGridAction(a) {
			t.Fatalf("%q 应为合法网格动作", a)
		}
	}
	for _, a := range []string{"", "buy", "SELL", "unknown", "hold "} {
		if isValidGridAction(a) {
			t.Fatalf("%q 不应为合法网格动作", a)
		}
	}
}

func TestBuildGridContextFromMarketData(t *testing.T) {
	cfg := testGridConfig()
	mkt := &market.Data{
		CurrentPrice:  100,
		PriceChange1h: 2,
		PriceChange4h: -1,
		FundingRate:   0.0001,
		CurrentEMA20:  102,
		CurrentMACD:   0.5,
		TimeframeData: map[string]*market.TimeframeSeriesData{
			"5m": {
				BOLLUpper:   []float64{110},
				BOLLMiddle:  []float64{100},
				BOLLLower:   []float64{90},
				ATR14:       3.5,
				RSI14Values: []float64{55},
			},
		},
		LongerTermContext: &market.LongerTermData{EMA50: 100, ATR14: 4.2},
	}

	ctx := BuildGridContextFromMarketData(mkt, cfg)
	if ctx.Symbol != "BTCUSDT" || ctx.CurrentPrice != 100 || ctx.GridCount != 10 ||
		ctx.TotalInvestment != 1000 || ctx.Leverage != 3 || ctx.Distribution != "gaussian" {
		t.Fatalf("配置字段映射错误：%+v", ctx)
	}
	if ctx.BollingerUpper != 110 || ctx.BollingerMiddle != 100 || ctx.BollingerLower != 90 {
		t.Fatalf("布林带提取错误：%+v", ctx)
	}
	if ctx.BollingerWidth != 20 {
		t.Fatalf("BollingerWidth = %v，期望 20", ctx.BollingerWidth)
	}
	if ctx.ATR14 != 3.5 {
		t.Fatalf("ATR14 应取 5m 数据：%v", ctx.ATR14)
	}
	if ctx.RSI14 != 55 || ctx.EMA20 != 102 || ctx.EMA50 != 100 || ctx.MACD != 0.5 {
		t.Fatalf("指标提取错误：%+v", ctx)
	}
	if ctx.EMADistance != 2 {
		t.Fatalf("EMADistance = %v，期望 2", ctx.EMADistance)
	}
	if ctx.FundingRate != 0.0001 || ctx.PriceChange1h != 2 || ctx.PriceChange4h != -1 {
		t.Fatalf("行情字段映射错误：%+v", ctx)
	}

	// 5m 缺数据时从较长期上下文回退 ATR14；EMA50 为 0 时 EMADistance 保持 0。
	fallback := BuildGridContextFromMarketData(&market.Data{
		CurrentPrice:      50,
		CurrentEMA20:      55,
		LongerTermContext: &market.LongerTermData{EMA50: 0, ATR14: 7.7},
	}, cfg)
	if fallback.ATR14 != 7.7 {
		t.Fatalf("ATR14 应从 LongerTermContext 回退，实际 %v", fallback.ATR14)
	}
	if fallback.EMADistance != 0 {
		t.Fatalf("EMA50=0 时 EMADistance 应为 0，实际 %v", fallback.EMADistance)
	}
}

func TestGetGridDecisionsContextSuccess(t *testing.T) {
	cfg := testGridConfig()
	ctx := &GridContext{Symbol: "BTCUSDT", CurrentPrice: 100, CurrentTime: "t"}
	fake := &gridFakeAI{resp: "```json\n[{\"action\":\"hold\",\"confidence\":90,\"reasoning\":\"震荡\"}]\n```"}

	decision, err := GetGridDecisions(ctx, fake, cfg, "zh")
	if err != nil {
		t.Fatalf("GetGridDecisions: %v", err)
	}
	if fake.calls != 1 {
		t.Fatalf("应调用 AI 1 次，实际 %d", fake.calls)
	}
	if !strings.Contains(fake.lastSystem, "BTCUSDT") || !strings.Contains(fake.lastUser, "Current Time") {
		t.Fatal("传递给 AI 的提示词不符")
	}
	if decision.SystemPrompt != fake.lastSystem || decision.UserPrompt != fake.lastUser {
		t.Fatal("FullDecision 应携带提示词")
	}
	if len(decision.Decisions) != 1 || decision.Decisions[0].Action != "hold" || decision.Decisions[0].Symbol != "BTCUSDT" {
		t.Fatalf("决策解析错误：%+v", decision.Decisions)
	}
	if decision.RawResponse != fake.resp || decision.Timestamp.IsZero() {
		t.Fatalf("原始响应/时间戳缺失：%+v", decision)
	}
}

func TestGetGridDecisionsContextParseFallback(t *testing.T) {
	cfg := testGridConfig()
	ctx := &GridContext{Symbol: "ETHUSDT", CurrentPrice: 2000, CurrentTime: "t"}
	fake := &gridFakeAI{resp: "sorry, I cannot answer in json"}

	decision, err := GetGridDecisionsContext(context.Background(), ctx, fake, cfg, "en")
	if err != nil {
		t.Fatalf("解析失败时应回退 hold 而非报错：%v", err)
	}
	if len(decision.Decisions) != 1 || decision.Decisions[0].Action != "hold" || decision.Decisions[0].Symbol != "ETHUSDT" {
		t.Fatalf("回退决策错误：%+v", decision.Decisions)
	}
}

func TestGetGridDecisionsContextErrors(t *testing.T) {
	cfg := testGridConfig()
	ctx := &GridContext{Symbol: "BTCUSDT", CurrentPrice: 100, CurrentTime: "t"}

	t.Run("ai error", func(t *testing.T) {
		fake := &gridFakeAI{err: errors.New("upstream 503")}
		if _, err := GetGridDecisionsContext(context.Background(), ctx, fake, cfg, "zh"); err == nil || !strings.Contains(err.Error(), "AI call failed") {
			t.Fatalf("AI 调用失败应返回错误，实际：%v", err)
		}
	})

	t.Run("canceled context", func(t *testing.T) {
		cctx, cancel := context.WithCancel(context.Background())
		cancel()
		fake := &gridFakeAI{resp: "[]"}
		if _, err := GetGridDecisionsContext(cctx, ctx, fake, cfg, "zh"); !errors.Is(err, context.Canceled) {
			t.Fatalf("已取消 ctx 应返回 context.Canceled，实际：%v", err)
		}
		if fake.calls != 0 {
			t.Fatal("ctx 已取消时不应调用 AI")
		}
	})

	t.Run("nil context defaults to background", func(t *testing.T) {
		fake := &gridFakeAI{resp: `[{"action":"hold"}]`}
		if _, err := GetGridDecisionsContext(nil, ctx, fake, cfg, "zh"); err != nil {
			t.Fatalf("nil ctx 应按 background 处理：%v", err)
		}
	})
}

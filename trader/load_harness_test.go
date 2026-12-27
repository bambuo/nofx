//go:build load

// 负载测试 harness：默认不参与 `go test ./...`，需显式：
//
//	go test -tags=load -run TestLoadTraderCycle -v -timeout 10m ./trader/
//
// 可通过环境变量调整场景：
//
//	LOAD_TRADERS=10,50,100   并发交易员档位
//	LOAD_CYCLES=2            每交易员周期数
//	LOAD_AI_LATENCY_MS=0,200 模拟 LLM 往返延迟（毫秒）
//	LOAD_WITH_STORE=0,1      0=store nil（纯计算）；1=共享 SQLite（测写瓶颈）
//	LOAD_VENUE_LATENCY_MS=0  模拟交易所接口延迟（毫秒）
//
// 设计说明：
//   - 每个虚拟交易员独立构造 *AutoTrader（白盒，同包），注入并发安全的
//     fake venue、fake LLM 与零网络开销的合成行情（经 StrategyEngine
//     SetMarketDataFetcher），不触达任何真实交易所 / 模型 / 行情接口。
//   - 决策响应使用「不在策略候选范围内的 symbol 的 hold」，仍完整跑完
//     提示词构建→AI 调用→JSON 解析→提案构建→策略宇宙过滤；被过滤后
//     不进入执行循环，避免执行成功分支中每条决策固定 1 秒的节流等待
//     干扰测量（该节流在生产路径由 executeProposal 成功后触发）。
package trader

import (
	"context"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	tradingdomain "nofx/domain/trading"
	"nofx/kernel"
	"nofx/logger"
	"nofx/market"
	"nofx/mcp"
	"nofx/store"

	"github.com/shopspring/decimal"
	"github.com/sirupsen/logrus"
)

const (
	loadSymbol    = "BTCUSDT"
	loadEquity    = 10000.0
	loadPrice     = 100.0
	loadPrimaryTF = "15m"
)

// ---------------------------------------------------------------------------
// fake venue（并发安全）
// ---------------------------------------------------------------------------

type loadVenue struct {
	mu            sync.Mutex
	equity        decimal.Decimal
	price         decimal.Decimal
	latency       time.Duration
	accountCalls  atomic.Int64
	positionCalls atomic.Int64
	submitCalls   atomic.Int64
}

func newLoadVenue(equity, price float64, latency time.Duration) *loadVenue {
	return &loadVenue{
		equity:  decimal.NewFromFloat(equity),
		price:   decimal.NewFromFloat(price),
		latency: latency,
	}
}

func (v *loadVenue) wait(ctx context.Context) error {
	if ctx == nil {
		if v.latency > 0 {
			time.Sleep(v.latency)
		}
		return nil
	}
	if v.latency <= 0 {
		return ctx.Err()
	}
	t := time.NewTimer(v.latency)
	defer t.Stop()
	select {
	case <-t.C:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (v *loadVenue) AccountSnapshot(ctx context.Context) (tradingdomain.AccountSnapshot, error) {
	v.accountCalls.Add(1)
	if err := v.wait(ctx); err != nil {
		return tradingdomain.AccountSnapshot{}, err
	}
	v.mu.Lock()
	eq := v.equity
	v.mu.Unlock()
	usdt := tradingdomain.Currency("USDT")
	return tradingdomain.AccountSnapshot{
		Currency:         usdt,
		TotalEquity:      tradingdomain.NewMoney(eq, usdt),
		WalletBalance:    tradingdomain.NewMoney(eq, usdt),
		AvailableBalance: tradingdomain.NewMoney(eq, usdt),
		UnrealizedPnL:    tradingdomain.NewMoney(decimal.Zero, usdt),
		MarginUsed:       tradingdomain.NewMoney(decimal.Zero, usdt),
		MarginUsedKnown:  true,
		ObservedAt:       time.Now(),
	}, nil
}

func (v *loadVenue) Positions(ctx context.Context) ([]tradingdomain.PositionSnapshot, error) {
	v.positionCalls.Add(1)
	if err := v.wait(ctx); err != nil {
		return nil, err
	}
	return nil, nil
}

func (v *loadVenue) MarketPrice(_ context.Context, _ tradingdomain.InstrumentID) (tradingdomain.Price, error) {
	v.mu.Lock()
	p := v.price
	v.mu.Unlock()
	return tradingdomain.NewPrice(p)
}

func (v *loadVenue) SubmitOrder(_ context.Context, intent tradingdomain.OrderIntent) (tradingdomain.OrderReport, error) {
	v.submitCalls.Add(1)
	v.mu.Lock()
	p := v.price
	v.mu.Unlock()
	fillPrice, err := tradingdomain.NewPrice(p)
	if err != nil {
		return tradingdomain.OrderReport{}, err
	}
	return tradingdomain.OrderReport{
		VenueOrderID:      "load-" + intent.ClientOrderID.String(),
		ClientOrderID:     intent.ClientOrderID,
		Instrument:        intent.Instrument,
		Effect:            intent.Effect,
		PositionSide:      intent.PositionSide,
		Side:              intent.Side,
		State:             tradingdomain.OrderFilled,
		RequestedQuantity: intent.Quantity,
		FilledQuantity:    intent.Quantity,
		AverageFillPrice:  fillPrice,
		ObservedAt:        time.Now(),
	}, nil
}

func (v *loadVenue) OrderCapabilities(context.Context, tradingdomain.InstrumentID) (tradingdomain.OrderCapabilities, error) {
	return tradingdomain.OrderCapabilities{
		OrderTypes: []tradingdomain.OrderType{tradingdomain.OrderTypeMarket, tradingdomain.OrderTypeLimit},
		Effects:    []tradingdomain.OrderEffect{tradingdomain.EffectOpen, tradingdomain.EffectClose},
	}, nil
}

func (v *loadVenue) ResolveOrder(_ context.Context, instrument tradingdomain.InstrumentID, ref tradingdomain.OrderReference) (tradingdomain.OrderReport, error) {
	return tradingdomain.OrderReport{
		VenueOrderID: ref.VenueOrderID,
		Instrument:   instrument,
		State:        tradingdomain.OrderFilled,
	}, nil
}

func (v *loadVenue) OpenOrders(context.Context, tradingdomain.InstrumentID) ([]tradingdomain.RestingOrder, error) {
	return nil, nil
}

func (v *loadVenue) CancelOrders(context.Context, tradingdomain.CancelOrderRequest) error { return nil }

func (v *loadVenue) SubmitProtection(_ context.Context, intent tradingdomain.ProtectionIntent) (tradingdomain.OrderReport, error) {
	return tradingdomain.OrderReport{
		VenueOrderID:      "load-protect-" + intent.ClientOrderID.String(),
		ClientOrderID:     intent.ClientOrderID,
		Instrument:        intent.Instrument,
		Effect:            tradingdomain.EffectProtect,
		PositionSide:      intent.PositionSide,
		State:             tradingdomain.OrderSubmitted,
		RequestedQuantity: intent.Quantity,
		ObservedAt:        time.Now(),
	}, nil
}

func (v *loadVenue) CancelProtection(context.Context, tradingdomain.ProtectionCancelRequest) error {
	return nil
}

var (
	_ tradingdomain.DerivativeVenue   = (*loadVenue)(nil)
	_ tradingdomain.ProtectionManager = (*loadVenue)(nil)
)

// ---------------------------------------------------------------------------
// fake LLM（实现 mcp.AIClient + mcp.ContextAIClient）
// ---------------------------------------------------------------------------

type loadAIClient struct {
	latency  time.Duration
	response string
	calls    atomic.Int64
}

func (a *loadAIClient) wait(ctx context.Context) error {
	if a.latency <= 0 {
		if ctx != nil {
			return ctx.Err()
		}
		return nil
	}
	t := time.NewTimer(a.latency)
	defer t.Stop()
	if ctx == nil {
		<-t.C
		return nil
	}
	select {
	case <-t.C:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (a *loadAIClient) SetAPIKey(string, string, string) {}
func (a *loadAIClient) SetTimeout(time.Duration)         {}

func (a *loadAIClient) CallWithMessages(systemPrompt, userPrompt string) (string, error) {
	return a.CallWithMessagesContext(context.Background(), systemPrompt, userPrompt)
}

func (a *loadAIClient) CallWithMessagesContext(ctx context.Context, systemPrompt, userPrompt string) (string, error) {
	if err := a.wait(ctx); err != nil {
		return "", err
	}
	a.calls.Add(1)
	return a.response, nil
}

func (a *loadAIClient) CallWithRequest(*mcp.Request) (string, error) {
	return a.CallWithMessages("", "")
}

func (a *loadAIClient) CallWithRequestStream(_ *mcp.Request, onChunk func(string)) (string, error) {
	resp, err := a.CallWithMessages("", "")
	if err == nil && onChunk != nil {
		onChunk(resp)
	}
	return resp, err
}

func (a *loadAIClient) CallWithRequestFull(*mcp.Request) (*mcp.LLMResponse, error) {
	resp, err := a.CallWithMessages("", "")
	if err != nil {
		return nil, err
	}
	return &mcp.LLMResponse{Content: resp}, nil
}

var (
	_ mcp.AIClient        = (*loadAIClient)(nil)
	_ mcp.ContextAIClient = (*loadAIClient)(nil)
)

// ---------------------------------------------------------------------------
// 合成行情（无网络；形状与 market.GetWithTimeframesContext 输出对齐）
// ---------------------------------------------------------------------------

func loadSyntheticMarketData(t *testing.T) *market.Data {
	t.Helper()
	const bars = 80
	now := time.Now().UTC().Truncate(15 * time.Minute)
	startMs := now.Add(-time.Duration(bars) * 15 * time.Minute).UnixMilli()

	primary := make([]market.Kline, bars)
	prevClose := loadPrice
	for i := 0; i < bars; i++ {
		openMs := startMs + int64(i)*15*60*1000
		open := prevClose
		closePrice := loadPrice + math.Sin(float64(i)/6)*3
		primary[i] = market.Kline{
			OpenTime:    openMs,
			Open:        open,
			High:        math.Max(open, closePrice) + 0.5,
			Low:         math.Min(open, closePrice) - 0.5,
			Close:       closePrice,
			Volume:      1000 + float64(i),
			CloseTime:   openMs + 15*60*1000 - 1,
			Trades:      100 + i,
			QuoteVolume: (1000 + float64(i)) * closePrice,
		}
		prevClose = closePrice
	}

	const longBars = 60
	longer := make([]market.Kline, longBars)
	longStart := time.Now().UTC().Add(-time.Duration(longBars) * 4 * time.Hour).UnixMilli()
	prev := loadPrice
	for i := range longer {
		openMs := longStart + int64(i)*4*60*60*1000
		c := loadPrice + math.Sin(float64(i)/5)*4
		longer[i] = market.Kline{
			OpenTime:  openMs,
			Open:      prev,
			High:      math.Max(prev, c) + 1,
			Low:       math.Min(prev, c) - 1,
			Close:     c,
			Volume:    5000 + float64(i),
			CloseTime: openMs + 4*60*60*1000 - 1,
		}
		prev = c
	}

	data, err := market.BuildDataFromKlines(loadSymbol, primary, longer)
	if err != nil {
		t.Fatalf("BuildDataFromKlines: %v", err)
	}
	// OI × price 需大于 15M USD，否则非持仓候选币会被 OI 过滤剔除。
	data.OpenInterest = &market.OIData{Latest: 1_000_000, Average: 1_000_000}
	data.FundingRate = 0.0001

	// 与真实多周期拉取一致：填充 TimeframeData[主周期]，让提示词走
	// formatTimeframeSeriesData 分支。
	const seriesBars = 30
	series := &market.TimeframeSeriesData{Timeframe: loadPrimaryTF}
	closes := make([]float64, 0, seriesBars)
	for _, k := range primary[bars-seriesBars:] {
		series.Klines = append(series.Klines, market.KlineBar{
			Time: k.OpenTime, Open: k.Open, High: k.High, Low: k.Low, Close: k.Close, Volume: k.Volume,
		})
		closes = append(closes, k.Close)
		series.Volume = append(series.Volume, k.Volume)
	}
	series.MidPrices = closes
	rolling := func(period int) []float64 {
		out := make([]float64, len(closes))
		for i := range closes {
			start := i - period + 1
			if start < 0 {
				start = 0
			}
			sum := 0.0
			for j := start; j <= i; j++ {
				sum += closes[j]
			}
			out[i] = sum / float64(i-start+1)
		}
		return out
	}
	series.EMA20Values = rolling(20)
	series.EMA50Values = rolling(50)
	series.MACDValues = rolling(12)
	series.RSI7Values = rolling(7)
	series.RSI14Values = rolling(14)
	series.ATR14 = 1.2
	series.BOLLUpper = make([]float64, len(closes))
	series.BOLLMiddle = rolling(20)
	series.BOLLLower = make([]float64, len(closes))
	for i, mid := range series.BOLLMiddle {
		series.BOLLUpper[i] = mid + 2
		series.BOLLLower[i] = mid - 2
	}
	data.TimeframeData = map[string]*market.TimeframeSeriesData{loadPrimaryTF: series}
	return data
}

func loadMarketFetcher(symbols map[string]*market.Data) kernel.MarketDataFetcher {
	return func(ctx context.Context, symbol string, timeframes []string, primaryTimeframe string, count int) (*market.Data, error) {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if d, ok := symbols[market.Normalize(symbol)]; ok {
			return d, nil
		}
		return nil, fmt.Errorf("load test: no synthetic market data for symbol %q", symbol)
	}
}

// 决策响应使用不在策略候选范围内的 symbol 的 hold：
// 完整跑完解析/提案/过滤，但被策略宇宙过滤后不进入执行循环，
// 避免执行成功分支中每条决策固定 1s 的节流等待主导测量。
func loadDecisionResponse() string {
	return `[{"symbol":"DOGEUSDT","action":"hold","confidence":80,"reasoning":"load test: outside strategy universe"}]`
}

// ---------------------------------------------------------------------------
// 虚拟交易员构造
// ---------------------------------------------------------------------------

func newLoadTrader(t *testing.T, id string, venue *loadVenue, ai *loadAIClient, fetcher kernel.MarketDataFetcher, st *store.Store) *AutoTrader {
	t.Helper()

	cfg := store.GetDefaultStrategyConfig("en")
	cfg.CoinSource = store.CoinSourceConfig{
		SourceType:  "static",
		StaticCoins: []string{loadSymbol},
	}
	cfg.Indicators.Klines.PrimaryTimeframe = loadPrimaryTF
	cfg.Indicators.Klines.PrimaryCount = 30
	cfg.Indicators.Klines.SelectedTimeframes = []string{loadPrimaryTF}

	spec, err := cfg.Compile()
	if err != nil {
		t.Fatalf("编译策略配置：%v", err)
	}
	engine := kernel.NewStrategyEngine(&cfg)
	engine.SetMarketDataFetcher(fetcher)

	at := &AutoTrader{
		id:         id,
		name:       id,
		aiModel:    "load",
		exchange:   "binance",
		exchangeID: "exchange-load",
		userID:     "load-user",
		config: AutoTraderConfig{
			ID:             id,
			Name:           id,
			AIModel:        "load",
			Exchange:       "binance",
			ExchangeID:     "exchange-load",
			StrategyConfig: &cfg,
			InitialBalance: loadEquity,
			IsCrossMargin:  true,
			ScanInterval:   time.Hour,
		},
		client:                NewExchangeClient(venue, "binance"),
		execution:             venue,
		protection:            venue,
		mcpClient:             ai,
		store:                 st,
		strategyEngine:        engine,
		strategySpec:          spec,
		initialBalance:        loadEquity,
		lastResetTime:         time.Now(),
		startTime:             time.Now(),
		positionFirstSeenTime: map[string]int64{},
		peakPnLCache:          map[string]float64{},
	}
	at.isRunningMutex.Lock()
	at.isRunning = true
	at.isRunningMutex.Unlock()
	return at
}

// ---------------------------------------------------------------------------
// 场景执行与统计
// ---------------------------------------------------------------------------

type loadConfig struct {
	traders        []int
	cycles         int
	aiLatencies    []time.Duration
	storeModes     []bool
	venueLatencyMs int
}

func envOrDefault(key, def string) string {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		return v
	}
	return def
}

func parseIntList(t *testing.T, key, def string) []int {
	t.Helper()
	var out []int
	for _, part := range strings.Split(envOrDefault(key, def), ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		n, err := strconv.Atoi(part)
		if err != nil || n <= 0 {
			t.Fatalf("环境变量 %s 含非法整数 %q", key, part)
		}
		out = append(out, n)
	}
	if len(out) == 0 {
		t.Fatalf("环境变量 %s 不能为空", key)
	}
	return out
}

func parseBoolList(t *testing.T, key, def string) []bool {
	t.Helper()
	var out []bool
	for _, part := range strings.Split(envOrDefault(key, def), ",") {
		part = strings.TrimSpace(part)
		switch part {
		case "0", "false":
			out = append(out, false)
		case "1", "true":
			out = append(out, true)
		case "":
		default:
			t.Fatalf("环境变量 %s 含非法布尔值 %q", key, part)
		}
	}
	if len(out) == 0 {
		t.Fatalf("环境变量 %s 不能为空", key)
	}
	return out
}

func loadConfigFromEnv(t *testing.T) loadConfig {
	t.Helper()
	cycles, err := strconv.Atoi(envOrDefault("LOAD_CYCLES", "2"))
	if err != nil || cycles <= 0 {
		t.Fatalf("LOAD_CYCLES 非法：%v", err)
	}
	venueLatency, err := strconv.Atoi(envOrDefault("LOAD_VENUE_LATENCY_MS", "0"))
	if err != nil || venueLatency < 0 {
		t.Fatalf("LOAD_VENUE_LATENCY_MS 非法：%v", err)
	}
	aiMsList := parseIntListAllowZero(t, "LOAD_AI_LATENCY_MS", "0,200")
	latencies := make([]time.Duration, 0, len(aiMsList))
	for _, ms := range aiMsList {
		latencies = append(latencies, time.Duration(ms)*time.Millisecond)
	}
	return loadConfig{
		traders:        parseIntList(t, "LOAD_TRADERS", "10,50,100"),
		cycles:         cycles,
		aiLatencies:    latencies,
		storeModes:     parseBoolList(t, "LOAD_WITH_STORE", "0,1"),
		venueLatencyMs: venueLatency,
	}
}

func parseIntListAllowZero(t *testing.T, key, def string) []int {
	t.Helper()
	var out []int
	for _, part := range strings.Split(envOrDefault(key, def), ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		n, err := strconv.Atoi(part)
		if err != nil || n < 0 {
			t.Fatalf("环境变量 %s 含非法整数 %q", key, part)
		}
		out = append(out, n)
	}
	if len(out) == 0 {
		t.Fatalf("环境变量 %s 不能为空", key)
	}
	return out
}

// silenceLoadLogger 在测量期间静音全局日志：避免 100 交易员的日志 IO
// 主导耗时并淹没测试输出；测完恢复。
func silenceLoadLogger() func() {
	oldLevel := logger.Log.GetLevel()
	oldOut := logger.Log.Out
	logger.Log.SetLevel(logrus.ErrorLevel)
	logger.Log.SetOutput(io.Discard)
	return func() {
		logger.Log.SetLevel(oldLevel)
		logger.Log.SetOutput(oldOut)
	}
}

type loadResult struct {
	traders      int
	cycles       int
	aiLatency    time.Duration
	withStore    bool
	wall         time.Duration
	totalCycles  int
	errors       int
	p50          time.Duration
	p95          time.Duration
	p99          time.Duration
	max          time.Duration
	mean         time.Duration
	throughput   float64
	goroutines   int
	heapDeltaMB  float64
	aiCalls      int64
	accountCalls int64
	storeRows    int64
}

func percentile(sorted []time.Duration, p float64) time.Duration {
	if len(sorted) == 0 {
		return 0
	}
	idx := int(math.Ceil(float64(len(sorted))*p)) - 1
	if idx < 0 {
		idx = 0
	}
	if idx >= len(sorted) {
		idx = len(sorted) - 1
	}
	return sorted[idx]
}

func runLoadScenario(t *testing.T, cfg loadConfig, n int, aiLatency time.Duration, withStore bool) loadResult {
	t.Helper()
	restoreLog := silenceLoadLogger()
	defer restoreLog()

	ctx := context.Background()

	var sharedStore *store.Store
	if withStore {
		st, err := store.New(filepath.Join(t.TempDir(), "load.db"))
		if err != nil {
			t.Fatalf("store.New: %v", err)
		}
		defer st.Close()
		sharedStore = st
	}

	venue := newLoadVenue(loadEquity, loadPrice, time.Duration(cfg.venueLatencyMs)*time.Millisecond)
	ai := &loadAIClient{latency: aiLatency, response: loadDecisionResponse()}
	fetcher := loadMarketFetcher(map[string]*market.Data{loadSymbol: loadSyntheticMarketData(t)})

	traders := make([]*AutoTrader, n)
	for i := range traders {
		traders[i] = newLoadTrader(t, fmt.Sprintf("load-%03d", i), venue, ai, fetcher, sharedStore)
	}

	runtime.GC()
	var memBefore, memAfter runtime.MemStats
	runtime.ReadMemStats(&memBefore)
	goroutinesBefore := runtime.NumGoroutine()

	samples := make([][]time.Duration, n)
	var errCount atomic.Int64
	var firstErr error
	var errMu sync.Mutex

	start := time.Now()
	var wg sync.WaitGroup
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			for c := 0; c < cfg.cycles; c++ {
				cyStart := time.Now()
				err := traders[i].runCycleContext(ctx)
				samples[i] = append(samples[i], time.Since(cyStart))
				if err != nil {
					errCount.Add(1)
					errMu.Lock()
					if firstErr == nil {
						firstErr = fmt.Errorf("trader %s cycle %d: %w", traders[i].id, c, err)
					}
					errMu.Unlock()
				}
			}
		}(i)
	}
	wg.Wait()
	wall := time.Since(start)

	runtime.GC()
	runtime.ReadMemStats(&memAfter)
	goroutinesAfter := runtime.NumGoroutine()
	goroutineDelta := goroutinesAfter - goroutinesBefore
	if goroutineDelta < 0 {
		goroutineDelta = 0
	}

	var all []time.Duration
	for _, s := range samples {
		all = append(all, s...)
	}
	sort.Slice(all, func(i, j int) bool { return all[i] < all[j] })
	var sum time.Duration
	for _, d := range all {
		sum += d
	}
	res := loadResult{
		traders:      n,
		cycles:       cfg.cycles,
		aiLatency:    aiLatency,
		withStore:    withStore,
		wall:         wall,
		totalCycles:  len(all),
		errors:       int(errCount.Load()),
		p50:          percentile(all, 0.50),
		p95:          percentile(all, 0.95),
		p99:          percentile(all, 0.99),
		max:          percentile(all, 1.0),
		goroutines:   goroutineDelta,
		aiCalls:      ai.calls.Load(),
		accountCalls: venue.accountCalls.Load(),
	}
	if len(all) > 0 {
		res.mean = sum / time.Duration(len(all))
		res.throughput = float64(len(all)) / wall.Seconds()
	}
	if memAfter.HeapAlloc > memBefore.HeapAlloc {
		res.heapDeltaMB = float64(memAfter.HeapAlloc-memBefore.HeapAlloc) / (1 << 20)
	}

	// 正确性校验：每个交易员每周期都完整走完决策链路
	if res.errors > 0 {
		t.Fatalf("场景 N=%d cycles=%d ai=%v store=%v 出现 %d 个周期错误，首个：%v",
			n, cfg.cycles, aiLatency, withStore, res.errors, firstErr)
	}
	want := int64(n * cfg.cycles)
	if res.aiCalls != want {
		t.Fatalf("AI 调用次数 = %d，期望 %d", res.aiCalls, want)
	}
	if res.accountCalls < want {
		t.Fatalf("账户快照调用次数 = %d，期望至少 %d", res.accountCalls, want)
	}
	if withStore {
		var rows int64
		if err := sharedStore.GormDB().Model(&store.DecisionRecordDB{}).
			Where("trader_id LIKE ?", "load-%").Count(&rows).Error; err != nil {
			t.Fatalf("统计决策记录：%v", err)
		}
		res.storeRows = rows
		if rows != want {
			t.Fatalf("决策记录落库 = %d，期望 %d", rows, want)
		}
	}
	return res
}

// TestLoadTraderCycle 是 100+ 并发交易员决策周期的负载基线。
// 默认档位：N=10/50/100 × AI 延迟 0/200ms × store 关闭/共享 SQLite。
func TestLoadTraderCycle(t *testing.T) {
	cfg := loadConfigFromEnv(t)
	t.Logf("负载配置：traders=%v cycles=%d ai_latency=%v with_store=%v venue_latency_ms=%d",
		cfg.traders, cfg.cycles, cfg.aiLatencies, cfg.storeModes, cfg.venueLatencyMs)
	t.Logf("%-6s %-6s %-9s %-8s %-12s %-10s %-10s %-10s %-10s %-10s %-10s %-9s",
		"N", "cycles", "AI延迟", "store", "吞吐(周期/s)", "均值", "P50", "P95", "P99", "最大", "goroutine", "堆增量MB")

	for _, withStore := range cfg.storeModes {
		for _, aiLatency := range cfg.aiLatencies {
			for _, n := range cfg.traders {
				res := runLoadScenario(t, cfg, n, aiLatency, withStore)
				t.Logf("%-6d %-6d %-9s %-8v %-12.1f %-10s %-10s %-10s %-10s %-10s %-10d %-9.2f",
					res.traders, res.cycles,
					res.aiLatency.String(), res.withStore,
					res.throughput,
					res.mean.Round(time.Millisecond), res.p50.Round(time.Millisecond),
					res.p95.Round(time.Millisecond), res.p99.Round(time.Millisecond),
					res.max.Round(time.Millisecond),
					res.goroutines, res.heapDeltaMB)
			}
		}
	}
}

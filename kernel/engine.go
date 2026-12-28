package kernel

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"nofx/domain/risk"
	strategyDomain "nofx/domain/strategy"
	tradingdomain "nofx/domain/trading"
	"nofx/logger"
	"nofx/market"
	"nofx/security"
	"slices"
	"sort"
	"strings"
	"time"
)

// ============================================================================
// 类型定义
// ============================================================================

// PositionInfo 仓位信息
type PositionInfo struct {
	Symbol           string  `json:"symbol"`
	Side             string  `json:"side"` // "long" 或 "short"
	EntryPrice       float64 `json:"entry_price"`
	MarkPrice        float64 `json:"mark_price"`
	Quantity         float64 `json:"quantity"`
	Leverage         int     `json:"leverage"`
	UnrealizedPnL    float64 `json:"unrealized_pnl"`
	UnrealizedPnLPct float64 `json:"unrealized_pnl_pct"`
	PeakPnLPct       float64 `json:"peak_pnl_pct"` // 历史峰值收益百分比
	LiquidationPrice float64 `json:"liquidation_price"`
	MarginUsed       float64 `json:"margin_used"`
	UpdateTime       int64   `json:"update_time"` // 仓位更新时间戳（毫秒）
}

// AccountInfo 账户信息
type AccountInfo struct {
	TotalEquity      float64 `json:"total_equity"`      // 账户净值
	AvailableBalance float64 `json:"available_balance"` // 可用余额
	UnrealizedPnL    float64 `json:"unrealized_pnl"`    // 未实现盈亏
	TotalPnL         float64 `json:"total_pnl"`         // 总盈亏
	TotalPnLPct      float64 `json:"total_pnl_pct"`     // 总盈亏百分比
	MarginUsed       float64 `json:"margin_used"`       // 已用保证金
	MarginUsedPct    float64 `json:"margin_used_pct"`   // 保证金使用率
	PositionCount    int     `json:"position_count"`    // 仓位数量
}

// CandidateCoin 候选币种（来自币池）
type CandidateCoin struct {
	Symbol  string   `json:"symbol"`
	Sources []string `json:"sources"` // 来源："static"、"hyper_all"、"hyper_main"、"hyper_rank"
}

// TradingStats 交易统计（供 AI 输入）
type TradingStats struct {
	TotalTrades    int     `json:"total_trades"`     // 交易总数（已平仓）
	WinRate        float64 `json:"win_rate"`         // 胜率（%）
	ProfitFactor   float64 `json:"profit_factor"`    // 盈利因子
	SharpeRatio    float64 `json:"sharpe_ratio"`     // 夏普比率
	TotalPnL       float64 `json:"total_pnl"`        // 总盈亏
	AvgWin         float64 `json:"avg_win"`          // 平均盈利
	AvgLoss        float64 `json:"avg_loss"`         // 平均亏损
	MaxDrawdownPct float64 `json:"max_drawdown_pct"` // 最大回撤（%）
}

// RecentOrder 最近完成的订单（供 AI 输入）
type RecentOrder struct {
	Symbol       string  `json:"symbol"`        // 交易对
	Side         string  `json:"side"`          // long/short
	EntryPrice   float64 `json:"entry_price"`   // 入场价
	ExitPrice    float64 `json:"exit_price"`    // 平仓价
	RealizedPnL  float64 `json:"realized_pnl"`  // 已实现盈亏
	PnLPct       float64 `json:"pnl_pct"`       // 盈亏百分比
	EntryTime    string  `json:"entry_time"`    // 入场时间
	ExitTime     string  `json:"exit_time"`     // 平仓时间
	HoldDuration string  `json:"hold_duration"` // 持仓时长，例如 "2h30m"
}

// Context 交易上下文（传给 AI 的完整信息）
type Context struct {
	CurrentTime     string                             `json:"current_time"`
	RuntimeMinutes  int                                `json:"runtime_minutes"`
	CallCount       int                                `json:"call_count"`
	Account         AccountInfo                        `json:"account"`
	Positions       []PositionInfo                     `json:"positions"`
	CandidateCoins  []CandidateCoin                    `json:"candidate_coins"`
	PromptVariant   string                             `json:"prompt_variant,omitempty"`
	TradingStats    *TradingStats                      `json:"trading_stats,omitempty"`
	RecentOrders    []RecentOrder                      `json:"recent_orders,omitempty"`
	MarketDataMap   map[string]*market.Data            `json:"-"`
	MultiTFMarket   map[string]map[string]*market.Data `json:"-"`
	BTCETHLeverage  int                                `json:"-"`
	AltcoinLeverage int                                `json:"-"`
	Timeframes      []string                           `json:"-"`
}

// Decision AI 交易决策
type Decision struct {
	Preflight risk.Trace `json:"-"` // 仅由本地预检生成，禁止从 AI 响应反序列化。
	Symbol    string     `json:"symbol"`
	Action    string     `json:"action"` // 标准动作："open_long"、"open_short"、"close_long"、"close_short"、"hold"、"wait"
	// 网格动作："place_buy_limit"、"place_sell_limit"、"cancel_order"、"cancel_all_orders"、"pause_grid"、"resume_grid"、"adjust_grid"

	// 开仓参数
	Leverage        int     `json:"leverage,omitempty"`
	PositionSizeUSD float64 `json:"position_size_usd,omitempty"`
	StopLoss        float64 `json:"stop_loss,omitempty"`
	TakeProfit      float64 `json:"take_profit,omitempty"`

	// 网格交易参数
	Price      float64 `json:"price,omitempty"`       // 限价单价格（用于网格）
	Quantity   float64 `json:"quantity,omitempty"`    // 订单数量（用于网格）
	LevelIndex int     `json:"level_index,omitempty"` // 网格层级索引
	OrderID    string  `json:"order_id,omitempty"`    // 订单 ID（用于撤单）

	// 通用参数
	Confidence int     `json:"confidence,omitempty"` // 置信度（0-100）
	RiskUSD    float64 `json:"risk_usd,omitempty"`   // 最大 USD 风险
	Reasoning  string  `json:"reasoning"`
}

// FullDecision AI 的完整决策（包括思维链）
type FullDecision struct {
	SystemPrompt string     `json:"system_prompt"`
	UserPrompt   string     `json:"user_prompt"`
	CoTTrace     string     `json:"cot_trace"`
	Decisions    []Decision `json:"decisions"`
	// Proposals 是由 Decisions 派生并经校验的可执行形式。
	// 扁平 DTO 仍保留用于提示词、审计载荷和网格策略。
	Proposals           []tradingdomain.Proposal `json:"-"`
	RawResponse         string                   `json:"raw_response"`
	Timestamp           time.Time                `json:"timestamp"`
	AIRequestDurationMs int64                    `json:"ai_request_duration_ms,omitempty"`
}

// ============================================================================
// StrategyEngine —— 核心策略执行引擎
// ============================================================================

// StrategyEngine 策略执行引擎
type StrategyEngine struct {
	config *strategyDomain.StrategyConfig
	// marketDataFetcher 可选行情取数器注入点（负载/单元测试用）；
	// nil 时回退 market.GetWithTimeframesContext（生产默认）。
	marketDataFetcher MarketDataFetcher
	// coinUniverse 候选币种发现端口；nil 时使用包级默认实现
	// （由 main 装配层通过 SetDefaultCoinUniverse 注入）。
	coinUniverse strategyDomain.CoinUniverse
}

// MarketDataFetcher 拉取单币种的多周期行情快照。
// 签名与 market.GetWithTimeframesContext 一致，便于替换外部行情源。
type MarketDataFetcher func(ctx context.Context, symbol string, timeframes []string, primaryTimeframe string, count int) (*market.Data, error)

// defaultCoinUniverse 是包级默认的候选币种发现实现，由装配层设置。
var defaultCoinUniverse strategyDomain.CoinUniverse

// SetDefaultCoinUniverse 安装默认候选币种发现实现（由 main/装配层调用；
// 传 nil 取消）。hyper_all / hyper_main / hyper_rank 币种源依赖它。
func SetDefaultCoinUniverse(u strategyDomain.CoinUniverse) {
	defaultCoinUniverse = u
}

// NewStrategyEngine 创建策略执行引擎。
func NewStrategyEngine(config *strategyDomain.StrategyConfig) *StrategyEngine {
	return &StrategyEngine{config: config}
}

// SetCoinUniverse 为当前引擎注入候选币种发现实现（优先于包级默认）。
func (e *StrategyEngine) SetCoinUniverse(u strategyDomain.CoinUniverse) {
	if e == nil {
		return
	}
	e.coinUniverse = u
}

// getCoinUniverse 返回生效的候选币种发现实现：引擎注入优先，其次包级默认。
func (e *StrategyEngine) getCoinUniverse() (strategyDomain.CoinUniverse, error) {
	if e != nil && e.coinUniverse != nil {
		return e.coinUniverse, nil
	}
	if defaultCoinUniverse != nil {
		return defaultCoinUniverse, nil
	}
	return nil, fmt.Errorf("coin universe provider is not configured (hyper_* coin sources require SetDefaultCoinUniverse or StrategyEngine.SetCoinUniverse)")
}

// SetMarketDataFetcher 注入行情取数器；传 nil 恢复默认的
// market.GetWithTimeframesContext。用于负载测试隔离外部行情依赖。
// 须在并发使用同一引擎之前调用（无内部锁）。
func (e *StrategyEngine) SetMarketDataFetcher(fn MarketDataFetcher) {
	if e == nil {
		return
	}
	e.marketDataFetcher = fn
}

// getMarketDataWithTimeframes 走注入的取数器；未注入时回退真实行情源。
func (e *StrategyEngine) getMarketDataWithTimeframes(ctx context.Context, symbol string, timeframes []string, primaryTimeframe string, count int) (*market.Data, error) {
	if e != nil && e.marketDataFetcher != nil {
		return e.marketDataFetcher(ctx, symbol, timeframes, primaryTimeframe, count)
	}
	return market.GetWithTimeframesContext(ctx, symbol, timeframes, primaryTimeframe, count)
}

func (e *StrategyEngine) usesHyperliquidNativeUniverse() bool {
	if e == nil || e.config == nil {
		return false
	}
	source := e.config.CoinSource
	if source.SourceType == "hyper_all" || source.SourceType == "hyper_main" || source.SourceType == "hyper_rank" || source.UseHyperAll || source.UseHyperMain {
		return true
	}
	return slices.ContainsFunc(source.StaticCoins, market.IsXyzDexAsset)
}

// GetRiskControlConfig 获取风控配置
func (e *StrategyEngine) GetRiskControlConfig() strategyDomain.RiskControlConfig {
	return e.config.RiskControl
}

// GetLanguage 返回配置中的语言，否则回退到自动检测
func (e *StrategyEngine) GetLanguage() Language {
	switch e.config.Language {
	case "zh":
		return LangChinese
	case "en":
		return LangEnglish
	default:
		// 为向后兼容，回退到根据提示词内容自动检测
		return detectLanguage(e.config.PromptSections.RoleDefinition)
	}
}

// GetConfig 获取完整策略配置
func (e *StrategyEngine) GetConfig() *strategyDomain.StrategyConfig {
	return e.config
}

// ============================================================================
// 候选币种
// ============================================================================

// GetCandidateCoins 根据策略配置获取候选币种
func (e *StrategyEngine) GetCandidateCoins() ([]CandidateCoin, error) {
	return e.GetCandidateCoinsContext(context.Background())
}

// GetCandidateCoinsContext 在候选币种远程发现期间传播调用方取消信号。
func (e *StrategyEngine) GetCandidateCoinsContext(ctx context.Context) ([]CandidateCoin, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	var candidates []CandidateCoin
	symbolSources := make(map[string][]string)

	coinSource := e.config.CoinSource

	switch coinSource.SourceType {
	case "static":
		for _, symbol := range coinSource.StaticCoins {
			symbol = market.Normalize(symbol)
			candidates = append(candidates, CandidateCoin{
				Symbol:  symbol,
				Sources: []string{"static"},
			})
		}

		return e.filterExcludedCoins(candidates), nil

	case "hyper_all":
		// 所有 Hyperliquid 永续合约币种
		if !coinSource.UseHyperAll {
			logger.Infof("⚠️  source_type 为 'hyper_all'，但 use_hyper_all 为 false，回退到静态币种")
			for _, symbol := range coinSource.StaticCoins {
				symbol = market.Normalize(symbol)
				candidates = append(candidates, CandidateCoin{
					Symbol:  symbol,
					Sources: []string{"static"},
				})
			}
			return e.filterExcludedCoins(candidates), nil
		}
		coins, err := e.getHyperAllCoinsContext(ctx)
		if err != nil {
			return nil, err
		}
		return e.filterExcludedCoins(coins), nil

	case "hyper_main":
		// 按 24 小时成交量排名的前 N 个 Hyperliquid 币种
		if !coinSource.UseHyperMain {
			logger.Infof("⚠️  source_type 为 'hyper_main'，但 use_hyper_main 为 false，回退到静态币种")
			for _, symbol := range coinSource.StaticCoins {
				symbol = market.Normalize(symbol)
				candidates = append(candidates, CandidateCoin{
					Symbol:  symbol,
					Sources: []string{"static"},
				})
			}
			return e.filterExcludedCoins(candidates), nil
		}
		coins, err := e.getHyperMainCoinsContext(ctx, coinSource.HyperMainLimit)
		if err != nil {
			return nil, err
		}
		return e.filterExcludedCoins(coins), nil

	case "hyper_rank":
		coins, err := e.getHyperRankCoinsContext(ctx, coinSource.HyperRankCategory, coinSource.HyperRankDirection, coinSource.HyperRankLimit)
		if err != nil {
			return nil, err
		}
		return e.filterExcludedCoins(coins), nil

	case "mixed":
		if coinSource.UseHyperAll {
			hyperCoins, err := e.getHyperAllCoinsContext(ctx)
			if err != nil {
				logger.Infof("⚠️  获取 Hyperliquid All 币种失败：%v", err)
			} else {
				for _, coin := range hyperCoins {
					symbolSources[coin.Symbol] = append(symbolSources[coin.Symbol], "hyper_all")
				}
			}
		}

		if coinSource.UseHyperMain {
			hyperMainCoins, err := e.getHyperMainCoinsContext(ctx, coinSource.HyperMainLimit)
			if err != nil {
				logger.Infof("⚠️  获取 Hyperliquid Main 币种失败：%v", err)
			} else {
				for _, coin := range hyperMainCoins {
					symbolSources[coin.Symbol] = append(symbolSources[coin.Symbol], "hyper_main")
				}
			}
		}

		for _, symbol := range coinSource.StaticCoins {
			symbol = market.Normalize(symbol)
			if _, exists := symbolSources[symbol]; !exists {
				symbolSources[symbol] = []string{"static"}
			} else {
				symbolSources[symbol] = append(symbolSources[symbol], "static")
			}
		}

		for symbol, sources := range symbolSources {
			candidates = append(candidates, CandidateCoin{
				Symbol:  symbol,
				Sources: sources,
			})
		}
		return e.filterExcludedCoins(candidates), nil

	default:
		return nil, fmt.Errorf("unknown coin source type: %s", coinSource.SourceType)
	}
}

// filterExcludedCoins 从候选列表中移除被排除的币种
func (e *StrategyEngine) filterExcludedCoins(candidates []CandidateCoin) []CandidateCoin {
	if len(e.config.CoinSource.ExcludedCoins) == 0 {
		return candidates
	}

	// 构建排除集合以实现 O(1) 查找
	excluded := make(map[string]bool)
	for _, coin := range e.config.CoinSource.ExcludedCoins {
		normalized := market.Normalize(coin)
		excluded[normalized] = true
	}

	// 过滤掉被排除的币种
	filtered := make([]CandidateCoin, 0, len(candidates))
	for _, c := range candidates {
		if !excluded[c.Symbol] {
			filtered = append(filtered, c)
		} else {
			logger.Infof("🚫 已排除币种：%s", c.Symbol)
		}
	}

	return filtered
}

// getHyperAllCoins 返回所有可用的 Hyperliquid 永续合约币种
func (e *StrategyEngine) getHyperAllCoins() ([]CandidateCoin, error) {
	return e.getHyperAllCoinsContext(context.Background())
}

func (e *StrategyEngine) getHyperAllCoinsContext(ctx context.Context) ([]CandidateCoin, error) {
	universe, err := e.getCoinUniverse()
	if err != nil {
		return nil, err
	}
	symbols, err := universe.AllSymbols(ctx)
	if err != nil {
		return nil, err
	}

	var candidates []CandidateCoin
	for _, symbol := range symbols {
		// 为兼容添加 USDT 后缀
		normalizedSymbol := market.Normalize(symbol + "USDT")
		candidates = append(candidates, CandidateCoin{
			Symbol:  normalizedSymbol,
			Sources: []string{"hyper_all"},
		})
	}
	logger.Infof("✅ 已加载 %d 个 Hyperliquid 币种（hyper_all）", len(candidates))
	return candidates, nil
}

// getHyperMainCoins 返回 24 小时成交量前 N 的 Hyperliquid 币种
func (e *StrategyEngine) getHyperMainCoins(limit int) ([]CandidateCoin, error) {
	return e.getHyperMainCoinsContext(context.Background(), limit)
}

func (e *StrategyEngine) getHyperMainCoinsContext(ctx context.Context, limit int) ([]CandidateCoin, error) {
	if limit <= 0 {
		limit = 20
	}

	universe, err := e.getCoinUniverse()
	if err != nil {
		return nil, err
	}
	symbols, err := universe.MainSymbols(ctx, limit)
	if err != nil {
		return nil, err
	}

	var candidates []CandidateCoin
	for _, symbol := range symbols {
		// 为兼容添加 USDT 后缀
		normalizedSymbol := market.Normalize(symbol + "USDT")
		candidates = append(candidates, CandidateCoin{
			Symbol:  normalizedSymbol,
			Sources: []string{"hyper_main"},
		})
	}
	logger.Infof("✅ 已按 24 小时成交量加载 %d 个 Hyperliquid 主流币种（hyper_main）", len(candidates))
	return candidates, nil
}

func clampHyperRankLimit(limit int) int {
	if limit <= 0 {
		return 5
	}
	if limit > 10 {
		return 10
	}
	return limit
}

func (e *StrategyEngine) getHyperRankCoins(category, direction string, limit int) ([]CandidateCoin, error) {
	return e.getHyperRankCoinsContext(context.Background(), category, direction, limit)
}

func (e *StrategyEngine) getHyperRankCoinsContext(ctx context.Context, category, direction string, limit int) ([]CandidateCoin, error) {
	category = strings.ToLower(strings.TrimSpace(category))
	if category == "" {
		category = "stock"
	}
	direction = strings.ToLower(strings.TrimSpace(direction))
	if direction == "" {
		direction = "gainers"
	}
	limit = clampHyperRankLimit(limit)

	universe, err := e.getCoinUniverse()
	if err != nil {
		return nil, err
	}
	listings, err := universe.Listings(ctx, category)
	if err != nil {
		return nil, err
	}

	// 排名逻辑保持在内核：按方向（涨幅/跌幅/成交额）排序后取前 limit。
	sort.SliceStable(listings, func(i, j int) bool {
		switch direction {
		case "losers":
			return listings[i].Change24hPct < listings[j].Change24hPct
		case "volume":
			return listings[i].Volume24h > listings[j].Volume24h
		default:
			return listings[i].Change24hPct > listings[j].Change24hPct
		}
	})

	if len(listings) > limit {
		listings = listings[:limit]
	}
	candidates := make([]CandidateCoin, 0, len(listings))
	source := fmt.Sprintf("hyper_rank_%s_%s", category, direction)
	for _, item := range listings {
		candidates = append(candidates, CandidateCoin{
			Symbol:  market.Normalize(item.Symbol),
			Sources: []string{source},
		})
	}
	logger.Infof("✅ 已加载 %d 个 Hyperliquid 排名币种（%s/%s，上限 %d）", len(candidates), category, direction, limit)
	return candidates, nil
}

// ============================================================================
// 外部数据
// ============================================================================

// FetchMarketData 根据策略配置获取市场数据。
// 若注入了 MarketDataFetcher（负载/单测），则经注入实现取数；否则回退真实行情源。
func (e *StrategyEngine) FetchMarketData(symbol string) (*market.Data, error) {
	if e != nil && e.marketDataFetcher != nil {
		return e.marketDataFetcher(context.Background(), symbol, []string{"3m", "4h"}, "3m", 100)
	}
	return market.Get(symbol)
}

// FetchExternalData 获取外部数据源
func (e *StrategyEngine) FetchExternalData() (map[string]any, error) {
	externalData := make(map[string]any)

	for _, source := range e.config.Indicators.ExternalDataSources {
		data, err := e.fetchSingleExternalSource(source)
		if err != nil {
			logger.Infof("⚠️  获取外部数据源 [%s] 失败：%v", source.Name, err)
			continue
		}
		externalData[source.Name] = data
	}

	return externalData, nil
}

func (e *StrategyEngine) fetchSingleExternalSource(source strategyDomain.ExternalDataSource) (any, error) {
	// SSRF 防护：请求前校验 URL
	if err := security.ValidateURL(source.URL); err != nil {
		return nil, fmt.Errorf("external source URL validation failed: %w", err)
	}

	timeout := time.Duration(source.RefreshSecs) * time.Second
	if timeout == 0 {
		timeout = 30 * time.Second
	}

	// 使用 SSRF 安全 HTTP 客户端
	client := security.SafeHTTPClient(timeout)

	req, err := http.NewRequest(source.Method, source.URL, nil)
	if err != nil {
		return nil, err
	}

	for k, v := range source.Headers {
		req.Header.Set(k, v)
	}

	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, err
	}

	var result any
	if err := json.Unmarshal(body, &result); err != nil {
		return nil, err
	}

	if source.DataPath != "" {
		result = extractJSONPath(result, source.DataPath)
	}

	return result, nil
}

func extractJSONPath(data any, path string) any {
	parts := strings.Split(path, ".")
	current := data

	for _, part := range parts {
		if m, ok := current.(map[string]any); ok {
			current = m[part]
		} else {
			return nil
		}
	}

	return current
}

// ============================================================================
// 辅助函数
// ============================================================================

// detectLanguage 根据文本内容检测语言
// 文本包含中文字符时返回 LangChinese，否则返回 LangEnglish
func detectLanguage(text string) Language {
	for _, r := range text {
		if r >= 0x4E00 && r <= 0x9FFF {
			return LangChinese
		}
	}
	return LangEnglish
}

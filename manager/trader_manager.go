package manager

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"nofx/logger"
	"nofx/store"
	"nofx/trader"
	"sort"
	"strings"
	"sync"
	"time"
)

func traderLogTag(traderID, traderName string) string {
	if traderName != "" {
		return fmt.Sprintf("[trader_id=%s trader_name=%s]", traderID, traderName)
	}
	return fmt.Sprintf("[trader_id=%s]", traderID)
}

// ComparisonTrader 交易员对比条目。
type ComparisonTrader struct {
	TraderID      string  `json:"trader_id"`
	TraderName    string  `json:"trader_name"`
	AIModel       string  `json:"ai_model"`
	Exchange      string  `json:"exchange"`
	TotalEquity   float64 `json:"total_equity"`
	TotalPnL      float64 `json:"total_pnl"`
	TotalPnLPct   float64 `json:"total_pnl_pct"`
	PositionCount int     `json:"position_count"`
	MarginUsedPct float64 `json:"margin_used_pct"`
	CallCount     int     `json:"call_count"`
	IsRunning     bool    `json:"is_running"`
}

// ComparisonResponse 交易员对比响应。
type ComparisonResponse struct {
	Traders []ComparisonTrader `json:"traders"`
	Count   int                `json:"count"`
}

// CompetitionTrader 竞赛/排行条目。
type CompetitionTrader struct {
	TraderID             string  `json:"trader_id"`
	TraderName           string  `json:"trader_name"`
	AIModel              string  `json:"ai_model"`
	Exchange             string  `json:"exchange"`
	TotalEquity          float64 `json:"total_equity"`
	TotalPnL             float64 `json:"total_pnl"`
	TotalPnLPct          float64 `json:"total_pnl_pct"`
	PositionCount        int     `json:"position_count"`
	MarginUsedPct        float64 `json:"margin_used_pct"`
	IsRunning            bool    `json:"is_running"`
	SystemPromptTemplate string  `json:"system_prompt_template"`
	Error                string  `json:"error,omitempty"`
}

// CompetitionResponse 竞赛响应。
type CompetitionResponse struct {
	Traders    []CompetitionTrader `json:"traders"`
	Count      int                 `json:"count"`
	TotalCount int                 `json:"total_count,omitempty"`
}

// TopTradersResponse 前五名交易员响应。
type TopTradersResponse struct {
	Traders []CompetitionTrader `json:"traders"`
	Count   int                 `json:"count"`
}

// CompetitionCache 竞赛数据缓存
type CompetitionCache struct {
	data      CompetitionResponse
	valid     bool
	timestamp time.Time
	mu        sync.RWMutex
}

// TraderManager 管理多个交易员实例
type TraderManager struct {
	traders          map[string]*trader.AutoTrader // 键：交易员 ID
	loadErrors       map[string]error              // 键：交易员 ID，值为最近一次加载错误
	competitionCache *CompetitionCache
	mu               sync.RWMutex
}

// NewTraderManager 创建交易员管理器
func NewTraderManager() *TraderManager {
	return &TraderManager{
		traders:          make(map[string]*trader.AutoTrader),
		loadErrors:       make(map[string]error),
		competitionCache: &CompetitionCache{},
	}
}

// GetLoadError 返回交易员最近一次加载错误
func (tm *TraderManager) GetLoadError(traderID string) error {
	tm.mu.RLock()
	defer tm.mu.RUnlock()
	return tm.loadErrors[traderID]
}

// GetTrader 按 ID 获取交易员
func (tm *TraderManager) GetTrader(id string) (*trader.AutoTrader, error) {
	tm.mu.RLock()
	defer tm.mu.RUnlock()

	t, exists := tm.traders[id]
	if !exists {
		return nil, fmt.Errorf("trader ID '%s' does not exist", id)
	}
	return t, nil
}

// GetAllTraders 获取所有交易员
func (tm *TraderManager) GetAllTraders() map[string]*trader.AutoTrader {
	tm.mu.RLock()
	defer tm.mu.RUnlock()

	result := make(map[string]*trader.AutoTrader)
	maps.Copy(result, tm.traders)
	return result
}

// GetTraderIDs 获取所有交易员 ID
func (tm *TraderManager) GetTraderIDs() []string {
	tm.mu.RLock()
	defer tm.mu.RUnlock()

	ids := make([]string, 0, len(tm.traders))
	for id := range tm.traders {
		ids = append(ids, id)
	}
	return ids
}

// StartAll 启动所有交易员
func (tm *TraderManager) StartAll() {
	tm.mu.RLock()
	defer tm.mu.RUnlock()

	logger.Info("🚀 正在启动所有交易员...")
	for id, t := range tm.traders {
		logger.Infof("%s ▶️ 正在启动交易员运行时", traderLogTag(id, t.GetName()))
		if err := t.Start(context.Background()); err != nil {
			logger.Warnf("%s 启动失败：%v", traderLogTag(id, t.GetName()), err)
		}
	}
}

// StopAll 停止所有交易员
func (tm *TraderManager) StopAll() {
	tm.mu.RLock()
	defer tm.mu.RUnlock()

	logger.Info("⏹  正在停止所有交易员...")
	for _, t := range tm.traders {
		t.Stop()
	}
}

// AutoStartRunningTraders 自动启动数据库中标记为运行中的交易员
func (tm *TraderManager) AutoStartRunningTraders(st *store.Store) {
	// 获取所有交易员配置（单次查询）
	traderList, err := st.Trader().ListAll()
	if err != nil {
		logger.Infof("⚠️ 获取交易员列表失败：%v", err)
		return
	}

	// 构建运行中交易员 ID 集合
	runningTraderIDs := make(map[string]bool)
	for _, traderCfg := range traderList {
		if traderCfg.IsRunning {
			runningTraderIDs[traderCfg.ID] = true
		}
	}

	if len(runningTraderIDs) == 0 {
		logger.Info("📋 没有需要自动恢复的交易员")
		return
	}

	tm.mu.RLock()
	defer tm.mu.RUnlock()

	startedCount := 0
	for id, t := range tm.traders {
		if runningTraderIDs[id] {
			logger.Infof("%s ▶️ 正在自动恢复交易员运行时", traderLogTag(id, t.GetName()))
			if err := t.Start(context.Background()); err != nil {
				logger.Warnf("%s 启动失败：%v", traderLogTag(id, t.GetName()), err)
			}
			startedCount++
		}
	}

	if startedCount > 0 {
		logger.Infof("✓ 已自动恢复 %d 个交易员", startedCount)
	}
}

// GetComparisonData 获取对比数据。
func (tm *TraderManager) GetComparisonData() (ComparisonResponse, error) {
	tm.mu.RLock()
	defer tm.mu.RUnlock()

	response := ComparisonResponse{Traders: make([]ComparisonTrader, 0, len(tm.traders))}

	for _, t := range tm.traders {
		account, err := t.GetAccountInfo()
		if err != nil {
			continue
		}

		status := t.GetStatus()

		response.Traders = append(response.Traders, ComparisonTrader{
			TraderID: t.GetID(), TraderName: t.GetName(), AIModel: t.GetAIModel(), Exchange: t.GetExchange(),
			TotalEquity: account.TotalEquity, TotalPnL: account.TotalPnL, TotalPnLPct: account.TotalPnLPct,
			PositionCount: account.PositionCount, MarginUsedPct: account.MarginUsedPct,
			CallCount: status.CallCount, IsRunning: status.IsRunning,
		})
	}

	response.Count = len(response.Traders)
	return response, nil
}

// GetCompetitionData 获取竞赛数据（全平台所有交易员）。
func (tm *TraderManager) GetCompetitionData() (CompetitionResponse, error) {
	// 检查缓存是否有效（30 秒内）
	tm.competitionCache.mu.RLock()
	if tm.competitionCache.valid && time.Since(tm.competitionCache.timestamp) < 30*time.Second {
		cachedData := tm.competitionCache.data
		cachedData.Traders = append([]CompetitionTrader(nil), tm.competitionCache.data.Traders...)
		tm.competitionCache.mu.RUnlock()
		logger.Infof("📋 返回竞赛数据缓存（缓存年龄：%.1f 秒）", time.Since(tm.competitionCache.timestamp).Seconds())
		return cachedData, nil
	}
	tm.competitionCache.mu.RUnlock()

	tm.mu.RLock()

	// 获取所有交易员列表（仅 ShowInCompetition = true 的交易员）
	allTraders := make([]*trader.AutoTrader, 0, len(tm.traders))
	for id, t := range tm.traders {
		if t.GetShowInCompetition() {
			allTraders = append(allTraders, t)
			logger.Infof("📋 竞赛数据包含交易员：%s（%s）", t.GetName(), id)
		} else {
			logger.Infof("📋 竞赛数据排除交易员（已隐藏）：%s（%s）", t.GetName(), id)
		}
	}
	tm.mu.RUnlock()

	logger.Infof("🔄 正在刷新竞赛数据，交易员数量：%d", len(allTraders))

	// 并发获取交易员数据
	traders := tm.getConcurrentTraderData(allTraders)

	// 按收益率降序排序
	sort.Slice(traders, func(i, j int) bool {
		return traders[i].TotalPnLPct > traders[j].TotalPnLPct
	})

	// 限制为前 50 名
	totalCount := len(traders)
	limit := 50
	if len(traders) > limit {
		traders = traders[:limit]
	}

	comparison := CompetitionResponse{
		Traders: traders, Count: len(traders), TotalCount: totalCount,
	}

	// 更新缓存
	tm.competitionCache.mu.Lock()
	tm.competitionCache.data = comparison
	tm.competitionCache.valid = true
	tm.competitionCache.timestamp = time.Now()
	tm.competitionCache.mu.Unlock()

	return comparison, nil
}

// getConcurrentTraderData 并发获取多个交易员的数据。
func (tm *TraderManager) getConcurrentTraderData(traders []*trader.AutoTrader) []CompetitionTrader {
	type traderResult struct {
		index int
		data  CompetitionTrader
	}

	// 创建结果通道
	resultChan := make(chan traderResult, len(traders))

	// 并发获取每个交易员的数据
	for i, t := range traders {
		go func(index int, trader *trader.AutoTrader) {
			// 为单个交易员设置 10 秒超时（为提升 DEX 可靠性，从 3 秒增加）
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()

			status := trader.GetStatus()
			account, accountErr := trader.GetAccountInfoContext(ctx)
			var traderData CompetitionTrader
			switch {
			case accountErr == nil:
				traderData = CompetitionTrader{
					TraderID: trader.GetID(), TraderName: trader.GetName(), AIModel: trader.GetAIModel(), Exchange: trader.GetExchange(),
					TotalEquity: account.TotalEquity, TotalPnL: account.TotalPnL, TotalPnLPct: account.TotalPnLPct,
					PositionCount: account.PositionCount, MarginUsedPct: account.MarginUsedPct,
					IsRunning: status.IsRunning, SystemPromptTemplate: trader.GetSystemPromptTemplate(),
				}
			case errors.Is(accountErr, context.DeadlineExceeded):
				logger.Infof("⏰ 获取交易员 %s（%s/%s）的账户信息超时（10 秒）", trader.GetName(), trader.GetID(), trader.GetExchange())
				traderData = CompetitionTrader{
					TraderID: trader.GetID(), TraderName: trader.GetName(), AIModel: trader.GetAIModel(), Exchange: trader.GetExchange(),
					IsRunning: status.IsRunning, SystemPromptTemplate: trader.GetSystemPromptTemplate(), Error: "Request timeout",
				}
			default:
				// 获取账户信息失败
				logger.Infof("⚠️ 获取交易员 %s（%s/%s）的账户信息失败：%v", trader.GetName(), trader.GetID(), trader.GetExchange(), accountErr)
				traderData = CompetitionTrader{
					TraderID: trader.GetID(), TraderName: trader.GetName(), AIModel: trader.GetAIModel(), Exchange: trader.GetExchange(),
					IsRunning: status.IsRunning, SystemPromptTemplate: trader.GetSystemPromptTemplate(), Error: "Failed to get account data",
				}
			}

			resultChan <- traderResult{index: index, data: traderData}
		}(i, t)
	}

	// 收集所有结果
	results := make([]CompetitionTrader, len(traders))
	for range traders {
		result := <-resultChan
		results[result.index] = result.data
	}

	return results
}

// GetTopTradersData 获取前 5 名交易员的数据（用于表现对比）。
func (tm *TraderManager) GetTopTradersData() (TopTradersResponse, error) {
	// 复用竞赛数据缓存，因为前 5 名是从全量数据中筛选的
	competitionData, err := tm.GetCompetitionData()
	if err != nil {
		return TopTradersResponse{}, err
	}

	// 限制为前 5 名
	limit := 5
	topTraders := competitionData.Traders
	if len(topTraders) > limit {
		topTraders = topTraders[:limit]
	}

	return TopTradersResponse{Traders: topTraders, Count: len(topTraders)}, nil
}

// RemoveTrader 从内存中移除交易员（不影响数据库）
// 用于在更新交易员配置时强制重新加载
// 如果交易员正在运行，会先将其停止
func (tm *TraderManager) RemoveTrader(traderID string) {
	tm.mu.Lock()
	defer tm.mu.Unlock()

	if t, exists := tm.traders[traderID]; exists {
		// 如果交易员正在运行则停止它（确保 goroutine 退出）
		status := t.GetStatus()
		if status.IsRunning {
			logger.Infof("⏹ 正在停止交易员 %s，随后从内存移除...", traderID)
			t.Stop()
		}
		delete(tm.traders, traderID)
		logger.Infof("✓ 交易员 %s 已从内存移除", traderID)
	}
}

func ensureHyperliquidNativeStrategy(traderName, exchangeType string, cfg *store.StrategyConfig) {
	if cfg == nil || strings.ToLower(strings.TrimSpace(exchangeType)) != "hyperliquid" {
		return
	}

	source := strings.ToLower(strings.TrimSpace(cfg.CoinSource.SourceType))
	if source == "hyper_rank" || source == "static" || source == "hyper_all" || source == "hyper_main" {
		return
	}

	logger.Warnf("⚠️ 交易员 %s 在 Hyperliquid 上使用旧式币种来源 %q；强制使用原生股票排名以避免回退到加密货币", traderName, cfg.CoinSource.SourceType)
	cfg.CoinSource.SourceType = "hyper_rank"
	cfg.CoinSource.UseHyperAll = false
	cfg.CoinSource.UseHyperMain = false
	if cfg.CoinSource.HyperRankCategory == "" {
		cfg.CoinSource.HyperRankCategory = "stock"
	}
	if cfg.CoinSource.HyperRankDirection == "" {
		cfg.CoinSource.HyperRankDirection = "gainers"
	}
	if cfg.CoinSource.HyperRankLimit <= 0 {
		cfg.CoinSource.HyperRankLimit = 5
	}
}

// LoadUserTradersFromStore 将指定用户的交易员从存储加载到内存
func (tm *TraderManager) LoadUserTradersFromStore(st *store.Store, userID string) error {
	tm.mu.Lock()
	defer tm.mu.Unlock()

	// 获取指定用户的所有交易员
	traders, err := st.Trader().List(userID)
	if err != nil {
		return fmt.Errorf("failed to get trader list for user %s: %w", userID, err)
	}

	logger.Infof("📋 正在加载用户 %s 的交易员配置：共 %d 个交易员", userID, len(traders))

	// 获取 AI 模型和交易所列表（在循环外只查询一次）
	aiModels, err := st.AIModel().List(userID)
	if err != nil {
		logger.Infof("⚠️ 获取用户 %s 的 AI 模型配置失败：%v", userID, err)
		return fmt.Errorf("failed to get AI model config: %w", err)
	}

	exchanges, err := st.Exchange().List(userID)
	if err != nil {
		logger.Infof("⚠️ 获取用户 %s 的交易所配置失败：%v", userID, err)
		return fmt.Errorf("failed to get exchange config: %w", err)
	}

	// 加载每个交易员的配置
	for _, traderCfg := range traders {
		// 检查该交易员是否已加载
		if _, exists := tm.traders[traderCfg.ID]; exists {
			// 交易员已加载 —— 属于正常情况，无需记录日志
			continue
		}

		// 从已查询的列表中查找 AI 模型配置
		var aiModelCfg *store.AIModel
		for _, model := range aiModels {
			if model.ID == traderCfg.AIModelID {
				aiModelCfg = model
				break
			}
		}
		if aiModelCfg == nil {
			for _, model := range aiModels {
				if model.Provider == traderCfg.AIModelID {
					aiModelCfg = model
					break
				}
			}
		}

		if aiModelCfg == nil {
			logger.Infof("⚠️ AI 模型 %s（交易员 %s）不存在，跳过", traderCfg.AIModelID, traderCfg.Name)
			continue
		}

		if !aiModelCfg.Enabled {
			logger.Infof("⚠️ AI 模型 %s（交易员 %s）未启用，跳过", traderCfg.AIModelID, traderCfg.Name)
			continue
		}

		// 从已查询的列表中查找交易所配置
		var exchangeCfg *store.Exchange
		for _, exchange := range exchanges {
			if exchange.ID == traderCfg.ExchangeID {
				exchangeCfg = exchange
				break
			}
		}

		if exchangeCfg == nil {
			logger.Infof("⚠️ 交易所 %s（交易员 %s）不存在，跳过", traderCfg.ExchangeID, traderCfg.Name)
			continue
		}

		if !exchangeCfg.Enabled {
			logger.Infof("⚠️ 交易所 %s（交易员 %s）未启用，跳过", traderCfg.ExchangeID, traderCfg.Name)
			continue
		}

		// 使用现有方法加载交易员
		logger.Infof("📦 正在加载交易员 %s（AI 模型：%s，交易所：%s/%s，策略 ID：%s）", traderCfg.Name, aiModelCfg.Provider, exchangeCfg.ExchangeType, exchangeCfg.AccountName, traderCfg.StrategyID)
		err = tm.addTraderFromStore(traderCfg, aiModelCfg, exchangeCfg, st)
		if err != nil {
			logger.Warnf("%s 加载交易员失败：%v", traderLogTag(traderCfg.ID, traderCfg.Name), err)
			// 保存错误以供后续获取
			tm.loadErrors[traderCfg.ID] = err
		} else {
			// 成功时清除此前的错误
			delete(tm.loadErrors, traderCfg.ID)
		}
	}

	return nil
}

// LoadTradersFromStore 将所有交易员从存储加载到内存（新 API）
func (tm *TraderManager) LoadTradersFromStore(st *store.Store) error {
	tm.mu.Lock()
	defer tm.mu.Unlock()

	// 获取所有用户
	userIDs, err := st.User().GetAllIDs()
	if err != nil {
		return fmt.Errorf("failed to get user list: %w", err)
	}

	logger.Infof("📋 找到 %d 个用户，正在加载所有交易员配置...", len(userIDs))

	var allTraders []*store.Trader
	for _, userID := range userIDs {
		// 获取每个用户的交易员
		traders, err := st.Trader().List(userID)
		if err != nil {
			logger.Infof("⚠️ 获取用户 %s 的交易员失败：%v", userID, err)
			continue
		}
		logger.Infof("📋 用户 %s：%d 个交易员", userID, len(traders))
		allTraders = append(allTraders, traders...)
	}

	logger.Infof("📋 已加载的交易员配置总数：%d", len(allTraders))

	// 获取每个交易员的 AI 模型和交易所配置
	for _, traderCfg := range allTraders {
		// 获取 AI 模型配置
		aiModels, err := st.AIModel().List(traderCfg.UserID)
		if err != nil {
			logger.Infof("⚠️  获取 AI 模型配置失败：%v", err)
			continue
		}

		var aiModelCfg *store.AIModel
		// 优先精确匹配 model.ID
		for _, model := range aiModels {
			if model.ID == traderCfg.AIModelID {
				aiModelCfg = model
				break
			}
		}
		// 如果没有精确匹配，尝试匹配 provider（向后兼容）
		if aiModelCfg == nil {
			for _, model := range aiModels {
				if model.Provider == traderCfg.AIModelID {
					aiModelCfg = model
					logger.Infof("⚠️  交易员 %s 使用旧式 provider 匹配：%s -> %s", traderCfg.Name, traderCfg.AIModelID, model.ID)
					break
				}
			}
		}

		if aiModelCfg == nil {
			logger.Infof("⚠️  AI 模型 %s（交易员 %s）不存在，跳过", traderCfg.AIModelID, traderCfg.Name)
			continue
		}

		if !aiModelCfg.Enabled {
			logger.Infof("⚠️  AI 模型 %s（交易员 %s）未启用，跳过", traderCfg.AIModelID, traderCfg.Name)
			continue
		}

		// 获取交易所配置
		exchanges, err := st.Exchange().List(traderCfg.UserID)
		if err != nil {
			logger.Infof("⚠️  获取交易所配置失败：%v", err)
			continue
		}

		var exchangeCfg *store.Exchange
		for _, exchange := range exchanges {
			if exchange.ID == traderCfg.ExchangeID {
				exchangeCfg = exchange
				break
			}
		}

		if exchangeCfg == nil {
			logger.Infof("⚠️  交易所 %s（交易员 %s）不存在，跳过", traderCfg.ExchangeID, traderCfg.Name)
			continue
		}

		if !exchangeCfg.Enabled {
			logger.Infof("⚠️  交易所 %s（交易员 %s）未启用，跳过", traderCfg.ExchangeID, traderCfg.Name)
			continue
		}

		// 添加到 TraderManager（ai500APIURL/oiTopAPIURL 已从策略配置获得）
		err = tm.addTraderFromStore(traderCfg, aiModelCfg, exchangeCfg, st)
		if err != nil {
			logger.Warnf("%s 添加交易员失败：%v", traderLogTag(traderCfg.ID, traderCfg.Name), err)
			continue
		}
	}

	logger.Infof("✓ 已成功将 %d 个交易员加载到内存", len(tm.traders))
	return nil
}

// addTraderFromStore 内部方法：根据存储配置添加交易员
func (tm *TraderManager) addTraderFromStore(traderCfg *store.Trader, aiModelCfg *store.AIModel, exchangeCfg *store.Exchange, st *store.Store) error {
	if _, exists := tm.traders[traderCfg.ID]; exists {
		return fmt.Errorf("trader ID '%s' already exists", traderCfg.ID)
	}

	// 加载策略配置（必须存在策略）
	var strategyConfig *store.StrategyConfig
	strategyConfigRaw := ""
	if traderCfg.StrategyID != "" {
		strategy, err := st.Strategy().Get(traderCfg.UserID, traderCfg.StrategyID)
		if err != nil {
			return fmt.Errorf("failed to load strategy %s for trader %s: %w", traderCfg.StrategyID, traderCfg.Name, err)
		}
		strategyConfigRaw = strategy.Config
		// 解析 JSON 配置
		strategyConfig, err = strategy.ParseConfig()
		if err != nil {
			return fmt.Errorf("failed to parse strategy config for trader %s: %w", traderCfg.Name, err)
		}
		strategyConfig.ClampLimits()
		logger.Infof("✓ 交易员 %s 已加载策略配置：%s（maxPos=%d，posRatio=%.1f）", traderCfg.Name, strategy.Name, strategyConfig.RiskControl.MaxPositions, strategyConfig.RiskControl.AltcoinMaxPositionValueRatio)
		ensureHyperliquidNativeStrategy(traderCfg.Name, exchangeCfg.ExchangeType, strategyConfig)
	} else {
		return fmt.Errorf("trader %s has no strategy configured", traderCfg.Name)
	}

	// 构建 AutoTraderConfig（ai500APIURL/oiTopAPIURL 从策略配置获得，供 StrategyEngine 使用）
	traderConfig := trader.AutoTraderConfig{
		ID:                    traderCfg.ID,
		Name:                  traderCfg.Name,
		StrategyID:            traderCfg.StrategyID,
		AIModel:               aiModelCfg.Provider,
		Exchange:              exchangeCfg.ExchangeType, // 交易所类型：binance/bybit/okx 等
		ExchangeID:            exchangeCfg.ID,           // 交易所账户 UUID（用于多账户）
		BinanceAPIKey:         "",
		BinanceSecretKey:      "",
		HyperliquidPrivateKey: "",
		HyperliquidTestnet:    exchangeCfg.Testnet,
		UseQwen:               aiModelCfg.Provider == "qwen",
		DeepSeekKey:           "",
		QwenKey:               "",
		CustomAPIURL:          aiModelCfg.CustomAPIURL,
		CustomModelName:       aiModelCfg.CustomModelName,
		ScanInterval:          time.Duration(traderCfg.ScanIntervalMinutes) * time.Minute,
		InitialBalance:        traderCfg.InitialBalance,
		IsCrossMargin:         traderCfg.IsCrossMargin,
		ShowInCompetition:     traderCfg.ShowInCompetition,
		StrategyConfig:        strategyConfig,
		StrategyConfigRaw:     strategyConfigRaw,
	}

	logger.Infof("📊 正在加载交易员 %s：ScanIntervalMinutes=%d（来自数据库），ScanInterval=%v",
		traderCfg.Name, traderCfg.ScanIntervalMinutes, traderConfig.ScanInterval)

	// 根据交易所类型设置 API 密钥（将 EncryptedString 转为 string）
	switch exchangeCfg.ExchangeType {
	case "binance":
		traderConfig.BinanceAPIKey = string(exchangeCfg.APIKey)
		traderConfig.BinanceSecretKey = string(exchangeCfg.SecretKey)
	case "bybit":
		traderConfig.BybitAPIKey = string(exchangeCfg.APIKey)
		traderConfig.BybitSecretKey = string(exchangeCfg.SecretKey)
	case "okx":
		traderConfig.OKXAPIKey = string(exchangeCfg.APIKey)
		traderConfig.OKXSecretKey = string(exchangeCfg.SecretKey)
		traderConfig.OKXPassphrase = string(exchangeCfg.Passphrase)
	case "bitget":
		traderConfig.BitgetAPIKey = string(exchangeCfg.APIKey)
		traderConfig.BitgetSecretKey = string(exchangeCfg.SecretKey)
		traderConfig.BitgetPassphrase = string(exchangeCfg.Passphrase)
	case "gate":
		traderConfig.GateAPIKey = string(exchangeCfg.APIKey)
		traderConfig.GateSecretKey = string(exchangeCfg.SecretKey)
	case "kucoin":
		traderConfig.KuCoinAPIKey = string(exchangeCfg.APIKey)
		traderConfig.KuCoinSecretKey = string(exchangeCfg.SecretKey)
		traderConfig.KuCoinPassphrase = string(exchangeCfg.Passphrase)
	case "hyperliquid":
		traderConfig.HyperliquidPrivateKey = string(exchangeCfg.APIKey)
		traderConfig.HyperliquidWalletAddr = exchangeCfg.HyperliquidWalletAddr
		traderConfig.HyperliquidUnifiedAcct = exchangeCfg.HyperliquidUnifiedAcct
	case "aster":
		traderConfig.AsterUser = exchangeCfg.AsterUser
		traderConfig.AsterSigner = exchangeCfg.AsterSigner
		traderConfig.AsterPrivateKey = string(exchangeCfg.AsterPrivateKey)
	case "lighter":
		traderConfig.LighterPrivateKey = string(exchangeCfg.LighterPrivateKey)
		traderConfig.LighterWalletAddr = exchangeCfg.LighterWalletAddr
		traderConfig.LighterAPIKeyPrivateKey = string(exchangeCfg.LighterAPIKeyPrivateKey)
		traderConfig.LighterAPIKeyIndex = exchangeCfg.LighterAPIKeyIndex
		traderConfig.LighterTestnet = exchangeCfg.Testnet
	case "indodax":
		traderConfig.IndodaxAPIKey = string(exchangeCfg.APIKey)
		traderConfig.IndodaxSecretKey = string(exchangeCfg.SecretKey)
		traderConfig.IndodaxTAPI2APIKey = string(exchangeCfg.IndodaxTAPI2APIKey)
		traderConfig.IndodaxTAPI2SecretKey = string(exchangeCfg.IndodaxTAPI2SecretKey)
	}

	// 根据 AI 模型设置 API 密钥（将 EncryptedString 转为 string）
	switch aiModelCfg.Provider {
	case "qwen":
		traderConfig.QwenKey = string(aiModelCfg.APIKey)
	case "deepseek":
		traderConfig.DeepSeekKey = string(aiModelCfg.APIKey)
	default:
		// 对于其他 provider（grok、openai、claude、gemini、kimi 等），使用 CustomAPIKey
		traderConfig.CustomAPIKey = string(aiModelCfg.APIKey)
	}

	// 创建交易员实例
	at, err := trader.NewAutoTrader(traderConfig, st, traderCfg.UserID)
	if err != nil {
		return fmt.Errorf("failed to create trader: %w", err)
	}

	// 设置自定义提示词（如果存在）
	if traderCfg.CustomPrompt != "" {
		at.SetCustomPrompt(traderCfg.CustomPrompt)
		at.SetOverrideBasePrompt(traderCfg.OverrideBasePrompt)
		if traderCfg.OverrideBasePrompt {
			logger.Infof("✓ 已设置自定义交易策略提示词（覆盖基础提示词）")
		} else {
			logger.Infof("✓ 已设置自定义交易策略提示词（补充基础提示词）")
		}
	}

	tm.traders[traderCfg.ID] = at
	logger.Infof("✓ 交易员 '%s'（%s + %s/%s）已加载到内存", traderCfg.Name, aiModelCfg.Provider, exchangeCfg.ExchangeType, exchangeCfg.AccountName)

	// 如果交易员在停机前处于运行状态，则自动启动
	if traderCfg.IsRunning {
		logger.Infof("%s 🔄 正在自动启动交易员（停机前处于运行状态）...", traderLogTag(traderCfg.ID, traderCfg.Name))
		exit, startErr := at.StartWithExit(context.Background())
		if startErr != nil {
			logger.Warnf("%s 自动启动失败：%v", traderLogTag(traderCfg.ID, traderCfg.Name), startErr)
		} else {
			go func(traderID, traderName, userID string) {
				if err := <-exit; err != nil {
					logger.Warnf("%s 交易员因错误停止：%v", traderLogTag(traderID, traderName), err)
					if st != nil {
						_ = st.Trader().UpdateStatus(userID, traderID, false)
					}
				}
			}(traderCfg.ID, traderCfg.Name, traderCfg.UserID)
			logger.Infof("%s ✅ 交易员自动启动成功", traderLogTag(traderCfg.ID, traderCfg.Name))
		}
	}

	return nil
}

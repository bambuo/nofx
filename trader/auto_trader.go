package trader

import (
	"fmt"
	strategyDomain "nofx/domain/strategy"
	tradingdomain "nofx/domain/trading"
	"nofx/kernel"
	"nofx/logger"
	"nofx/mcp"
	_ "nofx/mcp/provider"
	"nofx/store"
	"nofx/trader/aster"
	"nofx/trader/binance"
	"nofx/trader/bitget"
	"nofx/trader/bybit"
	"nofx/trader/gate"
	"nofx/trader/hyperliquid"
	"nofx/trader/indodax"
	"nofx/trader/kucoin"
	"nofx/trader/lighter"
	"nofx/trader/okx"
	"sync"
	"time"
)

func (at *AutoTrader) logTag() string {
	if at == nil {
		return "[trader_id=unknown]"
	}
	if at.name != "" {
		return fmt.Sprintf("[trader_id=%s trader_name=%s]", at.id, at.name)
	}
	return fmt.Sprintf("[trader_id=%s]", at.id)
}

func (at *AutoTrader) logInfof(format string, args ...any) {
	values := append([]any{at.logTag()}, args...)
	logger.Infof("%s "+format, values...)
}

func (at *AutoTrader) logWarnf(format string, args ...any) {
	values := append([]any{at.logTag()}, args...)
	logger.Warnf("%s "+format, values...)
}

func (at *AutoTrader) logErrorf(format string, args ...any) {
	values := append([]any{at.logTag()}, args...)
	logger.Errorf("%s "+format, values...)
}

// AutoTraderConfig 自动交易配置（简化版 —— 所有决策由 AI 做出）
type AutoTraderConfig struct {
	// 交易员标识
	ID         string // 交易员唯一标识（用于日志目录等）
	Name       string // 交易员显示名称
	StrategyID string // 用于刷新实时策略配置的关联策略 ID
	AIModel    string // AI 模型："qwen" 或 "deepseek"

	// 交易平台选择
	Exchange   string // 交易所类型："binance"、"bybit"、"okx"、"bitget"、"gate"、"hyperliquid"、"aster" 或 "lighter"
	ExchangeID string // 交易所账户 UUID（支持多账户）

	// Binance API 配置
	BinanceAPIKey    string
	BinanceSecretKey string

	// Bybit API 配置
	BybitAPIKey    string
	BybitSecretKey string

	// OKX API 配置
	OKXAPIKey     string
	OKXSecretKey  string
	OKXPassphrase string

	// Bitget API 配置
	BitgetAPIKey     string
	BitgetSecretKey  string
	BitgetPassphrase string

	// Gate API 配置
	GateAPIKey    string
	GateSecretKey string

	// KuCoin API 配置
	KuCoinAPIKey     string
	KuCoinSecretKey  string
	KuCoinPassphrase string

	// Indodax API 配置
	IndodaxAPIKey    string
	IndodaxSecretKey string

	// Hyperliquid 配置
	HyperliquidPrivateKey  string
	HyperliquidWalletAddr  string
	HyperliquidTestnet     bool
	HyperliquidUnifiedAcct bool // 统一账户模式：现货 USDC 作为永续合约保证金

	// Aster 配置
	AsterUser       string // Aster 主钱包地址
	AsterSigner     string // Aster API 钱包地址
	AsterPrivateKey string // Aster API 钱包私钥

	// LIGHTER 配置
	LighterWalletAddr       string // LIGHTER 钱包地址（L1 钱包）
	LighterPrivateKey       string // LIGHTER L1 私钥（用于账户识别）
	LighterAPIKeyPrivateKey string // LIGHTER API Key 私钥（40 字节，用于交易签名）
	LighterAPIKeyIndex      int    // LIGHTER API Key 索引（0-255）
	LighterTestnet          bool   // 是否使用测试网

	// AI 配置
	UseQwen     bool
	DeepSeekKey string
	QwenKey     string

	// 自定义 AI API 配置
	CustomAPIURL    string
	CustomAPIKey    string
	CustomModelName string

	// 扫描配置
	ScanInterval time.Duration // 扫描间隔（建议 15 分钟）

	// 账户配置
	InitialBalance float64 // 初始余额（用于盈亏计算，必须手动设置）

	// 风控（仅作为提示，AI 可自主决策）
	MaxDailyLoss    float64       // 每日最大亏损百分比（提示）
	MaxDrawdown     float64       // 最大回撤百分比（提示）
	StopTradingTime time.Duration // 风控触发后的暂停时长

	// 持仓模式
	IsCrossMargin bool // true=全仓保证金模式，false=逐仓保证金模式

	// 竞赛可见性
	ShowInCompetition bool // 是否在竞赛页面展示

	// 策略配置（使用完整策略配置）
	StrategyConfig    *store.StrategyConfig // 策略配置（包含币种来源、指标、风控、提示词等）
	StrategyConfigRaw string                // 来自数据库的原始策略配置 JSON，用于检测实时编辑
}

// AutoTrader 自动交易员
type AutoTrader struct {
	id                    string // 交易员唯一标识
	name                  string // 交易员显示名称
	aiModel               string // AI 模型名称
	exchange              string // 交易平台类型（binance/bybit 等）
	exchangeID            string // 交易所账户 UUID
	showInCompetition     bool   // 是否在竞赛页面展示
	config                AutoTraderConfig
	trader                Trader // 使用 Trader 接口（支持多个平台）
	execution             tradingdomain.ExecutionVenue
	mcpClient             mcp.AIClient
	store                 *store.Store           // 数据存储（决策记录等）
	strategyEngine        *kernel.StrategyEngine // 策略引擎（使用策略配置）
	strategySpec          *strategyDomain.Spec   // 经校验的可执行策略配置
	cycleNumber           int                    // 当前周期编号
	initialBalance        float64
	dailyPnL              float64
	customPrompt          string // 自定义交易策略提示词
	overrideBasePrompt    bool   // 是否覆盖基础提示词
	lastResetTime         time.Time
	stopUntil             time.Time
	isRunning             bool
	isRunningMutex        sync.RWMutex // 保护 isRunning 标志的互斥锁
	startTime             time.Time    // 系统启动时间
	callCount             int          // AI 调用次数
	openMu                sync.Mutex
	pendingOpens          map[string]pendingOpen
	positionFirstSeenTime map[string]int64   // 仓位首次出现时间（symbol_side -> 毫秒时间戳）
	stopMonitorCh         chan struct{}      // 用于停止监控 goroutine
	monitorWg             sync.WaitGroup     // 用于等待监控 goroutine 结束
	peakPnLCache          map[string]float64 // 峰值利润缓存（symbol -> 峰值盈亏百分比）
	peakPnLCacheMutex     sync.RWMutex       // 缓存读写锁
	lastBalanceSyncTime   time.Time          // 最近余额同步时间
	userID                string             // 用户 ID
	gridState             *GridState         // 网格交易状态（仅在 StrategyType == "grid_trading" 时使用）
	consecutiveAIFailures int                // AI 调用连续失败次数
	safeMode              bool               // 安全模式：不开新仓，保护现有仓位
	safeModeReason        string             // 启用安全模式的原因
}

// NewAutoTrader 创建自动交易员
// st 参数用于将决策记录保存到数据库
func NewAutoTrader(config AutoTraderConfig, st *store.Store, userID string) (*AutoTrader, error) {
	// 设置默认值
	if config.ID == "" {
		config.ID = "default_trader"
	}
	if config.Name == "" {
		config.Name = "Default Trader"
	}
	if config.AIModel == "" {
		if config.UseQwen {
			config.AIModel = "qwen"
		} else {
			config.AIModel = "deepseek"
		}
	}

	// 根据 provider 初始化 AI 客户端
	var mcpClient mcp.AIClient
	aiModel := config.AIModel
	if config.UseQwen && aiModel == "" {
		aiModel = "qwen"
	}

	// 解析 API 密钥（provider 级覆盖）
	apiKey := config.CustomAPIKey
	customURL := config.CustomAPIURL
	switch aiModel {
	case "qwen":
		if config.QwenKey != "" {
			apiKey = config.QwenKey
		}
	case "deepseek", "":
		if config.DeepSeekKey != "" {
			apiKey = config.DeepSeekKey
		}
	}

	// 通过注册表创建客户端（覆盖所有已注册 provider）
	if aiModel == "custom" {
		mcpClient = mcp.New()
	} else if aiModel == "" {
		aiModel = "deepseek"
		mcpClient = mcp.NewAIClientByProvider(aiModel)
	} else {
		mcpClient = mcp.NewAIClientByProvider(aiModel)
	}
	if mcpClient == nil {
		mcpClient = mcp.New()
	}

	mcpClient.SetAPIKey(apiKey, customURL, config.CustomModelName)
	logger.Infof("🤖 [%s] Using %s AI", config.Name, aiModel)

	if config.CustomAPIURL != "" || config.CustomModelName != "" {
		logger.Infof("🔧 [%s] Custom config - URL: %s, Model: %s", config.Name, config.CustomAPIURL, config.CustomModelName)
	}

	// 设置默认交易平台
	if config.Exchange == "" {
		config.Exchange = "binance"
	}

	// 根据配置创建相应交易员
	var trader Trader
	var err error

	// 记录持仓模式（通用）
	marginModeStr := "Cross Margin"
	if !config.IsCrossMargin {
		marginModeStr = "Isolated Margin"
	}
	logger.Infof("📊 [%s] Position mode: %s", config.Name, marginModeStr)

	switch config.Exchange {
	case "binance":
		logger.Infof("🏦 [%s] Using Binance Futures trading", config.Name)
		trader = binance.NewFuturesTrader(config.BinanceAPIKey, config.BinanceSecretKey, userID)
	case "bybit":
		logger.Infof("🏦 [%s] Using Bybit Futures trading", config.Name)
		trader = bybit.NewBybitTrader(config.BybitAPIKey, config.BybitSecretKey)
	case "okx":
		logger.Infof("🏦 [%s] Using OKX Futures trading", config.Name)
		trader = okx.NewOKXTrader(config.OKXAPIKey, config.OKXSecretKey, config.OKXPassphrase)
	case "bitget":
		logger.Infof("🏦 [%s] Using Bitget Futures trading", config.Name)
		trader = bitget.NewBitgetTrader(config.BitgetAPIKey, config.BitgetSecretKey, config.BitgetPassphrase)
	case "gate":
		logger.Infof("🏦 [%s] Using Gate.io Futures trading", config.Name)
		trader = gate.NewGateTrader(config.GateAPIKey, config.GateSecretKey)
	case "kucoin":
		logger.Infof("🏦 [%s] Using KuCoin Futures trading", config.Name)
		trader = kucoin.NewKuCoinTrader(config.KuCoinAPIKey, config.KuCoinSecretKey, config.KuCoinPassphrase)
	case "hyperliquid":
		logger.Infof("🏦 [%s] Using Hyperliquid trading", config.Name)
		trader, err = hyperliquid.NewHyperliquidTrader(config.HyperliquidPrivateKey, config.HyperliquidWalletAddr, config.HyperliquidTestnet, config.HyperliquidUnifiedAcct)
		if err != nil {
			return nil, fmt.Errorf("failed to initialize Hyperliquid trader: %w", err)
		}
	case "aster":
		logger.Infof("🏦 [%s] Using Aster trading", config.Name)
		trader, err = aster.NewAsterTrader(config.AsterUser, config.AsterSigner, config.AsterPrivateKey)
		if err != nil {
			return nil, fmt.Errorf("failed to initialize Aster trader: %w", err)
		}
	case "lighter":
		logger.Infof("🏦 [%s] Using LIGHTER trading", config.Name)

		if config.LighterWalletAddr == "" || config.LighterAPIKeyPrivateKey == "" {
			return nil, fmt.Errorf("Lighter requires wallet address and API Key private key")
		}

		// Lighter 仅支持主网（测试网已禁用）
		trader, err = lighter.NewLighterTraderV2(
			config.LighterWalletAddr,
			config.LighterAPIKeyPrivateKey,
			config.LighterAPIKeyIndex,
			false, // Lighter 始终使用主网
		)
		if err != nil {
			return nil, fmt.Errorf("failed to initialize LIGHTER trader: %w", err)
		}
		logger.Infof("✓ LIGHTER trader initialized successfully")
	case "indodax":
		logger.Infof("🏦 [%s] Using Indodax Spot trading", config.Name)
		trader = indodax.NewIndodaxTrader(config.IndodaxAPIKey, config.IndodaxSecretKey)
	default:
		return nil, fmt.Errorf("unsupported trading platform: %s", config.Exchange)
	}

	// 校验初始余额配置，为 0 时从交易所自动获取
	if config.InitialBalance <= 0 {
		logger.Infof("📊 [%s] Initial balance not set, attempting to fetch current balance from exchange...", config.Name)
		account, err := trader.GetBalance()
		if err != nil {
			return nil, fmt.Errorf("initial balance not set and unable to fetch balance from exchange: %w", err)
		}
		// 尝试多个余额字段名（不同交易所返回不同格式）
		balanceKeys := []string{"total_equity", "totalWalletBalance", "wallet_balance", "totalEq", "balance"}
		var foundBalance float64
		for _, key := range balanceKeys {
			if balance, ok := account[key].(float64); ok && balance > 0 {
				foundBalance = balance
				break
			}
		}
		if foundBalance > 0 {
			config.InitialBalance = foundBalance
			logger.Infof("✓ [%s] Auto-fetched initial balance: %.2f USDT", config.Name, foundBalance)
			// 保存到数据库，使其跨重启持久保留
			if st != nil {
				if err := st.Trader().UpdateInitialBalance(userID, config.ID, foundBalance); err != nil {
					logger.Infof("⚠️  [%s] Failed to save initial balance to database: %v", config.Name, err)
				} else {
					logger.Infof("✓ [%s] Initial balance saved to database", config.Name)
				}
			}
		} else {
			return nil, fmt.Errorf("initial balance must be greater than 0, please set InitialBalance in config or ensure exchange account has balance")
		}
	}

	// 获取上次周期编号（用于恢复）
	var cycleNumber int
	if st != nil {
		cycleNumber, _ = st.Decision().GetLastCycleNumber(config.ID)
		logger.Infof("📊 [%s] Decision records will be stored to database", config.Name)
	}

	// 创建策略引擎（必须有策略配置）
	if config.StrategyConfig == nil {
		return nil, fmt.Errorf("[%s] strategy not configured", config.Name)
	}
	strategyEngine := kernel.NewStrategyEngine(config.StrategyConfig)
	strategySpec, err := config.StrategyConfig.Compile()
	if err != nil {
		return nil, fmt.Errorf("[%s] invalid strategy configuration: %w", config.Name, err)
	}
	logger.Infof("✓ [%s] Using strategy engine (strategy configuration loaded)", config.Name)

	return &AutoTrader{
		id:                    config.ID,
		name:                  config.Name,
		aiModel:               config.AIModel,
		exchange:              config.Exchange,
		exchangeID:            config.ExchangeID,
		showInCompetition:     config.ShowInCompetition,
		config:                config,
		trader:                trader,
		execution:             newLegacyVenue(trader, config.Exchange),
		mcpClient:             mcpClient,
		store:                 st,
		strategyEngine:        strategyEngine,
		strategySpec:          strategySpec,
		cycleNumber:           cycleNumber,
		initialBalance:        config.InitialBalance,
		lastResetTime:         time.Now(),
		startTime:             time.Now(),
		callCount:             0,
		isRunning:             false,
		positionFirstSeenTime: make(map[string]int64),
		stopMonitorCh:         make(chan struct{}),
		monitorWg:             sync.WaitGroup{},
		peakPnLCache:          make(map[string]float64),
		peakPnLCacheMutex:     sync.RWMutex{},
		lastBalanceSyncTime:   time.Now(),
		userID:                userID,
	}, nil
}

func (at *AutoTrader) reloadStrategyConfigIfChanged() error {
	if at == nil || at.store == nil || at.config.StrategyID == "" {
		return nil
	}

	strategy, err := at.store.Strategy().Get(at.userID, at.config.StrategyID)
	if err != nil {
		return fmt.Errorf("failed to load strategy %s: %w", at.config.StrategyID, err)
	}

	if at.strategyEngine != nil && strategy.Config == at.config.StrategyConfigRaw {
		return nil
	}

	strategyConfig, err := strategy.ParseConfig()
	if err != nil {
		return fmt.Errorf("failed to parse strategy %s: %w", strategy.Name, err)
	}
	strategyConfig.ClampLimits()
	strategySpec, err := strategyConfig.Compile()
	if err != nil {
		return fmt.Errorf("invalid strategy %s: %w", strategy.Name, err)
	}

	at.config.StrategyConfig = strategyConfig
	at.config.StrategyConfigRaw = strategy.Config
	at.strategyEngine = kernel.NewStrategyEngine(strategyConfig)
	at.strategySpec = strategySpec
	at.logInfof("🔄 Strategy config refreshed from DB: %s", strategy.Name)
	return nil
}

// Run 运行自动交易主循环
func (at *AutoTrader) Run() error {
	at.isRunningMutex.Lock()
	at.isRunning = true
	at.isRunningMutex.Unlock()

	at.stopMonitorCh = make(chan struct{})
	at.startTime = time.Now()

	logger.Info("🚀 AI-driven automatic trading system started")
	at.logInfof("💰 Initial balance: %.2f USDT", at.initialBalance)
	at.logInfof("⚙️  Scan interval: %v", at.config.ScanInterval)
	logger.Info("🤖 AI will make full decisions on leverage, position size, stop loss/take profit, etc.")

	at.monitorWg.Add(1)
	defer at.monitorWg.Done()

	// 启动回撤监控
	at.startDrawdownMonitor()

	// 使用 Lighter 交易所时启动 Lighter 订单同步
	if at.exchange == "lighter" {
		if lighterTrader, ok := at.trader.(*lighter.LighterTraderV2); ok && at.store != nil {
			lighterTrader.StartOrderSync(at.id, at.exchangeID, at.exchange, at.store, 30*time.Second, at.stopMonitorCh)
			at.logInfof("🔄 Lighter order+position sync enabled (every 30s)")
		}
	}

	// 使用 Hyperliquid 交易所时启动 Hyperliquid 订单同步
	if at.exchange == "hyperliquid" {
		if hyperliquidTrader, ok := at.trader.(*hyperliquid.HyperliquidTrader); ok && at.store != nil {
			hyperliquidTrader.StartOrderSync(at.id, at.exchangeID, at.exchange, at.store, 30*time.Second, at.stopMonitorCh)
			at.logInfof("🔄 Hyperliquid order+position sync enabled (every 30s)")
		}
	}

	// 使用 Bybit 交易所时启动 Bybit 订单同步
	if at.exchange == "bybit" {
		if bybitTrader, ok := at.trader.(*bybit.BybitTrader); ok && at.store != nil {
			bybitTrader.StartOrderSync(at.id, at.exchangeID, at.exchange, at.store, 30*time.Second, at.stopMonitorCh)
			at.logInfof("🔄 Bybit order+position sync enabled (every 30s)")
		}
	}

	// 使用 OKX 交易所时启动 OKX 订单同步
	if at.exchange == "okx" {
		if okxTrader, ok := at.trader.(*okx.OKXTrader); ok && at.store != nil {
			okxTrader.StartOrderSync(at.id, at.exchangeID, at.exchange, at.store, 30*time.Second, at.stopMonitorCh)
			at.logInfof("🔄 OKX order+position sync enabled (every 30s)")
		}
	}

	// 使用 Bitget 交易所时启动 Bitget 订单同步
	if at.exchange == "bitget" {
		if bitgetTrader, ok := at.trader.(*bitget.BitgetTrader); ok && at.store != nil {
			bitgetTrader.StartOrderSync(at.id, at.exchangeID, at.exchange, at.store, 30*time.Second, at.stopMonitorCh)
			at.logInfof("🔄 Bitget order+position sync enabled (every 30s)")
		}
	}

	// 使用 Aster 交易所时启动 Aster 订单同步
	if at.exchange == "aster" {
		if asterTrader, ok := at.trader.(*aster.AsterTrader); ok && at.store != nil {
			asterTrader.StartOrderSync(at.id, at.exchangeID, at.exchange, at.store, 30*time.Second, at.stopMonitorCh)
			at.logInfof("🔄 Aster order+position sync enabled (every 30s)")
		}
	}

	// 使用 Binance 交易所时启动 Binance 订单同步
	if at.exchange == "binance" {
		if binanceTrader, ok := at.trader.(*binance.FuturesTrader); ok && at.store != nil {
			binanceTrader.StartOrderSync(at.id, at.exchangeID, at.exchange, at.store, 30*time.Second, at.stopMonitorCh)
			at.logInfof("🔄 Binance order+position sync enabled (every 30s)")
		}
	}

	// 使用 Gate 交易所时启动 Gate 订单同步
	if at.exchange == "gate" {
		if gateTrader, ok := at.trader.(*gate.GateTrader); ok && at.store != nil {
			gateTrader.StartOrderSync(at.id, at.exchangeID, at.exchange, at.store, 30*time.Second, at.stopMonitorCh)
			at.logInfof("🔄 Gate order+position sync enabled (every 30s)")
		}
	}

	// 使用 KuCoin 交易所时启动 KuCoin 订单同步
	if at.exchange == "kucoin" {
		if kucoinTrader, ok := at.trader.(*kucoin.KuCoinTrader); ok && at.store != nil {
			kucoinTrader.StartOrderSync(at.id, at.exchangeID, at.exchange, at.store, 30*time.Second, at.stopMonitorCh)
			at.logInfof("🔄 KuCoin order+position sync enabled (every 30s)")
		}
	}

	// 检查是否为网格交易策略
	isGridStrategy := at.IsGridStrategy()
	if isGridStrategy {
		at.logInfof("🔲 Grid trading strategy detected, initializing grid...")
		if err := at.InitializeGrid(); err != nil {
			at.logErrorf("❌ Failed to initialize grid: %v", err)
			return fmt.Errorf("grid initialization failed: %w", err)
		}
	}

	// 首次运行时立即执行
	at.logInfof("▶️ Running first trading cycle immediately; next cycle starts after %v", at.config.ScanInterval)
	if isGridStrategy {
		if err := at.RunGridCycle(); err != nil {
			at.logErrorf("❌ Grid execution failed: %v", err)
		}
	} else {
		if err := at.runCycle(); err != nil {
			at.logErrorf("❌ Execution failed: %v", err)
		}
	}

	ticker := time.NewTicker(at.config.ScanInterval)
	defer ticker.Stop()

	for {
		at.isRunningMutex.RLock()
		running := at.isRunning
		at.isRunningMutex.RUnlock()

		if !running {
			break
		}

		select {
		case <-ticker.C:
			if isGridStrategy {
				if err := at.RunGridCycle(); err != nil {
					at.logErrorf("❌ Grid execution failed: %v", err)
				}
			} else {
				if err := at.runCycle(); err != nil {
					at.logErrorf("❌ Execution failed: %v", err)
				}
			}
		case <-at.stopMonitorCh:
			at.logInfof("⏹ Stop signal received, exiting automatic trading main loop")
			return nil
		}
	}

	return nil
}

// Stop 停止自动交易
func (at *AutoTrader) Stop() {
	at.isRunningMutex.Lock()
	if !at.isRunning {
		at.isRunningMutex.Unlock()
		return
	}
	at.isRunning = false
	at.isRunningMutex.Unlock()

	close(at.stopMonitorCh) // 通知监控 goroutine 停止
	at.monitorWg.Wait()     // 等待监控 goroutine 结束
	logger.Info("⏹ Automatic trading system stopped")
}

// GetID 获取交易员 ID
func (at *AutoTrader) GetID() string {
	return at.id
}

// GetUnderlyingTrader 返回底层 Trader 接口实现
// 供网格交易及其他需要直接访问交易所的组件使用
func (at *AutoTrader) GetUnderlyingTrader() Trader {
	return at.trader
}

// GetName 获取交易员名称
func (at *AutoTrader) GetName() string {
	return at.name
}

// GetAIModel 获取 AI 模型
func (at *AutoTrader) GetAIModel() string {
	return at.aiModel
}

// GetExchange 获取交易所
func (at *AutoTrader) GetExchange() string {
	return at.exchange
}

// GetShowInCompetition 返回交易员是否应在竞赛中展示
func (at *AutoTrader) GetShowInCompetition() bool {
	return at.showInCompetition
}

// SetShowInCompetition 设置交易员是否应在竞赛中展示
func (at *AutoTrader) SetShowInCompetition(show bool) {
	at.showInCompetition = show
}

// SetCustomPrompt 设置自定义交易策略提示词
func (at *AutoTrader) SetCustomPrompt(prompt string) {
	at.customPrompt = prompt
}

// SetOverrideBasePrompt 设置是否覆盖基础提示词
func (at *AutoTrader) SetOverrideBasePrompt(override bool) {
	at.overrideBasePrompt = override
}

// GetSystemPromptTemplate 获取当前系统提示词模板名称（来自策略配置）
func (at *AutoTrader) GetSystemPromptTemplate() string {
	if at.strategyEngine != nil {
		config := at.strategyEngine.GetConfig()
		if config.CustomPrompt != "" {
			return "custom"
		}
	}
	return "strategy"
}

// GetCandidateCoins 返回交易员策略引擎当前的候选币种集合。
func (at *AutoTrader) GetCandidateCoins() ([]kernel.CandidateCoin, error) {
	if at.strategyEngine == nil {
		return nil, fmt.Errorf("strategy engine not configured")
	}
	return at.strategyEngine.GetCandidateCoins()
}

// GetStrategyConfig 返回交易员当前使用的策略配置。
func (at *AutoTrader) GetStrategyConfig() *store.StrategyConfig {
	if at.strategyEngine == nil {
		return at.config.StrategyConfig
	}
	return at.strategyEngine.GetConfig()
}

// GetStore 获取数据存储（供外部访问决策记录等）
func (at *AutoTrader) GetStore() *store.Store {
	return at.store
}

// calculatePnLPercentage 计算盈亏百分比（基于保证金，自动考虑杠杆）
// 收益率 = 未实现盈亏 / 保证金 x 100%
func calculatePnLPercentage(unrealizedPnl, marginUsed float64) float64 {
	if marginUsed > 0 {
		return (unrealizedPnl / marginUsed) * 100
	}
	return 0.0
}

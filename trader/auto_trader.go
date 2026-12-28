package trader

import (
	"context"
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
	"nofx/trader/types"
	"strings"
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

func (at *AutoTrader) executionVenue() tradingdomain.DerivativeVenue {
	if at.execution == nil {
		panic("trader execution venue is not configured")
	}
	return at.execution
}

func normalizedVenueName(exchange string) string {
	venue := strings.ToLower(strings.TrimSpace(exchange))
	if venue == "" {
		return "unknown"
	}
	return venue
}

func (at *AutoTrader) executionVenueName() string {
	return normalizedVenueName(at.exchange)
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
	IndodaxAPIKey         string
	IndodaxSecretKey      string
	IndodaxTAPI2APIKey    string
	IndodaxTAPI2SecretKey string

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
	client                *ExchangeClient
	execution             tradingdomain.DerivativeVenue
	protection            tradingdomain.ProtectionManager
	marginReviewer        tradingdomain.OpenMarginReviewer
	settingsWriter        tradingdomain.ContractSettingsWriter
	leverageConfigurator  tradingdomain.LeverageConfigurator
	mcpClient             mcp.AIClient
	store                 *store.Store           // 数据存储（决策记录等）
	observer              types.RuntimeObserver  // 运行时观察者（nil 时回退装配层默认实现）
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
	positionFirstSeenTime map[string]int64 // 仓位首次出现时间（symbol_side -> 毫秒时间戳）
	lifecycleMu           sync.Mutex
	runCancel             context.CancelFunc
	runDone               chan struct{}
	monitorWg             sync.WaitGroup     // 等待回撤监控和订单同步循环退出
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
	logger.Infof("🤖 [%s] 正在使用 %s AI", config.Name, aiModel)

	if config.CustomAPIURL != "" || config.CustomModelName != "" {
		logger.Infof("🔧 [%s] 自定义配置 - URL：%s，模型：%s", config.Name, config.CustomAPIURL, config.CustomModelName)
	}

	// 设置默认交易平台
	if config.Exchange == "" {
		config.Exchange = "binance"
	}

	// 根据配置创建相应交易员
	var venue any
	var err error

	// 记录持仓模式（通用）
	marginModeStr := "Cross Margin"
	if !config.IsCrossMargin {
		marginModeStr = "Isolated Margin"
	}
	logger.Infof("📊 [%s] 仓位模式：%s", config.Name, marginModeStr)

	switch config.Exchange {
	case "binance":
		logger.Infof("🏦 [%s] 正在使用 Binance 期货交易", config.Name)
		venue = binance.NewFuturesTrader(config.BinanceAPIKey, config.BinanceSecretKey, userID)
	case "bybit":
		logger.Infof("🏦 [%s] 正在使用 Bybit 期货交易", config.Name)
		venue = bybit.NewBybitTrader(config.BybitAPIKey, config.BybitSecretKey)
	case "okx":
		logger.Infof("🏦 [%s] 正在使用 OKX 期货交易", config.Name)
		venue = okx.NewOKXTrader(config.OKXAPIKey, config.OKXSecretKey, config.OKXPassphrase)
	case "bitget":
		logger.Infof("🏦 [%s] 正在使用 Bitget 期货交易", config.Name)
		venue = bitget.NewBitgetTrader(config.BitgetAPIKey, config.BitgetSecretKey, config.BitgetPassphrase)
	case "gate":
		logger.Infof("🏦 [%s] 正在使用 Gate.io 期货交易", config.Name)
		venue = gate.NewGateTrader(config.GateAPIKey, config.GateSecretKey)
	case "kucoin":
		logger.Infof("🏦 [%s] 正在使用 KuCoin 期货交易", config.Name)
		venue = kucoin.NewKuCoinTrader(config.KuCoinAPIKey, config.KuCoinSecretKey, config.KuCoinPassphrase)
	case "hyperliquid":
		logger.Infof("🏦 [%s] 正在使用 Hyperliquid 交易", config.Name)
		venue, err = hyperliquid.NewHyperliquidTrader(config.HyperliquidPrivateKey, config.HyperliquidWalletAddr, config.HyperliquidTestnet, config.HyperliquidUnifiedAcct)
		if err != nil {
			return nil, fmt.Errorf("failed to initialize Hyperliquid trader: %w", err)
		}
	case "aster":
		logger.Infof("🏦 [%s] 正在使用 Aster 交易", config.Name)
		venue, err = aster.NewAsterTrader(config.AsterUser, config.AsterSigner, config.AsterPrivateKey)
		if err != nil {
			return nil, fmt.Errorf("failed to initialize Aster trader: %w", err)
		}
	case "lighter":
		logger.Infof("🏦 [%s] 正在使用 LIGHTER 交易", config.Name)

		if config.LighterWalletAddr == "" || config.LighterAPIKeyPrivateKey == "" {
			return nil, fmt.Errorf("Lighter requires wallet address and API Key private key")
		}

		// Lighter 仅支持主网（测试网已禁用）
		venue, err = lighter.NewLighterTraderV2(
			config.LighterWalletAddr,
			config.LighterAPIKeyPrivateKey,
			config.LighterAPIKeyIndex,
			false, // Lighter 始终使用主网
		)
		if err != nil {
			return nil, fmt.Errorf("failed to initialize LIGHTER trader: %w", err)
		}
		logger.Infof("✓ LIGHTER 交易员初始化成功")
	case "indodax":
		logger.Infof("🏦 [%s] 正在使用 Indodax 现货交易", config.Name)
		spot := indodax.NewIndodaxTrader(config.IndodaxAPIKey, config.IndodaxSecretKey)
		spot.ConfigureTAPI2(config.IndodaxTAPI2APIKey, config.IndodaxTAPI2SecretKey)
		venue = spot
	default:
		return nil, fmt.Errorf("unsupported trading platform: %s", config.Exchange)
	}

	derivativeVenue, ok := venue.(tradingdomain.DerivativeVenue)
	if !ok {
		return nil, fmt.Errorf("%s does not support managed derivative trading: %w", config.Exchange, tradingdomain.UnsupportedCapability(config.Exchange, tradingdomain.CapabilityDerivativeOrder, "managed trading requires account, derivative position, quote, order resolution, open-order and cancellation capabilities"))
	}
	protection, _ := venue.(tradingdomain.ProtectionManager)
	marginReviewer, _ := venue.(tradingdomain.OpenMarginReviewer)
	settingsWriter, _ := venue.(tradingdomain.ContractSettingsWriter)
	leverageConfigurator, _ := venue.(tradingdomain.LeverageConfigurator)
	if config.StrategyConfig != nil && config.StrategyConfig.RiskControl.EnforceMaxMarginUsage && marginReviewer == nil {
		return nil, unsupportedManagedCapability(config.Exchange, tradingdomain.CapabilityOpenMarginReview, "strategy enables maximum margin enforcement but the venue has no fresh margin reviewer")
	}

	// 校验初始余额配置，为 0 时从交易所自动获取
	if config.InitialBalance <= 0 {
		logger.Infof("📊 [%s] 未设置初始余额，正在尝试从交易所获取当前余额...", config.Name)
		account, err := derivativeVenue.AccountSnapshot(context.Background())
		if err != nil {
			return nil, fmt.Errorf("initial balance not set and unable to fetch balance from exchange: %w", err)
		}
		foundBalance := account.TotalEquity.InexactFloat64()
		if foundBalance <= 0 {
			foundBalance = account.WalletBalance.InexactFloat64()
		}
		if foundBalance <= 0 {
			foundBalance = account.AvailableBalance.InexactFloat64()
		}
		if foundBalance > 0 {
			config.InitialBalance = foundBalance
			logger.Infof("✓ [%s] 已自动获取初始余额：%.2f USDT", config.Name, foundBalance)
			// 保存到数据库，使其跨重启持久保留
			if st != nil {
				if err := st.Trader().UpdateInitialBalance(userID, config.ID, foundBalance); err != nil {
					logger.Infof("⚠️  [%s] 保存初始余额到数据库失败：%v", config.Name, err)
				} else {
					logger.Infof("✓ [%s] 初始余额已保存到数据库", config.Name)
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
		logger.Infof("📊 [%s] 决策记录将存储到数据库", config.Name)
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
	logger.Infof("✓ [%s] 正在使用策略引擎（策略配置已加载）", config.Name)

	client := NewExchangeClient(venue, config.Exchange)
	return &AutoTrader{
		id:                    config.ID,
		name:                  config.Name,
		aiModel:               config.AIModel,
		exchange:              config.Exchange,
		exchangeID:            config.ExchangeID,
		showInCompetition:     config.ShowInCompetition,
		config:                config,
		client:                client,
		execution:             derivativeVenue,
		protection:            protection,
		marginReviewer:        marginReviewer,
		settingsWriter:        settingsWriter,
		leverageConfigurator:  leverageConfigurator,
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
	at.logInfof("🔄 已从数据库刷新策略配置：%s", strategy.Name)
	return nil
}

// Run 运行自动交易主循环
func (at *AutoTrader) Run() error {
	return at.RunContext(context.Background())
}

// RunContext 运行自动交易主循环。停止信号、父 context 取消、回撤监控和订单同步
// 共享同一生命周期；返回前会等待全部后台循环退出，避免 Stop 返回后仍继续交易。
func (at *AutoTrader) RunContext(parent context.Context) error {
	ctx, cancel, runDone, err := at.beginRun(parent)
	if err != nil {
		return err
	}
	return at.runManaged(ctx, cancel, runDone)
}

// Start 同步登记运行实例后启动后台循环。调用返回后 Stop 立即具有可取消和可等待的句柄，
// 消除了 go Run() 与 Stop() 并发时可能错过停止信号的竞态。
func (at *AutoTrader) Start(parent context.Context) error {
	_, err := at.StartWithExit(parent)
	return err
}

// StartWithExit 返回运行结果通道，便于调用方在后台循环异常结束时同步持久化状态。
func (at *AutoTrader) StartWithExit(parent context.Context) (<-chan error, error) {
	ctx, cancel, runDone, err := at.beginRun(parent)
	if err != nil {
		return nil, err
	}
	result := make(chan error, 1)
	go func() {
		runErr := at.runManaged(ctx, cancel, runDone)
		result <- runErr
		close(result)
		if runErr != nil && ctx.Err() == nil {
			at.logErrorf("❌ 交易员运行时错误：%v", runErr)
		}
	}()
	return result, nil
}

func (at *AutoTrader) beginRun(parent context.Context) (context.Context, context.CancelFunc, chan struct{}, error) {
	if parent == nil {
		parent = context.Background()
	}
	ctx, cancel := context.WithCancel(parent)
	runDone := make(chan struct{})

	at.lifecycleMu.Lock()
	if at.runCancel != nil {
		at.lifecycleMu.Unlock()
		cancel()
		return nil, nil, nil, fmt.Errorf("trader %s is already running", at.id)
	}
	at.runCancel = cancel
	at.runDone = runDone
	at.isRunningMutex.Lock()
	at.isRunning = true
	at.startTime = time.Now()
	at.isRunningMutex.Unlock()
	at.lifecycleMu.Unlock()
	return ctx, cancel, runDone, nil
}

func (at *AutoTrader) runManaged(ctx context.Context, cancel context.CancelFunc, runDone chan struct{}) error {
	defer func() {
		cancel()
		at.monitorWg.Wait()
		at.isRunningMutex.Lock()
		at.isRunning = false
		at.isRunningMutex.Unlock()
		at.lifecycleMu.Lock()
		if at.runDone == runDone {
			at.runCancel = nil
			at.runDone = nil
		}
		at.lifecycleMu.Unlock()
		close(runDone)
	}()

	logger.Info("🚀 AI 驱动的自动交易系统已启动")
	at.logInfof("💰 初始余额：%.2f USDT", at.initialBalance)
	at.logInfof("⚙️  扫描间隔：%v", at.config.ScanInterval)
	logger.Info("🤖 AI 将自行决定杠杆、仓位规模、止损/止盈等全部交易参数。")

	// 回撤监控观察同一 context，Stop/RunContext 返回前会等待它退出。
	at.startDrawdownMonitorContext(ctx)

	// 订单同步器同样由 WaitGroup 跟踪，Cancel 会中止在途同步并等待退出。
	if at.client != nil && at.store != nil && at.client.SupportsOrderSync() {
		at.monitorWg.Go(func() {
			at.logInfof("🔄 已启用 %s 订单与仓位同步（每 30 秒）", at.exchange)
			if err := at.client.RunOrderSync(ctx, at.id, at.exchangeID, at.exchange, at.store, 30*time.Second); err != nil && ctx.Err() == nil {
				at.logErrorf("❌ 订单同步异常退出：%v", err)
			}
		})
	}

	// 检查是否为网格交易策略
	isGridStrategy := at.IsGridStrategy()
	if isGridStrategy {
		at.logInfof("🔲 检测到网格交易策略，正在初始化网格...")
		if err := at.initializeGridContext(ctx); err != nil {
			at.logErrorf("❌ 初始化网格失败：%v", err)
			return fmt.Errorf("grid initialization failed: %w", err)
		}
	}

	// 首次运行时立即执行
	at.logInfof("▶️ 立即运行首个交易周期；下个周期将在 %v 后开始", at.config.ScanInterval)
	if isGridStrategy {
		if err := at.RunGridCycleContext(ctx); err != nil && ctx.Err() == nil {
			at.logErrorf("❌ 网格执行失败：%v", err)
		}
	} else {
		if err := at.runCycleContext(ctx); err != nil && ctx.Err() == nil {
			at.logErrorf("❌ 执行失败：%v", err)
		}
	}
	if ctx.Err() != nil {
		at.logInfof("⏹ 收到停止信号，退出自动交易主循环")
		return nil
	}

	ticker := time.NewTicker(at.config.ScanInterval)
	defer ticker.Stop()

	for {
		select {
		case <-ticker.C:
			if isGridStrategy {
				if err := at.RunGridCycleContext(ctx); err != nil && ctx.Err() == nil {
					at.logErrorf("❌ 网格执行失败：%v", err)
				}
			} else {
				if err := at.runCycleContext(ctx); err != nil && ctx.Err() == nil {
					at.logErrorf("❌ 执行失败：%v", err)
				}
			}
		case <-ctx.Done():
			at.logInfof("⏹ 收到停止信号，退出自动交易主循环")
			return nil
		}
	}
}

// Stop 停止自动交易
func (at *AutoTrader) Stop() {
	at.lifecycleMu.Lock()
	cancel := at.runCancel
	done := at.runDone
	if cancel == nil || done == nil {
		at.lifecycleMu.Unlock()
		return
	}
	cancel()
	at.isRunningMutex.Lock()
	at.isRunning = false
	at.isRunningMutex.Unlock()
	at.lifecycleMu.Unlock()

	<-done // 等待主循环、回撤监控和订单同步全部退出
	logger.Info("⏹ 自动交易系统已停止")
}

// GetID 获取交易员 ID
func (at *AutoTrader) GetID() string {
	return at.id
}

// GetExchangeClient 返回只暴露类型化端口和受管同步器的交易所客户端。
func (at *AutoTrader) GetExchangeClient() *ExchangeClient {
	return at.client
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

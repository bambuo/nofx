package main

import (
	"nofx/api"
	"nofx/auth"
	"nofx/config"
	"nofx/crypto"
	"nofx/kernel"
	"nofx/logger"
	"nofx/manager"
	"nofx/mcp"
	_ "nofx/mcp/provider"
	"nofx/observability"
	"nofx/provider/hyperliquid"
	"nofx/store"
	"nofx/telemetry"
	"nofx/trader"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"

	"github.com/google/uuid"
	"github.com/joho/godotenv"
)

func main() {
	// 本地管理子命令（账户恢复）直接操作
	// 数据库，从不启动 HTTP 服务器。因此恢复需要
	// 通过 shell/文件访问主机，而非网络请求，从而使
	// NOFX 暴露于公网时依然安全。参见 cli.go。
	if runCLISubcommand(os.Args[1:]) {
		return
	}

	// 加载 .env 环境变量
	_ = godotenv.Load()

	// 初始化日志器
	logger.Init(nil)

	logger.Info("╔════════════════════════════════════════════════════════════╗")
	logger.Info("║           🚀 NOFX - AI 驱动的交易系统                     ║")
	logger.Info("╚════════════════════════════════════════════════════════════╝")

	// 初始化全局配置（从 .env 加载）。
	// MustInit 在不安全配置下（例如缺失或使用默认 JWT_SECRET）拒绝启动。
	config.MustInit()
	cfg := config.Get()
	logger.Info("✅ 配置已加载")

	// 体验改进遥测初始化与 AI token 用量回调（装配层职责；config 只负责加载配置）
	telemetry.Init(cfg.ExperienceImprovement, "")
	mcp.TokenUsageCallback = func(usage mcp.TokenUsage) {
		telemetry.TrackAIUsage(telemetry.AIUsageEvent{
			ModelProvider: usage.Provider,
			ModelName:     usage.Model,
			InputTokens:   usage.PromptTokens,
			OutputTokens:  usage.CompletionTokens,
		})
	}

	// 装配默认候选币种发现实现（Hyperliquid 目录）；
	// 策略内核据此发现 hyper_all/hyper_main/hyper_rank 候选，不再直接依赖具体交易所 provider。
	kernel.SetDefaultCoinUniverse(hyperliquid.NewCoinUniverse())

	// 装配交易运行时观察者（metrics/realtime/telemetry 适配器）；
	// 交易执行层只依赖观察者端口，不再直接调用横切包全局函数。
	trader.SetDefaultObserver(observability.NewRuntimeObserver())

	// 在初始化数据库之前初始化加密服务（以便 EncryptedString 读取时能解密）
	logger.Info("🔐 正在初始化加密服务...")
	cryptoService, err := crypto.NewCryptoService()
	if err != nil {
		logger.Fatalf("❌ 初始化加密服务失败：%v", err)
	}
	crypto.SetGlobalCryptoService(cryptoService)
	logger.Info("✅ 加密服务初始化成功")

	// 从配置初始化数据库
	// 为向后兼容：命令行参数覆盖配置（仅 SQLite）
	if len(os.Args) > 1 {
		cfg.DBPath = os.Args[1]
	}
	// 确保数据目录存在（用于 SQLite）
	if cfg.DBType == "sqlite" {
		if dir := filepath.Dir(cfg.DBPath); dir != "." {
			if err := os.MkdirAll(dir, 0755); err != nil {
				logger.Errorf("创建数据目录失败：%v", err)
			}
		}
	}

	logger.Infof("📋 正在初始化数据库（%s）...", cfg.DBType)
	dbType := store.DBTypeSQLite
	if cfg.DBType == "postgres" {
		dbType = store.DBTypePostgres
	}
	st, err := store.NewWithConfig(store.DBConfig{
		Type:     dbType,
		Path:     cfg.DBPath,
		Host:     cfg.DBHost,
		Port:     cfg.DBPort,
		User:     cfg.DBUser,
		Password: cfg.DBPassword,
		DBName:   cfg.DBName,
		SSLMode:  cfg.DBSSLMode,
	})
	if err != nil {
		logger.Fatalf("❌ 初始化数据库失败：%v", err)
	}
	defer st.Close()

	// 为体验改进初始化安装 ID（匿名统计）
	initInstallationID(st)

	// 设置 JWT 密钥
	auth.SetJWTSecret(cfg.JWTSecret)
	logger.Info("🔑 JWT 密钥已配置")

	// WebSocket 行情监控器已不再使用
	// 所有 K 线数据现在来自 CoinAnk API，不再来自 Binance WebSocket 缓存
	// 为避免不必要连接而注释掉：
	// 旧调用（已停用）：go market.NewWSMonitor(150).Start(nil)
	// 旧日志（已停用）：logger.Info("📊 WebSocket market monitor started")
	// 旧等待（已停用）：time.Sleep(500 * time.Millisecond)
	logger.Info("📊 所有市场数据使用 CoinAnk API（WebSocket 缓存已禁用）")

	// 创建 TraderManager
	traderManager := manager.NewTraderManager()

	// 从数据库将所有交易员加载到内存（可能自动启动 IsRunning=true 的交易员）
	if err := traderManager.LoadTradersFromStore(st); err != nil {
		logger.Fatalf("❌ 加载交易员失败：%v", err)
	}

	// 显示已加载的交易员信息
	traders, err := st.Trader().List("default")
	if err != nil {
		logger.Fatalf("❌ 获取交易员列表失败：%v", err)
	}

	logger.Info("🤖 数据库中的 AI 交易员配置：")
	if len(traders) == 0 {
		logger.Info("  （暂无交易员配置，请通过 Web 界面创建）")
	} else {
		for _, t := range traders {
			status := "❌ Stopped"
			if t.IsRunning {
				status = "✅ Running"
			}
			idShort := t.ID
			if len(idShort) > 8 {
				idShort = idShort[:8]
			}
			logger.Infof("  • %s [%s] %s - AI 模型：%s，交易所：%s",
				t.Name, idShort, status, t.AIModelID, t.ExchangeID)
		}
	}

	// 启动 API 服务器
	server := api.NewServer(traderManager, st, cryptoService, cfg.APIServerPort)

	go func() {
		if err := server.Start(); err != nil {
			logger.Fatalf("❌ 启动 API 服务器失败：%v", err)
		}
	}()

	// 等待中断信号
	quit := make(chan os.Signal, 1)
	signal.Notify(quit, syscall.SIGINT, syscall.SIGTERM)

	logger.Info("✅ 系统启动成功，等待交易指令...")
	logger.Info("📌 提示：使用 Ctrl+C 停止系统")

	<-quit
	logger.Info("📴 已收到关闭信号，正在关闭系统...")

	if err := server.Shutdown(); err != nil {
		logger.Warnf("⚠️ HTTP 服务器关闭出错：%v", err)
	}
	logger.Info("✅ HTTP 服务器已停止")

	// nofxiAgent.Stop() 已由上方 defer 处理

	// 停止所有交易员
	traderManager.StopAll()
	logger.Info("✅ 系统已安全关闭")
}

// initInstallationID 为体验改进初始化匿名安装 ID
// 该 ID 持久化在数据库中，用于匿名使用统计
func initInstallationID(st *store.Store) {
	const key = "installation_id"

	// 尝试从数据库加载
	installationID, err := st.GetSystemConfig(key)
	if err != nil {
		logger.Warnf("⚠️ 加载安装 ID 失败：%v", err)
	}

	// 如果不存在则生成新 ID
	if installationID == "" {
		installationID = uuid.New().String()
		if err := st.SetSystemConfig(key, installationID); err != nil {
			logger.Warnf("⚠️ 保存安装 ID 失败：%v", err)
		}
		logger.Infof("📊 已生成新的安装 ID：%s", installationID[:8]+"...")
	}

	// 在体验模块中设置安装 ID
	telemetry.SetInstallationID(installationID)
}

package main

import (
	"nofx/api"
	"nofx/auth"
	"nofx/config"
	"nofx/crypto"
	"nofx/logger"
	"nofx/manager"
	_ "nofx/mcp/provider"
	"nofx/store"
	"nofx/telemetry"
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
	logger.Info("║           🚀 NOFX - AI-Powered Trading System              ║")
	logger.Info("╚════════════════════════════════════════════════════════════╝")

	// 初始化全局配置（从 .env 加载）。
	// MustInit 在不安全配置下（例如缺失或使用默认 JWT_SECRET）拒绝启动。
	config.MustInit()
	cfg := config.Get()
	logger.Info("✅ Configuration loaded")

	// 在初始化数据库之前初始化加密服务（以便 EncryptedString 读取时能解密）
	logger.Info("🔐 Initializing encryption service...")
	cryptoService, err := crypto.NewCryptoService()
	if err != nil {
		logger.Fatalf("❌ Failed to initialize encryption service: %v", err)
	}
	crypto.SetGlobalCryptoService(cryptoService)
	logger.Info("✅ Encryption service initialized successfully")

	// 从配置初始化数据库
	// 为向后兼容：命令行参数覆盖配置（仅 SQLite）
	if len(os.Args) > 1 {
		cfg.DBPath = os.Args[1]
	}
	// 确保数据目录存在（用于 SQLite）
	if cfg.DBType == "sqlite" {
		if dir := filepath.Dir(cfg.DBPath); dir != "." {
			if err := os.MkdirAll(dir, 0755); err != nil {
				logger.Errorf("Failed to create data directory: %v", err)
			}
		}
	}

	logger.Infof("📋 Initializing database (%s)...", cfg.DBType)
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
		logger.Fatalf("❌ Failed to initialize database: %v", err)
	}
	defer st.Close()

	// 为体验改进初始化安装 ID（匿名统计）
	initInstallationID(st)

	// 设置 JWT 密钥
	auth.SetJWTSecret(cfg.JWTSecret)
	logger.Info("🔑 JWT secret configured")

	// WebSocket 行情监控器已不再使用
	// 所有 K 线数据现在来自 CoinAnk API，不再来自 Binance WebSocket 缓存
	// 为避免不必要连接而注释掉：
	// 旧调用（已停用）：go market.NewWSMonitor(150).Start(nil)
	// 旧日志（已停用）：logger.Info("📊 WebSocket market monitor started")
	// 旧等待（已停用）：time.Sleep(500 * time.Millisecond)
	logger.Info("📊 Using CoinAnk API for all market data (WebSocket cache disabled)")

	// 创建 TraderManager
	traderManager := manager.NewTraderManager()

	// 从数据库将所有交易员加载到内存（可能自动启动 IsRunning=true 的交易员）
	if err := traderManager.LoadTradersFromStore(st); err != nil {
		logger.Fatalf("❌ Failed to load traders: %v", err)
	}

	// 显示已加载的交易员信息
	traders, err := st.Trader().List("default")
	if err != nil {
		logger.Fatalf("❌ Failed to get trader list: %v", err)
	}

	logger.Info("🤖 AI Trader Configurations in Database:")
	if len(traders) == 0 {
		logger.Info("  (No trader configurations, please create via Web interface)")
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
			logger.Infof("  • %s [%s] %s - AI Model: %s, Exchange: %s",
				t.Name, idShort, status, t.AIModelID, t.ExchangeID)
		}
	}

	// 启动 API 服务器
	server := api.NewServer(traderManager, st, cryptoService, cfg.APIServerPort)

	go func() {
		if err := server.Start(); err != nil {
			logger.Fatalf("❌ Failed to start API server: %v", err)
		}
	}()

	// 等待中断信号
	quit := make(chan os.Signal, 1)
	signal.Notify(quit, syscall.SIGINT, syscall.SIGTERM)

	logger.Info("✅ System started successfully, waiting for trading commands...")
	logger.Info("📌 Tip: Use Ctrl+C to stop the system")

	<-quit
	logger.Info("📴 Shutdown signal received, closing system...")

	if err := server.Shutdown(); err != nil {
		logger.Warnf("⚠️ HTTP server shutdown error: %v", err)
	}
	logger.Info("✅ HTTP server stopped")

	// nofxiAgent.Stop() 已由上方 defer 处理

	// 停止所有交易员
	traderManager.StopAll()
	logger.Info("✅ System shut down safely")
}

// initInstallationID 为体验改进初始化匿名安装 ID
// 该 ID 持久化在数据库中，用于匿名使用统计
func initInstallationID(st *store.Store) {
	const key = "installation_id"

	// 尝试从数据库加载
	installationID, err := st.GetSystemConfig(key)
	if err != nil {
		logger.Warnf("⚠️ Failed to load installation ID: %v", err)
	}

	// 如果不存在则生成新 ID
	if installationID == "" {
		installationID = uuid.New().String()
		if err := st.SetSystemConfig(key, installationID); err != nil {
			logger.Warnf("⚠️ Failed to save installation ID: %v", err)
		}
		logger.Infof("📊 Generated new installation ID: %s", installationID[:8]+"...")
	}

	// 在体验模块中设置安装 ID
	telemetry.SetInstallationID(installationID)
}

package api

import (
	"context"
	"fmt"
	"net"
	"net/http"
	assistantpkg "nofx/assistant"
	"nofx/auth"
	"nofx/config"
	"nofx/crypto"
	"nofx/logger"
	"nofx/manager"
	"nofx/realtime"
	"nofx/service"
	"nofx/store"
	"os"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
)

// Server HTTP API 服务器
type Server struct {
	router                *gin.Engine
	traderManager         *manager.TraderManager
	store                 *store.Store
	cryptoHandler         *CryptoHandler
	exchangeAccountStates *service.ExchangeAccountStateService
	strategyPrompt        *service.StrategyPromptService
	positionClose         *service.PositionCloseService
	httpServer            *http.Server
	port                  int
	telegramReloadCh      chan<- struct{}       // 通知 Telegram 机器人重新加载
	authLimiter           *ipRateLimiter        // 登录/注册的按 IP 限流
	apiLimiter            *ipRateLimiter        // 全 API 按 IP 的常规限流
	assistantLimiter      *ipRateLimiter        // 助手对话（LLM 成本）独立预算
	wsLimiter             *ipRateLimiter        // WebSocket 升级独立预算，不与普通 API 抢额度
	assistant             *assistantpkg.Service // 基于 ADK 的对话助手
	// requireConfirmations 控制高风险写操作的双阶段确认；nil 时读全局配置。
	// 测试可注入以覆盖环境开关。
	requireConfirmations func() bool
	// wsHub 是实时推送中枢；仅在 WS_PUSH_ENABLED 开启时初始化。
	wsHub *realtime.Hub
}

// NewServer 创建 API 服务器
func NewServer(traderManager *manager.TraderManager, st *store.Store, cryptoService *crypto.CryptoService, port int) *Server {
	// 设置为 Release 模式（减少日志输出）
	gin.SetMode(gin.ReleaseMode)

	router := gin.Default()

	// 安全：显式声明可信代理（默认仅回环 + RFC1918），防止伪造
	// X-Forwarded-For 绕过按 IP 的限流；见 security.go。
	applyTrustedProxies(router)

	// 启用 CORS
	router.Use(corsMiddleware())

	// 基础安全响应头（nosniff / 防点击劫持 / CSP 观察模式等）
	router.Use(securityHeadersMiddleware())

	// 创建加密处理器
	cryptoHandler := NewCryptoHandler(cryptoService)

	s := &Server{
		router:                router,
		traderManager:         traderManager,
		store:                 st,
		cryptoHandler:         cryptoHandler,
		exchangeAccountStates: service.NewExchangeAccountStateService(st),
		strategyPrompt:        service.NewStrategyPromptService(st),
		positionClose:         service.NewPositionCloseService(st),
		port:                  port,
		// 认证限流：允许少量突发（输入错误/刷新页面），之后每个 IP 持续约每 6 秒
		// 1 次尝试（10 次/分钟）。这对人类足够宽松，
		// 对在线密码暴力破解则形成阻碍。
		authLimiter: newIPRateLimiter(1.0/6.0, 8),
		// 全 API 限流：300 req/min/IP、突发 100。按 DashboardRoute 多面板
		// 轮询聚合（约 25 req/min/会话）留了多标签页与代理后共享 IP 的余量。
		apiLimiter: newIPRateLimiter(5.0, 100),
		// 助手对话触发 LLM 调用，独立且更严：10 req/min/IP、突发 5。
		assistantLimiter: newIPRateLimiter(10.0/60.0, 5),
		// WS 升级独立预算：30 次/min/IP、突发 10。断线退避（1s→30s）
		// 产生的重连风暴不会挤占普通 API 的共享桶。
		wsLimiter: newIPRateLimiter(30.0/60.0, 10),
	}
	assistantService, err := assistantpkg.NewService(st, traderManager)
	if err != nil {
		logger.Errorf("[Assistant] 初始化 ADK 运行时失败：%v", err)
	} else {
		s.assistant = assistantService
		logger.Info("🤖 NOFXi 助手已初始化（Google ADK Go v2）")
	}

	// 实时推送：开关开启时创建中枢、注册取数器并安装事件出口。
	if config.Get().WSPushEnabled {
		s.wsHub = realtime.NewHub()
		s.wireRealtimeFetchers()
		realtime.SetSink(s.wsHub.Enqueue)
		logger.Info("📡 实时推送已启用（/api/ws：positions/orders/decisions/equity）")
	}

	// 设置路由
	s.setupRoutes()

	return s
}

// wireRealtimeFetchers 为四个数据域注册推送载荷取数器。
// 载荷契约：positions/orders 返回与对应 REST 端点同形的全量列表（前端整体替换），
// decisions/equity 只返回最新一条（前端做增量并入），事件帧自带 channel 字段。
func (s *Server) wireRealtimeFetchers() {
	s.wsHub.SetFetcher(realtime.ChannelPositions, func(ctx context.Context, traderID string) (any, error) {
		trader, err := s.traderManager.GetTrader(traderID)
		if err != nil {
			return nil, err
		}
		return trader.GetPositionsContext(ctx)
	})
	s.wsHub.SetFetcher(realtime.ChannelOrders, func(ctx context.Context, traderID string) (any, error) {
		return s.store.Order().GetTraderOrdersFiltered(traderID, "", "", 100)
	})
	s.wsHub.SetFetcher(realtime.ChannelDecisions, func(ctx context.Context, traderID string) (any, error) {
		records, err := s.store.Decision().GetLatestRecords(traderID, 1)
		if err != nil {
			return nil, err
		}
		return records, nil
	})
	s.wsHub.SetFetcher(realtime.ChannelEquity, func(ctx context.Context, traderID string) (any, error) {
		snapshots, err := s.store.Equity().GetLatest(traderID, 1)
		if err != nil {
			return nil, err
		}
		return snapshots, nil
	})
}

// corsMiddleware 返回 CORS 处理器。允许来源来自 CORS_ALLOWED_ORIGINS
// （逗号分隔）。字面值 "*" 启用宽松模式 —— 请勿
// 在生产环境使用：JWT 通过 Authorization 头发送，因此通配 ACAO
// 会使被盗令牌可在任意站点重放。
func corsMiddleware() gin.HandlerFunc {
	raw := strings.TrimSpace(os.Getenv("CORS_ALLOWED_ORIGINS"))
	allowAny := raw == "*"
	var allowlist map[string]struct{}
	if !allowAny {
		allowlist = make(map[string]struct{})
		for o := range strings.SplitSeq(raw, ",") {
			o = strings.TrimSpace(o)
			if o == "" {
				continue
			}
			allowlist[o] = struct{}{}
		}
		if len(allowlist) == 0 {
			// 本地开发的安全默认值。
			for _, o := range []string{
				"http://localhost:3000",
				"http://127.0.0.1:3000",
				"http://localhost:5173",
				"http://127.0.0.1:5173",
			} {
				allowlist[o] = struct{}{}
			}
			logger.Warnf("[CORS] 未设置 CORS_ALLOWED_ORIGINS；仅默认允许 localhost 开发来源。生产环境请设置此环境变量。")
		}
		if allowAny {
			logger.Warnf("[CORS] 在生产环境中 CORS_ALLOWED_ORIGINS=* 不安全；请限制为实际部署来源。")
		}
	}
	return func(c *gin.Context) {
		origin := c.GetHeader("Origin")
		if origin != "" {
			switch {
			case allowAny:
				c.Writer.Header().Set("Access-Control-Allow-Origin", origin)
				c.Writer.Header().Set("Vary", "Origin")
			default:
				if _, ok := allowlist[origin]; ok {
					c.Writer.Header().Set("Access-Control-Allow-Origin", origin)
					c.Writer.Header().Set("Vary", "Origin")
				}
				// 未知来源：不设置 ACAO；浏览器会阻止。
			}
		}
		c.Writer.Header().Set("Access-Control-Allow-Methods", "GET, POST, PUT, DELETE, OPTIONS")
		c.Writer.Header().Set("Access-Control-Allow-Headers", "Content-Type, Authorization")
		c.Writer.Header().Set("Access-Control-Max-Age", "600")

		if c.Request.Method == "OPTIONS" {
			c.AbortWithStatus(http.StatusOK)
			return
		}
		c.Next()
	}
}

// setupRoutes 设置路由
func (s *Server) setupRoutes() {
	// 即使 Server 是直接构造的（例如在测试中）而不是通过 NewServer，
	// 也确保认证限流器存在。
	if s.authLimiter == nil {
		s.authLimiter = newIPRateLimiter(1.0/6.0, 8)
	}
	if s.apiLimiter == nil {
		s.apiLimiter = newIPRateLimiter(5.0, 100)
	}
	if s.assistantLimiter == nil {
		s.assistantLimiter = newIPRateLimiter(10.0/60.0, 5)
	}
	if s.wsLimiter == nil {
		s.wsLimiter = newIPRateLimiter(30.0/60.0, 10)
	}

	// 实时推送（开关控制；认证由首帧 JWT 完成，不走 Authorization 头，
	// 因此注册在无认证中间件的根组上）。独立组挂 wsLimiter：
	// 重连风暴不消耗全局 apiLimiter，普通 API 也不被 WS 抢占。
	if s.wsHub != nil {
		wsRoutes := s.router.Group("/api", rateLimitMiddleware(s.wsLimiter))
		wsRoutes.GET("/ws", s.handleWebSocket)
	}

	// API 路由组（全 API 按 IP 限流兜底；更严预算见 authRoutes/assistant）
	api := s.router.Group("/api", rateLimitMiddleware(s.apiLimiter))
	{
		// 健康检查
		api.Any("/health", s.handleHealth)

		// 管理员登录（管理员模式使用，公开）

		// 系统支持的模型和交易所（无需身份验证）
		s.route(api, "GET", "/supported-models", "List supported AI model providers", s.handleGetSupportedModels)
		s.route(api, "GET", "/supported-exchanges", "List supported exchange types", s.handleGetSupportedExchanges)

		// 系统配置（无需身份验证，供前端判断管理员模式/注册状态）
		s.route(api, "GET", "/config", "Get system configuration", s.handleGetSystemConfig)

		// 加密相关端点（无需身份验证，不向机器人开放）。
		// 安全：仅暴露配置和公钥端点。传输
		// 加密是单向的（客户端使用服务器公钥加密；
		// 服务器在已认证的配置更新处理器内部解密）。
		// 公开的 POST /crypto/decrypt 会成为解密预言机：任何
		// 未认证调用方都能重放截获的密文并取回
		// 明文（交易所/API 凭据）。因此特意不
		// 注册该端点。参见 crypto_handler.go。
		api.GET("/crypto/config", s.cryptoHandler.HandleGetCryptoConfig)
		api.GET("/crypto/public-key", s.cryptoHandler.HandleGetPublicKey)

		// 公开竞赛数据（无需身份验证）
		s.route(api, "GET", "/traders", "Public trader list", s.handlePublicTraderList)
		s.route(api, "GET", "/competition", "Public competition data", s.handlePublicCompetition)
		s.route(api, "GET", "/top-traders", "Top traders leaderboard", s.handleTopTraders)
		s.route(api, "GET", "/equity-history", "Equity history for a trader", s.handleEquityHistory)
		s.route(api, "POST", "/equity-history-batch", "Batch equity history for multiple traders", s.handleEquityHistoryBatch)
		s.route(api, "GET", "/traders/:id/public-config", "Public trader configuration", s.handleGetPublicTraderConfig)

		// 市场数据（无需身份验证）
		s.route(api, "GET", "/klines", "Candlestick data (?symbol=&interval=&limit=)", s.handleKlines)
		s.route(api, "GET", "/symbols", "Available trading symbols", s.handleSymbols)

		// 公开策略市场（无需身份验证）
		s.route(api, "GET", "/strategies/public", "Public strategy market", s.handlePublicStrategies)
		s.route(api, "POST", "/strategies/estimate-tokens", "Estimate token usage for a strategy config", s.handleEstimateTokens)

		// 认证相关路由（无需身份验证）。
		// 这些路由按 IP 限流以削弱在线密码暴力破解；参见
		// ratelimit.go。公开块中的其他路由均为只读或
		// 幂等，因此限流仅作用于凭据端点。
		authRoutes := api.Group("/", rateLimitMiddleware(s.authLimiter))
		s.route(authRoutes, "POST", "/register", "Register new user", s.handleRegister)
		s.route(authRoutes, "POST", "/login", "User login, returns JWT token", s.handleLogin)
		// 安全：密码/账户恢复不通过 HTTP 暴露。一个
		// 未认证的恢复端点在任何公网部署中都是远程认证绕过
		// （确认短语位于前端并由 API 返回，因此它只是操作阻力，
		// 并非身份验证）。恢复功能现在是
		// 在主机上运行的本地 CLI —— `nofx reset-password` /
		// `nofx reset-account` —— 需要攻击者没有的 shell 访问权限。
		// 参见 cli.go。

		// 需要身份验证的路由
		protected := api.Group("/", s.authMiddleware())
		{
			// NOFXi 对话助手（ADK 运行时、持久化会话、
			// 用户作用域的类型化工具和需明确确认的操作）。
			s.route(protected, "GET", "/assistant/config", "Get NOFXi assistant model options", s.handleAssistantConfig)
			s.route(protected, "GET", "/assistant/sessions", "List current user's assistant conversations", s.handleAssistantSessions)
			s.route(protected, "GET", "/assistant/sessions/:id", "Get assistant conversation messages", s.handleAssistantSessionMessages)
			s.route(protected, "GET", "/assistant/sessions/:id/actions", "List assistant action previews for a conversation", s.handleAssistantSessionActions)
			s.route(protected, "DELETE", "/assistant/sessions/:id", "Delete an assistant conversation", s.handleAssistantSessionDelete)
			s.route(protected, "POST", "/assistant/chat", "Send a message to the NOFXi assistant", rateLimitHandler(s.assistantLimiter, s.handleAssistantChat))
			s.route(protected, "GET", "/assistant/actions/:id", "Get a pending assistant action", s.handleAssistantAction)
			s.route(protected, "POST", "/assistant/actions/:id/confirm", "Confirm and execute a pending assistant action", s.handleAssistantActionConfirm)
			s.route(protected, "POST", "/assistant/actions/:id/cancel", "Cancel a pending assistant action", s.handleAssistantActionCancel)

			// 登出（加入黑名单）
			s.route(protected, "POST", "/logout", "Logout (blacklist token)", s.handleLogout)

			// 系统健康快照（周期耗时/同步延迟/行情年龄/保护覆盖/未完结订单）
			s.route(protected, "GET", "/system/health", "Trading runtime health snapshot", s.handleSystemHealth)

			// 用户账户管理
			s.routeWithSchema(protected, "PUT", "/user/password", "Change current user password",
				`Body: {"new_password":"<string, min 8 chars>"}`,
				s.handleChangePassword)

			// 服务器 IP 查询（需要身份验证，用于白名单配置）
			s.route(protected, "GET", "/server-ip", "Get server public IP (for exchange whitelist)", s.handleGetServerIP)

			// AI 交易员管理
			s.routeWithSchema(protected, "GET", "/my-traders", "List user's traders with status",
				`Returns: [{"trader_id":"<EXACT id — use this as trader_id in all ?trader_id= queries and POST /traders/:id/start|stop>","trader_name":"<string>","is_running":<bool>}]
NOTE: The id field is "trader_id" (NOT "id"). Always read trader_id from this endpoint before querying data.`,
				s.handleTraderList)
			s.routeWithSchema(protected, "GET", "/traders/:id/config", "Get full trader configuration",
				`:id = trader_id from GET /api/my-traders`,
				s.handleGetTraderConfig)
			s.routeWithSchema(protected, "POST", "/traders", "Create a new AI trader",
				`Body: {"name":"<string, required>","ai_model_id":"<EXACT id field from GET /api/models — e.g. 'abc123_deepseek', NOT the provider name 'deepseek'>","exchange_id":"<EXACT id field from GET /api/exchanges — e.g. '05785d3b-841e-...', NOT the type name>","strategy_id":"<EXACT id field from GET /api/strategies>","scan_interval_minutes":<int, default 15, minimum 3>}
IMPORTANT: ai_model_id and exchange_id must be the full "id" value from the Account State, not the provider/type name.`,
				s.handleCreateTrader)
			s.routeConfirmable(protected, "PUT", "/traders/:id", "Update trader configuration",
				`:id = trader_id from GET /api/my-traders
Body: {"name":"<string>","ai_model_id":"<EXACT id from GET /api/models>","exchange_id":"<EXACT id from GET /api/exchanges>","strategy_id":"<EXACT id from GET /api/strategies>","scan_interval_minutes":<int, min 3>,"is_cross_margin":<bool>}
Only include fields you want to change.`,
				traderConfirmSpec(assistantpkg.ActionUpdateTrader, previewUpdateTrader), s.handleUpdateTrader)
			s.routeConfirmable(protected, "DELETE", "/traders/:id", "Delete trader",
				`:id = trader_id from GET /api/my-traders. Stops and permanently removes the trader and all its data.`,
				traderConfirmSpec(assistantpkg.ActionDeleteTrader, previewDeleteTrader), s.handleDeleteTrader)
			s.routeConfirmable(protected, "POST", "/traders/:id/start", "Start trader — begins live trading",
				`:id = trader_id from GET /api/my-traders. No request body needed. The trader must have a valid exchange and AI model configured.`,
				traderConfirmSpec(assistantpkg.ActionStartTrader, previewStartTrader), s.handleStartTrader)
			s.routeConfirmable(protected, "POST", "/traders/:id/stop", "Stop trader — halts live trading",
				`:id = trader_id from GET /api/my-traders. No request body needed. Gracefully stops the trading loop.`,
				traderConfirmSpec(assistantpkg.ActionStopTrader, previewStopTrader), s.handleStopTrader)
			s.routeConfirmable(protected, "PUT", "/traders/:id/prompt", "Override the trader's AI system prompt",
				`Body: {"prompt":"<string — the full custom prompt text>"}`,
				traderConfirmSpec(assistantpkg.ActionUpdateTraderPrm, previewUpdateTraderPrompt), s.handleUpdateTraderPrompt)
			s.routeWithSchema(protected, "POST", "/traders/:id/sync-balance", "Sync account balance from exchange",
				`:id = trader_id from GET /api/my-traders. No request body needed. Refreshes initial_balance from the exchange.`,
				s.handleSyncBalance)
			s.routeConfirmable(protected, "POST", "/traders/:id/close-position", "Force-close an open position",
				`:id = trader_id from GET /api/my-traders.
Body: {"symbol":"<string, e.g. BTCUSDT — must match an open position symbol from GET /api/positions>","side":"<LONG|SHORT>"}`,
				traderConfirmSpec(assistantpkg.ActionClosePosition, previewClosePosition), s.handleClosePosition)
			s.routeWithSchema(protected, "PUT", "/traders/:id/competition", "Toggle competition leaderboard visibility",
				`:id = trader_id from GET /api/my-traders.
Body: {"show_in_competition":<bool>}`,
				s.handleToggleCompetition)
			s.routeWithSchema(protected, "GET", "/traders/:id/grid-risk", "Get grid trading risk info",
				`:id = trader_id from GET /api/my-traders.`,
				s.handleGetGridRiskInfo)

			// AI 模型配置
			s.routeWithSchema(protected, "GET", "/models", "List AI model configs",
				`Returns: [{"id":"<EXACT id — use this as ai_model_id when creating/updating a trader>","name":"<display name>","provider":"<short provider name — NOT a valid id>","enabled":<bool>}]
CRITICAL: The "id" field (e.g. "abc123_deepseek") is what you must use for ai_model_id. The "provider" field ("deepseek") is NOT valid as an id.`,
				s.handleGetModelConfigs)
			s.routeWithSchema(protected, "PUT", "/models", "Configure an AI model provider",
				`Body: {"models":{"<model_id>":{"enabled":<bool>,"api_key":"<string>","custom_api_url":"<string, leave empty to use provider default>","custom_model_name":"<string, leave empty to use provider default>"}}}
model_id values: "openai","deepseek","qwen","kimi","grok","gemini","claude"
Defaults when custom fields empty: openai→api.openai.com/v1, deepseek→api.deepseek.com, qwen→dashscope.aliyuncs.com/compatible-mode/v1, kimi→api.moonshot.ai/v1, grok→api.x.ai/v1, gemini→generativelanguage.googleapis.com/v1beta/openai, claude→api.anthropic.com/v1`,
				s.handleUpdateModelConfigs)

			// 交易所配置
			s.routeWithSchema(protected, "GET", "/exchanges", "List exchange accounts",
				`Returns: [{"id":"<EXACT id — use this as exchange_id when creating/updating a trader>","exchange_type":"<e.g. okx, binance>","account_name":"<user label>","enabled":<bool>}]
CRITICAL: Always use the "id" field for exchange_id. Do not use "exchange_type" as an id.`,
				s.handleGetExchangeConfigs)
			s.routeWithSchema(protected, "GET", "/exchanges/account-state", "Get connection and balance state for each exchange account",
				`Returns: {"states":{"<exchange_id>":{"status":"ok|disabled|missing_credentials|invalid_credentials|permission_denied|unavailable","display_balance":"<string>","total_equity":<number>,"available_balance":<number>,"asset":"USDT|USDC","checked_at":"<RFC3339>","error_code":"<string>","error_message":"<string>"}}}
Use this endpoint to show balance and health in the exchange list without depending on traders.`,
				s.handleGetExchangeAccountStates)
			s.routeWithSchema(protected, "POST", "/exchanges", "Create a new exchange account",
				`Body: {"exchange_type":"<string>","account_name":"<string, user label>","enabled":true,"api_key":"<string>","secret_key":"<string>","passphrase":"<string, required for okx/gate/kucoin>"}
exchange_type values: "binance","bybit","okx","bitget","gate","kucoin","indodax" (CEX) | "hyperliquid","aster","lighter" (DEX)
Required fields by exchange:
  binance/bybit/bitget/indodax: api_key + secret_key
  okx/gate/kucoin: api_key + secret_key + passphrase
  hyperliquid: hyperliquid_wallet_addr + api_key (agent wallet private key)
  aster: aster_user + aster_signer + aster_private_key
  lighter: lighter_wallet_addr + lighter_private_key + lighter_api_key_private_key + lighter_api_key_index`,
				s.handleCreateExchange)
			s.routeWithSchema(protected, "PUT", "/exchanges", "Update an existing exchange account configuration",
				`Body: {"id":"<EXACT id from GET /api/exchanges>","exchange_type":"<string>","account_name":"<string>","enabled":<bool>,"api_key":"<string>","secret_key":"<string>","passphrase":"<string, for okx/gate/kucoin>"}
Use this to enable/disable an exchange or update API credentials. The "id" field is required to identify which exchange to update.`,
				s.handleUpdateExchangeConfigs)
			s.routeConfirmable(protected, "DELETE", "/exchanges/:id", "Delete exchange account",
				`:id = EXACT id from GET /api/exchanges. Permanently removes the exchange account and disconnects any traders using it.`,
				confirmSpecFor(assistantpkg.ActionDeleteExchange, "exchange",
					func(c *gin.Context) string { return c.Param("id") }, previewDeleteExchange), s.handleDeleteExchange)

			// Telegram 机器人配置
			s.routeWithSchema(protected, "GET", "/telegram", "Get Telegram bot configuration",
				`Returns: {"bot_token":"<string>","model_id":"<EXACT id of configured AI model>","chat_id":"<bound Telegram chat id, empty if not bound>"}`,
				s.handleGetTelegramConfig)
			s.routeWithSchema(protected, "POST", "/telegram", "Set Telegram bot token and AI model",
				`Body: {"bot_token":"<string — Telegram BotFather token>","model_id":"<EXACT id from GET /api/models>"}
Both fields are required. After saving, the user must send /start in Telegram to bind their account.`,
				s.handleUpdateTelegramConfig)
			s.routeWithSchema(protected, "POST", "/telegram/model", "Update Telegram bot AI model only",
				`Body: {"model_id":"<EXACT id from GET /api/models>"}`,
				s.handleUpdateTelegramModel)
			s.routeWithSchema(protected, "DELETE", "/telegram/binding", "Unbind Telegram account",
				`No body needed. Clears the Telegram chat_id binding so the user can re-bind with /start.`,
				s.handleUnbindTelegram)

			// 策略管理
			s.routeWithSchema(protected, "GET", "/strategies", "List user's strategies",
				`Returns: [{"id":"<EXACT id — use as strategy_id when creating/updating a trader>","name":"<string>","is_active":<bool>,"is_default":<bool>}]
CRITICAL: Always use the "id" field for strategy_id.`,
				s.handleGetStrategies)
			s.routeWithSchema(protected, "GET", "/strategies/active", "Get the currently active strategy",
				`Returns the strategy marked is_active=true for this user, or the system default. Use this to find which strategy is currently in use.`,
				s.handleGetActiveStrategy)
			s.routeWithSchema(protected, "GET", "/strategies/default-config", "Get default strategy config with all fields and sensible values — use as reference for building configs",
				`No parameters needed. Returns a complete StrategyConfig object with all fields populated with recommended defaults. Read this before building a custom config.`,
				s.handleGetDefaultStrategyConfig)
			s.route(protected, "POST", "/strategies/preview-prompt", "Preview the AI prompt that will be generated from a config", s.handlePreviewPrompt)
			s.route(protected, "POST", "/strategies/test-run", "Test-run strategy AI analysis", s.handleStrategyTestRun)
			s.route(protected, "GET", "/strategies/:id", "Get strategy by ID", s.handleGetStrategy)
			s.routeWithSchema(protected, "POST", "/strategies", "Create a new trading strategy",
				`Body: {"name":"<string, required>","description":"<string, optional>","lang":"zh|en","config":<StrategyConfig object, OPTIONAL — if omitted the system applies complete working defaults automatically (Hyperliquid top-10 volume coins, standard indicators, standard risk control)>}
IMPORTANT: For most use cases just POST {"name":"<name>"} — the backend fills everything in. Only include "config" when the user explicitly requests custom settings (specific coins, custom leverage, custom timeframes).

StrategyConfig fields:
  coin_source.source_type: "hyper_main" (Hyperliquid top coins by 24h volume; default) | "hyper_all" | "hyper_rank" | "static"
  coin_source.static_coins: explicit symbol list when source_type="static"
  coin_source.hyper_main_limit: number of top-volume Hyperliquid coins (default 10)
  coin_source.hyper_rank_category: "stock"|"commodity"|"index"|"forex"|"pre_ipo"|"crypto"|"all"
  coin_source.hyper_rank_direction: "gainers"|"losers"|"volume"
  coin_source.hyper_rank_limit: number of ranked coins (default 5, max 10)
  indicators.klines.primary_timeframe: "1m"|"3m"|"5m"|"15m"|"1h"|"4h" — scalping→"5m", trend/swing→"1h"/"4h"
  indicators.klines.primary_count: number of candles (20-100)
  indicators.klines.enable_multi_timeframe: true for trend/swing analysis
  indicators.klines.selected_timeframes: e.g. ["5m","15m","1h","4h"]
  indicators.enable_raw_klines: ALWAYS true (raw OHLCV required)
  indicators.enable_ema: true for trend-following (EMA crossover signals)
  indicators.enable_macd: true for trend + momentum confirmation
  indicators.enable_rsi: true for overbought/oversold, divergence detection
  indicators.enable_boll: true for volatility, range trading, breakout strategies
  indicators.enable_atr: true for volatility measurement and stop-loss sizing
  indicators.enable_volume: ALWAYS true
  indicators.enable_oi: ALWAYS true (open interest data)
  indicators.enable_funding_rate: ALWAYS true
  indicators.ema_periods: [20,50] default, [9,21] for faster signals
  indicators.rsi_periods: [7,14] default
  indicators.atr_periods: [14] default
  indicators.boll_periods: [20] default
  risk_control.max_positions: max simultaneous positions (1=single coin, 3=diversified, 5=wide)
  risk_control.btc_eth_max_leverage: BTC/ETH leverage (conservative:3-5, moderate:5-10, aggressive:10-20)
  risk_control.altcoin_max_leverage: altcoin leverage (usually lower than BTC leverage)
  risk_control.btc_eth_max_position_value_ratio: max position size as multiple of equity (default 5)
  risk_control.altcoin_max_position_value_ratio: default 1
  risk_control.max_margin_usage: 0.5-0.95 (default 0.9 = use up to 90% margin)
  risk_control.min_position_size: minimum USDT per trade (default 12)
  risk_control.min_risk_reward_ratio: minimum profit/loss ratio required (default 3 = 3:1)
  risk_control.min_confidence: minimum AI confidence to open position (default 75, range 60-90)
  prompt_sections.role_definition: describe the AI's trading persona and goal
  prompt_sections.trading_frequency: guidelines on how often to trade
  prompt_sections.entry_standards: conditions that must align before entering a position
  prompt_sections.decision_process: step-by-step decision-making framework`,
				s.handleCreateStrategy)
			s.routeWithSchema(protected, "PUT", "/strategies/:id", "Update an existing strategy — WORKFLOW: 1) GET /api/strategies/:id first to read current config 2) Merge your changes into the full config 3) PUT with complete merged config 4) GET again to verify saved values",
				`Body: {"name":"<string>","description":"<string>","config":<complete StrategyConfig — same structure as POST /api/strategies>}
IMPORTANT: config is merged with existing values server-side, but always send the complete section you are modifying.
After updating, always GET /api/strategies/:id to verify and show the user actual saved values.`,
				s.handleUpdateStrategy)
			s.routeConfirmable(protected, "DELETE", "/strategies/:id", "Delete strategy",
				`:id = EXACT id from GET /api/strategies. Cannot delete a strategy that is currently assigned to a running trader.`,
				confirmSpecFor(assistantpkg.ActionDeleteStrategy, "strategy",
					func(c *gin.Context) string { return c.Param("id") }, previewDeleteStrategy), s.handleDeleteStrategy)
			s.routeWithSchema(protected, "POST", "/strategies/:id/activate", "Mark a strategy as the active strategy for this user",
				`:id = EXACT id from GET /api/strategies.
No request body needed. Sets this strategy as is_active=true (and deactivates the previous active strategy).
After activating, create or update a trader with this strategy_id to apply it.`,
				s.handleActivateStrategy)
			s.routeWithSchema(protected, "POST", "/strategies/:id/duplicate", "Duplicate an existing strategy",
				`:id = EXACT id from GET /api/strategies. Creates a copy with " (copy)" appended to the name.`,
				s.handleDuplicateStrategy)

			// 指定交易员的数据（使用查询参数 ?trader_id=xxx）
			// 重要：所有 ?trader_id= 值必须严格等于 GET /api/my-traders 返回的 "trader_id" 字段
			s.routeWithSchema(protected, "GET", "/status", "Trader running status",
				`Query: ?trader_id=<EXACT trader_id from GET /api/my-traders>
Returns: {"is_running":<bool>,"trader_id":"<string>"}`,
				s.handleStatus)
			s.routeWithSchema(protected, "GET", "/account", "Account balance and equity",
				`Query: ?trader_id=<EXACT trader_id from GET /api/my-traders>
Returns: {"balance":<float>,"equity":<float>,"unrealized_pnl":<float>,"initial_balance":<float>,"total_return_pct":<float>}`,
				s.handleAccount)
			s.routeWithSchema(protected, "GET", "/positions", "Current open positions",
				`Query: ?trader_id=<EXACT trader_id from GET /api/my-traders>
Returns: [{"symbol":"<string>","side":"long|short","size":<float>,"entry_price":<float>,"mark_price":<float>,"unrealized_pnl":<float>,"leverage":<int>}]`,
				s.handlePositions)
			s.routeWithSchema(protected, "GET", "/positions/history", "Closed position history",
				`Query: ?trader_id=<EXACT trader_id from GET /api/my-traders>&limit=<int, default 20>`,
				s.handlePositionHistory)
			s.routeWithSchema(protected, "GET", "/trades", "Trade records",
				`Query: ?trader_id=<EXACT trader_id from GET /api/my-traders>&limit=<int, default 20>`,
				s.handleTrades)
			s.routeWithSchema(protected, "GET", "/orders", "All order records",
				`Query: ?trader_id=<EXACT trader_id from GET /api/my-traders>&limit=<int, default 20>`,
				s.handleOrders)
			s.routeWithSchema(protected, "GET", "/orders/:id/fills", "Order fill details",
				`:id = order id from GET /api/orders`,
				s.handleOrderFills)
			s.routeWithSchema(protected, "GET", "/open-orders", "Open orders currently on exchange",
				`Query: ?trader_id=<EXACT trader_id from GET /api/my-traders>`,
				s.handleOpenOrders)
			s.routeWithSchema(protected, "GET", "/decisions", "AI trading decisions (decision records)",
				`Query: ?trader_id=<EXACT trader_id from GET /api/my-traders>&limit=<int, default 20>
Returns: [{"id":"<string>","symbol":"<string>","action":"open_long|open_short|close_long|close_short|hold","confidence":<int>,"reasoning":"<string>","created_at":"<timestamp>"}]`,
				s.handleDecisions)
			s.routeWithSchema(protected, "GET", "/decisions/latest", "Latest AI decisions (most recent scan results)",
				`Query: ?trader_id=<EXACT trader_id from GET /api/my-traders>
Returns the most recent AI decision for each symbol analyzed in the last scan cycle.`,
				s.handleLatestDecisions)
			s.routeWithSchema(protected, "GET", "/statistics", "Trading performance statistics",
				`Query: ?trader_id=<EXACT trader_id from GET /api/my-traders>
Returns: {"total_trades":<int>,"winning_trades":<int>,"win_rate":<float>,"total_pnl":<float>,"sharpe_ratio":<float>,"max_drawdown":<float>}`,
				s.handleStatistics)
			s.routeWithSchema(protected, "GET", "/statistics/full", "Full trade-quality metrics (win rate, profit factor, Sharpe, max drawdown)",
				`Query: ?trader_id=<EXACT trader_id from GET /api/my-traders>
Returns: {"total_trades","win_trades","loss_trades","win_rate","profit_factor","sharpe_ratio","total_pnl","total_fee","avg_win","avg_loss","max_drawdown_pct"}`,
				s.handleStatisticsFull)

		}
	}
}

// handleHealth 健康检查
// 只返回存活状态（供容器健康检查使用）；运行细节见 GET /api/system/health。
func (s *Server) handleHealth(c *gin.Context) {
	c.JSON(http.StatusOK, gin.H{
		"status":  "ok",
		"time":    time.Now().UTC().Format(time.RFC3339),
		"details": "/api/system/health",
	})
}

// handleGetSystemConfig 获取系统配置（客户端需要知道的配置）
func (s *Server) handleGetSystemConfig(c *gin.Context) {
	userCount, _ := s.store.User().Count()
	c.JSON(http.StatusOK, gin.H{
		"initialized":      userCount > 0,
		"btc_eth_leverage": 10,
		"altcoin_leverage": 5,
	})
}

// handleGetServerIP 获取服务器 IP 地址（用于白名单配置）
func (s *Server) handleGetServerIP(c *gin.Context) {
	// 尝试通过第三方 API 获取公网 IP
	publicIP := getPublicIPFromAPI()

	// 如果第三方 API 失败，从网络接口获取第一个公网 IP
	if publicIP == "" {
		publicIP = getPublicIPFromInterface()
	}

	// 如果仍无法获取，返回错误
	if publicIP == "" {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Unable to get public IP address"})
		return
	}

	c.JSON(http.StatusOK, gin.H{
		"public_ip": publicIP,
		"message":   "Please add this IP address to the whitelist",
	})
}

// getPublicIPFromAPI 通过第三方 API 获取公网 IP（仅 IPv4）
func getPublicIPFromAPI() string {
	// 尝试多个公网 IP 查询服务（仅 IPv4 端点）
	services := []string{
		"https://api4.ipify.org?format=text", // 仅 IPv4
		"https://ipv4.icanhazip.com",         // 仅 IPv4
		"https://v4.ident.me",                // 仅 IPv4
		"https://api.ipify.org?format=text",  // 可能返回 IPv4 或 IPv6
	}

	client := &http.Client{
		Timeout: 5 * time.Second,
	}

	for _, service := range services {
		resp, err := client.Get(service)
		if err != nil {
			continue
		}
		defer resp.Body.Close()

		if resp.StatusCode == http.StatusOK {
			body := make([]byte, 128)
			n, err := resp.Body.Read(body)
			if err != nil && err.Error() != "EOF" {
				continue
			}

			ip := strings.TrimSpace(string(body[:n]))
			parsedIP := net.ParseIP(ip)
			// 验证是否为有效 IPv4 地址（不含 ":"）
			if parsedIP != nil && parsedIP.To4() != nil {
				return ip
			}
		}
	}

	return ""
}

// getPublicIPFromInterface 从网络接口获取第一个公网 IP
func getPublicIPFromInterface() string {
	interfaces, err := net.Interfaces()
	if err != nil {
		return ""
	}

	for _, iface := range interfaces {
		// 跳过已禁用的接口和回环接口
		if iface.Flags&net.FlagUp == 0 || iface.Flags&net.FlagLoopback != 0 {
			continue
		}

		addrs, err := iface.Addrs()
		if err != nil {
			continue
		}

		for _, addr := range addrs {
			var ip net.IP
			switch v := addr.(type) {
			case *net.IPNet:
				ip = v.IP
			case *net.IPAddr:
				ip = v.IP
			}

			if ip == nil || ip.IsLoopback() {
				continue
			}

			// 只考虑 IPv4 地址
			if ip.To4() != nil {
				ipStr := ip.String()
				// 排除私有 IP 地址范围
				if !isPrivateIP(ip) {
					return ipStr
				}
			}
		}
	}

	return ""
}

// isPrivateIP 判断是否为私有 IP 地址
func isPrivateIP(ip net.IP) bool {
	// 私有 IP 地址范围：
	// 10.0.0.0/8
	// 172.16.0.0/12
	// 192.168.0.0/16
	privateRanges := []string{
		"10.0.0.0/8",
		"172.16.0.0/12",
		"192.168.0.0/16",
	}

	for _, cidr := range privateRanges {
		_, subnet, _ := net.ParseCIDR(cidr)
		if subnet.Contains(ip) {
			return true
		}
	}

	return false
}

// getTraderFromQuery 从 ?trader_id= 查询参数解析交易员，
// 严格限定为已认证调用方本人。
//
// 所有权始终根据 store 中调用方自己的交易员列表强制执行。
// 我们特意从不回退到全局内存交易员 map
// （TraderManager 保存每个账户的交易员）：为调用方不拥有的交易员
// 返回其中的条目会造成跨租户数据泄露（IDOR）——
// 刚注册且没有自己交易员的用户原本可以传入任意
// 其他账户的 trader_id，读取其余额、仓位和 AI 决策。
func (s *Server) getTraderFromQuery(c *gin.Context) (*manager.TraderManager, string, error) {
	userID := c.GetString("user_id")
	traderID := c.Query("trader_id")

	// 确保用户的交易员已加载到内存。
	if err := s.traderManager.LoadUserTradersFromStore(s.store, userID); err != nil {
		logger.Infof("⚠️ 加载用户 %s 的交易员失败：%v", userID, err)
	}

	// 严格从调用方自己的交易员列表中解析。
	userTraders, err := s.store.Trader().List(userID)
	if err != nil {
		return nil, "", fmt.Errorf("failed to load traders for this account: %w", err)
	}
	if len(userTraders) == 0 {
		return nil, "", fmt.Errorf("No available traders")
	}

	if traderID == "" {
		// 未指定 trader_id —— 默认使用调用方的第一个交易员。
		return s.traderManager, userTraders[0].ID, nil
	}

	// 提供了 trader_id —— 它必须属于调用方。
	for _, t := range userTraders {
		if t.ID == traderID {
			return s.traderManager, traderID, nil
		}
	}
	return nil, "", fmt.Errorf("trader not found for this account")
}

// authMiddleware JWT 身份验证中间件
func (s *Server) authMiddleware() gin.HandlerFunc {
	return func(c *gin.Context) {
		authHeader := c.GetHeader("Authorization")
		if authHeader == "" {
			c.JSON(http.StatusUnauthorized, gin.H{"error": "Missing Authorization header"})
			c.Abort()
			return
		}

		// 检查 Bearer 令牌格式
		tokenParts := strings.Split(authHeader, " ")
		if len(tokenParts) != 2 || tokenParts[0] != "Bearer" {
			c.JSON(http.StatusUnauthorized, gin.H{"error": "Invalid Authorization format"})
			c.Abort()
			return
		}

		tokenString := tokenParts[1]

		// 黑名单检查
		if auth.IsTokenBlacklisted(tokenString) {
			c.JSON(http.StatusUnauthorized, gin.H{"error": "Token expired, please login again"})
			c.Abort()
			return
		}

		// 校验 JWT 令牌
		claims, err := auth.ValidateJWT(tokenString)
		if err != nil {
			logger.Errorf("[Auth] 无效令牌：%v", err)
			c.JSON(http.StatusUnauthorized, gin.H{"error": "Invalid or expired token"})
			c.Abort()
			return
		}

		// 将用户信息存入上下文
		c.Set("user_id", claims.UserID)
		c.Set("email", claims.Email)
		c.Next()
	}
}

// Start 启动服务器
func (s *Server) Start() error {
	addr := fmt.Sprintf(":%d", s.port)
	logger.Infof("🌐 API 服务器正在启动：http://localhost%s", addr)
	logger.Infof("📊 API 文档：")
	logger.Infof("  • GET  /api/health           - 健康检查")
	logger.Infof("  • GET  /api/traders          - 公开 AI 交易员排行榜前 50 名（无需认证）")
	logger.Infof("  • GET  /api/competition      - 公开竞赛数据（无需认证）")
	logger.Infof("  • GET  /api/top-traders      - 前 5 名交易员数据（无需认证，用于表现对比）")
	logger.Infof("  • GET  /api/equity-history?trader_id=xxx - 公开收益率历史数据（无需认证，用于竞赛）")
	logger.Infof("  • GET  /api/equity-history-batch?trader_ids=a,b,c - 批量获取历史数据（无需认证，用于优化表现对比）")
	logger.Infof("  • GET  /api/traders/:id/public-config - 公开交易员配置（无需认证，不含敏感信息）")
	logger.Infof("  • POST /api/traders          - 创建新的 AI 交易员")
	logger.Infof("  • DELETE /api/traders/:id    - 删除 AI 交易员")
	logger.Infof("  • POST /api/traders/:id/start - 启动 AI 交易员")
	logger.Infof("  • POST /api/traders/:id/stop  - 停止 AI 交易员")
	logger.Infof("  • GET  /api/models           - 获取 AI 模型配置")
	logger.Infof("  • PUT  /api/models           - 更新 AI 模型配置")
	logger.Infof("  • GET  /api/exchanges        - 获取交易所配置")
	logger.Infof("  • PUT  /api/exchanges        - 更新交易所配置")
	logger.Infof("  • GET  /api/status?trader_id=xxx     - 指定交易员的系统状态")
	logger.Infof("  • GET  /api/account?trader_id=xxx    - 指定交易员的账户信息")
	logger.Infof("  • GET  /api/positions?trader_id=xxx  - 指定交易员的仓位列表")
	logger.Infof("  • GET  /api/decisions?trader_id=xxx  - 指定交易员的决策日志")
	logger.Infof("  • GET  /api/decisions/latest?trader_id=xxx - 指定交易员的最新决策")
	logger.Infof("  • GET  /api/statistics?trader_id=xxx - 指定交易员的统计信息")
	logger.Infof("  • GET  /api/system/health - 交易运行健康快照（周期耗时/同步延迟/行情年龄/保护覆盖）")
	logger.Info()

	s.httpServer = &http.Server{
		Addr:    addr,
		Handler: s.router,
	}
	return s.httpServer.ListenAndServe()
}

// Shutdown 优雅关闭服务器
func (s *Server) Shutdown() error {
	if s.httpServer == nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	return s.httpServer.Shutdown(ctx)
}

// SetTelegramReloadCh 设置用于通知 Telegram 机器人重新加载的通道
func (s *Server) SetTelegramReloadCh(ch chan<- struct{}) {
	s.telegramReloadCh = ch
}

package config

import (
	"fmt"
	"nofx/mcp"
	"nofx/telemetry"
	"os"
	"strconv"
	"strings"
)

// insecureDefaultJWTSecret 是历史遗留的默认回退值。当
// JWT_SECRET 与之匹配（或缺失）时拒绝启动，可防止服务器在无提示的情况下使用
// 众所周知的密钥签发令牌。
const insecureDefaultJWTSecret = "default-jwt-secret-change-in-production"

// minJWTSecretLength 是 HS256 签名密钥可接受的最小字节长度。
// 短于 32 字节的 HS256 密钥可被暴力破解。
const minJWTSecretLength = 32

// 全局配置实例
var global *Config

// Config 是全局配置（从 .env 加载）
// 仅包含真正的全局配置，交易相关配置位于 trader/strategy 层
type Config struct {
	// 服务配置
	APIServerPort int
	JWTSecret     string

	// 数据库配置
	DBType     string // sqlite 或 postgres
	DBPath     string // SQLite 数据库文件路径
	DBHost     string // PostgreSQL 主机
	DBPort     int    // PostgreSQL 端口
	DBUser     string // PostgreSQL 用户
	DBPassword string // PostgreSQL 密码
	DBName     string // PostgreSQL 数据库名
	DBSSLMode  string // PostgreSQL SSL 模式

	// 安全配置
	// TransportEncryption 启用浏览器端 API 密钥加密
	// 需要 HTTPS 或 localhost。通过 IP 进行 HTTP 访问时设为 false。
	TransportEncryption bool

	// ConfirmationRequired 对高风险写操作（启动/停止/删除交易员、手动平仓、
	// 覆盖交易员配置与提示词）启用服务端双阶段确认：无确认令牌的请求
	// 返回 confirmation_required 预览。默认关闭；在所有写客户端（Web、
	// Telegram）升级为两步调用后再开启。
	ConfirmationRequired bool

	// WSPushEnabled 启用 /api/ws 实时推送（持仓/订单/决策/净值四个频道）。
	// 默认关闭，HTTP 轮询路径不受影响；前端接入推送后轮询降级为兜底。
	WSPushEnabled bool

	// 体验改进（匿名使用统计）
	// 帮助我们了解产品使用情况并改进体验
	// 设置 EXPERIENCE_IMPROVEMENT=false 可禁用
	ExperienceImprovement bool

	// 行情数据供应商 API Key
	AlpacaAPIKey    string // 用于美股的 Alpaca API 密钥
	AlpacaSecretKey string // Alpaca 密钥
	TwelveDataKey   string // 用于外汇和金属的 TwelveData API 密钥

}

// MustInit 初始化全局配置，失败时触发 panic。应在 main() 中调用，以便
// 进程在不安全的配置下（例如默认 JWT 密钥）拒绝启动。
func MustInit() {
	if err := initConfig(); err != nil {
		panic(fmt.Sprintf("config: %v", err))
	}
}

// Init 从 .env 初始化全局配置。在 main 中优先使用 MustInit。
func Init() {
	if err := initConfig(); err != nil {
		// 对测试、工具等非 main 调用方保留历史上的软失败行为；
		// 调用方仍可通过 Get() 返回 nil 感知错误。
		fmt.Fprintf(os.Stderr, "配置初始化失败：%v\n", err)
	}
}

func initConfig() error {
	cfg := &Config{
		APIServerPort:         8080,
		ExperienceImprovement: true, // 默认启用，用于帮助改进产品
		// 数据库默认值
		DBType:    "sqlite",
		DBPath:    "data/data.db",
		DBHost:    "localhost",
		DBPort:    5432,
		DBUser:    "postgres",
		DBName:    "nofx",
		DBSSLMode: "disable",
	}

	// 从环境变量加载
	if v := os.Getenv("JWT_SECRET"); v != "" {
		cfg.JWTSecret = strings.TrimSpace(v)
	}
	if cfg.JWTSecret == "" {
		return fmt.Errorf("JWT_SECRET is required (set a random %d+ byte value in .env)", minJWTSecretLength)
	}
	if cfg.JWTSecret == insecureDefaultJWTSecret {
		return fmt.Errorf("JWT_SECRET matches the insecure default; generate a fresh random value (e.g. `openssl rand -base64 48`)")
	}
	if len(cfg.JWTSecret) < minJWTSecretLength {
		return fmt.Errorf("JWT_SECRET must be at least %d bytes (got %d); generate via `openssl rand -base64 48`", minJWTSecretLength, len(cfg.JWTSecret))
	}

	if v := os.Getenv("API_SERVER_PORT"); v != "" {
		if port, err := strconv.Atoi(v); err == nil && port > 0 {
			cfg.APIServerPort = port
		}
	}

	// 传输加密：默认关闭，便于部署
	// 设置 TRANSPORT_ENCRYPTION=true 启用（需要 HTTPS 或 localhost）
	if v := os.Getenv("TRANSPORT_ENCRYPTION"); v != "" {
		cfg.TransportEncryption = strings.ToLower(v) == "true"
	}

	// 高风险写操作服务端确认：默认关闭，保持旧行为。
	// 设置 CONFIRMATION_REQUIRED=true 启用。
	if v := os.Getenv("CONFIRMATION_REQUIRED"); v != "" {
		cfg.ConfirmationRequired = strings.ToLower(v) == "true"
	}

	// 实时推送：默认关闭，保持轮询行为。
	// 设置 WS_PUSH_ENABLED=true 启用 /api/ws。
	if v := os.Getenv("WS_PUSH_ENABLED"); v != "" {
		cfg.WSPushEnabled = strings.ToLower(v) == "true"
	}

	// 体验改进：匿名使用统计
	// 默认启用，设置 EXPERIENCE_IMPROVEMENT=false 可禁用
	if v := os.Getenv("EXPERIENCE_IMPROVEMENT"); v != "" {
		cfg.ExperienceImprovement = strings.ToLower(v) != "false"
	}

	// 行情数据供应商 API Key
	cfg.AlpacaAPIKey = os.Getenv("ALPACA_API_KEY")
	cfg.AlpacaSecretKey = os.Getenv("ALPACA_SECRET_KEY")
	cfg.TwelveDataKey = os.Getenv("TWELVEDATA_API_KEY")

	// 数据库配置
	if v := os.Getenv("DB_TYPE"); v != "" {
		cfg.DBType = strings.ToLower(v)
	}
	if v := os.Getenv("DB_PATH"); v != "" {
		cfg.DBPath = v
	}
	if v := os.Getenv("DB_HOST"); v != "" {
		cfg.DBHost = v
	}
	if v := os.Getenv("DB_PORT"); v != "" {
		if port, err := strconv.Atoi(v); err == nil && port > 0 {
			cfg.DBPort = port
		}
	}
	if v := os.Getenv("DB_USER"); v != "" {
		cfg.DBUser = v
	}
	if v := os.Getenv("DB_PASSWORD"); v != "" {
		cfg.DBPassword = v
	}
	if v := os.Getenv("DB_NAME"); v != "" {
		cfg.DBName = v
	}
	if v := os.Getenv("DB_SSLMODE"); v != "" {
		cfg.DBSSLMode = v
	}

	global = cfg

	// 初始化体验改进功能（安装 ID 将在数据库初始化后设置）
	telemetry.Init(cfg.ExperienceImprovement, "")

	// 设置 AI token 用量追踪回调
	mcp.TokenUsageCallback = func(usage mcp.TokenUsage) {
		telemetry.TrackAIUsage(telemetry.AIUsageEvent{
			ModelProvider: usage.Provider,
			ModelName:     usage.Model,
			InputTokens:   usage.PromptTokens,
			OutputTokens:  usage.CompletionTokens,
		})
	}
	return nil
}

// Get 返回全局配置
func Get() *Config {
	if global == nil {
		Init()
	}
	return global
}

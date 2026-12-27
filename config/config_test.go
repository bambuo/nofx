package config

import (
	"strings"
	"testing"
)

func clearConfigEnv(t *testing.T) {
	t.Helper()
	for _, k := range []string{
		"JWT_SECRET", "API_SERVER_PORT", "TRANSPORT_ENCRYPTION", "CONFIRMATION_REQUIRED",
		"WS_PUSH_ENABLED", "EXPERIENCE_IMPROVEMENT", "ALPACA_API_KEY", "ALPACA_SECRET_KEY",
		"TWELVEDATA_API_KEY", "DB_TYPE", "DB_PATH", "DB_HOST", "DB_PORT", "DB_USER",
		"DB_PASSWORD", "DB_NAME", "DB_SSLMODE",
	} {
		t.Setenv(k, "")
	}
}

func TestInitConfigRejectsWeakJWTSecrets(t *testing.T) {
	cases := []struct {
		name   string
		secret string
		want   string
	}{
		{"missing", "", "JWT_SECRET is required"},
		{"insecure default", insecureDefaultJWTSecret, "insecure default"},
		{"too short", "short-secret", "at least 32"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			clearConfigEnv(t)
			t.Setenv("JWT_SECRET", tc.secret)
			err := initConfig()
			if err == nil {
				t.Fatal("不安全的 JWT 密钥应拒绝启动")
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("错误应包含 %q，实际：%v", tc.want, err)
			}
		})
	}
}

func TestInitConfigDefaults(t *testing.T) {
	clearConfigEnv(t)
	t.Setenv("JWT_SECRET", strings.Repeat("a", 32))

	if err := initConfig(); err != nil {
		t.Fatalf("initConfig: %v", err)
	}
	cfg := Get()
	if cfg == nil {
		t.Fatal("Get() 应返回配置")
	}
	if cfg.APIServerPort != 8080 {
		t.Fatalf("默认端口应为 8080，实际 %d", cfg.APIServerPort)
	}
	if cfg.DBType != "sqlite" || cfg.DBPath != "data/data.db" {
		t.Fatalf("默认数据库配置错误：type=%q path=%q", cfg.DBType, cfg.DBPath)
	}
	if cfg.DBHost != "localhost" || cfg.DBPort != 5432 || cfg.DBUser != "postgres" ||
		cfg.DBName != "nofx" || cfg.DBSSLMode != "disable" {
		t.Fatalf("默认 PostgreSQL 配置错误：%+v", cfg)
	}
	if cfg.TransportEncryption || cfg.ConfirmationRequired || cfg.WSPushEnabled {
		t.Fatalf("安全开关默认应为关闭：%+v", cfg)
	}
	if !cfg.ExperienceImprovement {
		t.Fatal("EXPERIENCE_IMPROVEMENT 默认应开启")
	}
}

func TestInitConfigEnvOverrides(t *testing.T) {
	clearConfigEnv(t)
	t.Setenv("JWT_SECRET", strings.Repeat("b", 48))
	t.Setenv("API_SERVER_PORT", "9090")
	t.Setenv("TRANSPORT_ENCRYPTION", "TRUE")
	t.Setenv("CONFIRMATION_REQUIRED", "true")
	t.Setenv("WS_PUSH_ENABLED", "true")
	t.Setenv("EXPERIENCE_IMPROVEMENT", "false")
	t.Setenv("DB_TYPE", "Postgres")
	t.Setenv("DB_PATH", "/tmp/custom.db")
	t.Setenv("DB_HOST", "db.internal")
	t.Setenv("DB_PORT", "5433")
	t.Setenv("DB_USER", "nofx_user")
	t.Setenv("DB_PASSWORD", "secret")
	t.Setenv("DB_NAME", "nofx_prod")
	t.Setenv("DB_SSLMODE", "require")
	t.Setenv("ALPACA_API_KEY", "alp")
	t.Setenv("ALPACA_SECRET_KEY", "alp-secret")
	t.Setenv("TWELVEDATA_API_KEY", "td")

	if err := initConfig(); err != nil {
		t.Fatalf("initConfig: %v", err)
	}
	cfg := Get()
	if cfg.APIServerPort != 9090 {
		t.Fatalf("APIServerPort = %d", cfg.APIServerPort)
	}
	if !cfg.TransportEncryption || !cfg.ConfirmationRequired || !cfg.WSPushEnabled {
		t.Fatalf("开关应被环境变量开启：%+v", cfg)
	}
	if cfg.ExperienceImprovement {
		t.Fatal("EXPERIENCE_IMPROVEMENT=false 应关闭体验改进")
	}
	if cfg.DBType != "postgres" {
		t.Fatalf("DB_TYPE 应规范化为小写，实际 %q", cfg.DBType)
	}
	if cfg.DBPath != "/tmp/custom.db" || cfg.DBHost != "db.internal" || cfg.DBPort != 5433 ||
		cfg.DBUser != "nofx_user" || cfg.DBPassword != "secret" || cfg.DBName != "nofx_prod" || cfg.DBSSLMode != "require" {
		t.Fatalf("DB 配置覆盖失败：%+v", cfg)
	}
	if cfg.AlpacaAPIKey != "alp" || cfg.AlpacaSecretKey != "alp-secret" || cfg.TwelveDataKey != "td" {
		t.Fatalf("行情密钥覆盖失败：%+v", cfg)
	}
}

func TestInitConfigIgnoresInvalidNumbers(t *testing.T) {
	clearConfigEnv(t)
	t.Setenv("JWT_SECRET", strings.Repeat("c", 32))
	t.Setenv("API_SERVER_PORT", "abc")
	t.Setenv("DB_PORT", "0")

	if err := initConfig(); err != nil {
		t.Fatalf("initConfig: %v", err)
	}
	cfg := Get()
	if cfg.APIServerPort != 8080 {
		t.Fatalf("非法 API_SERVER_PORT 应保持默认 8080，实际 %d", cfg.APIServerPort)
	}
	if cfg.DBPort != 5432 {
		t.Fatalf("非法 DB_PORT 应保持默认 5432，实际 %d", cfg.DBPort)
	}
}

func TestMustInitPanicsOnInvalidConfig(t *testing.T) {
	clearConfigEnv(t)
	orig := global
	t.Cleanup(func() { global = orig })

	defer func() {
		if r := recover(); r == nil {
			t.Fatal("MustInit 在配置不安全时应 panic 拒绝启动")
		}
	}()
	MustInit()
}

func TestGetInitializesWhenNil(t *testing.T) {
	clearConfigEnv(t)
	t.Setenv("JWT_SECRET", strings.Repeat("d", 40))
	orig := global
	global = nil
	t.Cleanup(func() { global = orig })

	cfg := Get()
	if cfg == nil || cfg.JWTSecret == "" {
		t.Fatalf("Get() 应在全局未初始化时自动初始化，实际：%+v", cfg)
	}
}

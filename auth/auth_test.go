package auth

import (
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
)

func withJWTSecret(t *testing.T, secret string) {
	t.Helper()
	orig := JWTSecret
	SetJWTSecret(secret)
	t.Cleanup(func() { SetJWTSecret(string(orig)) })
}

func TestHashPasswordAndCheck(t *testing.T) {
	password := "correct horse battery staple"
	hash, err := HashPassword(password)
	if err != nil {
		t.Fatalf("HashPassword: %v", err)
	}
	if hash == password || strings.Contains(hash, password) {
		t.Fatal("哈希结果不得包含明文密码")
	}
	if !CheckPassword(password, hash) {
		t.Fatal("正确密码应校验通过")
	}
	if CheckPassword("wrong-password", hash) {
		t.Fatal("错误密码不应校验通过")
	}
	if CheckPassword("", hash) {
		t.Fatal("空密码不应校验通过")
	}

	// bcrypt 加盐：同一密码两次哈希结果不同。
	hash2, err := HashPassword(password)
	if err != nil {
		t.Fatalf("HashPassword(2): %v", err)
	}
	if hash == hash2 {
		t.Fatal("同一密码两次哈希应不同（加盐）")
	}
}

func TestGenerateAndValidateJWT(t *testing.T) {
	withJWTSecret(t, "test-secret-that-is-long-enough-0123456789")

	before := time.Now()
	token, err := GenerateJWT("user-1", "user@example.com")
	if err != nil {
		t.Fatalf("GenerateJWT: %v", err)
	}
	if token == "" {
		t.Fatal("应生成非空令牌")
	}

	claims, err := ValidateJWT(token)
	if err != nil {
		t.Fatalf("ValidateJWT: %v", err)
	}
	if claims.UserID != "user-1" || claims.Email != "user@example.com" {
		t.Fatalf("claims 不匹配：%+v", claims)
	}
	if claims.Issuer != "nofxAI" {
		t.Fatalf("Issuer = %q", claims.Issuer)
	}
	if claims.ExpiresAt == nil {
		t.Fatal("缺少过期时间")
	}
	ttl := claims.ExpiresAt.Time.Sub(before)
	if ttl < 23*time.Hour || ttl > 25*time.Hour {
		t.Fatalf("过期时间应在 24 小时左右，实际 %v", ttl)
	}
}

func TestValidateJWTRejectsInvalidTokens(t *testing.T) {
	withJWTSecret(t, "test-secret-that-is-long-enough-0123456789")

	t.Run("malformed", func(t *testing.T) {
		if _, err := ValidateJWT("not-a-jwt"); err == nil {
			t.Fatal("畸形令牌应被拒绝")
		}
		if _, err := ValidateJWT(""); err == nil {
			t.Fatal("空令牌应被拒绝")
		}
	})

	t.Run("foreign secret", func(t *testing.T) {
		claims := Claims{
			UserID: "user-1",
			Email:  "user@example.com",
			RegisteredClaims: jwt.RegisteredClaims{
				ExpiresAt: jwt.NewNumericDate(time.Now().Add(time.Hour)),
				IssuedAt:  jwt.NewNumericDate(time.Now()),
				Issuer:    "nofxAI",
			},
		}
		token := jwt.NewWithClaims(jwt.SigningMethodHS256, claims)
		signed, err := token.SignedString([]byte("another-secret-that-is-also-long-enough-999"))
		if err != nil {
			t.Fatal(err)
		}
		if _, err := ValidateJWT(signed); err == nil {
			t.Fatal("其他密钥签发的令牌应被拒绝")
		}
	})

	t.Run("expired", func(t *testing.T) {
		claims := Claims{
			UserID: "user-1",
			Email:  "user@example.com",
			RegisteredClaims: jwt.RegisteredClaims{
				ExpiresAt: jwt.NewNumericDate(time.Now().Add(-time.Hour)),
				IssuedAt:  jwt.NewNumericDate(time.Now().Add(-2 * time.Hour)),
				Issuer:    "nofxAI",
			},
		}
		signed, err := jwt.NewWithClaims(jwt.SigningMethodHS256, claims).SignedString(JWTSecret)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := ValidateJWT(signed); err == nil {
			t.Fatal("过期令牌应被拒绝")
		}
	})

	t.Run("non-HMAC signing method", func(t *testing.T) {
		claims := Claims{
			UserID: "user-1",
			RegisteredClaims: jwt.RegisteredClaims{
				ExpiresAt: jwt.NewNumericDate(time.Now().Add(time.Hour)),
			},
		}
		signed, err := jwt.NewWithClaims(jwt.SigningMethodNone, claims).
			SignedString(jwt.UnsafeAllowNoneSignatureType)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := ValidateJWT(signed); err == nil {
			t.Fatal("非 HMAC 签名方法的令牌应被拒绝")
		}
	})
}

func TestBlacklistTokenLifecycle(t *testing.T) {
	const active = "blacklist-test-active-token"
	const expired = "blacklist-test-expired-token"

	if IsTokenBlacklisted(active) {
		t.Fatal("未加入黑名单的令牌不应命中")
	}

	BlacklistToken(active, time.Now().Add(time.Hour))
	if !IsTokenBlacklisted(active) {
		t.Fatal("已加入黑名单的令牌应被命中")
	}

	// 过期条目在查询时自动清理并返回 false。
	BlacklistToken(expired, time.Now().Add(-time.Minute))
	if IsTokenBlacklisted(expired) {
		t.Fatal("已过期的黑名单条目不应命中")
	}
	if !IsTokenBlacklisted(active) {
		t.Fatal("清理其他条目不应影响仍有效的黑名单项")
	}
}

func TestBlacklistConcurrentAccess(t *testing.T) {
	var wg sync.WaitGroup
	for i := 0; i < 16; i++ {
		wg.Add(1)
		go func(n int) {
			defer wg.Done()
			token := "concurrent-token-" + string(rune('a'+n))
			BlacklistToken(token, time.Now().Add(time.Hour))
			_ = IsTokenBlacklisted(token)
		}(i)
	}
	wg.Wait()
}

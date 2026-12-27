package api

import (
	"math"
	"net/http"
	"sync"
	"time"

	"github.com/gin-gonic/gin"
)

// ipRateLimiter 是轻量、无依赖的令牌桶限流器，以
// 客户端 IP 为键。它用于限制未认证的认证端点
// （登录/注册），抵御在线暴力破解攻击。
//
// 设计说明：
//   - 每个 IP 一个令牌桶并延迟补充（无后台 goroutine）。
//   - 空闲令牌桶会被机会式淘汰，因此大量不同来源
//     IP（例如伪造的 X-Forwarded-For）无法让 map 无限增长。
//   - 这是限流器而非认证器。在反向代理后方，
//     实际键取决于 gin 的 ClientIP() 解析结果；在代理处
//     终止 TLS 的运维人员应配置受信任代理，使 ClientIP()
//     反映真实对端，而非可伪造的请求头。
type ipRateLimiter struct {
	mu      sync.Mutex
	buckets map[string]*rlBucket
	rate    float64 // 每秒补充的令牌数
	burst   float64 // 最大令牌数（以及初始填充量）
	lastGC  time.Time
}

type rlBucket struct {
	tokens float64
	last   time.Time
}

// newIPRateLimiter 创建限流器，允许最多 `burst` 次请求的突发，
// 之后每个客户端 IP 以 `ratePerSec` 令牌/秒补充。
func newIPRateLimiter(ratePerSec, burst float64) *ipRateLimiter {
	return &ipRateLimiter{
		buckets: make(map[string]*rlBucket),
		rate:    ratePerSec,
		burst:   burst,
	}
}

// allow 报告在 now 时刻是否允许来自 key 的请求，允许时消耗
// 一个令牌。
func (l *ipRateLimiter) allow(key string, now time.Time) bool {
	l.mu.Lock()
	defer l.mu.Unlock()

	// 机会式 GC：丢弃空闲超过 10 分钟的令牌桶。即使遭遇伪造 IP 洪泛，
	// 无需后台 goroutine 也能限制内存。
	if l.lastGC.IsZero() {
		l.lastGC = now
	}
	if now.Sub(l.lastGC) > time.Minute {
		for k, b := range l.buckets {
			if now.Sub(b.last) > 10*time.Minute {
				delete(l.buckets, k)
			}
		}
		l.lastGC = now
	}

	b, ok := l.buckets[key]
	if !ok {
		b = &rlBucket{tokens: l.burst, last: now}
		l.buckets[key] = b
	}

	// 根据已过时间补充令牌，上限为 burst。
	elapsed := now.Sub(b.last).Seconds()
	if elapsed > 0 {
		b.tokens = math.Min(l.burst, b.tokens+elapsed*l.rate)
		b.last = now
	}

	if b.tokens < 1 {
		return false
	}
	b.tokens--
	return true
}

// reject 检查并消耗 key 的一个令牌；超限时写 429 并中止。
func (l *ipRateLimiter) reject(c *gin.Context) bool {
	if l.allow(c.ClientIP(), time.Now()) {
		return false
	}
	c.Header("Retry-After", "60")
	c.JSON(http.StatusTooManyRequests, gin.H{
		"error": "Too many requests. Please slow down and try again in a minute.",
	})
	c.Abort()
	return true
}

// rateLimitMiddleware 按客户端 IP 限制请求速率，调用方超过配置速率时
// 返回 429。
func rateLimitMiddleware(l *ipRateLimiter) gin.HandlerFunc {
	return func(c *gin.Context) {
		if l.reject(c) {
			return
		}
		c.Next()
	}
}

// rateLimitHandler 给单个高成本端点套独立预算（如助手对话触发 LLM 调用）。
func rateLimitHandler(l *ipRateLimiter, h gin.HandlerFunc) gin.HandlerFunc {
	return func(c *gin.Context) {
		if l.reject(c) {
			return
		}
		h(c)
	}
}

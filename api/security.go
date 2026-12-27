package api

import (
	"os"
	"strings"

	"nofx/logger"

	"github.com/gin-gonic/gin"
)

// defaultTrustedProxyCIDRs 是 TRUSTED_PROXIES 未设置时的回退：回环 + RFC1918。
// 该拓扑覆盖「同机 nginx / docker 网络代理到后端」的常规部署；公网直连时
// 未受信来源的 X-Forwarded-For 一律被忽略，登录限流键无法被伪造。
var defaultTrustedProxyCIDRs = []string{
	"127.0.0.0/8",
	"::1/128",
	"10.0.0.0/8",
	"172.16.0.0/12",
	"192.168.0.0/16",
}

// parseTrustedProxies 解析逗号分隔的 TRUSTED_PROXIES（IP/CIDR）。
// 配置了无效条目时记录警告并回退默认集合，绝不放大信任面。
func parseTrustedProxies(raw string) []string {
	if strings.TrimSpace(raw) == "" {
		return defaultTrustedProxyCIDRs
	}
	var out []string
	for _, p := range strings.Split(raw, ",") {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	if len(out) == 0 {
		return defaultTrustedProxyCIDRs
	}
	return out
}

// applyTrustedProxies 显式设置 gin 的可信代理。gin 默认信任全部来源，
// 会让 ClientIP()（限流键）采信任意客户端伪造的 X-Forwarded-For。
func applyTrustedProxies(r *gin.Engine) {
	proxies := parseTrustedProxies(strings.TrimSpace(os.Getenv("TRUSTED_PROXIES")))
	if err := r.SetTrustedProxies(proxies); err != nil {
		logger.Warnf("[安全] TRUSTED_PROXIES 解析失败，回退默认集合：%v", err)
		_ = r.SetTrustedProxies(defaultTrustedProxyCIDRs)
	}
}

// cspReportOnly 是内容安全策略观察值：覆盖 TradingView 外链脚本/iframe 与
// GitHub API 直连等已知外部资源；确认无误报后可收敛为强制 CSP。
// 前端大量使用内联 style（React style 属性），style-src 必须放行 unsafe-inline。
const cspReportOnly = "default-src 'self'; " +
	"script-src 'self' https://s3.tradingview.com https://www.tradingview.com; " +
	"style-src 'self' 'unsafe-inline'; " +
	"img-src 'self' data: blob: https:; " +
	"font-src 'self' data:; " +
	"connect-src 'self' ws: wss: https://api.github.com; " +
	"frame-src https://s3.tradingview.com https://www.tradingview.com; " +
	"object-src 'none'; base-uri 'self'; frame-ancestors 'none'"

// securityHeadersMiddleware 为所有响应添加基础安全头。
// HSTS 仅在请求本身走 TLS 时输出（TLS 在代理处终止时由边缘配置负责）。
func securityHeadersMiddleware() gin.HandlerFunc {
	return func(c *gin.Context) {
		h := c.Writer.Header()
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("X-Frame-Options", "DENY")
		h.Set("Referrer-Policy", "strict-origin-when-cross-origin")
		h.Set("Permissions-Policy", "camera=(), microphone=(), geolocation=()")
		h.Set("Content-Security-Policy-Report-Only", cspReportOnly)
		if c.Request.TLS != nil {
			h.Set("Strict-Transport-Security", "max-age=31536000; includeSubDomains")
		}
		c.Next()
	}
}

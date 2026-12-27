package api

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
)

func TestParseTrustedProxies(t *testing.T) {
	got := parseTrustedProxies("")
	if len(got) != len(defaultTrustedProxyCIDRs) {
		t.Fatalf("空配置应回退默认集合，实际 %v", got)
	}
	got = parseTrustedProxies("1.2.3.4, 10.0.0.0/8 ,")
	if len(got) != 2 || got[0] != "1.2.3.4" || got[1] != "10.0.0.0/8" {
		t.Fatalf("解析结果错误：%v", got)
	}
	if got = parseTrustedProxies("   "); len(got) != len(defaultTrustedProxyCIDRs) {
		t.Fatalf("全空白应回退默认集合：%v", got)
	}
}

// 默认信任回环：来自 127.0.0.1 的请求，X-Forwarded-For 生效。
func TestApplyTrustedProxiesLoopbackTrusted(t *testing.T) {
	t.Setenv("TRUSTED_PROXIES", "")
	gin.SetMode(gin.TestMode)
	r := gin.New()
	applyTrustedProxies(r)
	r.GET("/whoami", func(c *gin.Context) { c.String(http.StatusOK, c.ClientIP()) })

	srv := httptest.NewServer(r)
	defer srv.Close()
	req, _ := http.NewRequest("GET", srv.URL+"/whoami", nil)
	req.Header.Set("X-Forwarded-For", "8.8.8.8")
	resp, err := srv.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	buf := make([]byte, 64)
	n, _ := resp.Body.Read(buf)
	if ip := string(buf[:n]); ip != "8.8.8.8" {
		t.Fatalf("回环默认受信时应采信 XFF，实际 ClientIP=%q", ip)
	}
}

// 自定义且不含回环：直连请求的 XFF 必须被忽略（限流键不可伪造）。
func TestApplyTrustedProxiesRejectsSpoofedXFF(t *testing.T) {
	t.Setenv("TRUSTED_PROXIES", "1.1.1.1")
	gin.SetMode(gin.TestMode)
	r := gin.New()
	applyTrustedProxies(r)
	r.GET("/whoami", func(c *gin.Context) { c.String(http.StatusOK, c.ClientIP()) })

	srv := httptest.NewServer(r)
	defer srv.Close()
	req, _ := http.NewRequest("GET", srv.URL+"/whoami", nil)
	req.Header.Set("X-Forwarded-For", "8.8.8.8")
	resp, err := srv.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	buf := make([]byte, 64)
	n, _ := resp.Body.Read(buf)
	if ip := string(buf[:n]); ip != "127.0.0.1" {
		t.Fatalf("未受信来源应忽略伪造 XFF，实际 ClientIP=%q", ip)
	}
}

func TestSecurityHeadersMiddleware(t *testing.T) {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.Use(securityHeadersMiddleware())
	r.GET("/t", func(c *gin.Context) { c.String(http.StatusOK, "ok") })

	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest("GET", "/t", nil))
	h := w.Header()
	for name, want := range map[string]string{
		"X-Content-Type-Options": "nosniff",
		"X-Frame-Options":        "DENY",
		"Referrer-Policy":        "strict-origin-when-cross-origin",
	} {
		if got := h.Get(name); got != want {
			t.Fatalf("%s = %q，预期 %q", name, got, want)
		}
	}
	if h.Get("Content-Security-Policy-Report-Only") == "" {
		t.Fatal("应输出 CSP-Report-Only 观察头")
	}
	// 明文 HTTP 不应输出 HSTS（避免在非 TLS 域上永久化）。
	if h.Get("Strict-Transport-Security") != "" {
		t.Fatal("非 TLS 请求不应输出 HSTS")
	}
}

func TestSecurityHeadersHSTSOnTLS(t *testing.T) {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.Use(securityHeadersMiddleware())
	r.GET("/t", func(c *gin.Context) { c.String(http.StatusOK, "ok") })

	srv := httptest.NewTLSServer(r)
	defer srv.Close()
	resp, err := srv.Client().Get(srv.URL + "/t")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.Header.Get("Strict-Transport-Security") == "" {
		t.Fatal("TLS 请求应输出 HSTS")
	}
}

func TestRateLimitHandlerPerEndpointBudget(t *testing.T) {
	l := newIPRateLimiter(0.0001, 2) // 突发 2，几乎不补充
	hits := 0
	handler := rateLimitHandler(l, func(c *gin.Context) { hits++ })

	for i := 0; i < 2; i++ {
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Request = httptest.NewRequest("GET", "/api/assistant/chat", nil)
		handler(c)
		if w.Code != http.StatusOK {
			t.Fatalf("前两次应放行，实际 %d", w.Code)
		}
	}
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest("GET", "/api/assistant/chat", nil)
	handler(c)
	if w.Code != http.StatusTooManyRequests {
		t.Fatalf("超出预算应 429，实际 %d", w.Code)
	}
	if !c.IsAborted() {
		t.Fatal("429 时必须 Abort，否则后续处理器仍会执行")
	}
	if hits != 2 {
		t.Fatalf("被拒绝的请求不应触达业务处理器，hits=%d", hits)
	}
}

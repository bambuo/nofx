package security

import (
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestValidateURLRejectsUnsafeURLs(t *testing.T) {
	cases := []struct {
		name       string
		rawURL     string
		wantReason string
	}{
		{"empty", "", "empty URL"},
		{"invalid format", "http://[::1", "invalid URL format"},
		{"ftp scheme", "ftp://example.com/file", "unsupported scheme: ftp"},
		{"file scheme", "file:///etc/passwd", "unsupported scheme: file"},
		{"empty host", "http://", "empty hostname"},
		{"localhost", "http://localhost:8080/api", "blocked hostname: localhost"},
		{"loopback literal", "http://127.0.0.1:8080/", "blocked hostname: 127.0.0.1"},
		{"ipv6 loopback", "http://[::1]:8080/", "blocked hostname: ::1"},
		{"unspecified", "http://0.0.0.0:8080/", "blocked hostname: 0.0.0.0"},
		{"gcp metadata", "http://metadata.google.internal/computeMetadata/v1/", "blocked hostname: metadata.google.internal"},
		{"aws metadata host", "http://instance-data/latest/", "blocked hostname: instance-data"},
		{"rfc1918 10/8", "http://10.0.0.5/", "resolves to private IP"},
		{"rfc1918 192.168", "http://192.168.1.1/", "resolves to private IP"},
		{"link local metadata", "http://169.254.169.254/latest/meta-data/", "resolves to private IP"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := ValidateURL(tc.rawURL)
			if err == nil {
				t.Fatalf("ValidateURL(%q) 应返回 SSRF 错误", tc.rawURL)
			}
			var ssrfErr *SSRFError
			if !errors.As(err, &ssrfErr) {
				t.Fatalf("错误类型应为 *SSRFError，实际 %T", err)
			}
			if ssrfErr.URL != tc.rawURL {
				t.Fatalf("SSRFError.URL = %q，期望 %q", ssrfErr.URL, tc.rawURL)
			}
			if !strings.Contains(err.Error(), tc.wantReason) {
				t.Fatalf("错误原因应包含 %q，实际：%v", tc.wantReason, err)
			}
		})
	}
}

func TestValidateURLAllowsPublicLiteralIPs(t *testing.T) {
	for _, u := range []string{"http://8.8.8.8/", "https://1.1.1.1/dns-query"} {
		if err := ValidateURL(u); err != nil {
			t.Fatalf("公网 IP %s 应放行，实际：%v", u, err)
		}
	}
}

func TestIsPrivateIP(t *testing.T) {
	cases := []struct {
		ip      string
		private bool
	}{
		{"8.8.8.8", false},
		{"1.1.1.1", false},
		{"127.0.0.1", true},
		{"10.1.2.3", true},
		{"172.16.0.1", true},
		{"192.168.0.1", true},
		{"169.254.169.254", true},
		{"::1", true},
		{"fc00::1", true},
	}
	for _, tc := range cases {
		if got := isPrivateIP(net.ParseIP(tc.ip)); got != tc.private {
			t.Fatalf("isPrivateIP(%s) = %v，期望 %v", tc.ip, got, tc.private)
		}
	}
	if !isPrivateIP(nil) {
		t.Fatal("无效 IP 应按私有地址处理")
	}
}

func TestSafeHTTPClientBlocksPrivateDial(t *testing.T) {
	client := SafeHTTPClient(2 * time.Second)
	_, err := client.Get("http://127.0.0.1:9/")
	if err == nil {
		t.Fatal("应当阻止拨号到私有地址")
	}
	if !strings.Contains(err.Error(), "SSRF protection") {
		t.Fatalf("错误应包含 SSRF protection，实际：%v", err)
	}
}

func TestSafeHTTPClientCheckRedirect(t *testing.T) {
	client := SafeHTTPClient(time.Second)
	via := make([]*http.Request, 10)
	req := httptest.NewRequest(http.MethodGet, "http://127.0.0.1/", nil)
	if err := client.CheckRedirect(req, via); err == nil || !strings.Contains(err.Error(), "too many redirects") {
		t.Fatalf("重定向链过长应被拒绝，实际：%v", err)
	}

	via = []*http.Request{httptest.NewRequest(http.MethodGet, "http://example.com/", nil)}
	if err := client.CheckRedirect(req, via); err == nil || !strings.Contains(err.Error(), "redirect blocked") {
		t.Fatalf("重定向到私有地址应被拒绝，实际：%v", err)
	}

	okReq := httptest.NewRequest(http.MethodGet, "http://8.8.8.8/", nil)
	if err := client.CheckRedirect(okReq, via); err != nil {
		t.Fatalf("重定向到公网地址应放行，实际：%v", err)
	}
}

func TestSafeGetRejectsUnsafeURL(t *testing.T) {
	_, err := SafeGet("http://localhost:8080/", time.Second)
	var ssrfErr *SSRFError
	if !errors.As(err, &ssrfErr) {
		t.Fatalf("SafeGet 应在发起请求前校验 URL，实际错误：%v", err)
	}
}

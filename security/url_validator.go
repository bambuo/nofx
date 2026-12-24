// security 包为应用程序提供安全工具
package security

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"
)

// 为防止 SSRF 而应屏蔽的私有/保留 IP 范围
var privateIPBlocks []*net.IPNet

func init() {
	// 初始化私有 IP 段
	// 这些范围不应通过用户控制的 URL 访问
	privateRanges := []string{
		"127.0.0.0/8",    // IPv4 回环地址
		"10.0.0.0/8",     // RFC1918 私有地址
		"172.16.0.0/12",  // RFC1918 私有地址
		"192.168.0.0/16", // RFC1918 私有地址
		"169.254.0.0/16", // 链路本地地址 / 云元数据地址
		"0.0.0.0/8",      // 当前网络
		"224.0.0.0/4",    // Multicast
		"240.0.0.0/4",    // Reserved
		"::1/128",        // IPv6 回环地址
		"fe80::/10",      // IPv6 链路本地地址
		"fc00::/7",       // IPv6 唯一本地地址
	}

	for _, cidr := range privateRanges {
		_, block, err := net.ParseCIDR(cidr)
		if err == nil {
			privateIPBlocks = append(privateIPBlocks, block)
		}
	}
}

// SSRFError 表示一次服务器端请求伪造尝试
type SSRFError struct {
	URL    string
	Reason string
}

func (e *SSRFError) Error() string {
	return fmt.Sprintf("SSRF blocked: %s - %s", e.URL, e.Reason)
}

// isPrivateIP 检查 IP 地址是否位于私有/保留范围
func isPrivateIP(ip net.IP) bool {
	if ip == nil {
		return true // 无效 IP，按私有地址处理
	}

	// 检查是否为回环地址
	if ip.IsLoopback() {
		return true
	}

	// 检查是否为链路本地地址
	if ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() {
		return true
	}

	// 检查是否为私有地址
	if ip.IsPrivate() {
		return true
	}

	// 检查是否命中显式列出的私有地址范围
	for _, block := range privateIPBlocks {
		if block.Contains(ip) {
			return true
		}
	}

	return false
}

// ValidateURL 检查 URL 是否可安全请求（不指向内部网络）
// URL 存在潜在危险时返回错误
func ValidateURL(rawURL string) error {
	if rawURL == "" {
		return &SSRFError{URL: rawURL, Reason: "empty URL"}
	}

	// 解析 URL
	parsedURL, err := url.Parse(rawURL)
	if err != nil {
		return &SSRFError{URL: rawURL, Reason: "invalid URL format"}
	}

	// 仅允许 http 和 https 协议
	scheme := strings.ToLower(parsedURL.Scheme)
	if scheme != "http" && scheme != "https" {
		return &SSRFError{URL: rawURL, Reason: fmt.Sprintf("unsupported scheme: %s", scheme)}
	}

	// 提取主机名（不含端口）
	host := parsedURL.Hostname()
	if host == "" {
		return &SSRFError{URL: rawURL, Reason: "empty hostname"}
	}

	// 屏蔽 localhost 与常见内部主机名
	lowerHost := strings.ToLower(host)
	blockedHosts := []string{
		"localhost",
		"127.0.0.1",
		"::1",
		"0.0.0.0",
		"metadata.google.internal",
		"metadata.google",
		"instance-data",
	}
	if slices.Contains(blockedHosts, lowerHost) {
		return &SSRFError{URL: rawURL, Reason: fmt.Sprintf("blocked hostname: %s", host)}
	}

	// 将主机名解析为 IP 地址
	// 这可捕获 DNS 重绑定，并确保检查实际目标地址
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	resolver := net.Resolver{}
	ips, err := resolver.LookupIPAddr(ctx, host)
	if err != nil {
		// 如果 DNS 解析失败，仍需检查它是否直接就是 IP 地址
		ip := net.ParseIP(host)
		if ip != nil {
			if isPrivateIP(ip) {
				return &SSRFError{URL: rawURL, Reason: "resolves to private IP address"}
			}
			return nil // 这是有效的公网 IP
		}
		// DNS 解析失败且并非 IP 地址，可能是拼写错误或不存在的域名
		// 予以放行，由 HTTP 客户端处理该错误
		return nil
	}

	// 检查所有解析出的 IP
	for _, ipAddr := range ips {
		if isPrivateIP(ipAddr.IP) {
			return &SSRFError{URL: rawURL, Reason: fmt.Sprintf("resolves to private IP: %s", ipAddr.IP)}
		}
	}

	return nil
}

// SafeHTTPClient 返回具备 SSRF 防护的 HTTP 客户端
// 它会校验 URL 并阻止访问私有网络
func SafeHTTPClient(timeout time.Duration) *http.Client {
	dialer := &net.Dialer{
		Timeout:   timeout,
		KeepAlive: 30 * time.Second,
	}

	transport := &http.Transport{
		DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
			// 从地址中提取主机
			host, _, err := net.SplitHostPort(addr)
			if err != nil {
				host = addr
			}

			// 解析并检查 IP
			ips, err := net.LookupIP(host)
			if err != nil {
				return nil, fmt.Errorf("SSRF protection: failed to resolve host %s: %w", host, err)
			}

			for _, ip := range ips {
				if isPrivateIP(ip) {
					return nil, fmt.Errorf("SSRF protection: blocked connection to private IP %s", ip)
				}
			}

			return dialer.DialContext(ctx, network, addr)
		},
	}

	return &http.Client{
		Timeout:   timeout,
		Transport: transport,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= 10 {
				return fmt.Errorf("too many redirects")
			}

			// 校验重定向 URL
			if err := ValidateURL(req.URL.String()); err != nil {
				return fmt.Errorf("SSRF protection: redirect blocked - %w", err)
			}

			return nil
		},
	}
}

// SafeGet 执行带有 SSRF 防护的 GET 请求
// 它会在请求前校验 URL，并使用安全的 HTTP 客户端
func SafeGet(rawURL string, timeout time.Duration) (*http.Response, error) {
	// 先校验 URL
	if err := ValidateURL(rawURL); err != nil {
		return nil, err
	}

	// 使用安全的 HTTP 客户端
	client := SafeHTTPClient(timeout)
	return client.Get(rawURL)
}

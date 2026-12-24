package api

import (
	"testing"
	"time"
)

// TestIPRateLimiterBurstThenThrottle 验证客户端获得 `burst` 次
// 立即尝试，随后被限流直到令牌补充。
func TestIPRateLimiterBurstThenThrottle(t *testing.T) {
	// 每秒 1 个令牌，突发容量为 3。
	l := newIPRateLimiter(1.0, 3)
	now := time.Unix(1_700_000_000, 0)

	// 同一时刻前 3 次请求被允许（突发容量）。
	for i := range 3 {
		if !l.allow("1.2.3.4", now) {
			t.Fatalf("request %d in burst should be allowed", i+1)
		}
	}
	// 同一时刻第 4 次被限流。
	if l.allow("1.2.3.4", now) {
		t.Fatalf("request beyond burst should be throttled")
	}

	// 1 秒后补充一个令牌 → 恰好再允许一次请求。
	now = now.Add(time.Second)
	if !l.allow("1.2.3.4", now) {
		t.Fatalf("one token should have refilled after 1s")
	}
	if l.allow("1.2.3.4", now) {
		t.Fatalf("only one token should refill per second")
	}
}

// TestIPRateLimiterIsolatesClients 验证一个 IP 耗尽令牌桶不会
// 限流另一个 IP。
func TestIPRateLimiterIsolatesClients(t *testing.T) {
	l := newIPRateLimiter(1.0, 2)
	now := time.Unix(1_700_000_000, 0)

	// 耗尽 IP A 的令牌。
	if !l.allow("10.0.0.1", now) || !l.allow("10.0.0.1", now) {
		t.Fatalf("IP A burst should be allowed")
	}
	if l.allow("10.0.0.1", now) {
		t.Fatalf("IP A should be throttled after burst")
	}

	// IP B 不受影响。
	if !l.allow("10.0.0.2", now) {
		t.Fatalf("IP B should be allowed regardless of IP A")
	}
}

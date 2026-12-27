package service

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"nofx/store"
)

func newAccountStateFixture(t *testing.T) (*ExchangeAccountStateService, *store.Store) {
	t.Helper()
	st, err := store.New(filepath.Join(t.TempDir(), "service.db"))
	if err != nil {
		t.Fatalf("store.New: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	return NewExchangeAccountStateService(st), st
}

func TestListClassifiesStatesWithoutNetwork(t *testing.T) {
	svc, st := newAccountStateFixture(t)
	rows := []*store.Exchange{
		{ID: "ex-disabled", UserID: "u1", ExchangeType: "binance", AccountName: "A", Name: "a", Type: "cex", Enabled: false},
		{ID: "ex-missing", UserID: "u1", ExchangeType: "binance", AccountName: "B", Name: "b", Type: "cex", Enabled: true},
		{ID: "ex-bogus", UserID: "u1", ExchangeType: "bogus", AccountName: "C", Name: "c", Type: "cex", Enabled: true},
	}
	for _, row := range rows {
		if err := st.GormDB().Create(row).Error; err != nil {
			t.Fatalf("create exchange: %v", err)
		}
	}

	states, err := svc.List(context.Background(), "u1")
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	if len(states) != 3 {
		t.Fatalf("应返回 3 个账户状态，实际 %d", len(states))
	}

	disabled := states["ex-disabled"]
	if disabled.Status != exchangeAccountStatusDisabled || disabled.ErrorCode != "EXCHANGE_DISABLED" ||
		disabled.Asset != "USDT" || disabled.CheckedAt.IsZero() || disabled.ExchangeID != "ex-disabled" {
		t.Fatalf("禁用账户状态错误：%+v", disabled)
	}

	missing := states["ex-missing"]
	if missing.Status != exchangeAccountStatusMissingCredentials || missing.ErrorCode != "MISSING_REQUIRED_FIELDS" ||
		!strings.Contains(missing.ErrorMessage, "Missing required fields") {
		t.Fatalf("缺凭证账户状态错误：%+v", missing)
	}

	bogus := states["ex-bogus"]
	if bogus.Status != exchangeAccountStatusUnavailable || bogus.ErrorCode != "UNSUPPORTED_EXCHANGE" {
		t.Fatalf("未知交易所状态错误：%+v", bogus)
	}

	// 缓存命中后应返回副本（修改返回值不影响缓存）。
	states["ex-disabled"] = ExchangeAccountState{Status: "mutated"}
	cached, ok := svc.cache.get("u1")
	if !ok || cached["ex-disabled"].Status != exchangeAccountStatusDisabled {
		t.Fatalf("缓存内容被外部修改：%+v", cached["ex-disabled"])
	}
	svc.Invalidate("u1")
	if _, ok := svc.cache.get("u1"); ok {
		t.Fatal("Invalidate 后不应命中缓存")
	}
}

func TestListEmptyUser(t *testing.T) {
	svc, _ := newAccountStateFixture(t)
	states, err := svc.List(context.Background(), "nobody")
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	if len(states) != 0 {
		t.Fatalf("无交易所配置应返回空映射，实际 %+v", states)
	}
}

func TestListNilServiceOrStore(t *testing.T) {
	var nilSvc *ExchangeAccountStateService
	if _, err := nilSvc.List(context.Background(), "u1"); err == nil {
		t.Fatal("nil service 应返回错误")
	}
	emptySvc := &ExchangeAccountStateService{}
	if _, err := emptySvc.List(context.Background(), "u1"); err == nil {
		t.Fatal("缺 store 应返回错误")
	}
	nilSvc.Invalidate("u1") // 不应 panic
}

func TestCacheExpiresAfterTTL(t *testing.T) {
	c := newExchangeAccountStateCache()
	c.set("u", map[string]ExchangeAccountState{"e": {Status: exchangeAccountStatusOK}})
	if _, ok := c.get("u"); !ok {
		t.Fatal("新写入缓存应命中")
	}
	c.mu.Lock()
	entry := c.entries["u"]
	entry.cachedAt = time.Now().Add(-exchangeAccountStateCacheTTL - time.Second)
	c.entries["u"] = entry
	c.mu.Unlock()
	if _, ok := c.get("u"); ok {
		t.Fatal("超过 TTL 的缓存不应命中")
	}
}

func TestExchangeAccountStateHelpers(t *testing.T) {
	if got := formatDisplayBalance(1234.5, "USDT"); got != "1234.5 USDT" {
		t.Fatalf("formatDisplayBalance = %q", got)
	}
	if got := formatDisplayBalance(100, ""); got != "100" {
		t.Fatalf("无资产时 displayBalance = %q", got)
	}
	if got := formatDisplayBalance(0.00001, "USDT"); got != "0 USDT" {
		t.Fatalf("极小值应格式化为 0，实际 %q", got)
	}

	if AccountAssetForExchange("hyperliquid") != "USDC" ||
		AccountAssetForExchange("aster") != "USDC" ||
		AccountAssetForExchange("lighter") != "USDC" ||
		AccountAssetForExchange("binance") != "USDT" {
		t.Fatal("账户资产映射错误")
	}

	if st, code, _ := classifyExchangeProbeError(nil); st != exchangeAccountStatusOK || code != "" {
		t.Fatalf("nil error 应返回 ok：%q %q", st, code)
	}
	cases := []struct {
		msg    string
		status string
		code   string
	}{
		{"unsupported exchange type: foo", exchangeAccountStatusUnavailable, "UNSUPPORTED_EXCHANGE"},
		{"api key is empty", exchangeAccountStatusMissingCredentials, "MISSING_REQUIRED_FIELDS"},
		{"permission denied for this key", exchangeAccountStatusPermissionDenied, "PERMISSION_DENIED"},
		{"invalid signature", exchangeAccountStatusInvalidCredentials, "INVALID_CREDENTIALS"},
		{"connection reset", exchangeAccountStatusUnavailable, "EXCHANGE_UNAVAILABLE"},
	}
	for _, tc := range cases {
		st, code, _ := classifyExchangeProbeError(errString(tc.msg))
		if st != tc.status || code != tc.code {
			t.Fatalf("classify(%q) = %s/%s，期望 %s/%s", tc.msg, st, code, tc.status, tc.code)
		}
	}

	if got := limitErrorMessage(""); got == "" {
		t.Fatal("空错误消息应返回默认文案")
	}
	long := strings.Repeat("x", 200)
	if got := limitErrorMessage(long); len(got) != 160 || !strings.HasSuffix(got, "...") {
		t.Fatalf("超长错误消息应截断为 160 字符：len=%d", len(got))
	}
}

type errString string

func (e errString) Error() string { return string(e) }

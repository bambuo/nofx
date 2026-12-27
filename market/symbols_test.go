package market

import (
	"context"
	"errors"
	"testing"
)

func TestListSymbolsRejectsUnsupportedExchange(t *testing.T) {
	_, err := ListSymbols(context.Background(), "kraken")
	if !errors.Is(err, ErrUnsupportedSymbolExchange) {
		t.Fatalf("不支持的交易所应返回 ErrUnsupportedSymbolExchange，实际：%v", err)
	}
}

func TestListSymbolsPropagatesCanceledContext(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := ListSymbols(ctx, "hyperliquid"); err == nil {
		t.Fatal("已取消的 ctx 应返回错误")
	}
}

func TestHyperliquidXYZDisplayAndCategory(t *testing.T) {
	if got := hyperliquidXYZDisplayBase("tsla"); got != "TESLA" {
		t.Fatalf("TSLA 展示名应为 TESLA，实际 %q", got)
	}
	if got := hyperliquidXYZDisplayBase("UNKNOWNXYZ"); got != "UNKNOWNXYZ" {
		t.Fatalf("未知标的应原样返回，实际 %q", got)
	}
	cases := map[string]string{
		"GOLD":    "commodity",
		"SP500":   "index",
		"EUR":     "forex",
		"SPCX":    "pre_ipo",
		"TSLA":    "stock",
		"UNKNOWN": "stock",
	}
	for base, want := range cases {
		if got := hyperliquidXYZCategory(base); got != want {
			t.Fatalf("category(%s) = %q，期望 %q", base, got, want)
		}
	}
	order := []string{"stock", "commodity", "index", "forex", "pre_ipo", "crypto", "other"}
	wantOrder := []int{0, 1, 2, 3, 4, 5, 99}
	for i, cat := range order {
		if got := hyperliquidCategoryOrder(cat); got != wantOrder[i] {
			t.Fatalf("categoryOrder(%s) = %d，期望 %d", cat, got, wantOrder[i])
		}
	}
}

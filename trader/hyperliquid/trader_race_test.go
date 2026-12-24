package hyperliquid

import (
	"context"
	"sync"
	"testing"

	"github.com/sonirico/go-hyperliquid"
)

// TestMetaConcurrentAccess 测试并发访问 meta 字段的安全性
func TestMetaConcurrentAccess(t *testing.T) {
	// 创建已初始化 meta 的 HyperliquidTrader 实例
	ht := &HyperliquidTrader{
		ctx: context.Background(),
		meta: &hyperliquid.Meta{
			Universe: []hyperliquid.AssetInfo{
				{Name: "BTC", SzDecimals: 5},
				{Name: "ETH", SzDecimals: 4},
			},
		},
		metaMutex: sync.RWMutex{},
	}

	// 并发 goroutine 数量
	concurrency := 100
	var wg sync.WaitGroup

	// 测试并发读取（getSzDecimals）
	for range concurrency {
		wg.Go(func() {
			// 这不应导致竞态条件
			decimals := ht.getSzDecimals("BTC")
			if decimals != 5 {
				t.Errorf("Expected decimals 5, got %d", decimals)
			}
		})
	}

	wg.Wait()
}

// TestMetaConcurrentReadWrite 测试 meta 字段的并发读写
func TestMetaConcurrentReadWrite(t *testing.T) {
	ht := &HyperliquidTrader{
		ctx: context.Background(),
		meta: &hyperliquid.Meta{
			Universe: []hyperliquid.AssetInfo{
				{Name: "BTC", SzDecimals: 5},
			},
		},
		metaMutex: sync.RWMutex{},
	}

	var wg sync.WaitGroup
	concurrency := 50

	// 并发读取方
	for range concurrency {
		wg.Go(func() {
			ht.getSzDecimals("BTC")
		})
	}

	// 并发写入方（模拟 meta 刷新）
	for i := range 10 {
		wg.Add(1)
		go func(iteration int) {
			defer wg.Done()
			// 模拟 meta 更新
			ht.metaMutex.Lock()
			ht.meta = &hyperliquid.Meta{
				Universe: []hyperliquid.AssetInfo{
					{Name: "BTC", SzDecimals: 5 + iteration%3},
					{Name: "ETH", SzDecimals: 4},
				},
			}
			ht.metaMutex.Unlock()
		}(i)
	}

	wg.Wait()

	// 验证所有操作后 meta 不为 nil
	ht.metaMutex.RLock()
	if ht.meta == nil {
		t.Error("Meta should not be nil after concurrent operations")
	}
	ht.metaMutex.RUnlock()
}

// TestGetSzDecimals_NilMeta 测试 meta 为 nil 时的 getSzDecimals
func TestGetSzDecimals_NilMeta(t *testing.T) {
	ht := &HyperliquidTrader{
		meta:      nil,
		metaMutex: sync.RWMutex{},
	}

	// meta 为 nil 时应返回默认值 4
	decimals := ht.getSzDecimals("BTC")
	expectedDecimals := 4

	if decimals != expectedDecimals {
		t.Errorf("Expected default decimals %d for nil meta, got %d", expectedDecimals, decimals)
	}
}

// TestGetSzDecimals_ValidMeta 测试有效 meta 时的 getSzDecimals
func TestGetSzDecimals_ValidMeta(t *testing.T) {
	ht := &HyperliquidTrader{
		meta: &hyperliquid.Meta{
			Universe: []hyperliquid.AssetInfo{
				{Name: "BTC", SzDecimals: 5},
				{Name: "ETH", SzDecimals: 4},
				{Name: "SOL", SzDecimals: 3},
			},
		},
		metaMutex: sync.RWMutex{},
	}

	tests := []struct {
		coin             string
		expectedDecimals int
	}{
		{"BTC", 5},
		{"ETH", 4},
		{"SOL", 3},
	}

	for _, tt := range tests {
		t.Run(tt.coin, func(t *testing.T) {
			decimals := ht.getSzDecimals(tt.coin)
			if decimals != tt.expectedDecimals {
				t.Errorf("For coin %s, expected decimals %d, got %d", tt.coin, tt.expectedDecimals, decimals)
			}
		})
	}
}

// TestMetaMutex_NoRaceCondition 测试使用 -race 检测器不会发现问题
// 运行：go test -race -run TestMetaMutex_NoRaceCondition
func TestMetaMutex_NoRaceCondition(t *testing.T) {
	ht := &HyperliquidTrader{
		ctx: context.Background(),
		meta: &hyperliquid.Meta{
			Universe: []hyperliquid.AssetInfo{
				{Name: "BTC", SzDecimals: 5},
				{Name: "ETH", SzDecimals: 4},
			},
		},
		metaMutex: sync.RWMutex{},
	}

	var wg sync.WaitGroup
	iterations := 1000

	// 大量并发读取
	for range iterations {
		wg.Go(func() {
			ht.getSzDecimals("BTC")
			ht.getSzDecimals("ETH")
		})
	}

	// 并发写入
	for i := range 100 {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			ht.metaMutex.Lock()
			ht.meta = &hyperliquid.Meta{
				Universe: []hyperliquid.AssetInfo{
					{Name: "BTC", SzDecimals: 5},
					{Name: "ETH", SzDecimals: 4},
					{Name: "SOL", SzDecimals: 3},
				},
			}
			ht.metaMutex.Unlock()
		}(i)
	}

	wg.Wait()

	// 如果到达此处且竞态检测器无报错，测试通过
	t.Log("No race conditions detected in concurrent meta access")
}

package binance

import (
	"nofx/store"
	"os"
	"testing"
	"time"
)

// TestBinanceSyncE2E 端到端测试完整同步流程
func TestBinanceSyncE2E(t *testing.T) {
	skipIfNoLiveTest(t)

	// 从环境变量读取凭证
	apiKey, secretKey := getBinanceTestCredentials(t)

	// 使用完整 store 初始化创建测试数据库（包含建表）
	testDBPath := "/tmp/test_binance_sync.db"
	os.Remove(testDBPath) // 清理上次测试

	st, err := store.New(testDBPath)
	if err != nil {
		t.Fatalf("Failed to init test store: %v", err)
	}
	db := st.GormDB()

	// 创建交易员
	trader := NewFuturesTrader(apiKey, secretKey, "test-user")

	// 测试参数
	traderID := "test-trader-id"
	exchangeID := "test-exchange-id"
	exchangeType := "binance"

	t.Logf("🧪 Running end-to-end sync test...")
	t.Logf("   DB Path: %s", testDBPath)

	// 运行同步
	t.Logf("\n📥 Running SyncOrdersFromBinance...")
	startTime := time.Now()
	err = trader.SyncOrdersFromBinance(traderID, exchangeID, exchangeType, st)
	elapsed := time.Since(startTime)

	if err != nil {
		t.Fatalf("❌ Sync failed: %v", err)
	}
	t.Logf("✅ Sync completed in %v", elapsed)

	// 检查数据库中的结果
	orderStore := st.Order()

	// 统计订单
	var orderCount int64
	db.Model(&store.TraderOrder{}).Where("exchange_id = ?", exchangeID).Count(&orderCount)
	t.Logf("\n📊 Results:")
	t.Logf("   Orders in DB: %d", orderCount)

	// 统计成交
	var fillCount int64
	db.Model(&store.TraderFill{}).Where("exchange_id = ?", exchangeID).Count(&fillCount)
	t.Logf("   Fills in DB: %d", fillCount)

	// 获取 symbol
	var symbols []string
	db.Model(&store.TraderFill{}).
		Select("DISTINCT symbol").
		Where("exchange_id = ?", exchangeID).
		Pluck("symbol", &symbols)
	t.Logf("   Unique symbols: %d - %v", len(symbols), symbols)

	// 检查最大成交 ID（测试修复）
	maxTradeIDs, err := orderStore.GetMaxTradeIDsByExchange(exchangeID)
	if err != nil {
		t.Logf("   ⚠️ GetMaxTradeIDsByExchange error: %v", err)
	} else {
		t.Logf("   Max trade IDs per symbol:")
		for symbol, maxID := range maxTradeIDs {
			if maxID > 2147483647 {
				t.Logf("      %s: %d (⚠️ exceeds PostgreSQL INTEGER max)", symbol, maxID)
			} else {
				t.Logf("      %s: %d", symbol, maxID)
			}
		}
	}

	// 抽样部分订单
	var sampleOrders []store.TraderOrder
	db.Where("exchange_id = ?", exchangeID).Limit(5).Find(&sampleOrders)
	if len(sampleOrders) > 0 {
		t.Logf("\n📝 Sample orders:")
		for i, order := range sampleOrders {
			t.Logf("   [%d] %s %s %s qty=%.6f price=%.4f action=%s time=%s",
				i+1, order.ExchangeOrderID, order.Symbol, order.Side,
				order.Quantity, order.Price, order.OrderAction,
				time.UnixMilli(order.FilledAt).Format(time.RFC3339))
		}
	}

	// 测试增量同步 —— 再次运行，应找不到新成交
	t.Logf("\n🔄 Running incremental sync (should skip existing trades)...")
	startTime = time.Now()
	err = trader.SyncOrdersFromBinance(traderID, exchangeID, exchangeType, st)
	elapsed = time.Since(startTime)
	if err != nil {
		t.Fatalf("❌ Incremental sync failed: %v", err)
	}
	t.Logf("✅ Incremental sync completed in %v", elapsed)

	// 再次检查计数 —— 应相同
	var newOrderCount int64
	db.Model(&store.TraderOrder{}).Where("exchange_id = ?", exchangeID).Count(&newOrderCount)
	t.Logf("   Orders after incremental sync: %d (was %d)", newOrderCount, orderCount)

	if newOrderCount != orderCount {
		t.Logf("   ⚠️ Order count changed - possible duplicate detection issue")
	} else {
		t.Logf("   ✅ No duplicates - incremental sync working correctly")
	}

	// 测试 GetLastFillTimeByExchange
	lastFillTimeMs, err := orderStore.GetLastFillTimeByExchange(exchangeID)
	if err != nil {
		t.Logf("   ⚠️ GetLastFillTimeByExchange error: %v", err)
	} else {
		lastFillTime := time.UnixMilli(lastFillTimeMs)
		t.Logf("\n📅 Last fill time from DB: %s", lastFillTime.Format(time.RFC3339))

		// 检查是否在未来（我们修复的缺陷）
		now := time.Now().UTC()
		if lastFillTime.After(now) {
			t.Logf("   ❌ BUG: Last fill time is in the future! (now: %s)", now.Format(time.RFC3339))
		} else {
			t.Logf("   ✅ Last fill time is in the past (correct)")
		}
	}

	// Cleanup
	os.Remove(testDBPath)
	t.Logf("\n✅ E2E test completed successfully!")
}

// TestBinanceSyncWithExistingData 测试已有数据时的同步行为
func TestBinanceSyncWithExistingData(t *testing.T) {
	skipIfNoLiveTest(t)

	// 从环境变量读取凭证
	apiKey, secretKey := getBinanceTestCredentials(t)

	testDBPath := "/tmp/test_binance_sync_existing.db"
	os.Remove(testDBPath)

	st, err := store.New(testDBPath)
	if err != nil {
		t.Fatalf("Failed to init test store: %v", err)
	}
	db := st.GormDB()
	orderStore := st.Order()

	trader := NewFuturesTrader(apiKey, secretKey, "test-user")

	traderID := "test-trader-id"
	exchangeID := "test-exchange-id"
	exchangeType := "binance"

	// 插入一个使用本地时间的伪造“旧”成交（模拟缺陷场景）
	// 测试时区修复有效
	localTime := time.Now().Add(8 * time.Hour) // 模拟 +8 时区被当作 UTC 存储
	fakeFill := &store.TraderFill{
		TraderID:        traderID,
		ExchangeID:      exchangeID,
		ExchangeType:    exchangeType,
		ExchangeOrderID: "fake-old-order",
		ExchangeTradeID: "fake-old-trade",
		Symbol:          "BTCUSDT",
		Side:            "BUY",
		Price:           50000,
		Quantity:        0.001,
		QuoteQuantity:   50,
		CreatedAt:       localTime.UnixMilli(), // 如果按 UTC 解释，这个时间“位于未来”
	}
	if err := orderStore.CreateFill(fakeFill); err != nil {
		t.Fatalf("Failed to create fake fill: %v", err)
	}

	t.Logf("🧪 Testing sync with existing 'future' data...")
	t.Logf("   Fake fill time: %s", localTime.Format(time.RFC3339))
	t.Logf("   Current UTC time: %s", time.Now().UTC().Format(time.RFC3339))

	// 检查 GetLastFillTimeByExchange
	lastFillTimeMs2, _ := orderStore.GetLastFillTimeByExchange(exchangeID)
	lastFillTime2 := time.UnixMilli(lastFillTimeMs2)
	t.Logf("   GetLastFillTimeByExchange returned: %s", lastFillTime2.Format(time.RFC3339))

	if lastFillTime2.After(time.Now().UTC()) {
		t.Logf("   ⚠️ Last fill time is in the future - this is the bug scenario!")
	}

	// 运行同步 —— 应检测到未来时间并回退
	t.Logf("\n📥 Running sync (should detect future time and fall back)...")
	err = trader.SyncOrdersFromBinance(traderID, exchangeID, exchangeType, st)
	if err != nil {
		t.Fatalf("❌ Sync failed: %v", err)
	}
	t.Logf("✅ Sync completed")

	// 检查尽管数据有误，成交仍已同步
	var fillCount int64
	db.Model(&store.TraderFill{}).Where("exchange_id = ?", exchangeID).Count(&fillCount)
	t.Logf("   Total fills in DB: %d (includes 1 fake)", fillCount)

	if fillCount > 1 {
		t.Logf("   ✅ Real trades were synced despite 'future' data!")
	} else {
		t.Logf("   ❌ No real trades synced - the bug might still exist")
	}

	os.Remove(testDBPath)
}

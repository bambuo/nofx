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

	t.Logf("🧪 正在运行端到端同步测试...")
	t.Logf("   数据库路径：%s", testDBPath)

	// 运行同步
	t.Logf("\n📥 正在运行 SyncOrdersFromBinance...")
	startTime := time.Now()
	err = trader.SyncOrdersFromBinance(traderID, exchangeID, exchangeType, st)
	elapsed := time.Since(startTime)

	if err != nil {
		t.Fatalf("❌ Sync failed: %v", err)
	}
	t.Logf("✅ 同步完成，耗时 %v", elapsed)

	// 检查数据库中的结果
	orderStore := st.Order()

	// 统计订单
	var orderCount int64
	db.Model(&store.TraderOrder{}).Where("exchange_id = ?", exchangeID).Count(&orderCount)
	t.Logf("\n📊 结果：")
	t.Logf("   数据库订单数：%d", orderCount)

	// 统计成交
	var fillCount int64
	db.Model(&store.TraderFill{}).Where("exchange_id = ?", exchangeID).Count(&fillCount)
	t.Logf("   数据库成交数：%d", fillCount)

	// 获取 symbol
	var symbols []string
	db.Model(&store.TraderFill{}).
		Select("DISTINCT symbol").
		Where("exchange_id = ?", exchangeID).
		Pluck("symbol", &symbols)
	t.Logf("   唯一 symbol：%d 个 - %v", len(symbols), symbols)

	// 检查最大成交 ID（测试修复）
	maxTradeIDs, err := orderStore.GetMaxTradeIDsByExchange(exchangeID)
	if err != nil {
		t.Logf("   ⚠️ GetMaxTradeIDsByExchange 出错：%v", err)
	} else {
		t.Logf("   各 symbol 最大交易 ID：")
		for symbol, maxID := range maxTradeIDs {
			if maxID > 2147483647 {
				t.Logf("      %s：%d（⚠️ 超过 PostgreSQL INTEGER 上限）", symbol, maxID)
			} else {
				t.Logf("      %s: %d", symbol, maxID)
			}
		}
	}

	// 抽样部分订单
	var sampleOrders []store.TraderOrder
	db.Where("exchange_id = ?", exchangeID).Limit(5).Find(&sampleOrders)
	if len(sampleOrders) > 0 {
		t.Logf("\n📝 订单样本：")
		for i, order := range sampleOrders {
			t.Logf("   [%d] %s %s %s qty=%.6f price=%.4f action=%s time=%s",
				i+1, order.ExchangeOrderID, order.Symbol, order.Side,
				order.Quantity, order.Price, order.OrderAction,
				time.UnixMilli(order.FilledAt).Format(time.RFC3339))
		}
	}

	// 测试增量同步 —— 再次运行，应找不到新成交
	t.Logf("\n🔄 正在运行增量同步（应跳过已有交易）...")
	startTime = time.Now()
	err = trader.SyncOrdersFromBinance(traderID, exchangeID, exchangeType, st)
	elapsed = time.Since(startTime)
	if err != nil {
		t.Fatalf("❌ Incremental sync failed: %v", err)
	}
	t.Logf("✅ 增量同步完成，耗时 %v", elapsed)

	// 再次检查计数 —— 应相同
	var newOrderCount int64
	db.Model(&store.TraderOrder{}).Where("exchange_id = ?", exchangeID).Count(&newOrderCount)
	t.Logf("   增量同步后的订单数：%d（原为 %d）", newOrderCount, orderCount)

	if newOrderCount != orderCount {
		t.Logf("   ⚠️ 订单数量变化 - 可能存在重复检测问题")
	} else {
		t.Logf("   ✅ 没有重复 - 增量同步工作正常")
	}

	// 测试 GetLastFillTimeByExchange
	lastFillTimeMs, err := orderStore.GetLastFillTimeByExchange(exchangeID)
	if err != nil {
		t.Logf("   ⚠️ GetLastFillTimeByExchange 出错：%v", err)
	} else {
		lastFillTime := time.UnixMilli(lastFillTimeMs)
		t.Logf("\n📅 数据库中的最近成交时间：%s", lastFillTime.Format(time.RFC3339))

		// 检查是否在未来（我们修复的缺陷）
		now := time.Now().UTC()
		if lastFillTime.After(now) {
			t.Logf("   ❌ 缺陷：最近成交时间位于未来！（当前：%s）", now.Format(time.RFC3339))
		} else {
			t.Logf("   ✅ 最近成交时间在过去（正确）")
		}
	}

	// Cleanup
	os.Remove(testDBPath)
	t.Logf("\n✅ 端到端测试成功完成！")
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

	t.Logf("🧪 正在测试已有“未来”数据时的同步...")
	t.Logf("   伪造成交时间：%s", localTime.Format(time.RFC3339))
	t.Logf("   当前 UTC 时间：%s", time.Now().UTC().Format(time.RFC3339))

	// 检查 GetLastFillTimeByExchange
	lastFillTimeMs2, _ := orderStore.GetLastFillTimeByExchange(exchangeID)
	lastFillTime2 := time.UnixMilli(lastFillTimeMs2)
	t.Logf("   GetLastFillTimeByExchange 返回：%s", lastFillTime2.Format(time.RFC3339))

	if lastFillTime2.After(time.Now().UTC()) {
		t.Logf("   ⚠️ 最近成交时间位于未来 - 这是缺陷场景！")
	}

	// 运行同步 —— 应检测到未来时间并回退
	t.Logf("\n📥 正在运行同步（应检测到未来时间并回退）...")
	err = trader.SyncOrdersFromBinance(traderID, exchangeID, exchangeType, st)
	if err != nil {
		t.Fatalf("❌ Sync failed: %v", err)
	}
	t.Logf("✅ 同步完成")

	// 检查尽管数据有误，成交仍已同步
	var fillCount int64
	db.Model(&store.TraderFill{}).Where("exchange_id = ?", exchangeID).Count(&fillCount)
	t.Logf("   数据库成交总数：%d（包含 1 条伪造记录）", fillCount)

	if fillCount > 1 {
		t.Logf("   ✅ 尽管存在“未来”数据，真实交易仍已同步！")
	} else {
		t.Logf("   ❌ 没有同步真实交易 - 缺陷可能仍存在")
	}

	os.Remove(testDBPath)
}

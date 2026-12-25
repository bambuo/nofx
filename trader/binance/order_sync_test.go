package binance

import (
	"context"
	"fmt"
	"os"
	"testing"
	"time"
)

func skipIfNoLiveTest(t *testing.T) {
	if os.Getenv("BINANCE_LIVE_TEST") != "1" {
		t.Skip("Skipping live test. Set BINANCE_LIVE_TEST=1 to run")
	}
}

func getBinanceTestCredentials(t *testing.T) (string, string) {
	apiKey := os.Getenv("BINANCE_TEST_API_KEY")
	secretKey := os.Getenv("BINANCE_TEST_SECRET_KEY")
	if apiKey == "" || secretKey == "" {
		t.Skip("Skipping test. Set BINANCE_TEST_API_KEY and BINANCE_TEST_SECRET_KEY env vars")
	}
	return apiKey, secretKey
}

func createBinanceTestTrader(t *testing.T) *FuturesTrader {
	apiKey, secretKey := getBinanceTestCredentials(t)
	trader := NewFuturesTrader(apiKey, secretKey, "test-user")
	return trader
}

// TestBinanceConnection 测试基本 API 连通性
func TestBinanceConnection(t *testing.T) {
	skipIfNoLiveTest(t)
	trader := createBinanceTestTrader(t)

	balance, err := trader.AccountSnapshot(context.Background())
	if err != nil {
		t.Fatalf("Failed to get balance: %v", err)
	}
	t.Logf("✅ 连接正常 - 余额：%v", balance)
}

// TestBinanceGetPositions 测试仓位获取
func TestBinanceGetPositions(t *testing.T) {
	skipIfNoLiveTest(t)
	trader := createBinanceTestTrader(t)

	positions, err := trader.Positions(context.Background())
	if err != nil {
		t.Fatalf("Failed to get positions: %v", err)
	}

	t.Logf("📊 找到 %d 个非零数量仓位：", len(positions))
	for i, pos := range positions {
		symbol := pos.Instrument.Symbol
		side := pos.Side.String()
		posAmt := pos.Quantity.Decimal().InexactFloat64()
		entryPrice := pos.EntryPrice.Decimal().InexactFloat64()
		unrealizedPnl := pos.UnrealizedPnL.InexactFloat64()

		t.Logf("  [%d] %s %s：qty=%.6f entry=%.4f pnl=%.4f",
			i+1, symbol, side, posAmt, entryPrice, unrealizedPnl)
	}
}

// TestBinanceGetCommissionSymbols 测试 COMMISSION 收入检测
func TestBinanceGetCommissionSymbols(t *testing.T) {
	skipIfNoLiveTest(t)
	trader := createBinanceTestTrader(t)

	// 测试不同时间范围
	timeRanges := []struct {
		name     string
		duration time.Duration
	}{
		{"1 hour", 1 * time.Hour},
		{"24 hours", 24 * time.Hour},
		{"7 days", 7 * 24 * time.Hour},
		{"30 days", 30 * 24 * time.Hour},
	}

	for _, tr := range timeRanges {
		startTime := time.Now().Add(-tr.duration)
		symbols, err := trader.GetCommissionSymbols(startTime)
		if err != nil {
			t.Logf("❌ %s：获取 COMMISSION symbol 失败：%v", tr.name, err)
			continue
		}
		t.Logf("📋 %s：COMMISSION symbol = %d 个 - %v", tr.name, len(symbols), symbols)
	}
}

// TestBinanceGetPnLSymbols 测试 REALIZED_PNL 收入检测
func TestBinanceGetPnLSymbols(t *testing.T) {
	skipIfNoLiveTest(t)
	trader := createBinanceTestTrader(t)

	timeRanges := []struct {
		name     string
		duration time.Duration
	}{
		{"1 hour", 1 * time.Hour},
		{"24 hours", 24 * time.Hour},
		{"7 days", 7 * 24 * time.Hour},
		{"30 days", 30 * 24 * time.Hour},
	}

	for _, tr := range timeRanges {
		startTime := time.Now().Add(-tr.duration)
		symbols, err := trader.GetPnLSymbols(startTime)
		if err != nil {
			t.Logf("❌ %s：获取 PnL symbol 失败：%v", tr.name, err)
			continue
		}
		t.Logf("📋 %s：REALIZED_PNL symbol = %d 个 - %v", tr.name, len(symbols), symbols)
	}
}

// TestBinanceGetAllIncomeTypes 测试所有收入类型以了解数据可用性
func TestBinanceGetAllIncomeTypes(t *testing.T) {
	skipIfNoLiveTest(t)
	trader := createBinanceTestTrader(t)

	// Binance API 返回的所有可能收入类型
	incomeTypes := []string{
		"TRANSFER",
		"WELCOME_BONUS",
		"REALIZED_PNL",
		"FUNDING_FEE",
		"COMMISSION",
		"INSURANCE_CLEAR",
		"REFERRAL_KICKBACK",
		"COMMISSION_REBATE",
		"API_REBATE",
		"CONTEST_REWARD",
		"CROSS_COLLATERAL_TRANSFER",
		"OPTIONS_PREMIUM_FEE",
		"OPTIONS_SETTLE_PROFIT",
		"INTERNAL_TRANSFER",
		"AUTO_EXCHANGE",
		"DELIVERED_SETTELMENT",
		"COIN_SWAP_DEPOSIT",
		"COIN_SWAP_WITHDRAW",
		"POSITION_LIMIT_INCREASE_FEE",
	}

	startTime := time.Now().Add(-7 * 24 * time.Hour)
	t.Logf("🔍 正在检查来自 %s 的所有收入类型：", startTime.Format(time.RFC3339))

	for _, incomeType := range incomeTypes {
		incomes, err := trader.client.NewGetIncomeHistoryService().
			IncomeType(incomeType).
			StartTime(startTime.UnixMilli()).
			Limit(100).
			Do(context.Background())
		if err != nil {
			t.Logf("  ❌ %s：错误 - %v", incomeType, err)
			continue
		}

		if len(incomes) > 0 {
			symbolMap := make(map[string]int)
			for _, inc := range incomes {
				if inc.Symbol != "" {
					symbolMap[inc.Symbol]++
				}
			}
			t.Logf("  ✅ %s：%d 条记录，symbol：%v", incomeType, len(incomes), symbolMap)
		} else {
			t.Logf("  ⚪ %s：0 条记录", incomeType)
		}
	}
}

// TestBinanceGetTradesForSymbol 测试指定 symbol 的成交获取
func TestBinanceGetTradesForSymbol(t *testing.T) {
	skipIfNoLiveTest(t)
	trader := createBinanceTestTrader(t)

	// 常见交易对
	symbols := []string{"BTCUSDT", "ETHUSDT", "SOLUSDT", "BNBUSDT", "XRPUSDT"}
	startTime := time.Now().Add(-7 * 24 * time.Hour)

	t.Logf("🔍 正在检查来自 %s 的常见 symbol 交易：", startTime.Format(time.RFC3339))

	for _, symbol := range symbols {
		trades, err := trader.GetTradesForSymbol(symbol, startTime, 100)
		if err != nil {
			t.Logf("  ❌ %s：错误 - %v", symbol, err)
			continue
		}

		if len(trades) > 0 {
			t.Logf("  ✅ %s：%d 笔交易", symbol, len(trades))
			// 输出首笔与末笔成交
			first := trades[0]
			last := trades[len(trades)-1]
			t.Logf("      首笔：%s %s %s qty=%.6f price=%.4f pnl=%.4f time=%s",
				first.TradeID, first.Symbol, first.Side,
				first.Quantity, first.Price, first.RealizedPnL,
				first.Time.Format(time.RFC3339))
			if len(trades) > 1 {
				t.Logf("      末笔：%s %s %s qty=%.6f price=%.4f pnl=%.4f time=%s",
					last.TradeID, last.Symbol, last.Side,
					last.Quantity, last.Price, last.RealizedPnL,
					last.Time.Format(time.RFC3339))
			}
		} else {
			t.Logf("  ⚪ %s：0 笔交易", symbol)
		}
	}
}

// TestBinanceTimestampFormats 测试不同时间戳格式
func TestBinanceTimestampFormats(t *testing.T) {
	skipIfNoLiveTest(t)

	now := time.Now()
	nowUTC := time.Now().UTC()

	t.Logf("🕐 时间对比：")
	t.Logf("  time.Now()：       %s（UnixMilli：%d）", now.Format(time.RFC3339), now.UnixMilli())
	t.Logf("  time.Now().UTC()： %s（UnixMilli：%d）", nowUTC.Format(time.RFC3339), nowUTC.UnixMilli())
	t.Logf("  差值：%v", now.Sub(nowUTC))

	// 关键点：无论时区如何，UnixMilli() 都应相同
	if now.UnixMilli() != nowUTC.UnixMilli() {
		t.Errorf("❌ UnixMilli() differs between local and UTC! This should never happen.")
	} else {
		t.Logf("  ✅ UnixMilli() 相同（行为正确）")
	}

	// 测试解析数据库中存储时间时的行为
	// 模拟旧数据库按本地时间存储的值
	oldLocalTime := time.Date(2026, 1, 6, 18, 0, 0, 0, time.Local)    // 本地时间 18:00
	oldLocalTimeAsUTC := time.Date(2026, 1, 6, 18, 0, 0, 0, time.UTC) // 相同数字但为 UTC

	t.Logf("\n🔍 时区不匹配场景：")
	t.Logf("  旧数据库时间（本地）：%s（UnixMilli：%d）", oldLocalTime.Format(time.RFC3339), oldLocalTime.UnixMilli())
	t.Logf("  同一时间按 UTC 解析：%s（UnixMilli：%d）", oldLocalTimeAsUTC.Format(time.RFC3339), oldLocalTimeAsUTC.UnixMilli())
	t.Logf("  差值：%v", time.Duration(oldLocalTimeAsUTC.UnixMilli()-oldLocalTime.UnixMilli())*time.Millisecond)

	// 如果服务器位于 +8 时区，差值应为 8 小时
	_, offset := now.Zone()
	t.Logf("  本地时区偏移：%d 秒（%d 小时）", offset, offset/3600)
}

// TestBinanceFullSyncSimulation 模拟完整同步过程
func TestBinanceFullSyncSimulation(t *testing.T) {
	skipIfNoLiveTest(t)
	trader := createBinanceTestTrader(t)

	t.Logf("🔄 正在模拟完整同步流程...")

	// 步骤 1：确定 lastSyncTime（模拟首次运行）
	lastSyncTime := time.Now().UTC().Add(-7 * 24 * time.Hour)
	t.Logf("\n📅 步骤 1：lastSyncTime = %s", lastSyncTime.Format(time.RFC3339))

	// 步骤 2：使用所有方法检测 symbol
	symbolMap := make(map[string]bool)

	// 方法 1：COMMISSION
	commissionSymbols, err := trader.GetCommissionSymbols(lastSyncTime)
	if err != nil {
		t.Logf("  ⚠️ COMMISSION 获取失败：%v", err)
	} else {
		t.Logf("  📋 COMMISSION symbol：%d 个 - %v", len(commissionSymbols), commissionSymbols)
		for _, s := range commissionSymbols {
			symbolMap[s] = true
		}
	}

	// 方法 2：仓位
	positions, err := trader.Positions(context.Background())
	if err != nil {
		t.Logf("  ⚠️ GetPositions 失败：%v", err)
	} else {
		var posSymbols []string
		for _, pos := range positions {
			if symbol := pos.Instrument.Symbol; symbol != "" {
				posSymbols = append(posSymbols, symbol)
				symbolMap[symbol] = true
			}
		}
		t.Logf("  📋 仓位 symbol：%d 个 - %v", len(posSymbols), posSymbols)
	}

	// 方法 3：REALIZED_PNL（回退）
	pnlSymbols, err := trader.GetPnLSymbols(lastSyncTime)
	if err != nil {
		t.Logf("  ⚠️ REALIZED_PNL 获取失败：%v", err)
	} else {
		t.Logf("  📋 REALIZED_PNL symbol：%d 个 - %v", len(pnlSymbols), pnlSymbols)
		for _, s := range pnlSymbols {
			symbolMap[s] = true
		}
	}

	// 收集所有 symbol
	var allSymbols []string
	for s := range symbolMap {
		allSymbols = append(allSymbols, s)
	}
	t.Logf("\n📊 步骤 2：待同步的唯一 symbol 总数：%d 个 - %v", len(allSymbols), allSymbols)

	if len(allSymbols) == 0 {
		t.Logf("❌ 未找到任何 symbol！这就是缺陷 - 没有可同步内容")
		t.Logf("\n🔍 正在排查为何未找到 symbol...")

		// 尝试查询所有收入（不按 type 筛选），看是否存在任何活动
		incomes, err := trader.client.NewGetIncomeHistoryService().
			StartTime(lastSyncTime.UnixMilli()).
			Limit(100).
			Do(context.Background())
		if err != nil {
			t.Logf("  获取全部收入失败：%v", err)
		} else {
			t.Logf("  全部收入记录（不按类型筛选）：%d", len(incomes))
			typeCount := make(map[string]int)
			for _, inc := range incomes {
				typeCount[inc.IncomeType]++
			}
			t.Logf("  收入类型明细：%v", typeCount)
		}
		return
	}

	// 步骤 3：查询每个 symbol 的成交
	t.Logf("\n📥 步骤 3：正在查询每个 symbol 的交易...")
	totalTrades := 0
	for _, symbol := range allSymbols {
		trades, err := trader.GetTradesForSymbol(symbol, lastSyncTime, 500)
		if err != nil {
			t.Logf("  ❌ %s：错误 - %v", symbol, err)
			continue
		}
		totalTrades += len(trades)
		t.Logf("  ✅ %s：%d 笔交易", symbol, len(trades))

		// 输出样本成交
		for i, trade := range trades {
			if i >= 3 {
				t.Logf("      ... 还有 %d 笔交易", len(trades)-3)
				break
			}
			t.Logf("      [%d] %s %s %s qty=%.6f price=%.4f pnl=%.4f fee=%.6f time=%s",
				i+1, trade.TradeID, trade.Symbol, trade.Side,
				trade.Quantity, trade.Price, trade.RealizedPnL, trade.Fee,
				trade.Time.Format(time.RFC3339))
		}
	}

	t.Logf("\n✅ 同步模拟完成：共找到 %d 笔交易，覆盖 %d 个 symbol",
		totalTrades, len(allSymbols))
}

// TestBinanceTradeIDRange 测试成交 ID 范围以了解数据
func TestBinanceTradeIDRange(t *testing.T) {
	skipIfNoLiveTest(t)
	trader := createBinanceTestTrader(t)

	// 先找出有成交的 symbol
	startTime := time.Now().Add(-30 * 24 * time.Hour)
	commissionSymbols, _ := trader.GetCommissionSymbols(startTime)
	pnlSymbols, _ := trader.GetPnLSymbols(startTime)

	symbolMap := make(map[string]bool)
	for _, s := range commissionSymbols {
		symbolMap[s] = true
	}
	for _, s := range pnlSymbols {
		symbolMap[s] = true
	}

	if len(symbolMap) == 0 {
		t.Log("未找到有活动的 symbol")
		return
	}

	t.Logf("🔍 正在检查有活动 symbol 的交易 ID 范围：")

	for symbol := range symbolMap {
		trades, err := trader.GetTradesForSymbol(symbol, startTime, 100)
		if err != nil || len(trades) == 0 {
			continue
		}

		var minID, maxID int64 = 1 << 62, 0
		for _, trade := range trades {
			var id int64
			fmt.Sscanf(trade.TradeID, "%d", &id)
			if id < minID {
				minID = id
			}
			if id > maxID {
				maxID = id
			}
		}

		t.Logf("  %s：%d 笔交易，ID 范围 [%d - %d]", symbol, len(trades), minID, maxID)

		// 检查是否有 ID 超过 PostgreSQL INTEGER 上限
		if maxID > 2147483647 {
			t.Logf("    ⚠️ 最大交易 ID %d 超过 PostgreSQL INTEGER 上限（2147483647）", maxID)
		}
	}
}

// TestBinanceIncomeAPIDirectCall 直接调用 API 以了解响应
func TestBinanceIncomeAPIDirectCall(t *testing.T) {
	skipIfNoLiveTest(t)
	trader := createBinanceTestTrader(t)

	startTime := time.Now().Add(-24 * time.Hour)
	t.Logf("🔍 直接调用 %s 的收入 API：", startTime.Format(time.RFC3339))
	t.Logf("   StartTime UnixMilli：%d", startTime.UnixMilli())

	// 不传 income type 过滤器，获取全部收入
	incomes, err := trader.client.NewGetIncomeHistoryService().
		StartTime(startTime.UnixMilli()).
		Limit(1000).
		Do(context.Background())
	if err != nil {
		t.Fatalf("Failed to get income: %v", err)
	}

	t.Logf("📋 收入记录总数：%d", len(incomes))

	// 按类型和 symbol 分组
	typeSymbolCount := make(map[string]map[string]int)
	for _, inc := range incomes {
		if typeSymbolCount[inc.IncomeType] == nil {
			typeSymbolCount[inc.IncomeType] = make(map[string]int)
		}
		typeSymbolCount[inc.IncomeType][inc.Symbol]++
	}

	for incType, symbols := range typeSymbolCount {
		t.Logf("  %s:", incType)
		for symbol, count := range symbols {
			if symbol == "" {
				symbol = "(no symbol)"
			}
			t.Logf("    %s：%d 条记录", symbol, count)
		}
	}

	// 输出样本记录
	if len(incomes) > 0 {
		t.Logf("\n📝 收入记录样本（前 5 条）：")
		for i, inc := range incomes {
			if i >= 5 {
				break
			}
			t.Logf("  [%d] Type=%s，Symbol=%s，Amount=%s，Time=%s",
				i+1, inc.IncomeType, inc.Symbol, inc.Income,
				time.UnixMilli(inc.Time).Format(time.RFC3339))
		}
	}
}

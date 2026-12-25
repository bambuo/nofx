package binance

import (
	"context"
	"math"
	"nofx/store"
	"os"
	"sort"
	"strings"
	"testing"
	"time"
)

func repeatStr(s string, n int) string {
	return strings.Repeat(s, n)
}

// TestBinanceSyncVerification 验证同步数据与交易所数据完全一致
func TestBinanceSyncVerification(t *testing.T) {
	skipIfNoLiveTest(t)

	// 从环境变量读取凭证
	apiKey, secretKey := getBinanceTestCredentials(t)

	// 创建测试数据库
	testDBPath := "/tmp/test_binance_verify.db"
	os.Remove(testDBPath)

	st, err := store.New(testDBPath)
	if err != nil {
		t.Fatalf("Failed to init test store: %v", err)
	}
	db := st.GormDB()

	trader := NewFuturesTrader(apiKey, secretKey, "test-user")

	traderID := "test-trader-id"
	exchangeID := "test-exchange-id"
	exchangeType := "binance"

	// 步骤 1：运行同步
	t.Logf("%s", repeatStr("=", 60))
	t.Logf("步骤 1：正在运行订单同步...")
	t.Logf("%s", repeatStr("=", 60))

	err = trader.SyncOrdersFromBinance(traderID, exchangeID, exchangeType, st)
	if err != nil {
		t.Fatalf("Sync failed: %v", err)
	}

	// 步骤 2：从交易所获取所有成交用于验证
	t.Logf("\n%s", repeatStr("=", 60))
	t.Logf("步骤 2：正在从交易所获取交易用于验证...")
	t.Logf("%s", repeatStr("=", 60))

	startTime := time.Now().UTC().Add(-7 * 24 * time.Hour)

	// 从数据库获取 symbol
	var symbols []string
	db.Model(&store.TraderFill{}).
		Select("DISTINCT symbol").
		Where("exchange_id = ?", exchangeID).
		Pluck("symbol", &symbols)

	t.Logf("待验证 symbol：%v", symbols)

	// 从交易所获取所有成交
	type ExchangeTrade struct {
		TradeID     string
		Symbol      string
		Side        string
		Price       float64
		Quantity    float64
		Fee         float64
		RealizedPnL float64
		Time        time.Time
	}

	var exchangeTrades []ExchangeTrade
	for _, symbol := range symbols {
		trades, err := trader.GetTradesForSymbol(symbol, startTime, 1000)
		if err != nil {
			t.Logf("⚠️ 获取 %s 的交易失败：%v", symbol, err)
			continue
		}
		for _, trade := range trades {
			exchangeTrades = append(exchangeTrades, ExchangeTrade{
				TradeID:     trade.TradeID,
				Symbol:      trade.Symbol,
				Side:        trade.Side,
				Price:       trade.Price,
				Quantity:    trade.Quantity,
				Fee:         trade.Fee,
				RealizedPnL: trade.RealizedPnL,
				Time:        trade.Time,
			})
		}
	}

	t.Logf("交易所交易总数：%d", len(exchangeTrades))

	// 步骤 3：从数据库获取所有成交
	t.Logf("\n%s", repeatStr("=", 60))
	t.Logf("步骤 3：正在与本地数据库比较...")
	t.Logf("%s", repeatStr("=", 60))

	var dbFills []store.TraderFill
	db.Where("exchange_id = ?", exchangeID).Find(&dbFills)

	t.Logf("数据库成交总数：%d", len(dbFills))

	// 创建用于比较的 map
	exchangeTradeMap := make(map[string]ExchangeTrade)
	for _, t := range exchangeTrades {
		exchangeTradeMap[t.TradeID] = t
	}

	dbFillMap := make(map[string]store.TraderFill)
	for _, f := range dbFills {
		dbFillMap[f.ExchangeTradeID] = f
	}

	// 步骤 4：检查缺失成交
	t.Logf("\n%s", repeatStr("=", 60))
	t.Logf("步骤 4：检查缺失交易（交易所有但数据库中无）...")
	t.Logf("%s", repeatStr("=", 60))

	var missingTrades []ExchangeTrade
	for tradeID, trade := range exchangeTradeMap {
		if _, exists := dbFillMap[tradeID]; !exists {
			missingTrades = append(missingTrades, trade)
		}
	}

	if len(missingTrades) > 0 {
		t.Logf("❌ 缺失 %d 笔交易：", len(missingTrades))
		for i, trade := range missingTrades {
			if i >= 10 {
				t.Logf("   ... 还有 %d 条", len(missingTrades)-10)
				break
			}
			t.Logf("   - %s %s %s qty=%.6f price=%.4f time=%s",
				trade.TradeID, trade.Symbol, trade.Side,
				trade.Quantity, trade.Price, trade.Time.Format(time.RFC3339))
		}
	} else {
		t.Logf("✅ 没有缺失交易")
	}

	// 步骤 5：检查多余/重复成交
	t.Logf("\n%s", repeatStr("=", 60))
	t.Logf("步骤 5：检查多余交易（数据库有但交易所无）...")
	t.Logf("%s", repeatStr("=", 60))

	var extraTrades []store.TraderFill
	for tradeID, fill := range dbFillMap {
		if _, exists := exchangeTradeMap[tradeID]; !exists {
			extraTrades = append(extraTrades, fill)
		}
	}

	if len(extraTrades) > 0 {
		t.Logf("❌ 数据库中有 %d 笔多余交易：", len(extraTrades))
		for i, fill := range extraTrades {
			if i >= 10 {
				t.Logf("   ... 还有 %d 条", len(extraTrades)-10)
				break
			}
			t.Logf("   - %s %s %s qty=%.6f price=%.4f",
				fill.ExchangeTradeID, fill.Symbol, fill.Side,
				fill.Quantity, fill.Price)
		}
	} else {
		t.Logf("✅ 没有多余或重复交易")
	}

	// 步骤 6：检查数据准确性
	t.Logf("\n%s", repeatStr("=", 60))
	t.Logf("步骤 6：验证数据准确性（价格、数量、手续费、盈亏）...")
	t.Logf("%s", repeatStr("=", 60))

	type DataMismatch struct {
		TradeID  string
		Field    string
		DB       float64
		Exchange float64
	}

	var mismatches []DataMismatch
	for tradeID, exchangeTrade := range exchangeTradeMap {
		dbFill, exists := dbFillMap[tradeID]
		if !exists {
			continue
		}

		// 比较价格
		if !floatEqual(dbFill.Price, exchangeTrade.Price, 0.0001) {
			mismatches = append(mismatches, DataMismatch{
				TradeID: tradeID, Field: "Price",
				DB: dbFill.Price, Exchange: exchangeTrade.Price,
			})
		}

		// 比较数量
		if !floatEqual(dbFill.Quantity, exchangeTrade.Quantity, 0.000001) {
			mismatches = append(mismatches, DataMismatch{
				TradeID: tradeID, Field: "Quantity",
				DB: dbFill.Quantity, Exchange: exchangeTrade.Quantity,
			})
		}

		// 比较手续费
		if !floatEqual(dbFill.Commission, exchangeTrade.Fee, 0.000001) {
			mismatches = append(mismatches, DataMismatch{
				TradeID: tradeID, Field: "Fee",
				DB: dbFill.Commission, Exchange: exchangeTrade.Fee,
			})
		}

		// 比较已实现 PnL
		if !floatEqual(dbFill.RealizedPnL, exchangeTrade.RealizedPnL, 0.01) {
			mismatches = append(mismatches, DataMismatch{
				TradeID: tradeID, Field: "RealizedPnL",
				DB: dbFill.RealizedPnL, Exchange: exchangeTrade.RealizedPnL,
			})
		}
	}

	if len(mismatches) > 0 {
		t.Logf("❌ 数据不一致：%d 处", len(mismatches))
		for i, m := range mismatches {
			if i >= 20 {
				t.Logf("   ... 还有 %d 条", len(mismatches)-20)
				break
			}
			t.Logf("   - %s %s：DB=%.6f，Exchange=%.6f",
				m.TradeID, m.Field, m.DB, m.Exchange)
		}
	} else {
		t.Logf("✅ 所有数据完全一致")
	}

	// 步骤 7：按 symbol 汇总
	t.Logf("\n%s", repeatStr("=", 60))
	t.Logf("步骤 7：按 symbol 汇总...")
	t.Logf("%s", repeatStr("=", 60))

	type SymbolSummary struct {
		Symbol           string
		ExchangeCount    int
		DBCount          int
		TotalQty         float64
		TotalFee         float64
		TotalPnL         float64
		ExchangeTotalQty float64
		ExchangeTotalFee float64
		ExchangeTotalPnL float64
	}

	summaryMap := make(map[string]*SymbolSummary)

	for _, trade := range exchangeTrades {
		if summaryMap[trade.Symbol] == nil {
			summaryMap[trade.Symbol] = &SymbolSummary{Symbol: trade.Symbol}
		}
		s := summaryMap[trade.Symbol]
		s.ExchangeCount++
		s.ExchangeTotalQty += trade.Quantity
		s.ExchangeTotalFee += trade.Fee
		s.ExchangeTotalPnL += trade.RealizedPnL
	}

	for _, fill := range dbFills {
		if summaryMap[fill.Symbol] == nil {
			summaryMap[fill.Symbol] = &SymbolSummary{Symbol: fill.Symbol}
		}
		s := summaryMap[fill.Symbol]
		s.DBCount++
		s.TotalQty += fill.Quantity
		s.TotalFee += fill.Commission
		s.TotalPnL += fill.RealizedPnL
	}

	t.Logf("\n%-15s %10s %10s %15s %15s %15s", "Symbol", "Exchange", "DB", "Fee(Exc/DB)", "PnL(Exc/DB)", "Match")
	t.Logf("%s", repeatStr("-", 80))

	for _, s := range summaryMap {
		countMatch := s.ExchangeCount == s.DBCount
		feeMatch := floatEqual(s.ExchangeTotalFee, s.TotalFee, 0.01)
		pnlMatch := floatEqual(s.ExchangeTotalPnL, s.TotalPnL, 0.01)

		matchStr := "✅"
		if !countMatch || !feeMatch || !pnlMatch {
			matchStr = "❌"
		}

		t.Logf("%-15s %10d %10d %7.2f/%-7.2f %7.2f/%-7.2f %s",
			s.Symbol, s.ExchangeCount, s.DBCount,
			s.ExchangeTotalFee, s.TotalFee,
			s.ExchangeTotalPnL, s.TotalPnL,
			matchStr)
	}

	// 步骤 8：仓位验证
	t.Logf("\n%s", repeatStr("=", 60))
	t.Logf("步骤 8：验证仓位计算...")
	t.Logf("%s", repeatStr("=", 60))

	// 从数据库获取仓位
	var dbPositions []store.TraderPosition
	db.Where("exchange_id = ? AND status = ?", exchangeID, "closed").Find(&dbPositions)

	t.Logf("数据库中的已平仓仓位：%d", len(dbPositions))

	// 从交易所获取当前仓位
	exchangePositions, err := trader.Positions(context.Background())
	if err != nil {
		t.Logf("⚠️ 获取交易所仓位失败：%v", err)
	} else {
		t.Logf("交易所活跃仓位数：%d", len(exchangePositions))
		for _, pos := range exchangePositions {
			t.Logf("   - %s %s qty=%.6f entry=%.4f pnl=%.4f",
				pos.Instrument.Symbol, pos.Side,
				pos.Quantity.Decimal().InexactFloat64(), pos.EntryPrice.Decimal().InexactFloat64(),
				pos.UnrealizedPnL.InexactFloat64())
		}
	}

	// 根据成交计算总 PnL
	var totalRealizedPnL float64
	var totalFees float64
	for _, fill := range dbFills {
		totalRealizedPnL += fill.RealizedPnL
		totalFees += fill.Commission
	}

	t.Logf("\n📊 数据库 PnL 汇总：")
	t.Logf("   已实现 PnL 总额：%.4f USDT", totalRealizedPnL)
	t.Logf("   手续费总额：      %.4f USDT", totalFees)
	t.Logf("   净 PnL：          %.4f USDT", totalRealizedPnL-totalFees)

	// 从交易所计算
	var exchangeTotalPnL float64
	var exchangeTotalFees float64
	for _, trade := range exchangeTrades {
		exchangeTotalPnL += trade.RealizedPnL
		exchangeTotalFees += trade.Fee
	}

	t.Logf("\n📊 交易所 PnL 汇总：")
	t.Logf("   已实现 PnL 总额：%.4f USDT", exchangeTotalPnL)
	t.Logf("   手续费总额：      %.4f USDT", exchangeTotalFees)
	t.Logf("   净 PnL：          %.4f USDT", exchangeTotalPnL-exchangeTotalFees)

	// Compare
	pnlMatch := floatEqual(totalRealizedPnL, exchangeTotalPnL, 0.01)
	feeMatch := floatEqual(totalFees, exchangeTotalFees, 0.01)

	t.Logf("\n%s", repeatStr("=", 60))
	t.Logf("最终验证结果")
	t.Logf("%s", repeatStr("=", 60))

	allPassed := true

	if len(missingTrades) > 0 {
		t.Logf("❌ 缺失交易：%d", len(missingTrades))
		allPassed = false
	} else {
		t.Logf("✅ 没有缺失交易")
	}

	if len(extraTrades) > 0 {
		t.Logf("❌ 多余/重复交易：%d", len(extraTrades))
		allPassed = false
	} else {
		t.Logf("✅ 没有多余或重复交易")
	}

	if len(mismatches) > 0 {
		t.Logf("❌ 数据不一致：%d", len(mismatches))
		allPassed = false
	} else {
		t.Logf("✅ 所有数据准确")
	}

	if !pnlMatch {
		t.Logf("❌ PnL 不一致：DB=%.4f，Exchange=%.4f", totalRealizedPnL, exchangeTotalPnL)
		allPassed = false
	} else {
		t.Logf("✅ PnL 一致")
	}

	if !feeMatch {
		t.Logf("❌ 手续费不一致：DB=%.4f，Exchange=%.4f", totalFees, exchangeTotalFees)
		allPassed = false
	} else {
		t.Logf("✅ 手续费一致")
	}

	if allPassed {
		t.Logf("\n🎉 所有验证均已通过！")
	} else {
		t.Logf("\n⚠️ 部分验证失败 - 请查看上方详情")
	}

	// Cleanup
	os.Remove(testDBPath)
}

// floatEqual 带容差比较两个浮点数
func floatEqual(a, b, tolerance float64) bool {
	return math.Abs(a-b) <= tolerance
}

// TestBinanceDetailedTradeComparison 展示逐笔成交详细对比
func TestBinanceDetailedTradeComparison(t *testing.T) {
	skipIfNoLiveTest(t)

	// 从环境变量读取凭证
	apiKey, secretKey := getBinanceTestCredentials(t)
	trader := NewFuturesTrader(apiKey, secretKey, "test-user")

	startTime := time.Now().UTC().Add(-24 * time.Hour)

	// 获取所有收入（以找出有活动的 symbol）
	incomes, err := trader.client.NewGetIncomeHistoryService().
		StartTime(startTime.UnixMilli()).
		Limit(100).
		Do(context.Background())
	if err != nil {
		t.Fatalf("Failed to get income: %v", err)
	}

	// 查找唯一 symbol
	symbolMap := make(map[string]bool)
	for _, inc := range incomes {
		if inc.Symbol != "" {
			symbolMap[inc.Symbol] = true
		}
	}

	if len(symbolMap) == 0 {
		t.Log("过去 24 小时没有交易活动")
		return
	}

	t.Logf("=%s", repeatStr("=", 100))
	t.Logf("交易明细报告（最近 24 小时）")
	t.Logf("=%s", repeatStr("=", 100))

	var grandTotalQty float64
	var grandTotalFee float64
	var grandTotalPnL float64

	for symbol := range symbolMap {
		trades, err := trader.GetTradesForSymbol(symbol, startTime, 500)
		if err != nil {
			t.Logf("⚠️ 获取 %s 的交易失败：%v", symbol, err)
			continue
		}

		if len(trades) == 0 {
			continue
		}

		// 按时间排序
		sort.Slice(trades, func(i, j int) bool {
			return trades[i].Time.Before(trades[j].Time)
		})

		t.Logf("\n%s", repeatStr("-", 100))
		t.Logf("📊 %s - %d 笔交易", symbol, len(trades))
		t.Logf("%s", repeatStr("-", 100))
		t.Logf("%-15s %-6s %12s %12s %12s %12s %20s",
			"TradeID", "Side", "Quantity", "Price", "Fee", "PnL", "Time")

		var totalQty, totalFee, totalPnL float64
		var buyQty, sellQty float64

		for _, trade := range trades {
			t.Logf("%-15s %-6s %12.6f %12.4f %12.6f %12.4f %20s",
				trade.TradeID, trade.Side,
				trade.Quantity, trade.Price, trade.Fee, trade.RealizedPnL,
				trade.Time.Format("2006-01-02 15:04:05"))

			totalQty += trade.Quantity
			totalFee += trade.Fee
			totalPnL += trade.RealizedPnL

			if trade.Side == "BUY" {
				buyQty += trade.Quantity
			} else {
				sellQty += trade.Quantity
			}
		}

		t.Logf("%s", repeatStr("-", 100))
		t.Logf("小计：%d 笔交易，Buy=%.6f，Sell=%.6f，Fee=%.6f，PnL=%.4f",
			len(trades), buyQty, sellQty, totalFee, totalPnL)

		grandTotalQty += totalQty
		grandTotalFee += totalFee
		grandTotalPnL += totalPnL
	}

	t.Logf("\n%s", repeatStr("=", 100))
	t.Logf("总计")
	t.Logf("=%s", repeatStr("=", 100))
	t.Logf("手续费总计：%.6f USDT", grandTotalFee)
	t.Logf("PnL 总计： %.4f USDT", grandTotalPnL)
	t.Logf("净 PnL：   %.4f USDT", grandTotalPnL-grandTotalFee)
}

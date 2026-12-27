package store

import (
	"math"
	"testing"
	"time"

	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
)

func newHistoryFixture(t *testing.T) *PositionStore {
	t.Helper()
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	if err != nil {
		t.Fatalf("open in-memory sqlite: %v", err)
	}
	positions := NewPositionStore(db)
	if err := positions.InitTables(); err != nil {
		t.Fatalf("init position tables: %v", err)
	}
	return positions
}

func TestCreateFromClosedPnLValidation(t *testing.T) {
	s := newHistoryFixture(t)
	const exit = int64(1700000000000)

	valid := func() *ClosedPnLRecord {
		return &ClosedPnLRecord{
			Symbol: "BTCUSDT", Side: "buy", EntryPrice: 100, ExitPrice: 110, Quantity: 1,
			RealizedPnL: 10, Fee: 0.1, Leverage: 5, EntryTime: exit - 3600000, ExitTime: exit,
			OrderID: "ord-1", CloseType: "manual", ExchangeID: "pos-1",
		}
	}

	cases := []struct {
		name string
		mod  func(*ClosedPnLRecord)
	}{
		{"empty symbol", func(r *ClosedPnLRecord) { r.Symbol = "" }},
		{"invalid side", func(r *ClosedPnLRecord) { r.Side = "sideways" }},
		{"zero quantity", func(r *ClosedPnLRecord) { r.Quantity = 0 }},
		{"zero exit price", func(r *ClosedPnLRecord) { r.ExitPrice = 0 }},
		{"zero entry price", func(r *ClosedPnLRecord) { r.EntryPrice = 0 }},
		{"exit time before 2000", func(r *ClosedPnLRecord) { r.ExitTime = 1000 }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rec := valid()
			tc.mod(rec)
			created, err := s.CreateFromClosedPnL("trader-1", "ex-1", "binance", rec)
			if err != nil {
				t.Fatalf("不应返回错误：%v", err)
			}
			if created {
				t.Fatal("无效记录不应被创建")
			}
		})
	}

	// 有效记录：side buy 归一化为 LONG
	created, err := s.CreateFromClosedPnL("trader-1", "ex-1", "binance", valid())
	if err != nil || !created {
		t.Fatalf("有效记录应创建：created=%v err=%v", created, err)
	}
	// 重复的交易所仓位 ID 应跳过
	created, err = s.CreateFromClosedPnL("trader-1", "ex-1", "binance", valid())
	if err != nil || created {
		t.Fatalf("重复记录应跳过：created=%v err=%v", created, err)
	}

	var pos TraderPosition
	if err := s.db.Where("exchange_position_id = ?", "pos-1").First(&pos).Error; err != nil {
		t.Fatalf("查询已创建记录: %v", err)
	}
	if pos.Side != "LONG" || pos.Status != "CLOSED" || pos.EntryQuantity != 1 || pos.RealizedPnL != 10 {
		t.Fatalf("归一化/默认值错误：%+v", pos)
	}

	// entryTime 早于 2000 年或晚于 exitTime 时回填为 exitTime
	rec := valid()
	rec.ExchangeID = "pos-2"
	rec.EntryTime = 0
	rec.ExitTime = exit + 1000
	created, err = s.CreateFromClosedPnL("trader-1", "ex-1", "binance", rec)
	if err != nil || !created {
		t.Fatalf("create pos-2: created=%v err=%v", created, err)
	}
	var pos2 TraderPosition
	if err := s.db.Where("exchange_position_id = ?", "pos-2").First(&pos2).Error; err != nil {
		t.Fatal(err)
	}
	if pos2.EntryTime != rec.ExitTime {
		t.Fatalf("无效 entryTime 应回填为 exitTime，实际 %d", pos2.EntryTime)
	}
}

func TestSyncClosedPositionsAndLastClosedTime(t *testing.T) {
	s := newHistoryFixture(t)
	const exit = int64(1700000000000)

	// 无已平仓记录：回退到 30 天前
	last, err := s.GetLastClosedPositionTime("trader-x")
	if err != nil {
		t.Fatalf("GetLastClosedPositionTime: %v", err)
	}
	expectedFallback := time.Now().UTC().Add(-30 * 24 * time.Hour).UnixMilli()
	if math.Abs(float64(last-expectedFallback)) > 60000 {
		t.Fatalf("空记录应回退约 30 天前，实际差 %d ms", last-expectedFallback)
	}

	records := []ClosedPnLRecord{
		{Symbol: "BTCUSDT", Side: "long", EntryPrice: 100, ExitPrice: 110, Quantity: 1,
			RealizedPnL: 10, EntryTime: exit - 3600000, ExitTime: exit, ExchangeID: "sync-1"},
		{Symbol: "ETHUSDT", Side: "short", EntryPrice: 200, ExitPrice: 190, Quantity: 1,
			RealizedPnL: 10, EntryTime: exit - 3600000, ExitTime: exit + 5000, ExchangeID: "sync-2"},
		// 与第一条重复
		{Symbol: "BTCUSDT", Side: "long", EntryPrice: 100, ExitPrice: 110, Quantity: 1,
			RealizedPnL: 10, EntryTime: exit - 3600000, ExitTime: exit, ExchangeID: "sync-1"},
	}
	created, skipped, err := s.SyncClosedPositions("trader-y", "ex-1", "binance", records)
	if err != nil {
		t.Fatalf("SyncClosedPositions: %v", err)
	}
	if created != 2 || skipped != 1 {
		t.Fatalf("created=%d skipped=%d，期望 2/1", created, skipped)
	}

	last, err = s.GetLastClosedPositionTime("trader-y")
	if err != nil || last != exit+5000 {
		t.Fatalf("最近平仓时间应为 %d，实际 %d (err=%v)", exit+5000, last, err)
	}
}

func TestGetHistorySummary(t *testing.T) {
	s := newHistoryFixture(t)
	const base = int64(1700000000000)
	const hour = int64(3600000)

	// 先验证空记录
	empty, err := s.GetHistorySummary("trader-empty")
	if err != nil {
		t.Fatalf("GetHistorySummary(empty): %v", err)
	}
	if empty.TotalTrades != 0 || empty.CurrentStreak != 0 || empty.MaxWinStreak != 0 {
		t.Fatalf("空记录摘要应为零值：%+v", empty)
	}

	// 两笔亏损（SHORT）在前，三笔盈利（LONG）在后（按 exit_time 递增）
	records := []ClosedPnLRecord{
		{Symbol: "ETHUSDT", Side: "short", EntryPrice: 200, ExitPrice: 210, Quantity: 1,
			RealizedPnL: -1, EntryTime: base, ExitTime: base + hour, ExchangeID: "h-1"},
		{Symbol: "ETHUSDT", Side: "short", EntryPrice: 200, ExitPrice: 220, Quantity: 1,
			RealizedPnL: -2, EntryTime: base + hour, ExitTime: base + 2*hour, ExchangeID: "h-2"},
		{Symbol: "BTCUSDT", Side: "long", EntryPrice: 100, ExitPrice: 105, Quantity: 1,
			RealizedPnL: 5, EntryTime: base + 2*hour, ExitTime: base + 3*hour, ExchangeID: "h-3"},
		{Symbol: "BTCUSDT", Side: "long", EntryPrice: 100, ExitPrice: 104, Quantity: 1,
			RealizedPnL: 4, EntryTime: base + 3*hour, ExitTime: base + 4*hour, ExchangeID: "h-4"},
		{Symbol: "SOLUSDT", Side: "long", EntryPrice: 50, ExitPrice: 53, Quantity: 1,
			RealizedPnL: 3, EntryTime: base + 4*hour, ExitTime: base + 5*hour, ExchangeID: "h-5"},
	}
	for i := range records {
		rec := records[i]
		created, err := s.CreateFromClosedPnL("trader-1", "ex-1", "binance", &rec)
		if err != nil || !created {
			t.Fatalf("创建记录 %d 失败：created=%v err=%v", i, created, err)
		}
	}

	summary, err := s.GetHistorySummary("trader-1")
	if err != nil {
		t.Fatalf("GetHistorySummary: %v", err)
	}
	if summary.TotalTrades != 5 {
		t.Fatalf("TotalTrades = %d，期望 5", summary.TotalTrades)
	}
	if math.Abs(summary.TotalPnL-9) > 1e-9 {
		t.Fatalf("TotalPnL = %v，期望 9", summary.TotalPnL)
	}
	if math.Abs(summary.WinRate-60) > 0.01 {
		t.Fatalf("WinRate = %v，期望 60", summary.WinRate)
	}
	if math.Abs(summary.AvgTradeReturn-1.8) > 1e-9 {
		t.Fatalf("AvgTradeReturn = %v，期望 1.8", summary.AvgTradeReturn)
	}
	if len(summary.BestSymbols) != 2 || summary.BestSymbols[0].Symbol != "BTCUSDT" || summary.BestSymbols[0].TotalPnL != 9 ||
		summary.BestSymbols[1].Symbol != "SOLUSDT" {
		t.Fatalf("BestSymbols 错误：%+v", summary.BestSymbols)
	}
	if len(summary.WorstSymbols) != 1 || summary.WorstSymbols[0].Symbol != "ETHUSDT" || summary.WorstSymbols[0].TotalPnL != -3 {
		t.Fatalf("WorstSymbols 错误：%+v", summary.WorstSymbols)
	}
	if summary.LongWinRate != 100 || math.Abs(summary.LongPnL-12) > 1e-9 {
		t.Fatalf("Long 统计错误：winrate=%v pnl=%v", summary.LongWinRate, summary.LongPnL)
	}
	if summary.ShortWinRate != 0 || math.Abs(summary.ShortPnL+3) > 1e-9 {
		t.Fatalf("Short 统计错误：winrate=%v pnl=%v", summary.ShortWinRate, summary.ShortPnL)
	}
	if math.Abs(summary.AvgHoldingMins-60) > 0.01 {
		t.Fatalf("AvgHoldingMins = %v，期望 60", summary.AvgHoldingMins)
	}
	if math.Abs(summary.RecentPnL-9) > 1e-9 || math.Abs(summary.RecentWinRate-60) > 0.01 {
		t.Fatalf("近期统计错误：pnl=%v winrate=%v", summary.RecentPnL, summary.RecentWinRate)
	}
	// 按 exit_time 降序：最近三笔盈利（连盈 3）→ 此前两笔连亏（连亏 2）
	if summary.CurrentStreak != -2 || summary.MaxWinStreak != 3 || summary.MaxLoseStreak != 2 {
		t.Fatalf("连胜统计错误：current=%d maxWin=%d maxLose=%d",
			summary.CurrentStreak, summary.MaxWinStreak, summary.MaxLoseStreak)
	}
}

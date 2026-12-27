package store

import (
	"testing"

	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
)

func newBuilderFixture(t *testing.T) (*PositionStore, *PositionBuilder) {
	t.Helper()
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	if err != nil {
		t.Fatalf("open in-memory sqlite: %v", err)
	}
	positions := NewPositionStore(db)
	if err := positions.InitTables(); err != nil {
		t.Fatalf("init position tables: %v", err)
	}
	return positions, NewPositionBuilder(positions)
}

func TestPositionBuilderOpenMergePartialAndFullClose(t *testing.T) {
	positions, pb := newBuilderFixture(t)
	const ts = int64(1700000000000)

	// 1) 新建开仓
	if err := pb.ProcessTrade("trader-1", "ex-1", "binance", "BTCUSDT", "LONG", "open_long",
		1.0, 100, 0.5, 0, ts, "ord-open-1"); err != nil {
		t.Fatalf("open: %v", err)
	}
	pos, err := positions.GetOpenPositionBySymbol("trader-1", "BTCUSDT", "LONG")
	if err != nil || pos == nil {
		t.Fatalf("应创建 OPEN 仓位：pos=%v err=%v", pos, err)
	}
	if pos.Quantity != 1.0 || pos.EntryPrice != 100 || pos.EntryOrderID != "ord-open-1" ||
		pos.Leverage != 1 || pos.Status != "OPEN" || pos.Source != "sync" ||
		pos.Fee != 0.5 || pos.EntryTime != ts || pos.ExchangeID != "ex-1" || pos.ExchangeType != "binance" {
		t.Fatalf("新建仓位字段错误：%+v", pos)
	}
	if pos.ExchangePositionID != "sync_BTCUSDT_LONG_1700000000000" {
		t.Fatalf("交易场所仓位 ID 格式错误：%s", pos.ExchangePositionID)
	}

	// 2) 同向加仓：加权平均入场价 (100+120)/2=110
	if err := pb.ProcessTrade("trader-1", "ex-1", "binance", "BTCUSDT", "LONG", "open_long",
		1.0, 120, 0.25, 0, ts+1000, "ord-open-2"); err != nil {
		t.Fatalf("merge open: %v", err)
	}
	pos, _ = positions.GetOpenPositionBySymbol("trader-1", "BTCUSDT", "LONG")
	if pos.Quantity != 2 || pos.EntryPrice != 110 || pos.Fee != 0.75 || pos.EntryQuantity != 2 {
		t.Fatalf("加仓合并结果错误：%+v", pos)
	}

	// 3) 部分平仓 0.5 @ 130：未提供 realizedPnL 时按 (130-110)*0.5=10 计算
	if err := pb.ProcessTrade("trader-1", "ex-1", "binance", "BTCUSDT", "LONG", "close_long",
		0.5, 130, 0.1, 0, ts+2000, "ord-close-1"); err != nil {
		t.Fatalf("partial close: %v", err)
	}
	pos, _ = positions.GetOpenPositionBySymbol("trader-1", "BTCUSDT", "LONG")
	if pos == nil {
		t.Fatal("部分平仓后仓位应仍为 OPEN")
	}
	if pos.Quantity != 1.5 || pos.RealizedPnL != 10 || pos.ExitPrice != 130 || pos.Fee != 0.85 {
		t.Fatalf("部分平仓结果错误：%+v", pos)
	}

	// 4) 全部平仓 1.5 @ 140：自动 PnL=(140-110)*1.5=45，累计 55
	// 最终平均平仓价 = (130*0.5 + 140*1.5)/2 = 137.5
	if err := pb.ProcessTrade("trader-1", "ex-1", "binance", "BTCUSDT", "LONG", "close_long",
		1.5, 140, 0.1, 0, ts+3000, "ord-close-2"); err != nil {
		t.Fatalf("full close: %v", err)
	}
	if open, _ := positions.GetOpenPositionBySymbol("trader-1", "BTCUSDT", "LONG"); open != nil {
		t.Fatalf("全部平仓后不应再有 OPEN 仓位：%+v", open)
	}
	var closed TraderPosition
	if err := positions.db.Where("trader_id = ? AND status = ?", "trader-1", "CLOSED").First(&closed).Error; err != nil {
		t.Fatalf("查询已平仓记录: %v", err)
	}
	if closed.Quantity != 2 || closed.ExitPrice != 137.5 || closed.RealizedPnL != 55 ||
		closed.Fee != 0.95 || closed.ExitOrderID != "ord-close-2" || closed.ExitTime != ts+3000 ||
		closed.CloseReason != "sync" {
		t.Fatalf("全部平仓结果错误：%+v", closed)
	}
}

func TestPositionBuilderOverQuantityCloseClamps(t *testing.T) {
	positions, pb := newBuilderFixture(t)
	const ts = int64(1700000000000)

	if err := pb.ProcessTrade("trader-5", "ex-1", "binance", "SOLUSDT", "LONG", "open_long",
		1, 100, 0, 0, ts, "o1"); err != nil {
		t.Fatalf("open: %v", err)
	}
	// 传入平仓量 5 > 持仓 1：按全部平仓处理（仓位数量被截断为持仓量）。
	// 注意：当前实现自动 PnL 仍按传入数量 5 计算（(110-100)*5=50），
	// 本测试锁定该既有行为，修改需评估对历史数据对账的影响。
	if err := pb.ProcessTrade("trader-5", "ex-1", "binance", "SOLUSDT", "LONG", "close_long",
		5, 110, 0, 0, ts+1000, "o2"); err != nil {
		t.Fatalf("close: %v", err)
	}
	var closed TraderPosition
	if err := positions.db.Where("trader_id = ? AND status = ?", "trader-5", "CLOSED").First(&closed).Error; err != nil {
		t.Fatalf("查询已平仓记录: %v", err)
	}
	if closed.Quantity != 1 || closed.ExitPrice != 110 || closed.RealizedPnL != 50 {
		t.Fatalf("超额平仓处理结果错误：%+v", closed)
	}
}

func TestPositionBuilderShortAutoPnL(t *testing.T) {
	positions, pb := newBuilderFixture(t)
	const ts = int64(1700000000000)

	if err := pb.ProcessTrade("trader-2", "ex-1", "binance", "ETHUSDT", "SHORT", "open_short",
		2, 100, 0, 0, ts, "o1"); err != nil {
		t.Fatalf("open short: %v", err)
	}
	if err := pb.ProcessTrade("trader-2", "ex-1", "binance", "ETHUSDT", "SHORT", "close_short",
		2, 90, 0, 0, ts+1000, "o2"); err != nil {
		t.Fatalf("close short: %v", err)
	}
	var closed TraderPosition
	if err := positions.db.Where("trader_id = ? AND status = ?", "trader-2", "CLOSED").First(&closed).Error; err != nil {
		t.Fatalf("查询已平仓记录: %v", err)
	}
	// 做空自动 PnL = (100-90)*2 = 20
	if closed.RealizedPnL != 20 {
		t.Fatalf("做空自动 PnL = %v，期望 20", closed.RealizedPnL)
	}
}

func TestPositionBuilderCloseWithoutOpenPositionIsNoop(t *testing.T) {
	positions, pb := newBuilderFixture(t)
	if err := pb.ProcessTrade("trader-3", "ex-1", "binance", "BTCUSDT", "LONG", "close_long",
		1, 100, 0, 5, 1700000000000, "o1"); err != nil {
		t.Fatalf("无对应持仓的平仓应静默跳过：%v", err)
	}
	var count int64
	positions.db.Model(&TraderPosition{}).Where("trader_id = ?", "trader-3").Count(&count)
	if count != 0 {
		t.Fatalf("不应写入任何仓位记录，实际 %d", count)
	}
}

func TestPositionBuilderIgnoresUnknownAction(t *testing.T) {
	positions, pb := newBuilderFixture(t)
	if err := pb.ProcessTrade("trader-4", "ex-1", "binance", "BTCUSDT", "LONG", "hold",
		1, 100, 0, 0, 1700000000000, "o1"); err != nil {
		t.Fatalf("未知动作应忽略：%v", err)
	}
	var count int64
	positions.db.Model(&TraderPosition{}).Where("trader_id = ?", "trader-4").Count(&count)
	if count != 0 {
		t.Fatalf("未知动作不应写入仓位，实际 %d", count)
	}
}

func TestQuantitiesMatch(t *testing.T) {
	if !quantitiesMatch(1.0, 1.00005) {
		t.Fatal("容差内的数量应视为相等")
	}
	if quantitiesMatch(1.0, 1.001) {
		t.Fatal("超出容差的数量不应视为相等")
	}
}

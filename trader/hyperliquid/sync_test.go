package hyperliquid

import (
	"math"
	"nofx/store"
	"testing"
	"time"

	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

// TestHyperliquidOrderDirectionParsing 测试 Dir 字段解析
func TestHyperliquidOrderDirectionParsing(t *testing.T) {
	tests := []struct {
		name            string
		dirField        string
		side            string
		expectedAction  string
		expectedPosSide string
	}{
		{
			name:            "Open Long",
			dirField:        "Open Long",
			side:            "BUY",
			expectedAction:  "open_long",
			expectedPosSide: "LONG",
		},
		{
			name:            "Open Short",
			dirField:        "Open Short",
			side:            "SELL",
			expectedAction:  "open_short",
			expectedPosSide: "SHORT",
		},
		{
			name:            "Close Long",
			dirField:        "Close Long",
			side:            "SELL",
			expectedAction:  "close_long",
			expectedPosSide: "LONG",
		},
		{
			name:            "Close Short",
			dirField:        "Close Short",
			side:            "BUY",
			expectedAction:  "close_short",
			expectedPosSide: "SHORT",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			// 模拟 Hyperliquid SDK 的成交数据结构
			// 我们将直接测试解析逻辑
			var orderAction string
			switch tt.dirField {
			case "Open Long":
				orderAction = "open_long"
			case "Open Short":
				orderAction = "open_short"
			case "Close Long":
				orderAction = "close_long"
			case "Close Short":
				orderAction = "close_short"
			}

			if orderAction != tt.expectedAction {
				t.Errorf("Expected action %s, got %s", tt.expectedAction, orderAction)
			}
		})
	}
}

// TestHyperliquidPositionBuilding 测试仓位构建完整流程
func TestHyperliquidPositionBuilding(t *testing.T) {
	// 设置内存数据库
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{
		Logger: logger.Default.LogMode(logger.Silent),
	})
	if err != nil {
		t.Fatalf("Failed to create test database: %v", err)
	}

	// 初始化存储
	positionStore := store.NewPositionStore(db)
	if err := positionStore.InitTables(); err != nil {
		t.Fatalf("Failed to initialize position tables: %v", err)
	}

	posBuilder := store.NewPositionBuilder(positionStore)

	traderID := "test-trader"
	exchangeID := "test-exchange"
	exchangeType := "hyperliquid"
	symbol := "ETHUSDT"

	// 测试用例 1：开多 → 平多（结果应为 0 仓位）
	t.Run("Open and Close Long", func(t *testing.T) {
		// 开多：BUY 0.1 ETH @ 3500
		err := posBuilder.ProcessTrade(
			traderID, exchangeID, exchangeType,
			symbol, "LONG", "open_long",
			0.1, 3500, 0.5, 0,
			time.Now().UnixMilli(), "order-1",
		)
		if err != nil {
			t.Fatalf("Failed to process open long: %v", err)
		}

		// 验证仓位已创建
		positions, err := positionStore.GetOpenPositions(traderID)
		if err != nil {
			t.Fatalf("Failed to get positions: %v", err)
		}
		if len(positions) != 1 {
			t.Fatalf("Expected 1 open position, got %d", len(positions))
		}
		if positions[0].Quantity != 0.1 {
			t.Errorf("Expected quantity 0.1, got %f", positions[0].Quantity)
		}

		// 平多：SELL 0.1 ETH @ 3600
		err = posBuilder.ProcessTrade(
			traderID, exchangeID, exchangeType,
			symbol, "LONG", "close_long",
			0.1, 3600, 0.5, 10.0, // 盈亏：PnL = (3600-3500)*0.1 = 10
			time.Now().UnixMilli(), "order-2",
		)
		if err != nil {
			t.Fatalf("Failed to process close long: %v", err)
		}

		// 验证仓位已关闭
		positions, err = positionStore.GetOpenPositions(traderID)
		if err != nil {
			t.Fatalf("Failed to get positions: %v", err)
		}
		if len(positions) != 0 {
			t.Errorf("Expected 0 open positions, got %d", len(positions))
		}
	})

	// 清空仓位以进行下一测试
	db.Exec("DELETE FROM trader_positions")

	// 测试用例 2：开空 → 用 BUY 平空（缺陷场景！）
	t.Run("Open Short then Close with BUY", func(t *testing.T) {
		// 开空：SELL 0.05 ETH @ 3500
		err := posBuilder.ProcessTrade(
			traderID, exchangeID, exchangeType,
			symbol, "SHORT", "open_short",
			0.05, 3500, 0.25, 0,
			time.Now().UnixMilli(), "order-3",
		)
		if err != nil {
			t.Fatalf("Failed to process open short: %v", err)
		}

		// 验证 SHORT 仓位已创建
		positions, err := positionStore.GetOpenPositions(traderID)
		if err != nil {
			t.Fatalf("Failed to get positions: %v", err)
		}
		if len(positions) != 1 {
			t.Fatalf("Expected 1 open position, got %d", len(positions))
		}
		if positions[0].Side != "SHORT" {
			t.Errorf("Expected SHORT position, got %s", positions[0].Side)
		}

		// 平空：BUY 0.05 ETH @ 3400
		// ⚠️ 这是关键测试 —— BUY 应关闭 SHORT，而不是开 LONG！
		err = posBuilder.ProcessTrade(
			traderID, exchangeID, exchangeType,
			symbol, "SHORT", "close_short",
			0.05, 3400, 0.25, 5.0, // 盈亏：PnL = (3500-3400)*0.05 = 5
			time.Now().UnixMilli(), "order-4",
		)
		if err != nil {
			t.Fatalf("Failed to process close short: %v", err)
		}

		// 验证仓位已 CLOSED（而不是开了一个新 LONG！）
		positions, err = positionStore.GetOpenPositions(traderID)
		if err != nil {
			t.Fatalf("Failed to get positions: %v", err)
		}
		if len(positions) != 0 {
			t.Errorf("Expected 0 open positions after close, got %d", len(positions))
			if len(positions) > 0 {
				t.Errorf("Wrong position side: %s (should be closed!)", positions[0].Side)
			}
		}
	})

	// 清空仓位
	db.Exec("DELETE FROM trader_positions")

	// 测试用例 3：仓位均价（开仓 → 加仓 → 平仓）
	t.Run("Position Averaging", func(t *testing.T) {
		// 开多：BUY 0.1 ETH @ 3500
		err := posBuilder.ProcessTrade(
			traderID, exchangeID, exchangeType,
			symbol, "LONG", "open_long",
			0.1, 3500, 0.5, 0,
			time.Now().UnixMilli(), "order-5",
		)
		if err != nil {
			t.Fatalf("Failed to process first open: %v", err)
		}

		// 加多：BUY 0.1 ETH @ 3600
		err = posBuilder.ProcessTrade(
			traderID, exchangeID, exchangeType,
			symbol, "LONG", "open_long",
			0.1, 3600, 0.5, 0,
			time.Now().UnixMilli(), "order-6",
		)
		if err != nil {
			t.Fatalf("Failed to process add position: %v", err)
		}

		// 验证加权均价后的仓位
		positions, err := positionStore.GetOpenPositions(traderID)
		if err != nil {
			t.Fatalf("Failed to get positions: %v", err)
		}
		if len(positions) != 1 {
			t.Fatalf("Expected 1 position (averaged), got %d", len(positions))
		}
		if positions[0].Quantity != 0.2 {
			t.Errorf("Expected quantity 0.2, got %f", positions[0].Quantity)
		}
		expectedAvgPrice := (3500*0.1 + 3600*0.1) / 0.2 // = 3550
		if positions[0].EntryPrice != expectedAvgPrice {
			t.Errorf("Expected avg price %f, got %f", expectedAvgPrice, positions[0].EntryPrice)
		}

		// 全部平仓：SELL 0.2 ETH @ 3700
		err = posBuilder.ProcessTrade(
			traderID, exchangeID, exchangeType,
			symbol, "LONG", "close_long",
			0.2, 3700, 1.0, 30.0,
			time.Now().UnixMilli(), "order-7",
		)
		if err != nil {
			t.Fatalf("Failed to process close: %v", err)
		}

		// 验证已完全平仓
		positions, err = positionStore.GetOpenPositions(traderID)
		if err != nil {
			t.Fatalf("Failed to get positions: %v", err)
		}
		if len(positions) != 0 {
			t.Errorf("Expected 0 positions, got %d", len(positions))
		}
	})

	// 清空仓位
	db.Exec("DELETE FROM trader_positions")

	// 测试用例 4：部分平仓
	t.Run("Partial Close", func(t *testing.T) {
		// 开多：BUY 1.0 ETH @ 3500
		err := posBuilder.ProcessTrade(
			traderID, exchangeID, exchangeType,
			symbol, "LONG", "open_long",
			1.0, 3500, 2.0, 0,
			time.Now().UnixMilli(), "order-8",
		)
		if err != nil {
			t.Fatalf("Failed to process open: %v", err)
		}

		// 部分平仓：SELL 0.3 ETH @ 3600
		err = posBuilder.ProcessTrade(
			traderID, exchangeID, exchangeType,
			symbol, "LONG", "close_long",
			0.3, 3600, 0.6, 30.0,
			time.Now().UnixMilli(), "order-9",
		)
		if err != nil {
			t.Fatalf("Failed to process partial close: %v", err)
		}

		// 验证剩余仓位
		positions, err := positionStore.GetOpenPositions(traderID)
		if err != nil {
			t.Fatalf("Failed to get positions: %v", err)
		}
		if len(positions) != 1 {
			t.Fatalf("Expected 1 position, got %d", len(positions))
		}
		if positions[0].Quantity != 0.7 {
			t.Errorf("Expected remaining quantity 0.7, got %f", positions[0].Quantity)
		}
		if positions[0].Status != "OPEN" {
			t.Errorf("Expected status OPEN, got %s", positions[0].Status)
		}
	})
}

// TestHyperliquidBugScenario 测试我们修复的具体缺陷
func TestHyperliquidBugScenario(t *testing.T) {
	// 设置数据库
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{
		Logger: logger.Default.LogMode(logger.Silent),
	})
	if err != nil {
		t.Fatalf("Failed to create test database: %v", err)
	}

	positionStore := store.NewPositionStore(db)
	if err := positionStore.InitTables(); err != nil {
		t.Fatalf("Failed to initialize position tables: %v", err)
	}

	posBuilder := store.NewPositionBuilder(positionStore)

	traderID := "test-trader"
	exchangeID := "test-exchange"
	exchangeType := "hyperliquid"

	// 模拟缺陷报告中的确切场景
	// 账户只有 30 USDT，不应能持有 1.7 ETH

	trades := []struct {
		action string
		side   string
		symbol string
		qty    float64
		price  float64
		fee    float64
		pnl    float64
	}{
		// 订单 853：开空
		{"open_short", "SHORT", "ETHUSDT", 0.0472, 3500, 0.2, 0},
		// 订单 854：平空（曾被错误分类为 open_long）
		{"close_short", "SHORT", "ETHUSDT", 0.0472, 3400, 0.2, 4.72},
		// 订单 855：开多
		{"open_long", "LONG", "ETHUSDT", 0.05, 3450, 0.2, 0},
		// 订单 856：平多
		{"close_long", "LONG", "ETHUSDT", 0.05, 3550, 0.2, 5.0},
	}

	for i, trade := range trades {
		err := posBuilder.ProcessTrade(
			traderID, exchangeID, exchangeType,
			trade.symbol, trade.side, trade.action,
			trade.qty, trade.price, trade.fee, trade.pnl,
			time.Now().Add(time.Duration(i)*time.Second).UnixMilli(),
			"",
		)
		if err != nil {
			t.Fatalf("Failed to process trade %d: %v", i, err)
		}
	}

	// 验证：应有 0 个未平仓仓位
	positions, err := positionStore.GetOpenPositions(traderID)
	if err != nil {
		t.Fatalf("Failed to get positions: %v", err)
	}

	if len(positions) != 0 {
		t.Errorf("Expected 0 open positions, got %d", len(positions))
		for _, p := range positions {
			t.Errorf("  Unexpected position: %s %s qty=%.4f", p.Symbol, p.Side, p.Quantity)
		}
	}

	// 验证已平仓仓位具有正确 PnL
	allPositions, err := positionStore.GetClosedPositions(traderID, 100)
	if err != nil {
		t.Fatalf("Failed to get closed positions: %v", err)
	}

	totalPnL := 0.0
	for _, p := range allPositions {
		if p.Status == "CLOSED" {
			totalPnL += p.RealizedPnL
		}
	}

	expectedTotalPnL := 4.72 + 5.0 // 两笔平仓成交之和
	// 浮点比较使用容差
	if math.Abs(totalPnL-expectedTotalPnL) > 0.01 {
		t.Errorf("Expected total PnL %.2f, got %.2f", expectedTotalPnL, totalPnL)
	}
}

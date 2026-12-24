package trader

import (
	"nofx/store"
	"testing"
	"time"

	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

// TestScenario 表示待测试的交易场景
type TestScenario struct {
	Name        string
	Trades      []TestTrade
	ExpectedPos []ExpectedPosition
}

// TestTrade 表示测试场景中的单笔成交
type TestTrade struct {
	Action      string // open_long、close_short 等
	Side        string // LONG 或 SHORT
	Symbol      string
	Quantity    float64
	Price       float64
	Fee         float64
	RealizedPnL float64
}

// ExpectedPosition 表示预期仓位状态
type ExpectedPosition struct {
	Symbol   string
	Side     string
	Quantity float64
	Status   string // OPEN 或 CLOSED
}

// 所有交易所都应通过的标准测试场景
func getStandardTestScenarios() []TestScenario {
	return []TestScenario{
		{
			Name: "Simple Open and Close Long",
			Trades: []TestTrade{
				{Action: "open_long", Side: "LONG", Symbol: "ETHUSDT", Quantity: 0.1, Price: 3500, Fee: 0.5, RealizedPnL: 0},
				{Action: "close_long", Side: "LONG", Symbol: "ETHUSDT", Quantity: 0.1, Price: 3600, Fee: 0.5, RealizedPnL: 10},
			},
			ExpectedPos: []ExpectedPosition{}, // 应完全平仓
		},
		{
			Name: "Simple Open and Close Short",
			Trades: []TestTrade{
				{Action: "open_short", Side: "SHORT", Symbol: "ETHUSDT", Quantity: 0.1, Price: 3500, Fee: 0.5, RealizedPnL: 0},
				{Action: "close_short", Side: "SHORT", Symbol: "ETHUSDT", Quantity: 0.1, Price: 3400, Fee: 0.5, RealizedPnL: 10},
			},
			ExpectedPos: []ExpectedPosition{},
		},
		{
			Name: "Position Averaging",
			Trades: []TestTrade{
				{Action: "open_long", Side: "LONG", Symbol: "BTCUSDT", Quantity: 0.01, Price: 50000, Fee: 1.0, RealizedPnL: 0},
				{Action: "open_long", Side: "LONG", Symbol: "BTCUSDT", Quantity: 0.01, Price: 51000, Fee: 1.0, RealizedPnL: 0},
				{Action: "close_long", Side: "LONG", Symbol: "BTCUSDT", Quantity: 0.02, Price: 52000, Fee: 2.0, RealizedPnL: 30},
			},
			ExpectedPos: []ExpectedPosition{},
		},
		{
			Name: "Partial Close",
			Trades: []TestTrade{
				{Action: "open_long", Side: "LONG", Symbol: "SOLUSDT", Quantity: 10, Price: 100, Fee: 2.0, RealizedPnL: 0},
				{Action: "close_long", Side: "LONG", Symbol: "SOLUSDT", Quantity: 3, Price: 105, Fee: 0.6, RealizedPnL: 15},
			},
			ExpectedPos: []ExpectedPosition{
				{Symbol: "SOLUSDT", Side: "LONG", Quantity: 7, Status: "OPEN"},
			},
		},
		{
			Name: "Multiple Symbols",
			Trades: []TestTrade{
				{Action: "open_long", Side: "LONG", Symbol: "ETHUSDT", Quantity: 0.1, Price: 3500, Fee: 0.5, RealizedPnL: 0},
				{Action: "open_short", Side: "SHORT", Symbol: "BTCUSDT", Quantity: 0.01, Price: 50000, Fee: 1.0, RealizedPnL: 0},
				{Action: "close_long", Side: "LONG", Symbol: "ETHUSDT", Quantity: 0.1, Price: 3600, Fee: 0.5, RealizedPnL: 10},
			},
			ExpectedPos: []ExpectedPosition{
				{Symbol: "BTCUSDT", Side: "SHORT", Quantity: 0.01, Status: "OPEN"},
			},
		},
		{
			Name: "Bug Scenario - Short then BUY to Close",
			Trades: []TestTrade{
				// 测试我们修复的那个具体缺陷
				{Action: "open_short", Side: "SHORT", Symbol: "ETHUSDT", Quantity: 0.0472, Price: 3500, Fee: 0.2, RealizedPnL: 0},
				{Action: "close_short", Side: "SHORT", Symbol: "ETHUSDT", Quantity: 0.0472, Price: 3400, Fee: 0.2, RealizedPnL: 4.72},
			},
			ExpectedPos: []ExpectedPosition{}, // 必须完全平仓！
		},
		{
			Name: "Multiple Opens and Closes",
			Trades: []TestTrade{
				{Action: "open_long", Side: "LONG", Symbol: "ETHUSDT", Quantity: 0.1, Price: 3500, Fee: 0.5, RealizedPnL: 0},
				{Action: "close_long", Side: "LONG", Symbol: "ETHUSDT", Quantity: 0.1, Price: 3600, Fee: 0.5, RealizedPnL: 10},
				{Action: "open_short", Side: "SHORT", Symbol: "ETHUSDT", Quantity: 0.05, Price: 3600, Fee: 0.3, RealizedPnL: 0},
				{Action: "close_short", Side: "SHORT", Symbol: "ETHUSDT", Quantity: 0.05, Price: 3500, Fee: 0.3, RealizedPnL: 5},
				{Action: "open_long", Side: "LONG", Symbol: "ETHUSDT", Quantity: 0.2, Price: 3550, Fee: 1.0, RealizedPnL: 0},
			},
			ExpectedPos: []ExpectedPosition{
				{Symbol: "ETHUSDT", Side: "LONG", Quantity: 0.2, Status: "OPEN"},
			},
		},
	}
}

// runStandardTests 运行所有标准测试场景
func runStandardTests(t *testing.T, exchangeName string) {
	scenarios := getStandardTestScenarios()

	for _, scenario := range scenarios {
		t.Run(scenario.Name, func(t *testing.T) {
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
			exchangeID := "test-exchange-" + exchangeName
			exchangeType := exchangeName

			// 处理所有成交
			for i, trade := range scenario.Trades {
				err := posBuilder.ProcessTrade(
					traderID, exchangeID, exchangeType,
					trade.Symbol, trade.Side, trade.Action,
					trade.Quantity, trade.Price, trade.Fee, trade.RealizedPnL,
					time.Now().Add(time.Duration(i)*time.Second).UnixMilli(),
					"",
				)
				if err != nil {
					t.Fatalf("Failed to process trade %d (%s): %v", i, trade.Action, err)
				}
			}

			// 验证预期仓位
			positions, err := positionStore.GetOpenPositions(traderID)
			if err != nil {
				t.Fatalf("Failed to get positions: %v", err)
			}

			if len(positions) != len(scenario.ExpectedPos) {
				t.Errorf("Expected %d open positions, got %d", len(scenario.ExpectedPos), len(positions))
				for _, p := range positions {
					t.Errorf("  Got: %s %s qty=%.4f status=%s", p.Symbol, p.Side, p.Quantity, p.Status)
				}
				return
			}

			// 验证每个预期仓位
			for _, expected := range scenario.ExpectedPos {
				found := false
				for _, actual := range positions {
					if actual.Symbol == expected.Symbol && actual.Side == expected.Side {
						found = true
						if actual.Quantity != expected.Quantity {
							t.Errorf("Position %s %s: expected qty %.4f, got %.4f",
								expected.Symbol, expected.Side, expected.Quantity, actual.Quantity)
						}
						if actual.Status != expected.Status {
							t.Errorf("Position %s %s: expected status %s, got %s",
								expected.Symbol, expected.Side, expected.Status, actual.Status)
						}
						break
					}
				}
				if !found {
					t.Errorf("Expected position not found: %s %s", expected.Symbol, expected.Side)
				}
			}
		})
	}
}

// TestAllExchangesStandardScenarios 为所有交易所运行标准场景
func TestAllExchangesStandardScenarios(t *testing.T) {
	exchanges := []string{"hyperliquid", "binance", "bybit", "okx", "bitget", "aster", "lighter"}

	for _, exchange := range exchanges {
		t.Run(exchange, func(t *testing.T) {
			runStandardTests(t, exchange)
		})
	}
}

// TestPositionAccumulationBug 测试仓位不会错误累积
func TestPositionAccumulationBug(t *testing.T) {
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

	// 模拟许多应相互抵消的成交
	// 测试我们不会错误累积仓位
	for i := range 10 {
		// 开多
		err := posBuilder.ProcessTrade(
			traderID, exchangeID, exchangeType,
			"ETHUSDT", "LONG", "open_long",
			0.1, 3500+float64(i*10), 0.5, 0,
			time.Now().Add(time.Duration(i*2)*time.Second).UnixMilli(),
			"",
		)
		if err != nil {
			t.Fatalf("Failed to open long %d: %v", i, err)
		}

		// 平多
		err = posBuilder.ProcessTrade(
			traderID, exchangeID, exchangeType,
			"ETHUSDT", "LONG", "close_long",
			0.1, 3600+float64(i*10), 0.5, 10,
			time.Now().Add(time.Duration(i*2+1)*time.Second).UnixMilli(),
			"",
		)
		if err != nil {
			t.Fatalf("Failed to close long %d: %v", i, err)
		}
	}

	// 应有 0 个未平仓仓位
	positions, err := positionStore.GetOpenPositions(traderID)
	if err != nil {
		t.Fatalf("Failed to get positions: %v", err)
	}

	if len(positions) != 0 {
		t.Errorf("Expected 0 positions after 10 open/close cycles, got %d", len(positions))
		for _, p := range positions {
			t.Errorf("  Unexpected: %s %s qty=%.4f", p.Symbol, p.Side, p.Quantity)
		}
	}

	// 应有 10 个正 PnL 的已平仓仓位
	allPositions, err := positionStore.GetClosedPositions(traderID, 100)
	if err != nil {
		t.Fatalf("Failed to get closed positions: %v", err)
	}

	closedCount := 0
	totalPnL := 0.0
	for _, p := range allPositions {
		if p.Status == "CLOSED" {
			closedCount++
			totalPnL += p.RealizedPnL
		}
	}

	if closedCount != 10 {
		t.Errorf("Expected 10 closed positions, got %d", closedCount)
	}

	if totalPnL <= 0 {
		t.Errorf("Expected positive total PnL, got %.2f", totalPnL)
	}
}

// TestQuantityPrecision 测试数量精度问题处理
func TestQuantityPrecision(t *testing.T) {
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
	exchangeType := "test"

	// 开仓
	err = posBuilder.ProcessTrade(
		traderID, exchangeID, exchangeType,
		"BTCUSDT", "LONG", "open_long",
		0.01, 50000, 1.0, 0,
		time.Now().UnixMilli(),
		"",
	)
	if err != nil {
		t.Fatalf("Failed to open: %v", err)
	}

	// 以因精度略有不同的数量平仓（0.00999999 对比 0.01）
	// 仍应在容差内完全平仓
	err = posBuilder.ProcessTrade(
		traderID, exchangeID, exchangeType,
		"BTCUSDT", "LONG", "close_long",
		0.00999999, 51000, 1.0, 10,
		time.Now().Add(time.Second).UnixMilli(),
		"",
	)
	if err != nil {
		t.Fatalf("Failed to close: %v", err)
	}

	// 应有 0 个未平仓仓位（在容差内）
	positions, err := positionStore.GetOpenPositions(traderID)
	if err != nil {
		t.Fatalf("Failed to get positions: %v", err)
	}

	if len(positions) != 0 {
		t.Errorf("Expected 0 positions (precision tolerance), got %d", len(positions))
	}
}

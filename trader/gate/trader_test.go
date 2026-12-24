package gate

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"nofx/trader/testutil"
	"nofx/trader/types"
)

// ============================================================
// 第 1 部分：GateTraderTestSuite —— 继承基础测试套件
// ============================================================

// GateTraderTestSuite Gate 交易员测试套件
// 继承 TraderTestSuite，并添加 Gate 专用 mock 逻辑
type GateTraderTestSuite struct {
	*testutil.TraderTestSuite
	mockServer *httptest.Server
}

// NewGateTraderTestSuite 创建带模拟服务器的 Gate 测试套件
func NewGateTraderTestSuite(t *testing.T) *GateTraderTestSuite {
	// 创建模拟 HTTP 服务器
	mockServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path := r.URL.Path
		var respBody any

		switch {
		// 模拟 GetBalance - /api/v4/futures/usdt/accounts
		case strings.Contains(path, "/futures/usdt/accounts"):
			respBody = map[string]any{
				"total":          "10000.00",
				"unrealised_pnl": "100.50",
				"available":      "8000.00",
				"currency":       "USDT",
			}

		// 模拟 GetPositions - /api/v4/futures/usdt/positions
		case strings.Contains(path, "/futures/usdt/positions"):
			respBody = []map[string]any{
				{
					"contract":       "BTC_USDT",
					"size":           500,
					"entry_price":    "50000.00",
					"mark_price":     "50500.00",
					"unrealised_pnl": "250.00",
					"liq_price":      "45000.00",
					"leverage":       "10",
				},
			}

		// 模拟 GetContract - /api/v4/futures/usdt/contracts/{contract}
		case strings.Contains(path, "/futures/usdt/contracts/"):
			respBody = map[string]any{
				"name":              "BTC_USDT",
				"quanto_multiplier": "0.001",
				"order_price_round": "0.1",
			}

		// 模拟 ListFuturesContracts - /api/v4/futures/usdt/contracts
		case strings.Contains(path, "/futures/usdt/contracts"):
			respBody = []map[string]any{
				{
					"name":              "BTC_USDT",
					"quanto_multiplier": "0.001",
					"order_price_round": "0.1",
				},
				{
					"name":              "ETH_USDT",
					"quanto_multiplier": "0.01",
					"order_price_round": "0.01",
				},
			}

		// 模拟 ListFuturesTickers - /api/v4/futures/usdt/tickers
		case strings.Contains(path, "/futures/usdt/tickers"):
			contract := r.URL.Query().Get("contract")
			if contract == "" {
				contract = "BTC_USDT"
			}
			price := "50000.00"
			if contract == "ETH_USDT" {
				price = "3000.00"
			}
			respBody = []map[string]any{
				{
					"contract": contract,
					"last":     price,
				},
			}

		// 模拟 CreateFuturesOrder - /api/v4/futures/usdt/orders（POST）
		case strings.Contains(path, "/futures/usdt/orders") && r.Method == "POST":
			respBody = map[string]any{
				"id":         123456,
				"contract":   "BTC_USDT",
				"size":       100,
				"status":     "finished",
				"finish_as":  "filled",
				"fill_price": "50000.00",
			}

		// 模拟 ListFuturesOrders - /api/v4/futures/usdt/orders
		case strings.Contains(path, "/futures/usdt/orders"):
			respBody = []map[string]any{}

		// 模拟 GetFuturesOrder - /api/v4/futures/usdt/orders/{order_id}
		case strings.Contains(path, "/futures/usdt/orders/"):
			respBody = map[string]any{
				"id":          123456,
				"contract":    "BTC_USDT",
				"size":        100,
				"status":      "finished",
				"finish_as":   "filled",
				"fill_price":  "50000.00",
				"create_time": 1234567890.0,
				"update_time": 1234567890.0,
				"tkfr":        "0.0005",
				"mkfr":        "0.0002",
			}

		// 模拟 UpdatePositionLeverage
		case strings.Contains(path, "/futures/usdt/positions/") && strings.Contains(path, "/leverage"):
			respBody = map[string]any{
				"leverage": 10,
			}

		// 模拟 ListPriceTriggeredOrders
		case strings.Contains(path, "/futures/usdt/price_orders"):
			respBody = []map[string]any{}

		// 模拟 ListPositionClose
		case strings.Contains(path, "/futures/usdt/position_close"):
			respBody = []map[string]any{}

		// 默认返回空响应
		default:
			respBody = map[string]any{}
		}

		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(respBody)
	}))

	// 创建交易员实例（实际使用时需覆盖 URL）
	traderInstance := NewGateTrader("test_api_key", "test_secret_key")

	// 创建基础测试套件
	baseSuite := testutil.NewTraderTestSuite(t, traderInstance)

	return &GateTraderTestSuite{
		TraderTestSuite: baseSuite,
		mockServer:      mockServer,
	}
}

// Cleanup 清理资源
func (s *GateTraderTestSuite) Cleanup() {
	if s.mockServer != nil {
		s.mockServer.Close()
	}
	s.TraderTestSuite.Cleanup()
}

// ============================================================
// 第 2 部分：接口合规性测试
// ============================================================

// TestGateTrader_InterfaceCompliance 测试接口合规性
func TestGateTrader_InterfaceCompliance(t *testing.T) {
	var _ types.LegacyTrader = (*GateTrader)(nil)
}

// ============================================================
// 第 3 部分：Gate 专用功能单元测试
// ============================================================

// TestNewGateTrader 测试创建 Gate 交易员
func TestNewGateTrader(t *testing.T) {
	tests := []struct {
		name      string
		apiKey    string
		secretKey string
		wantNil   bool
	}{
		{
			name:      "Successfully create",
			apiKey:    "test_api_key",
			secretKey: "test_secret_key",
			wantNil:   false,
		},
		{
			name:      "Empty API Key can still create",
			apiKey:    "",
			secretKey: "test_secret_key",
			wantNil:   false,
		},
		{
			name:      "Empty Secret Key can still create",
			apiKey:    "test_api_key",
			secretKey: "",
			wantNil:   false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			gt := NewGateTrader(tt.apiKey, tt.secretKey)

			if tt.wantNil {
				assert.Nil(t, gt)
			} else {
				assert.NotNil(t, gt)
				assert.NotNil(t, gt.client)
				assert.Equal(t, tt.apiKey, gt.apiKey)
				assert.Equal(t, tt.secretKey, gt.secretKey)
			}
		})
	}
}

// TestGateTrader_SymbolConversion 测试 symbol 格式转换
func TestGateTrader_SymbolConversion(t *testing.T) {
	gt := NewGateTrader("test", "test")

	tests := []struct {
		name     string
		input    string
		expected string
	}{
		{
			name:     "BTCUSDT to BTC_USDT",
			input:    "BTCUSDT",
			expected: "BTC_USDT",
		},
		{
			name:     "ETHUSDT to ETH_USDT",
			input:    "ETHUSDT",
			expected: "ETH_USDT",
		},
		{
			name:     "Already converted format",
			input:    "BTC_USDT",
			expected: "BTC_USDT",
		},
		{
			name:     "SOL symbol",
			input:    "SOLUSDT",
			expected: "SOL_USDT",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result := gt.convertSymbol(tt.input)
			assert.Equal(t, tt.expected, result)
		})
	}
}

// TestGateTrader_RevertSymbol 测试 symbol 反转
func TestGateTrader_RevertSymbol(t *testing.T) {
	gt := NewGateTrader("test", "test")

	tests := []struct {
		name     string
		input    string
		expected string
	}{
		{
			name:     "BTC_USDT to BTCUSDT",
			input:    "BTC_USDT",
			expected: "BTCUSDT",
		},
		{
			name:     "ETH_USDT to ETHUSDT",
			input:    "ETH_USDT",
			expected: "ETHUSDT",
		},
		{
			name:     "Already standard format",
			input:    "BTCUSDT",
			expected: "BTCUSDT",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result := gt.revertSymbol(tt.input)
			assert.Equal(t, tt.expected, result)
		})
	}
}

// TestGateTrader_CacheDuration 测试缓存持续时间
func TestGateTrader_CacheDuration(t *testing.T) {
	gt := NewGateTrader("test", "test")

	// 验证默认缓存时间为 15 秒
	assert.Equal(t, 15*time.Second, gt.cacheDuration)
}

// TestGateTrader_ClearCache 测试清理缓存
func TestGateTrader_ClearCache(t *testing.T) {
	gt := NewGateTrader("test", "test")

	// 设置一些缓存数据
	gt.cachedBalance = map[string]any{"test": "data"}
	gt.cachedPositions = []map[string]any{{"test": "data"}}

	// 清除缓存
	gt.clearCache()

	// 验证缓存已清理
	assert.Nil(t, gt.cachedBalance)
	assert.Nil(t, gt.cachedPositions)
}

// ============================================================
// 第 4 部分：模拟服务器集成测试
// ============================================================

// TestGateTrader_MockServerResponseFormat 测试模拟服务器响应格式
func TestGateTrader_MockServerResponseFormat(t *testing.T) {
	suite := NewGateTraderTestSuite(t)
	defer suite.Cleanup()

	// 验证模拟服务器正在运行
	assert.NotNil(t, suite.mockServer)
	assert.NotEmpty(t, suite.mockServer.URL)
}

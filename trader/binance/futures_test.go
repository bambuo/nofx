package binance

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/adshao/go-binance/v2/futures"
	"github.com/stretchr/testify/assert"
	"nofx/trader/testutil"
	"nofx/trader/types"
)

// ============================================================
// 1. BinanceFuturesTestSuite —— 继承基础测试套件
// ============================================================

// BinanceFuturesTestSuite Binance Futures 交易员测试套件
// 继承 TraderTestSuite，并添加 Binance Futures 专用 mock 逻辑
type BinanceFuturesTestSuite struct {
	*testutil.TraderTestSuite // 嵌入基础测试套件
	mockServer                *httptest.Server
	cancelAllCalls            *atomic.Int32
}

// NewBinanceFuturesTestSuite 创建 Binance Futures 测试套件
func NewBinanceFuturesTestSuite(t *testing.T) *BinanceFuturesTestSuite {
	cancelAllCalls := &atomic.Int32{}
	// 创建模拟 HTTP 服务器
	mockServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "DELETE" && r.URL.Path == "/fapi/v1/allOpenOrders" {
			cancelAllCalls.Add(1)
		}
		// 根据 URL 路径返回不同模拟响应
		path := r.URL.Path

		var respBody any

		switch {
		// 模拟 GetBalance - /fapi/v2/balance
		case path == "/fapi/v2/balance":
			respBody = []map[string]any{
				{
					"accountAlias":       "test",
					"asset":              "USDT",
					"balance":            "10000.00",
					"crossWalletBalance": "10000.00",
					"crossUnPnl":         "100.50",
					"availableBalance":   "8000.00",
					"maxWithdrawAmount":  "8000.00",
				},
			}

		// 模拟 GetAccount - /fapi/v2/account
		case path == "/fapi/v2/account":
			respBody = map[string]any{
				"totalWalletBalance":    "10000.00",
				"availableBalance":      "8000.00",
				"totalUnrealizedProfit": "100.50",
				"assets": []map[string]any{
					{
						"asset":                  "USDT",
						"walletBalance":          "10000.00",
						"unrealizedProfit":       "100.50",
						"marginBalance":          "10100.50",
						"maintMargin":            "200.00",
						"initialMargin":          "2000.00",
						"positionInitialMargin":  "2000.00",
						"openOrderInitialMargin": "0.00",
						"crossWalletBalance":     "10000.00",
						"crossUnPnl":             "100.50",
						"availableBalance":       "8000.00",
						"maxWithdrawAmount":      "8000.00",
					},
				},
			}

		// 模拟 GetPositions - /fapi/v2/positionRisk
		case path == "/fapi/v2/positionRisk":
			respBody = []map[string]any{
				{
					"symbol":           "BTCUSDT",
					"positionAmt":      "0.5",
					"entryPrice":       "50000.00",
					"markPrice":        "50500.00",
					"unRealizedProfit": "250.00",
					"liquidationPrice": "45000.00",
					"leverage":         "10",
					"positionSide":     "LONG",
				},
			}

		// 模拟 GetMarketPrice - /fapi/v1/ticker/price 和 /fapi/v2/ticker/price
		case path == "/fapi/v1/ticker/price" || path == "/fapi/v2/ticker/price":
			symbol := r.URL.Query().Get("symbol")
			if symbol == "" {
				// 返回所有价格
				respBody = []map[string]any{
					{"Symbol": "BTCUSDT", "Price": "50000.00", "Time": 1234567890},
					{"Symbol": "ETHUSDT", "Price": "3000.00", "Time": 1234567890},
				}
			} else if symbol == "INVALIDUSDT" {
				// 返回错误
				w.WriteHeader(http.StatusBadRequest)
				json.NewEncoder(w).Encode(map[string]any{
					"code": -1121,
					"msg":  "Invalid symbol.",
				})
				return
			} else {
				// 返回单个价格（注意：即使带 symbol 参数也返回数组）
				price := "50000.00"
				if symbol == "ETHUSDT" {
					price = "3000.00"
				}
				respBody = []map[string]any{
					{
						"Symbol": symbol,
						"Price":  price,
						"Time":   1234567890,
					},
				}
			}

		// 模拟 ExchangeInfo - /fapi/v1/exchangeInfo
		case path == "/fapi/v1/exchangeInfo":
			respBody = map[string]any{
				"symbols": []map[string]any{
					{
						"symbol":             "BTCUSDT",
						"status":             "TRADING",
						"baseAsset":          "BTC",
						"quoteAsset":         "USDT",
						"pricePrecision":     2,
						"quantityPrecision":  3,
						"baseAssetPrecision": 8,
						"quotePrecision":     8,
						"filters": []map[string]any{
							{
								"filterType": "PRICE_FILTER",
								"minPrice":   "0.01",
								"maxPrice":   "1000000",
								"tickSize":   "0.01",
							},
							{
								"filterType": "LOT_SIZE",
								"minQty":     "0.001",
								"maxQty":     "10000",
								"stepSize":   "0.001",
							},
						},
					},
					{
						"symbol":             "ETHUSDT",
						"status":             "TRADING",
						"baseAsset":          "ETH",
						"quoteAsset":         "USDT",
						"pricePrecision":     2,
						"quantityPrecision":  3,
						"baseAssetPrecision": 8,
						"quotePrecision":     8,
						"filters": []map[string]any{
							{
								"filterType": "PRICE_FILTER",
								"minPrice":   "0.01",
								"maxPrice":   "100000",
								"tickSize":   "0.01",
							},
							{
								"filterType": "LOT_SIZE",
								"minQty":     "0.001",
								"maxQty":     "10000",
								"stepSize":   "0.001",
							},
						},
					},
				},
			}

		// 模拟 CreateOrder - /fapi/v1/order（POST）
		case path == "/fapi/v1/order" && r.Method == "POST":
			symbol := r.FormValue("symbol")
			if symbol == "" {
				symbol = "BTCUSDT"
			}
			respBody = map[string]any{
				"orderId":       123456,
				"symbol":        symbol,
				"status":        "FILLED",
				"clientOrderId": r.FormValue("newClientOrderId"),
				"price":         r.FormValue("price"),
				"avgPrice":      r.FormValue("price"),
				"origQty":       r.FormValue("quantity"),
				"executedQty":   r.FormValue("quantity"),
				"cumQty":        r.FormValue("quantity"),
				"cumQuote":      "1000.00",
				"timeInForce":   r.FormValue("timeInForce"),
				"type":          r.FormValue("type"),
				"reduceOnly":    r.FormValue("reduceOnly") == "true",
				"side":          r.FormValue("side"),
				"positionSide":  r.FormValue("positionSide"),
				"stopPrice":     r.FormValue("stopPrice"),
				"workingType":   r.FormValue("workingType"),
			}

		// 模拟 CancelOrder - /fapi/v1/order（DELETE）
		case path == "/fapi/v1/order" && r.Method == "DELETE":
			respBody = map[string]any{
				"orderId": 123456,
				"symbol":  r.URL.Query().Get("symbol"),
				"status":  "CANCELED",
			}

		// 模拟 ListOpenOrders - /fapi/v1/openOrders
		case path == "/fapi/v1/openOrders":
			respBody = []map[string]any{}

		// 模拟 CancelAllOrders - /fapi/v1/allOpenOrders（DELETE）
		case path == "/fapi/v1/allOpenOrders" && r.Method == "DELETE":
			respBody = map[string]any{
				"code": 200,
				"msg":  "The operation of cancel all open order is done.",
			}

		// 模拟 SetLeverage - /fapi/v1/leverage
		case path == "/fapi/v1/leverage":
			// 将字符串转换为整数
			leverageStr := r.FormValue("leverage")
			leverage := 10 // 默认值
			if leverageStr != "" {
				// 注意：这里直接返回整数，而非字符串
				fmt.Sscanf(leverageStr, "%d", &leverage)
			}
			respBody = map[string]any{
				"leverage":         leverage,
				"maxNotionalValue": "1000000",
				"symbol":           r.FormValue("symbol"),
			}

		// 模拟 SetMarginType - /fapi/v1/marginType
		case path == "/fapi/v1/marginType":
			respBody = map[string]any{
				"code": 200,
				"msg":  "success",
			}

		// 模拟 ChangePositionMode - /fapi/v1/positionSide/dual
		case path == "/fapi/v1/positionSide/dual":
			respBody = map[string]any{
				"code": 200,
				"msg":  "success",
			}

		// 模拟 ServerTime - /fapi/v1/time
		case path == "/fapi/v1/time":
			respBody = map[string]any{
				"serverTime": 1234567890000,
			}

		// 默认返回空响应
		default:
			respBody = map[string]any{}
		}

		// 序列化响应
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(respBody)
	}))

	// 创建 futures.Client 并配置使用模拟服务器
	client := futures.NewClient("test_api_key", "test_secret_key")
	client.BaseURL = mockServer.URL
	client.HTTPClient = mockServer.Client()

	// 创建 FuturesTrader
	traderInstance := &FuturesTrader{
		client:        client,
		cacheDuration: 0, // 测试时禁用缓存
	}

	// 创建基础测试套件
	baseSuite := testutil.NewTraderTestSuite(t, traderInstance)

	return &BinanceFuturesTestSuite{
		TraderTestSuite: baseSuite,
		mockServer:      mockServer,
		cancelAllCalls:  cancelAllCalls,
	}
}

// Cleanup 清理资源
func (s *BinanceFuturesTestSuite) Cleanup() {
	if s.mockServer != nil {
		s.mockServer.Close()
	}
	s.TraderTestSuite.Cleanup()
}

// ============================================================
// 2. 使用 BinanceFuturesTestSuite 运行通用测试
// ============================================================

// TestFuturesTrader_InterfaceCompliance 测试接口合规性
func TestFuturesTrader_InterfaceCompliance(t *testing.T) {
	var _ types.LegacyTrader = (*FuturesTrader)(nil)
}

// TestFuturesTrader_CommonInterface 使用测试套件运行所有通用接口测试
func TestFuturesTrader_CommonInterface(t *testing.T) {
	// 创建测试套件
	suite := NewBinanceFuturesTestSuite(t)
	defer suite.Cleanup()

	// 运行所有通用接口测试
	suite.RunAllTests()
}

// ============================================================
// 3. Binance Futures 专用单元测试
// ============================================================

// TestNewFuturesTrader 测试创建 Binance Futures 交易员
func TestNewFuturesTrader(t *testing.T) {
	// 创建模拟 HTTP 服务器
	mockServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path := r.URL.Path

		var respBody any

		switch path {
		case "/fapi/v1/time":
			respBody = map[string]any{
				"serverTime": 1234567890000,
			}
		case "/fapi/v1/positionSide/dual":
			respBody = map[string]any{
				"code": 200,
				"msg":  "success",
			}
		default:
			respBody = map[string]any{}
		}

		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(respBody)
	}))
	defer mockServer.Close()

	// 测试成功创建
	t1 := NewFuturesTrader("test_api_key", "test_secret_key", "test_user")

	// 修改客户端使用模拟服务器
	t1.client.BaseURL = mockServer.URL
	t1.client.HTTPClient = mockServer.Client()

	assert.NotNil(t, t1)
	assert.NotNil(t, t1.client)
	assert.Equal(t, 15*time.Second, t1.cacheDuration)
}

// TestCalculatePositionSize 测试仓位规模计算
func TestCalculatePositionSize(t *testing.T) {
	ft := &FuturesTrader{}

	tests := []struct {
		name         string
		balance      float64
		riskPercent  float64
		price        float64
		leverage     int
		wantQuantity float64
	}{
		{
			name:         "normal calculation",
			balance:      10000,
			riskPercent:  2,
			price:        50000,
			leverage:     10,
			wantQuantity: 0.04, // (10000 * 0.02 * 10) / 50000 = 0.04
		},
		{
			name:         "high leverage",
			balance:      10000,
			riskPercent:  1,
			price:        3000,
			leverage:     20,
			wantQuantity: 0.6667, // (10000 * 0.01 * 20) / 3000 = 0.6667
		},
		{
			name:         "low risk",
			balance:      5000,
			riskPercent:  0.5,
			price:        50000,
			leverage:     5,
			wantQuantity: 0.0025, // (5000 * 0.005 * 5) / 50000 = 0.0025
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			quantity := ft.CalculatePositionSize(tt.balance, tt.riskPercent, tt.price, tt.leverage)
			assert.InDelta(t, tt.wantQuantity, quantity, 0.0001, "calculated position size is incorrect")
		})
	}
}

// TestGetBrOrderID 测试订单 ID 生成
func TestGetBrOrderID(t *testing.T) {
	// 测试 3 次，确保每次生成的 ID 唯一
	ids := make(map[string]bool)
	for range 3 {
		id := getBrOrderID()

		// 检查格式
		assert.True(t, strings.HasPrefix(id, "x-KzrpZaP9"), "order ID should start with x-KzrpZaP9")

		// 检查长度（应 <= 32）
		assert.LessOrEqual(t, len(id), 32, "order ID length should not exceed 32 characters")

		// 检查唯一性
		assert.False(t, ids[id], "order ID should be unique")
		ids[id] = true
	}
}

func TestBinanceCloseKeepsOtherOrdersAndReportsFill(t *testing.T) {
	suite := NewBinanceFuturesTestSuite(t)
	defer suite.Cleanup()
	suite.cancelAllCalls.Store(0)
	result, err := suite.Trader.CloseLong("BTCUSDT", 0.1)
	if err != nil {
		t.Fatalf("CloseLong failed: %v", err)
	}
	if got := suite.cancelAllCalls.Load(); got != 0 {
		t.Fatalf("close issued %d cancel-all requests; remaining protection must stay live", got)
	}
	if result["executedQty"] != 0.1 {
		t.Fatalf("close did not preserve execution report: %#v", result)
	}
}

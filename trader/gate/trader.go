package gate

import (
	"context"
	"net/http"
	tradingdomain "nofx/domain/trading"
	"strings"
	"sync"
	"time"

	"github.com/gateio/gateapi-go/v6"
)

// GateTrader 为 Gate.io Futures 实现 types.Trader 接口
type GateTrader struct {
	apiKey    string
	secretKey string
	client    *gateapi.APIClient
	ctx       context.Context

	// 缓存字段
	cachedAccount       *tradingdomain.AccountSnapshot
	balanceCacheTime    time.Time
	balanceCacheMutex   sync.RWMutex
	cachedPositions     []tradingdomain.PositionSnapshot
	positionsCacheTime  time.Time
	positionsCacheMutex sync.RWMutex
	contractsCache      map[string]*gateapi.Contract
	contractsCacheMutex sync.RWMutex
	cacheDuration       time.Duration
}

// NewGateTrader 创建新的 Gate 交易员实例
func NewGateTrader(apiKey, secretKey string) *GateTrader {
	config := gateapi.NewConfiguration()
	config.AddDefaultHeader("X-Gate-Channel-Id", "nofx")
	// SDK 默认 HTTP 客户端无超时 —— 挂起的连接会
	// 让交易循环无限阻塞。
	config.HTTPClient = &http.Client{Timeout: 30 * time.Second}
	client := gateapi.NewAPIClient(config)

	ctx := context.WithValue(context.Background(),
		gateapi.ContextGateAPIV4,
		gateapi.GateAPIV4{
			Key:    apiKey,
			Secret: secretKey,
		},
	)

	return &GateTrader{
		apiKey:         apiKey,
		secretKey:      secretKey,
		client:         client,
		ctx:            ctx,
		contractsCache: make(map[string]*gateapi.Contract),
		cacheDuration:  15 * time.Second,
	}
}

// convertSymbol 转换 symbol 格式（例如 BTCUSDT -> BTC_USDT）
func (t *GateTrader) convertSymbol(symbol string) string {
	// 如果已是正确格式
	if strings.Contains(symbol, "_") {
		return symbol
	}
	// 将 BTCUSDT 转换为 BTC_USDT
	if before, ok := strings.CutSuffix(symbol, "USDT"); ok {
		base := before
		return base + "_USDT"
	}
	return symbol
}

// revertSymbol 将 symbol 转回标准格式（例如 BTC_USDT -> BTCUSDT）
func (t *GateTrader) revertSymbol(symbol string) string {
	return strings.ReplaceAll(symbol, "_", "")
}

// getContract 带缓存获取合约信息
func (t *GateTrader) getContract(symbol string) (*gateapi.Contract, error) {
	return t.contractContext(context.Background(), symbol)
}

// clearCache 清除所有缓存
func (t *GateTrader) clearCache() {
	t.balanceCacheMutex.Lock()
	t.cachedAccount = nil
	t.balanceCacheMutex.Unlock()

	t.positionsCacheMutex.Lock()
	t.cachedPositions = nil
	t.positionsCacheMutex.Unlock()
}

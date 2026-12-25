package bybit

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	tradingdomain "nofx/domain/trading"
	"nofx/logger"
	"strconv"
	"sync"
	"time"

	bybit "github.com/bybit-exchange/bybit.go.api"
)

// BybitTrader Bybit USDT 永续合约交易员
type BybitTrader struct {
	client    *bybit.Client
	apiKey    string
	secretKey string

	// 余额缓存
	cachedBalance     *tradingdomain.AccountSnapshot
	balanceCacheTime  time.Time
	balanceCacheMutex sync.RWMutex

	// 仓位缓存
	cachedPositions     []tradingdomain.PositionSnapshot
	positionsCacheTime  time.Time
	positionsCacheMutex sync.RWMutex

	// 交易对精度缓存（symbol -> qtyStep）
	qtyStepCache      map[string]float64
	qtyStepCacheMutex sync.RWMutex

	// 缓存时长（15 秒）
	cacheDuration time.Duration
}

// NewBybitTrader 创建 Bybit 交易员
func NewBybitTrader(apiKey, secretKey string) *BybitTrader {
	const src = "Up000938"

	client := bybit.NewBybitHttpClient(apiKey, secretKey, bybit.WithBaseURL(bybit.MAINNET))

	// 设置 HTTP transport。使用专用客户端，而非修改
	// SDK 默认的 http.DefaultClient：修改它会让 referer 请求头
	// 泄漏到进程内其他所有请求，而且默认客户端
	// 没有超时，挂起的连接会让交易循环阻塞。
	if client != nil {
		defaultTransport := http.DefaultTransport
		if client.HTTPClient != nil && client.HTTPClient != http.DefaultClient && client.HTTPClient.Transport != nil {
			defaultTransport = client.HTTPClient.Transport
		}

		client.HTTPClient = &http.Client{
			Timeout: 30 * time.Second,
			Transport: &headerRoundTripper{
				base:      defaultTransport,
				refererID: src,
			},
		}
	}

	trader := &BybitTrader{
		client:        client,
		apiKey:        apiKey,
		secretKey:     secretKey,
		cacheDuration: 15 * time.Second,
		qtyStepCache:  make(map[string]float64),
	}

	logger.Infof("🔵 [Bybit] 交易员已初始化")

	return trader
}

// headerRoundTripper 用于添加自定义请求头的 HTTP RoundTripper
type headerRoundTripper struct {
	base      http.RoundTripper
	refererID string
}

func (h *headerRoundTripper) RoundTrip(req *http.Request) (*http.Response, error) {
	req.Header.Set("Referer", h.refererID)
	return h.base.RoundTrip(req)
}

// getQtyStep 获取交易对的数量步长
func (t *BybitTrader) getQtyStep(symbol string) float64 {
	// 先检查缓存
	t.qtyStepCacheMutex.RLock()
	if step, ok := t.qtyStepCache[symbol]; ok {
		t.qtyStepCacheMutex.RUnlock()
		return step
	}
	t.qtyStepCacheMutex.RUnlock()

	// 直接调用公开 API 获取合约信息
	url := fmt.Sprintf("https://api.bybit.com/v5/market/instruments-info?category=linear&symbol=%s", symbol)
	resp, err := http.Get(url)
	if err != nil {
		logger.Infof("⚠️ [Bybit] 获取 %s 的精度信息失败：%v", symbol, err)
		return 1 // 默认为整数
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return 1
	}

	var result struct {
		RetCode int `json:"retCode"`
		Result  struct {
			List []struct {
				LotSizeFilter struct {
					QtyStep string `json:"qtyStep"`
				} `json:"lotSizeFilter"`
			} `json:"list"`
		} `json:"result"`
	}

	if err := json.Unmarshal(body, &result); err != nil {
		return 1
	}

	if result.RetCode != 0 || len(result.Result.List) == 0 {
		return 1
	}

	qtyStep, _ := strconv.ParseFloat(result.Result.List[0].LotSizeFilter.QtyStep, 64)
	if qtyStep <= 0 {
		qtyStep = 1
	}

	// 缓存结果
	t.qtyStepCacheMutex.Lock()
	t.qtyStepCache[symbol] = qtyStep
	t.qtyStepCacheMutex.Unlock()

	logger.Infof("🔵 [Bybit] %s 的 qtyStep：%v", symbol, qtyStep)

	return qtyStep
}

// 辅助方法

func (t *BybitTrader) clearCache() {
	t.balanceCacheMutex.Lock()
	t.cachedBalance = nil
	t.balanceCacheMutex.Unlock()

	t.positionsCacheMutex.Lock()
	t.cachedPositions = nil
	t.positionsCacheMutex.Unlock()
}

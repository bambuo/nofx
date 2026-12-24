package binance

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"net/http"
	"nofx/hook"
	"nofx/logger"
	"strings"
	"sync"
	"time"

	"github.com/adshao/go-binance/v2/futures"
)

// getBrOrderID 生成唯一订单 ID（用于期货合约）
// 格式：x-{BR_ID}{TIMESTAMP}{RANDOM}
// 期货限制为 32 个字符，统一遵循该限制
// 使用纳秒时间戳和随机数确保全局唯一（碰撞概率 < 10^-20）
func getBrOrderID() string {
	brID := "KzrpZaP9" // 期货 broker ID

	// 计算可用空间：32 - len("x-KzrpZaP9") = 32 - 11 = 21 个字符
	// 分配：13 位时间戳 + 8 位随机数 = 21 个字符（充分利用）
	timestamp := time.Now().UnixNano() % 10000000000000 // 13 位纳秒时间戳

	// 生成 4 字节随机数（8 个十六进制数字）
	randomBytes := make([]byte, 4)
	rand.Read(randomBytes)
	randomHex := hex.EncodeToString(randomBytes)

	// 格式：x-KzrpZaP9{13 位时间戳}{8 位随机数}
	// 示例：x-KzrpZaP91234567890123abcdef12（恰好 31 个字符）
	orderID := fmt.Sprintf("x-%s%d%s", brID, timestamp, randomHex)

	// 确保不超过 32 字符限制（理论上恰好 31 个字符）
	if len(orderID) > 32 {
		orderID = orderID[:32]
	}

	return orderID
}

// FuturesTrader Binance 期货交易员
type FuturesTrader struct {
	client *futures.Client

	// 余额缓存
	cachedBalance     map[string]any
	balanceCacheTime  time.Time
	balanceCacheMutex sync.RWMutex

	// 仓位缓存
	cachedPositions     []map[string]any
	positionsCacheTime  time.Time
	positionsCacheMutex sync.RWMutex

	// 缓存有效期（15 秒）
	cacheDuration time.Duration
}

// NewFuturesTrader 创建期货交易员
func NewFuturesTrader(apiKey, secretKey string, userId string) *FuturesTrader {
	client := futures.NewClient(apiKey, secretKey)
	// SDK 默认使用无超时的 http.DefaultClient —— 挂起的
	// 连接会让交易循环无限阻塞。
	client.HTTPClient = &http.Client{Timeout: 30 * time.Second}

	hookRes := hook.HookExec[hook.NewBinanceTraderResult](hook.NEW_BINANCE_TRADER, userId, client)
	if hookRes != nil && hookRes.GetResult() != nil {
		client = hookRes.GetResult()
	}

	// 同步时间以避免 "Timestamp ahead" 错误
	syncBinanceServerTime(client)
	trader := &FuturesTrader{
		client:        client,
		cacheDuration: 15 * time.Second, // 15 秒缓存
	}

	// 设置双向持仓模式（对冲模式）
	// 这是必需的，因为代码使用 PositionSide（LONG/SHORT）
	if err := trader.setDualSidePosition(); err != nil {
		logger.Infof("⚠️ Failed to set dual-side position mode: %v (ignore this warning if already in dual-side mode)", err)
	}

	return trader
}

// setDualSidePosition 设置双向持仓模式（初始化时调用）
func (t *FuturesTrader) setDualSidePosition() error {
	// 尝试设置双向持仓模式
	err := t.client.NewChangePositionModeService().
		DualSide(true). // true = 双向持仓（对冲模式）
		Do(context.Background())

	if err != nil {
		// 如果错误消息包含 "No need to change"，说明已是双向持仓模式
		if strings.Contains(err.Error(), "No need to change position side") {
			logger.Infof("  ✓ Account is already in dual-side position mode (Hedge Mode)")
			return nil
		}
		// 其他错误会返回（但调用方初始化不会因此中断）
		return err
	}

	logger.Infof("  ✓ Account has been switched to dual-side position mode (Hedge Mode)")
	logger.Infof("  ℹ️  Dual-side position mode allows holding both long and short positions simultaneously")
	return nil
}

// syncBinanceServerTime 同步 Binance 服务器时间，确保请求时间戳有效
func syncBinanceServerTime(client *futures.Client) {
	serverTime, err := client.NewServerTimeService().Do(context.Background())
	if err != nil {
		logger.Infof("⚠️ Failed to sync Binance server time: %v", err)
		return
	}

	now := time.Now().UnixMilli()
	offset := now - serverTime
	client.TimeOffset = offset
	logger.Infof("⏱ Binance server time synced, offset %dms", offset)
}

// 辅助函数

func contains(s, substr string) bool {
	return len(s) >= len(substr) && stringContains(s, substr)
}

func stringContains(s, substr string) bool {
	for i := 0; i <= len(s)-len(substr); i++ {
		if s[i:i+len(substr)] == substr {
			return true
		}
	}
	return false
}

// calculatePrecision 根据 stepSize 计算精度
func calculatePrecision(stepSize string) int {
	// 去除尾随零
	stepSize = trimTrailingZeros(stepSize)

	// 查找小数点
	dotIndex := -1
	for i := 0; i < len(stepSize); i++ {
		if stepSize[i] == '.' {
			dotIndex = i
			break
		}
	}

	// 如果没有小数点或小数点位于末尾，精度为 0
	if dotIndex == -1 || dotIndex == len(stepSize)-1 {
		return 0
	}

	// 返回小数点后的位数
	return len(stepSize) - dotIndex - 1
}

// trimTrailingZeros 移除尾随零
func trimTrailingZeros(s string) string {
	// 如果没有小数点则直接返回
	if !stringContains(s, ".") {
		return s
	}

	// 从后向前遍历以移除尾随零
	for len(s) > 0 && s[len(s)-1] == '0' {
		s = s[:len(s)-1]
	}

	// 如果最后一个字符是小数点，也一并移除
	if len(s) > 0 && s[len(s)-1] == '.' {
		s = s[:len(s)-1]
	}

	return s
}

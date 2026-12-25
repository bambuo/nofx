package hyperliquid

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"nofx/logger"
	"strings"
	"time"
)

// refreshMetaIfNeeded 在无效时刷新 meta 信息（Asset ID 为 0 时触发）。
//
// 注意：go-hyperliquid v0.27 将 `NameToAsset(coin) int` 重命名为
// `CoinToAsset(coin) (int, bool)` —— 第二个返回值 `ok` 表示
// 币种是否存在于 meta 缓存。我们将 `!ok`（或永续合约资产 ID 为零）
// 视为“需要刷新”，与旧代码行为一致。
func (t *HyperliquidTrader) refreshMetaIfNeeded(coin string) error {
	if assetID, ok := t.exchange.Info().CoinToAsset(coin); ok && assetID != 0 {
		return nil // Meta 正常，无需刷新
	}

	logger.Infof("⚠️  %s 的 Asset ID 为 0，正在尝试刷新 Meta 信息...", coin)

	// 刷新 Meta 信息
	meta, err := t.exchange.Info().Meta(t.ctx)
	if err != nil {
		return fmt.Errorf("failed to refresh Meta information: %w", err)
	}

	// 并发安全：使用写锁保护 meta 字段更新
	t.metaMutex.Lock()
	t.meta = meta
	t.metaMutex.Unlock()

	logger.Infof("✅ Meta 信息已刷新，包含 %d 个资产", len(meta.Universe))

	// 刷新后验证 Asset ID
	assetID, ok := t.exchange.Info().CoinToAsset(coin)
	if !ok || assetID == 0 {
		return fmt.Errorf("❌ Even after refreshing Meta, Asset ID for %s is still 0. Possible reasons:\n"+
			"  1. This coin is not listed on Hyperliquid\n"+
			"  2. Coin name is incorrect (should be BTC not BTCUSDT)\n"+
			"  3. API connection issue", coin)
	}

	logger.Infof("✅ 刷新后 Asset ID 检查通过：%s -> %d", coin, assetID)
	return nil
}

// fetchXyzMeta 获取 xyz dex 资产（股票、外汇、商品）的元数据
func (t *HyperliquidTrader) fetchXyzMeta(ctx context.Context) error {
	if ctx == nil {
		ctx = context.Background()
	}
	// 构建 xyz dex meta 请求
	reqBody := map[string]string{
		"type": "meta",
		"dex":  "xyz",
	}

	jsonBody, err := json.Marshal(reqBody)
	if err != nil {
		return fmt.Errorf("failed to marshal request: %w", err)
	}

	apiURL := "https://api.hyperliquid.xyz/info"

	req, err := http.NewRequestWithContext(ctx, "POST", apiURL, bytes.NewBuffer(jsonBody))
	if err != nil {
		return fmt.Errorf("failed to create request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")

	client := &http.Client{Timeout: 30 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return fmt.Errorf("failed to execute request: %w", err)
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return fmt.Errorf("failed to read response: %w", err)
	}

	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("xyz dex meta API error (status %d): %s", resp.StatusCode, string(body))
	}

	var meta xyzDexMeta
	if err := json.Unmarshal(body, &meta); err != nil {
		return fmt.Errorf("failed to parse response: %w", err)
	}

	t.xyzMetaMutex.Lock()
	t.xyzMeta = &meta
	t.xyzMetaMutex.Unlock()

	logger.Infof("✅ 已获取 xyz dex meta，包含 %d 个资产", len(meta.Universe))
	return nil
}

// getXyzSzDecimals 获取 xyz dex 资产的数量精度
func (t *HyperliquidTrader) getXyzSzDecimals(coin string) int {
	t.xyzMetaMutex.RLock()
	defer t.xyzMetaMutex.RUnlock()

	if t.xyzMeta == nil {
		logger.Infof("⚠️  xyz meta 信息为空，使用默认精度 2")
		return 2 // 股票/外汇的默认精度
	}

	// meta API 返回的名称带 xyz: 前缀，因此确保正确匹配
	lookupName := coin
	if !strings.HasPrefix(lookupName, "xyz:") {
		lookupName = "xyz:" + lookupName
	}

	// 在 xyzMeta.Universe 中查找对应资产
	for _, asset := range t.xyzMeta.Universe {
		if asset.Name == lookupName {
			return asset.SzDecimals
		}
	}

	logger.Infof("⚠️  未找到 %s 的精度信息，使用默认精度 2", lookupName)
	return 2 // 股票/外汇的默认精度
}

// getXyzAssetIndex 获取 xyz dex 资产的资产索引
func (t *HyperliquidTrader) getXyzAssetIndex(baseCoin string) int {
	t.xyzMetaMutex.RLock()
	defer t.xyzMetaMutex.RUnlock()

	if t.xyzMeta == nil {
		return -1
	}

	// meta API 返回的名称带 xyz: 前缀，因此确保正确匹配
	lookupName := baseCoin
	if !strings.HasPrefix(lookupName, "xyz:") {
		lookupName = "xyz:" + lookupName
	}

	for i, asset := range t.xyzMeta.Universe {
		if asset.Name == lookupName {
			return i
		}
	}
	return -1
}

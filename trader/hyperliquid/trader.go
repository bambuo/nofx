package hyperliquid

import (
	"context"
	"crypto/ecdsa"
	"fmt"
	"nofx/logger"
	hlprovider "nofx/provider/hyperliquid"
	"strconv"
	"strings"
	"sync"

	"github.com/ethereum/go-ethereum/crypto"
	"github.com/sonirico/go-hyperliquid"
)

// HyperliquidTrader Hyperliquid 交易员
type HyperliquidTrader struct {
	exchange         *hyperliquid.Exchange
	ctx              context.Context
	walletAddr       string
	meta             *hyperliquid.Meta // 缓存 meta 信息（包括精度）
	metaMutex        sync.RWMutex      // 保护 meta 字段的并发访问
	isCrossMargin    bool              // 是否使用全仓保证金模式
	isUnifiedAccount bool              // 是否使用统一账户模式（现货作为永续合约保证金）
	// xyz dex 支持（股票、外汇、商品）
	xyzMeta      *xyzDexMeta
	xyzMetaMutex sync.RWMutex
	privateKey   *ecdsa.PrivateKey // 用于 xyz dex 签名
	isTestnet    bool
}

// xyzDexMeta 表示 xyz dex 资产的元数据
type xyzDexMeta struct {
	Universe []xyzAssetInfo `json:"universe"`
}

// xyzAssetInfo 表示单个 xyz dex 资产的信息
type xyzAssetInfo struct {
	Name        string `json:"name"`
	SzDecimals  int    `json:"szDecimals"`
	MaxLeverage int    `json:"maxLeverage"`
}

// xyz dex 资产（股票、外汇、商品、指数）
// 根据 xyz dex API 实际可用资产更新
var xyzDexAssets = map[string]bool{
	// 股票（美股永续合约）
	"TSLA": true, "NVDA": true, "AAPL": true, "MSFT": true, "META": true,
	"AMZN": true, "GOOGL": true, "AMD": true, "COIN": true, "NFLX": true,
	"PLTR": true, "HOOD": true, "INTC": true, "MSTR": true, "TSM": true,
	"ORCL": true, "MU": true, "RIVN": true, "COST": true, "LLY": true,
	"CRCL": true, "SKHX": true, "SNDK": true,
	// 外汇（货币对）
	"EUR": true, "JPY": true,
	// 商品（贵金属）
	"GOLD": true, "SILVER": true,
	// Index
	"XYZ100": true,
}

// isXyzDexAsset 检查 symbol 是否为 xyz dex 资产。
// 保持委托给 provider map，使新上市的 xyz 市场（例如
// SAMSUNG-USDC / SK-HYNIX-USDC）不会被意外误判为加密货币。
func isXyzDexAsset(symbol string) bool {
	return hlprovider.IsXYZAsset(symbol)
}

// convertSymbolToHyperliquid 将标准/显示 symbol 转换为 Hyperliquid 格式。
// 示例："BTCUSDT" -> "BTC"、"TSLA" -> "xyz:TSLA"、"SAMSUNG-USDC" -> "xyz:SMSN"。
func convertSymbolToHyperliquid(symbol string) string {
	return hlprovider.FormatCoinForAPI(symbol)
}

// absFloat 返回浮点数的绝对值
func absFloat(x float64) float64 {
	if x < 0 {
		return -x
	}
	return x
}

func newExchangeClient(ctx context.Context, privateKey *ecdsa.PrivateKey, apiURL, walletAddr string) (*hyperliquid.Exchange, error) {
	exchange, err := hyperliquid.NewExchange(
		ctx,
		privateKey,
		apiURL,
		nil,        // Meta —— 自动获取
		"",         // vault 地址（个人账户为空）
		walletAddr, // 钱包地址
		nil,        // SpotMeta —— 自动获取
		nil,        // perpDexs —— 自动获取
	)
	if err != nil {
		return nil, fmt.Errorf("Hyperliquid API is temporarily unavailable, please retry: %w", err)
	}
	return exchange, nil
}

// NewHyperliquidTrader 创建 Hyperliquid 交易员
// unifiedAccount：为 true 时，现货 USDC 余额用作永续合约交易保证金
func NewHyperliquidTrader(privateKeyHex string, walletAddr string, testnet bool, unifiedAccount bool) (*HyperliquidTrader, error) {
	// 移除私钥的 0x 前缀（如存在，不区分大小写）
	privateKeyHex = strings.TrimPrefix(strings.ToLower(privateKeyHex), "0x")

	// 解析私钥
	privateKey, err := crypto.HexToECDSA(privateKeyHex)
	if err != nil {
		return nil, fmt.Errorf("failed to parse private key: %w", err)
	}

	// 选择 API URL
	apiURL := hyperliquid.MainnetAPIURL
	if testnet {
		apiURL = hyperliquid.TestnetAPIURL
	}

	// 安全增强：实施 Agent Wallet 最佳实践
	// 参考：https://hyperliquid.gitbook.io/hyperliquid-docs/for-developers/api/nonces-and-api-wallets
	agentAddr := crypto.PubkeyToAddress(*privateKey.Public().(*ecdsa.PublicKey)).Hex()

	if walletAddr == "" {
		return nil, fmt.Errorf("❌ Configuration error: Main wallet address (hyperliquid_wallet_addr) not provided\n" +
			"🔐 Correct configuration pattern:\n" +
			"  1. hyperliquid_private_key = Agent Private Key (for signing only, balance should be ~0)\n" +
			"  2. hyperliquid_wallet_addr = Main Wallet Address (holds funds, never expose private key)\n" +
			"💡 Please create an Agent Wallet on Hyperliquid official website and authorize it before configuration:\n" +
			"   https://app.hyperliquid.xyz/ → Settings → API Wallets")
	}

	// 检查用户是否意外使用主钱包私钥（安全风险）
	if strings.EqualFold(walletAddr, agentAddr) {
		logger.Infof("⚠️⚠️⚠️ WARNING: Main wallet address (%s) matches Agent wallet address!", walletAddr)
		logger.Infof("   This indicates you may be using your main wallet private key, which poses extremely high security risks!")
		logger.Infof("   Recommendation: Immediately create a separate Agent Wallet on Hyperliquid official website")
		logger.Infof("   Reference: https://hyperliquid.gitbook.io/hyperliquid-docs/for-developers/api/nonces-and-api-wallets")
	} else {
		logger.Infof("✓ Using Agent Wallet mode (secure)")
		logger.Infof("  └─ Agent wallet address: %s (for signing)", agentAddr)
		logger.Infof("  └─ Main wallet address: %s (holds funds)", walletAddr)
	}

	ctx := context.Background()

	exchange, err := newExchangeClient(ctx, privateKey, apiURL, walletAddr)
	if err != nil {
		return nil, err
	}

	logger.Infof("✓ Hyperliquid trader initialized successfully (testnet=%v, wallet=%s)", testnet, walletAddr)

	// 获取 meta 信息（包括精度及其他配置）
	meta, err := exchange.Info().Meta(ctx)
	if err != nil {
		return nil, fmt.Errorf("failed to get meta information: %w", err)
	}

	// 安全检查：验证 Agent 钱包余额（应接近 0）
	// 仅在独立 Agent 钱包时检查（主钱包作为 agent 时不检查）
	if !strings.EqualFold(walletAddr, agentAddr) {
		agentState, err := exchange.Info().UserState(ctx, agentAddr)
		if err == nil && agentState != nil && agentState.CrossMarginSummary.AccountValue != "" {
			// 解析 Agent 钱包余额
			agentBalance, _ := strconv.ParseFloat(agentState.CrossMarginSummary.AccountValue, 64)

			if agentBalance > 100 {
				// 严重：Agent 钱包持有过多资金
				logger.Infof("🚨🚨🚨 CRITICAL SECURITY WARNING 🚨🚨🚨")
				logger.Infof("   Agent wallet balance: %.2f USDC (exceeds safe threshold of 100 USDC)", agentBalance)
				logger.Infof("   Agent wallet address: %s", agentAddr)
				logger.Infof("   ⚠️  Agent wallets should only be used for signing and hold minimal/zero balance")
				logger.Infof("   ⚠️  High balance in Agent wallet poses security risks")
				logger.Infof("   📖 Reference: https://hyperliquid.gitbook.io/hyperliquid-docs/for-developers/api/nonces-and-api-wallets")
				logger.Infof("   💡 Recommendation: Transfer funds to main wallet and keep Agent wallet balance near 0")
				return nil, fmt.Errorf("security check failed: Agent wallet balance too high (%.2f USDC), exceeds 100 USDC threshold", agentBalance)
			} else if agentBalance > 10 {
				// 警告：Agent 钱包有余额（可接受但不理想）
				logger.Infof("⚠️  Notice: Agent wallet address (%s) has some balance: %.2f USDC", agentAddr, agentBalance)
				logger.Infof("   While not critical, it's recommended to keep Agent wallet balance near 0 for security")
			} else {
				// 正常：Agent 钱包余额安全
				logger.Infof("✓ Agent wallet balance is safe: %.2f USDC (near zero as recommended)", agentBalance)
			}
		} else if err != nil {
			// 查询 agent 余额失败 —— 记录警告但不阻塞初始化
			logger.Infof("⚠️  Could not verify Agent wallet balance (query failed): %v", err)
			logger.Infof("   Proceeding with initialization, but please manually verify Agent wallet balance is near 0")
		}
	}

	if unifiedAccount {
		logger.Infof("✓ Unified Account mode enabled: Spot USDC will be used as collateral for Perp trading")
	}

	return &HyperliquidTrader{
		exchange:         exchange,
		ctx:              ctx,
		walletAddr:       walletAddr,
		meta:             meta,
		isCrossMargin:    true,           // 默认使用全仓保证金模式
		isUnifiedAccount: unifiedAccount, // 统一账户：现货作为永续合约保证金
		privateKey:       privateKey,
		isTestnet:        testnet,
	}, nil
}

// FormatQuantity 按正确精度格式化数量
func (t *HyperliquidTrader) FormatQuantity(symbol string, quantity float64) (string, error) {
	coin := convertSymbolToHyperliquid(symbol)
	szDecimals := t.getSzDecimals(coin)

	// 使用 szDecimals 格式化数量
	formatStr := fmt.Sprintf("%%.%df", szDecimals)
	return fmt.Sprintf(formatStr, quantity), nil
}

// getSzDecimals 获取币种的数量精度
func (t *HyperliquidTrader) getSzDecimals(coin string) int {
	// 并发安全：使用读锁保护 meta 字段访问
	t.metaMutex.RLock()
	defer t.metaMutex.RUnlock()

	if t.meta == nil {
		logger.Infof("⚠️  meta information is empty, using default precision 4")
		return 4 // 默认精度
	}

	// 在 meta.Universe 中查找对应币种
	for _, asset := range t.meta.Universe {
		if asset.Name == coin {
			return asset.SzDecimals
		}
	}

	logger.Infof("⚠️  Precision information not found for %s, using default precision 4", coin)
	return 4 // 默认精度
}

// roundToSzDecimals 将数量舍入到正确精度
func (t *HyperliquidTrader) roundToSzDecimals(coin string, quantity float64) float64 {
	szDecimals := t.getSzDecimals(coin)

	// 计算乘数（10^szDecimals）
	multiplier := 1.0
	for range szDecimals {
		multiplier *= 10.0
	}

	// Round
	return float64(int(quantity*multiplier+0.5)) / multiplier
}

// roundPriceToSigfigs 将价格舍入到 5 位有效数字
// Hyperliquid 要求价格使用 5 位有效数字
func (t *HyperliquidTrader) roundPriceToSigfigs(price float64) float64 {
	if price == 0 {
		return 0
	}

	const sigfigs = 5 // Hyperliquid 标准：5 位有效数字

	// 计算价格量级
	var magnitude float64
	if price < 0 {
		magnitude = -price
	} else {
		magnitude = price
	}

	// 计算所需乘数
	multiplier := 1.0
	for magnitude >= 10 {
		magnitude /= 10
		multiplier /= 10
	}
	for magnitude < 1 {
		magnitude *= 10
		multiplier *= 10
	}

	// 应用有效数字精度
	for range sigfigs - 1 {
		multiplier *= 10
	}

	// Round
	rounded := float64(int(price*multiplier+0.5)) / multiplier
	return rounded
}

package lighter

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	tradingdomain "nofx/domain/trading"
	"nofx/logger"
	"strings"
	"sync"
	"time"

	lighterClient "github.com/elliottech/lighter-go/client"
	lighterHTTP "github.com/elliottech/lighter-go/client/http"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/shopspring/decimal"
	tradertypes "nofx/trader/types"
)

// AccountInfo LIGHTER 账户信息
type AccountInfo struct {
	AccountIndex     int64                 `json:"account_index"`
	Index            int64                 `json:"index"` // 与 account_index 相同
	L1Address        string                `json:"l1_address"`
	AvailableBalance string                `json:"available_balance"`
	Collateral       string                `json:"collateral"`
	CrossAssetValue  string                `json:"cross_asset_value"`
	TotalEquity      string                `json:"total_equity"`
	UnrealizedPnl    string                `json:"unrealized_pnl"`
	Positions        []LighterPositionInfo `json:"positions"`
}

// LighterPositionInfo 来自 Lighter 账户 API 的仓位信息
type LighterPositionInfo struct {
	MarketID              int    `json:"market_id"`
	Symbol                string `json:"symbol"`
	Sign                  int    `json:"sign"`            // 1 = 多头，-1 = 空头
	Position              string `json:"position"`        // 仓位数量
	AvgEntryPrice         string `json:"avg_entry_price"` // 入场价
	PositionValue         string `json:"position_value"`  // 以 USD 计的仓位价值
	LiquidationPrice      string `json:"liquidation_price"`
	UnrealizedPnl         string `json:"unrealized_pnl"`
	RealizedPnl           string `json:"realized_pnl"`
	InitialMarginFraction string `json:"initial_margin_fraction"` // 例如 "5.00" 表示 5% = 20x 杠杆
	AllocatedMargin       string `json:"allocated_margin"`
	MarginMode            int    `json:"margin_mode"` // 0 = 全仓，1 = 逐仓
}

// AccountResponse LIGHTER 账户 API 响应
// API 可能在 "accounts" 或 "sub_accounts" 字段返回账户
type AccountResponse struct {
	Code        int           `json:"code"`
	Message     string        `json:"message"`
	Accounts    []AccountInfo `json:"accounts"`
	SubAccounts []AccountInfo `json:"sub_accounts"` // 子账户字段
}

// LighterTraderV2 使用官方 lighter-go SDK 的新实现
type LighterTraderV2 struct {
	ctx        context.Context
	walletAddr string // Ethereum 钱包地址

	client  *http.Client
	baseURL string
	testnet bool
	chainID uint32

	// SDK 客户端
	httpClient lighterClient.MinimalHTTPClient
	txClient   *lighterClient.TxClient

	// API Key 管理
	apiKeyPrivateKey string // 40 字节 API Key 私钥（用于交易签名）
	apiKeyIndex      uint8  // API Key 索引（默认 0）
	accountIndex     int64  // 账户索引
	apiKeyValid      bool   // API 密钥是否已向服务器验证

	// 身份验证令牌
	authToken    string
	tokenExpiry  time.Time
	accountMutex sync.RWMutex

	// Desired venue margin modes persist across accepted leverage updates.
	marginModesMutex sync.RWMutex
	marginModes      map[string]tradingdomain.MarginMode

	// 市场信息缓存
	symbolPrecision map[string]SymbolPrecision
	precisionMutex  sync.RWMutex

	// 市场索引缓存
	marketIndexMap      map[string]uint16 // symbol -> market_id 映射
	marketMutex         sync.RWMutex
	marketListCache     []MarketInfo // 缓存的市场列表
	marketListCacheTime time.Time    // 缓存填充时间
}

// NewLighterTraderV2 创建新的 LIGHTER 交易员（使用官方 SDK）
// Parameters:
//   - walletAddr：Ethereum 钱包地址（必填）
//   - apiKeyPrivateKeyHex：API Key 私钥（40 字节，用于交易签名）
//   - apiKeyIndex：API Key 索引（0-255）
//   - testnet：是否使用测试网
func NewLighterTraderV2(walletAddr, apiKeyPrivateKeyHex string, apiKeyIndex int, testnet bool) (*LighterTraderV2, error) {
	// 1. 校验钱包地址
	if walletAddr == "" {
		return nil, fmt.Errorf("wallet address is required")
	}

	// 转换为校验和地址（Lighter API 区分大小写）
	walletAddr = ToChecksumAddress(walletAddr)
	logger.Infof("使用校验和地址：%s", walletAddr)

	// 2. 校验 API Key
	if apiKeyPrivateKeyHex == "" {
		return nil, fmt.Errorf("API Key private key is required")
	}

	// 3. 确定 API URL 和 Chain ID
	// 注意：Python SDK 主网使用 304，测试网使用 300（并非 L1 链 ID）
	baseURL := "https://mainnet.zklighter.elliot.ai"
	chainID := uint32(304) // 主网 Lighter Chain ID（来自 Python SDK）
	if testnet {
		baseURL = "https://testnet.zklighter.elliot.ai"
		chainID = uint32(300) // 测试网 Lighter Chain ID（来自 Python SDK）
	}

	// 4. 创建 HTTP 客户端
	httpClient := lighterHTTP.NewClient(baseURL)

	trader := &LighterTraderV2{
		ctx:        context.Background(),
		walletAddr: walletAddr,
		client: &http.Client{
			Timeout: 30 * time.Second,
		},
		baseURL:          baseURL,
		testnet:          testnet,
		chainID:          chainID,
		httpClient:       httpClient,
		apiKeyPrivateKey: apiKeyPrivateKeyHex,
		apiKeyIndex:      uint8(apiKeyIndex),
		symbolPrecision:  make(map[string]SymbolPrecision),
		marketIndexMap:   make(map[string]uint16),
	}

	// 5. 初始化账户（获取账户索引）
	if err := trader.initializeAccount(); err != nil {
		return nil, fmt.Errorf("failed to initialize account: %w", err)
	}

	// 6. 创建 TxClient（用于交易签名）
	txClient, err := lighterClient.NewTxClient(
		httpClient,
		apiKeyPrivateKeyHex,
		trader.accountIndex,
		trader.apiKeyIndex,
		trader.chainID,
	)
	if err != nil {
		return nil, fmt.Errorf("failed to create TxClient: %w", err)
	}

	trader.txClient = txClient

	// 7. 验证 API Key 正确
	if err := trader.checkClient(); err != nil {
		trader.apiKeyValid = false
		logger.Warnf("⚠️  API Key 验证失败：%v", err)
		logger.Warnf("⚠️  ❌ NOFX 中保存的 API 密钥与 Lighter 上注册的 API 密钥不匹配。")
		logger.Warnf("⚠️  ❌ 所有交易操作（开仓/平仓、撤单）都会因 'invalid signature' 错误而失败。")
		logger.Warnf("⚠️  🔧 修复方法：在 NOFX 交易所设置中更新 Lighter API 密钥，填入 app.lighter.xyz 中的正确密钥")
		// 此处不失败，允许交易员继续执行读取操作（余额、仓位）
	} else {
		trader.apiKeyValid = true
	}

	logger.Infof("✓ LIGHTER 交易员已初始化（account=%d，apiKey=%d，testnet=%v，apiKeyValid=%v）",
		trader.accountIndex, trader.apiKeyIndex, testnet, trader.apiKeyValid)

	return trader, nil
}

// initializeAccount 初始化账户信息（获取账户索引）
func (t *LighterTraderV2) initializeAccount() error {
	// 按 L1 地址获取账户信息
	accountInfo, err := t.getAccountByL1Address()
	if err != nil {
		return fmt.Errorf("failed to get account info: %w", err)
	}

	t.accountMutex.Lock()
	t.accountIndex = accountInfo.AccountIndex
	t.accountMutex.Unlock()

	logger.Infof("✓ 账户索引：%d", t.accountIndex)
	return nil
}

// getAccountByL1Address 按 L1 钱包地址获取 LIGHTER 账户信息
// 同时支持主账户和子账户
func (t *LighterTraderV2) getAccountByL1Address() (*AccountInfo, error) {
	endpoint := fmt.Sprintf("%s/api/v1/account?by=l1_address&value=%s", t.baseURL, t.walletAddr)

	req, err := http.NewRequest("GET", endpoint, nil)
	if err != nil {
		return nil, err
	}

	resp, err := t.client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, err
	}

	// 记录原始响应以供调试
	logger.Debugf("LIGHTER 账户 API 响应：%s", string(body))

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("failed to get account (status %d): %s", resp.StatusCode, string(body))
	}

	// 解析响应 —— Lighter 可能在 "accounts" 或 "sub_accounts" 返回账户
	var accountResp AccountResponse
	if err := json.Unmarshal(body, &accountResp); err != nil {
		return nil, fmt.Errorf("failed to parse account response: %w", err)
	}

	// 检查 API 错误
	if accountResp.Code != 0 && accountResp.Code != 200 {
		return nil, fmt.Errorf("Lighter API error (code %d): %s", accountResp.Code, accountResp.Message)
	}

	// 先尝试 accounts，再尝试 sub_accounts
	var allAccounts []AccountInfo
	allAccounts = append(allAccounts, accountResp.Accounts...)
	allAccounts = append(allAccounts, accountResp.SubAccounts...)

	if len(allAccounts) == 0 {
		return nil, fmt.Errorf("no account found for wallet address: %s (try depositing funds first at app.lighter.xyz)", t.walletAddr)
	}

	// 记录账户摘要
	logger.Infof("找到 %d 个账户（主账户：%d，子账户：%d）", len(allAccounts), len(accountResp.Accounts), len(accountResp.SubAccounts))
	for i, acc := range allAccounts {
		logger.Debugf("  Account[%d]：索引=%d，抵押金=%s", i, acc.AccountIndex, acc.Collateral)
	}

	account := &allAccounts[0]
	// 如果 account_index 为 0，则使用 index 字段
	if account.AccountIndex == 0 && account.Index != 0 {
		account.AccountIndex = account.Index
	}

	return account, nil
}

// ApiKeyResponse API 密钥查询响应
type ApiKeyResponse struct {
	Code    int `json:"code"`
	ApiKeys []struct {
		AccountIndex int64  `json:"account_index"`
		ApiKeyIndex  uint8  `json:"api_key_index"`
		Nonce        int64  `json:"nonce"`
		PublicKey    string `json:"public_key"`
	} `json:"api_keys"`
}

// getApiKeyFromServer 从 Lighter 服务器获取 API 密钥公钥
// 使用自有 HTTP 客户端而非 SDK 全局客户端，以避免连接问题
func (t *LighterTraderV2) getApiKeyFromServer() (string, error) {
	endpoint := fmt.Sprintf("%s/api/v1/apikeys?account_index=%d&api_key_index=%d",
		t.baseURL, t.accountIndex, t.apiKeyIndex)

	req, err := http.NewRequest("GET", endpoint, nil)
	if err != nil {
		return "", err
	}

	resp, err := t.client.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return "", err
	}

	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("API error (status %d): %s", resp.StatusCode, string(body))
	}

	var result ApiKeyResponse
	if err := json.Unmarshal(body, &result); err != nil {
		return "", fmt.Errorf("failed to parse response: %w", err)
	}

	if result.Code != 200 {
		return "", fmt.Errorf("API error (code %d)", result.Code)
	}

	if len(result.ApiKeys) == 0 {
		return "", fmt.Errorf("no API keys found for account %d", t.accountIndex)
	}

	return result.ApiKeys[0].PublicKey, nil
}

// checkClient 验证 API Key 是否正确
func (t *LighterTraderV2) checkClient() error {
	if t.txClient == nil {
		return fmt.Errorf("TxClient not initialized")
	}

	// 获取服务器上注册的 API 密钥公钥（使用自有 HTTP 客户端）
	serverPubKey, err := t.getApiKeyFromServer()
	if err != nil {
		return fmt.Errorf("failed to get API Key: %w", err)
	}

	// 从 SDK 获取本地 API 密钥公钥
	pubKeyBytes := t.txClient.GetKeyManager().PubKeyBytes()
	localPubKey := hexutil.Encode(pubKeyBytes[:])
	localPubKey = strings.TrimPrefix(localPubKey, "0x")

	// 比较公钥
	if serverPubKey != localPubKey {
		return fmt.Errorf("API Key mismatch: local=%s, server=%s", localPubKey, serverPubKey)
	}

	logger.Infof("✓ API Key 验证通过")
	return nil
}

// GenerateAndRegisterAPIKey 生成新 API Key 并注册到 LIGHTER
// 注意：这需要 L1 私钥签名，因此调用时必须可访问 L1 私钥
func (t *LighterTraderV2) GenerateAndRegisterAPIKey(seed string) (privateKey, publicKey string, err error) {
	// 此函数需要调用官方 SDK 的 GenerateAPIKey 函数
	// 但它是 sharedlib 中的 CGO 函数，无法在纯 Go 代码中直接调用
	//
	// Solutions:
	// 1. 让用户从 LIGHTER 网站生成 API Key
	// 2. 或我们可以实现简单的 API Key 生成包装器

	return "", "", fmt.Errorf("GenerateAndRegisterAPIKey feature not implemented yet, please generate API Key from LIGHTER website")
}

// refreshAuthToken 刷新身份验证令牌（使用官方 SDK）
func (t *LighterTraderV2) refreshAuthToken() error {
	if t.txClient == nil {
		return fmt.Errorf("TxClient not initialized, please set API Key first")
	}

	// 使用官方 SDK 生成 auth token（有效期 7 小时）
	deadline := time.Now().Add(7 * time.Hour)
	authToken, err := t.txClient.GetAuthToken(deadline)
	if err != nil {
		return fmt.Errorf("failed to generate auth token: %w", err)
	}

	t.accountMutex.Lock()
	t.authToken = authToken
	t.tokenExpiry = deadline
	t.accountMutex.Unlock()

	logger.Infof("✓ 认证令牌已生成（有效期至：%s）", deadline.Format(time.RFC3339))
	return nil
}

// ensureAuthToken 确保身份验证令牌有效
func (t *LighterTraderV2) ensureAuthToken() error {
	t.accountMutex.RLock()
	expired := time.Now().After(t.tokenExpiry.Add(-30 * time.Minute)) // 提前 30 分钟刷新
	t.accountMutex.RUnlock()

	if expired {
		logger.Info("🔄 认证令牌即将过期，正在刷新...")
		return t.refreshAuthToken()
	}

	return nil
}

// GetExchangeType 获取交易所类型
func (t *LighterTraderV2) GetExchangeType() string {
	return "lighter"
}

// Cleanup 清理资源
func (t *LighterTraderV2) Cleanup() error {
	logger.Info("⏹  LIGHTER 交易员清理完成")
	return nil
}

// ClosedPnL 从成交历史推导近期平仓记录。
func (t *LighterTraderV2) ClosedPnL(ctx context.Context, query tradingdomain.ClosedPnLQuery) ([]tradingdomain.ClosedPnL, error) {
	trades, err := t.GetTradesContext(ctx, query.Since, query.Limit)
	if err != nil {
		return nil, err
	}
	records := make([]tradingdomain.ClosedPnL, 0)
	for _, trade := range trades {
		if trade.RealizedPnL == 0 {
			continue
		}
		instrument, err := tradingdomain.NewInstrumentID("lighter", trade.Symbol)
		if err != nil {
			return nil, err
		}
		side := tradingdomain.PositionShort
		if strings.EqualFold(trade.Side, "SELL") {
			side = tradingdomain.PositionLong
		}
		exitRaw := decimal.NewFromFloat(trade.Price)
		pnlRaw := decimal.NewFromFloat(trade.RealizedPnL)
		entryRaw := exitRaw
		if trade.Quantity > 0 {
			adjustment := pnlRaw.Div(decimal.NewFromFloat(trade.Quantity))
			if side == tradingdomain.PositionLong {
				entryRaw = exitRaw.Sub(adjustment)
			} else {
				entryRaw = exitRaw.Add(adjustment)
			}
		}
		if entryRaw.IsNegative() {
			entryRaw = decimal.Zero
		}
		entry, _ := tradingdomain.NewPrice(entryRaw)
		exitPrice, _ := tradingdomain.NewPrice(exitRaw)
		quantity, _ := tradingdomain.NewQuantity(decimal.NewFromFloat(trade.Quantity).Abs())
		records = append(records, tradingdomain.ClosedPnL{
			Instrument: instrument, PositionSide: side, EntryPrice: entry, ExitPrice: exitPrice,
			Quantity: quantity, RealizedPnL: tradingdomain.NewMoney(pnlRaw, "USDC"),
			Commission: tradingdomain.NewMoney(decimal.NewFromFloat(trade.Fee), "USDC"),
			OpenedAt:   trade.Time, ClosedAt: trade.Time, OrderID: trade.TradeID, CloseType: "unknown",
		})
	}
	return records, nil
}

// GetTrades 从 Lighter 获取成交历史
func (t *LighterTraderV2) GetTrades(startTime time.Time, limit int) ([]tradertypes.TradeRecord, error) {
	return t.GetTradesContext(context.Background(), startTime, limit)
}

func (t *LighterTraderV2) GetTradesContext(ctx context.Context, startTime time.Time, limit int) ([]tradertypes.TradeRecord, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	// 确保已有账户索引
	if t.accountIndex == 0 {
		if err := t.initializeAccount(); err != nil {
			return nil, fmt.Errorf("failed to get account index: %w", err)
		}
	}

	// 使用正确参数构建请求 URL
	// 必填：sort_by、limit
	// 可选：account_index、from（毫秒时间戳，-1 表示不筛选）
	// 注意：OpenAPI 规范使用 "from" 而非 "var_from"
	// 认证：使用 "auth" 查询参数（而非 Authorization 请求头）
	if err := t.ensureAuthToken(); err != nil {
		return nil, fmt.Errorf("failed to get auth token: %w", err)
	}

	// 对 auth token 进行 URL 编码（其中冒号需要编码）
	encodedAuth := url.QueryEscape(t.authToken)
	// 构建端点 —— 使用 from=-1 获取全部成交（不按时间筛选）
	endpoint := fmt.Sprintf("%s/api/v1/trades?account_index=%d&sort_by=timestamp&sort_dir=desc&limit=%d&auth=%s",
		t.baseURL, t.accountIndex, limit, encodedAuth)

	logger.Infof("🔍 正在调用 Lighter GetTrades API：%s", endpoint[:min(len(endpoint), 150)]+"...")

	req, err := http.NewRequestWithContext(ctx, "GET", endpoint, nil)
	if err != nil {
		return nil, fmt.Errorf("failed to create request: %w", err)
	}

	resp, err := t.client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("failed to get trades: %w", err)
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, fmt.Errorf("failed to read response: %w", err)
	}

	if resp.StatusCode != http.StatusOK {
		logger.Infof("⚠️  Lighter 交易 API 返回 %d：%s", resp.StatusCode, string(body))
		return []tradertypes.TradeRecord{}, nil
	}

	// 调试：记录原始响应
	logger.Debugf("Lighter 交易 API 响应：%s", string(body))

	var response LighterTradeResponse
	if err := json.Unmarshal(body, &response); err != nil {
		logger.Infof("⚠️  无法将交易响应解析为对象：%v", err)
		var trades []LighterTrade
		if err := json.Unmarshal(body, &trades); err != nil {
			logger.Infof("⚠️  无法将交易响应解析为数组：%v", err)
			return []tradertypes.TradeRecord{}, nil
		}
		response.Trades = trades
	}

	if response.Code != 200 && response.Code != 0 {
		logger.Infof("⚠️  交易 API 返回非成功状态码：%d", response.Code)
		return []tradertypes.TradeRecord{}, nil
	}

	// 构建 market_id -> symbol 映射
	marketMap := make(map[int]string)
	markets, err := t.fetchMarketList()
	if err != nil {
		logger.Infof("⚠️  获取市场列表失败：%v，使用回退映射", err)
		// 回退市场 ID（常见项）
		marketMap[0] = "BTC"
		marketMap[1] = "ETH"
		marketMap[2] = "SOL"
	} else {
		for _, m := range markets {
			marketMap[int(m.MarketID)] = m.Symbol
		}
	}

	// 转换为统一 TradeRecord 格式
	var result []tradertypes.TradeRecord
	for _, lt := range response.Trades {
		price, _ := parseFloat(lt.Price)
		qty, _ := parseFloat(lt.Size)

		// 根据 taker_fee 或 maker_fee 计算手续费（为 int64，需要转换）
		var fee float64
		if lt.TakerFee > 0 {
			fee = float64(lt.TakerFee) / 1e6 // 从最小单位转换（USDT 为 6 位小数）
		} else if lt.MakerFee > 0 {
			fee = float64(lt.MakerFee) / 1e6
		}

		// 根据 market_id 获取 symbol
		symbol := marketMap[lt.MarketID]
		if symbol == "" {
			symbol = fmt.Sprintf("MARKET%d", lt.MarketID)
		}

		// 根据我方账户是 bid（买方）还是 ask（卖方）确定方向
		// IsMakerAsk：true = ask（卖方）为 maker，false = bid（买方）为 maker
		var side string
		var isTaker bool
		if lt.BidAccountID == t.accountIndex {
			side = "BUY"
			isTaker = lt.IsMakerAsk // 如果 maker 是 ask，则我方（bid）是 taker
		} else if lt.AskAccountID == t.accountIndex {
			side = "SELL"
			isTaker = !lt.IsMakerAsk // 如果 maker 不是 ask，则我方（ask）是 taker
		} else {
			// bid 和 ask 都不是我方账户 —— 跳过该成交
			continue
		}

		// 根据仓位变化确定仓位方向和动作
		var positionSide, orderAction string
		var posBefore float64
		var signChanged bool

		if isTaker {
			posBefore, _ = parseFloat(lt.TakerPositionSizeBefore)
			signChanged = lt.TakerPositionSignChanged
		} else {
			posBefore, _ = parseFloat(lt.MakerPositionSizeBefore)
			signChanged = lt.MakerPositionSignChanged
		}

		// 根据以下信息确定订单动作：
		// 1. posBefore：本笔成交前仓位（正=LONG，负=SHORT，0=无仓位）
		// 2. side：BUY 或 SELL
		// 3. signChanged：仓位是否翻转方向
		//
		// Logic:
		// - 无仓位时 BUY（posBefore ≈ 0）：open_long
		// - 无仓位时 SELL（posBefore ≈ 0）：open_short
		// - LONG 时 BUY（posBefore > 0）：open_long（加多）
		// - LONG 时 SELL（posBefore > 0）：close_long（减多）
		// - SHORT 时 BUY（posBefore < 0）：close_short（减空）
		// - SHORT 时 SELL（posBefore < 0）：open_short（加空）
		// - 仓位翻转且 signChanged：拆分为平仓 + 开仓

		const EPSILON = 0.0001
		tradeTime := time.UnixMilli(lt.Timestamp).UTC()

		// 计算成交后仓位
		var posAfter float64
		if side == "SELL" {
			posAfter = posBefore - qty
		} else {
			posAfter = posBefore + qty
		}

		// 检查仓位是否翻转（signChanged 且翻转前后均有显著数量）
		if signChanged && math.Abs(posBefore) > EPSILON && math.Abs(posAfter) > EPSILON {
			// 仓位已翻转 —— 拆分为平仓 + 开仓
			closeQty := math.Abs(posBefore)
			openQty := math.Abs(posAfter)

			var closeAction, closeSide, openAction, openSide string
			if posBefore > 0 {
				closeSide, closeAction = "LONG", "close_long"
				openSide, openAction = "SHORT", "open_short"
			} else {
				closeSide, closeAction = "SHORT", "close_short"
				openSide, openAction = "LONG", "open_long"
			}

			closeTrade := tradertypes.TradeRecord{
				TradeID:      fmt.Sprintf("%d_close", lt.TradeID),
				Symbol:       symbol,
				Side:         side,
				PositionSide: closeSide,
				OrderAction:  closeAction,
				Price:        price,
				Quantity:     closeQty,
				RealizedPnL:  0,
				Fee:          fee * (closeQty / qty),
				Time:         tradeTime.Add(-time.Millisecond),
			}
			result = append(result, closeTrade)

			openTrade := tradertypes.TradeRecord{
				TradeID:      fmt.Sprintf("%d_open", lt.TradeID),
				Symbol:       symbol,
				Side:         side,
				PositionSide: openSide,
				OrderAction:  openAction,
				Price:        price,
				Quantity:     openQty,
				RealizedPnL:  0,
				Fee:          fee * (openQty / qty),
				Time:         tradeTime,
			}
			result = append(result, openTrade)

			logger.Infof("  🔄 方向翻转：%s %.4f → %s %.4f", closeSide, closeQty, openSide, openQty)
			continue
		}

		// 根据仓位方向和成交买卖侧确定动作
		if math.Abs(posBefore) < EPSILON {
			// 之前无仓位 → 开新仓
			if side == "BUY" {
				positionSide, orderAction = "LONG", "open_long"
			} else {
				positionSide, orderAction = "SHORT", "open_short"
			}
		} else if posBefore > 0 {
			// 原为 LONG
			if side == "BUY" {
				positionSide, orderAction = "LONG", "open_long" // 加多
			} else {
				positionSide, orderAction = "LONG", "close_long" // 减多
			}
		} else {
			// 原为 SHORT（posBefore < 0）
			if side == "BUY" {
				positionSide, orderAction = "SHORT", "close_short" // 减空
			} else {
				positionSide, orderAction = "SHORT", "open_short" // 加空
			}
		}

		trade := tradertypes.TradeRecord{
			TradeID:      fmt.Sprintf("%d", lt.TradeID),
			Symbol:       symbol,
			Side:         side,
			PositionSide: positionSide,
			OrderAction:  orderAction,
			Price:        price,
			Quantity:     qty,
			RealizedPnL:  0, // API 中不可用
			Fee:          fee,
			Time:         time.UnixMilli(lt.Timestamp).UTC(),
		}
		result = append(result, trade)
	}

	return result, nil
}

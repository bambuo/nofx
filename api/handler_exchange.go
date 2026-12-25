package api

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"

	"nofx/config"
	"nofx/crypto"
	"nofx/logger"
	"nofx/store"

	"github.com/gin-gonic/gin"
)

type ExchangeConfig struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	Type      string `json:"type"` // "cex" 或 "dex"
	Enabled   bool   `json:"enabled"`
	APIKey    string `json:"apiKey,omitempty"`
	SecretKey string `json:"secretKey,omitempty"`
	Testnet   bool   `json:"testnet,omitempty"`
}

// SafeExchangeConfig 安全的交易所配置结构（不含敏感信息）
type SafeExchangeConfig struct {
	ID                     string `json:"id"`            // UUID
	ExchangeType           string `json:"exchange_type"` // 支持的交易所："binance"、"bybit"、"okx"、"hyperliquid"、"aster"、"lighter"
	AccountName            string `json:"account_name"`  // 用户定义的账户名称
	Name                   string `json:"name"`          // 显示名称
	Type                   string `json:"type"`          // "cex" 或 "dex"
	Enabled                bool   `json:"enabled"`
	HasAPIKey              bool   `json:"has_api_key"`
	HasSecretKey           bool   `json:"has_secret_key"`
	HasPassphrase          bool   `json:"has_passphrase"`
	HasIndodaxTAPI2APIKey  bool   `json:"has_indodax_tapi2_api_key"`
	HasIndodaxTAPI2Secret  bool   `json:"has_indodax_tapi2_secret_key"`
	Testnet                bool   `json:"testnet,omitempty"`
	HyperliquidWalletAddr  string `json:"hyperliquidWalletAddr"` // Hyperliquid 钱包地址（非敏感）
	HyperliquidUnifiedAcct bool   `json:"hyperliquidUnifiedAccount"`
	HasAsterPrivateKey     bool   `json:"has_aster_private_key"`
	AsterUser              string `json:"asterUser"`         // Aster 用户名（非敏感）
	AsterSigner            string `json:"asterSigner"`       // Aster 签名者（非敏感）
	LighterWalletAddr      string `json:"lighterWalletAddr"` // LIGHTER 钱包地址（非敏感）
	HasLighterPrivateKey   bool   `json:"has_lighter_private_key"`
	HasLighterAPIKey       bool   `json:"has_lighter_api_key_private_key"`
}

func safeExchangeConfigFromStore(exchange *store.Exchange) SafeExchangeConfig {
	return SafeExchangeConfig{
		ID:                     exchange.ID,
		ExchangeType:           exchange.ExchangeType,
		AccountName:            exchange.AccountName,
		Name:                   exchange.Name,
		Type:                   exchange.Type,
		Enabled:                exchange.Enabled,
		HasAPIKey:              exchange.APIKey != "",
		HasSecretKey:           exchange.SecretKey != "",
		HasPassphrase:          exchange.Passphrase != "",
		HasIndodaxTAPI2APIKey:  exchange.IndodaxTAPI2APIKey != "",
		HasIndodaxTAPI2Secret:  exchange.IndodaxTAPI2SecretKey != "",
		Testnet:                exchange.Testnet,
		HyperliquidWalletAddr:  exchange.HyperliquidWalletAddr,
		HyperliquidUnifiedAcct: exchange.HyperliquidUnifiedAcct,
		HasAsterPrivateKey:     exchange.AsterPrivateKey != "",
		AsterUser:              exchange.AsterUser,
		AsterSigner:            exchange.AsterSigner,
		LighterWalletAddr:      exchange.LighterWalletAddr,
		HasLighterPrivateKey:   exchange.LighterPrivateKey != "",
		HasLighterAPIKey:       exchange.LighterAPIKeyPrivateKey != "",
	}
}

// ExchangeConfigUpdate 是单个交易所账户的更新载荷。它是
// 命名类型（而非内联匿名结构体），使 utils.go 中的日志脱敏器
// 保证覆盖每个敏感字段 —— 两种形状之间的漂移曾导致
// passphrase/私钥此前出现在日志中。
type ExchangeConfigUpdate struct {
	Enabled                 bool   `json:"enabled"`
	APIKey                  string `json:"api_key"`
	SecretKey               string `json:"secret_key"`
	Passphrase              string `json:"passphrase"` // OKX 专用
	IndodaxTAPI2APIKey      string `json:"indodax_tapi2_api_key"`
	IndodaxTAPI2SecretKey   string `json:"indodax_tapi2_secret_key"`
	Testnet                 bool   `json:"testnet"`
	HyperliquidWalletAddr   string `json:"hyperliquid_wallet_addr"`
	HyperliquidUnifiedAcct  *bool  `json:"hyperliquid_unified_account"` // 统一账户模式
	AsterUser               string `json:"aster_user"`
	AsterSigner             string `json:"aster_signer"`
	AsterPrivateKey         string `json:"aster_private_key"`
	LighterWalletAddr       string `json:"lighter_wallet_addr"`
	LighterPrivateKey       string `json:"lighter_private_key"`
	LighterAPIKeyPrivateKey string `json:"lighter_api_key_private_key"`
	LighterAPIKeyIndex      int    `json:"lighter_api_key_index"`
}

type UpdateExchangeConfigRequest struct {
	Exchanges map[string]ExchangeConfigUpdate `json:"exchanges"`
}

// CreateExchangeRequest 创建新交易所账户的请求结构
type CreateExchangeRequest struct {
	ExchangeType            string `json:"exchange_type" binding:"required"` // 支持的交易所："binance"、"bybit"、"okx"、"hyperliquid"、"aster"、"lighter"
	AccountName             string `json:"account_name"`                     // 用户定义的账户名称
	Enabled                 bool   `json:"enabled"`
	APIKey                  string `json:"api_key"`
	SecretKey               string `json:"secret_key"`
	Passphrase              string `json:"passphrase"`
	IndodaxTAPI2APIKey      string `json:"indodax_tapi2_api_key"`
	IndodaxTAPI2SecretKey   string `json:"indodax_tapi2_secret_key"`
	Testnet                 bool   `json:"testnet"`
	HyperliquidWalletAddr   string `json:"hyperliquid_wallet_addr"`
	HyperliquidUnifiedAcct  *bool  `json:"hyperliquid_unified_account"` // 统一账户模式：现货作为永续合约保证金
	AsterUser               string `json:"aster_user"`
	AsterSigner             string `json:"aster_signer"`
	AsterPrivateKey         string `json:"aster_private_key"`
	LighterWalletAddr       string `json:"lighter_wallet_addr"`
	LighterPrivateKey       string `json:"lighter_private_key"`
	LighterAPIKeyPrivateKey string `json:"lighter_api_key_private_key"`
	LighterAPIKeyIndex      int    `json:"lighter_api_key_index"`
}

// handleGetExchangeConfigs 获取交易所配置
func (s *Server) handleGetExchangeConfigs(c *gin.Context) {
	userID := c.GetString("user_id")
	logger.Infof("🔍 正在查询用户 %s 的交易所配置", userID)
	exchanges, err := s.store.Exchange().List(userID)
	if err != nil {
		SafeInternalError(c, "Failed to get exchange configs", err)
		return
	}

	// 如果数据库中没有交易所，返回空数组（用户需要创建账户）
	if len(exchanges) == 0 {
		logger.Infof("⚠️ 用户 %s 在数据库中没有交易所配置", userID)
		c.JSON(http.StatusOK, []SafeExchangeConfig{})
		return
	}

	logger.Infof("✅ 找到 %d 个交易所配置", len(exchanges))

	// 转换为安全响应结构，移除敏感信息
	safeExchanges := make([]SafeExchangeConfig, 0, len(exchanges))
	for _, exchange := range exchanges {
		if !store.IsVisibleExchange(exchange) {
			continue
		}
		safeExchanges = append(safeExchanges, safeExchangeConfigFromStore(exchange))
	}

	c.JSON(http.StatusOK, safeExchanges)
}

func effectiveHyperliquidUnifiedAccount(exchangeType string, requested *bool, fallback ...bool) bool {
	if requested != nil {
		return *requested
	}
	if strings.EqualFold(exchangeType, "hyperliquid") {
		if len(fallback) > 0 {
			return fallback[0]
		}
		return true
	}
	return false
}

// handleUpdateExchangeConfigs 更新交易所配置（根据配置同时支持加密和明文）
func (s *Server) handleUpdateExchangeConfigs(c *gin.Context) {
	userID := c.GetString("user_id")
	cfg := config.Get()

	// 读取原始请求体
	bodyBytes, err := c.GetRawData()
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "Failed to read request body"})
		return
	}

	var req UpdateExchangeConfigRequest

	// 检查是否启用了传输加密
	if !cfg.TransportEncryption {
		// 未启用传输加密，接受明文 JSON
		if err := json.Unmarshal(bodyBytes, &req); err != nil {
			logger.Infof("❌ 解析明文 JSON 请求失败：%v", err)
			c.JSON(http.StatusBadRequest, gin.H{"error": "Invalid request format"})
			return
		}
		logger.Infof("📝 收到明文交易所配置（UserID：%s）", userID)
	} else {
		// 已启用传输加密，要求加密载荷
		var encryptedPayload crypto.EncryptedPayload
		if err := json.Unmarshal(bodyBytes, &encryptedPayload); err != nil {
			logger.Infof("❌ 解析加密载荷失败：%v", err)
			c.JSON(http.StatusBadRequest, gin.H{"error": "Invalid request format, encrypted transmission required"})
			return
		}

		// 验证加密数据
		if encryptedPayload.WrappedKey == "" {
			logger.Infof("❌ 检测到未加密请求（UserID：%s）", userID)
			c.JSON(http.StatusBadRequest, gin.H{
				"error":   "This endpoint only supports encrypted transmission, please use encrypted client",
				"code":    "ENCRYPTION_REQUIRED",
				"message": "Encrypted transmission is required for security reasons",
			})
			return
		}

		// 解密数据
		decrypted, err := s.cryptoHandler.cryptoService.DecryptSensitiveData(&encryptedPayload)
		if err != nil {
			logger.Infof("❌ 解密交易所配置失败（UserID：%s）：%v", userID, err)
			c.JSON(http.StatusBadRequest, gin.H{"error": "Failed to decrypt data"})
			return
		}

		// 解析解密后的数据
		if err := json.Unmarshal([]byte(decrypted), &req); err != nil {
			logger.Infof("❌ 解析解密后的数据失败：%v", err)
			c.JSON(http.StatusBadRequest, gin.H{"error": "Failed to parse decrypted data"})
			return
		}
		logger.Infof("🔓 已解密交易所配置数据（UserID：%s）", userID)
	}

	// 更新每个交易所的配置并记录需要重新加载的交易员
	tradersToReload := make(map[string]bool)
	for exchangeID, exchangeData := range req.Exchanges {
		existing, err := s.store.Exchange().GetByID(userID, exchangeID)
		if err != nil {
			SafeInternalError(c, fmt.Sprintf("Load exchange %s", exchangeID), err)
			return
		}
		effectiveAPIKey := strings.TrimSpace(exchangeData.APIKey)
		if effectiveAPIKey == "" {
			effectiveAPIKey = strings.TrimSpace(string(existing.APIKey))
		}
		effectiveSecretKey := strings.TrimSpace(exchangeData.SecretKey)
		if effectiveSecretKey == "" {
			effectiveSecretKey = strings.TrimSpace(string(existing.SecretKey))
		}
		effectivePassphrase := strings.TrimSpace(exchangeData.Passphrase)
		if effectivePassphrase == "" {
			effectivePassphrase = strings.TrimSpace(string(existing.Passphrase))
		}
		effectiveTAPI2APIKey := strings.TrimSpace(exchangeData.IndodaxTAPI2APIKey)
		if effectiveTAPI2APIKey == "" {
			effectiveTAPI2APIKey = strings.TrimSpace(string(existing.IndodaxTAPI2APIKey))
		}
		effectiveTAPI2Secret := strings.TrimSpace(exchangeData.IndodaxTAPI2SecretKey)
		if effectiveTAPI2Secret == "" {
			effectiveTAPI2Secret = strings.TrimSpace(string(existing.IndodaxTAPI2SecretKey))
		}
		if existing.ExchangeType == "indodax" && (effectiveTAPI2APIKey == "") != (effectiveTAPI2Secret == "") {
			SafeBadRequest(c, "Indodax Trade API 2.0 API key and secret key must be configured together")
			return
		}
		effectiveAsterPrivateKey := strings.TrimSpace(exchangeData.AsterPrivateKey)
		if effectiveAsterPrivateKey == "" {
			effectiveAsterPrivateKey = strings.TrimSpace(string(existing.AsterPrivateKey))
		}
		effectiveLighterAPIKeyPrivateKey := strings.TrimSpace(exchangeData.LighterAPIKeyPrivateKey)
		if effectiveLighterAPIKeyPrivateKey == "" {
			effectiveLighterAPIKeyPrivateKey = strings.TrimSpace(string(existing.LighterAPIKeyPrivateKey))
		}
		effectiveHyperliquidWalletAddr := strings.TrimSpace(exchangeData.HyperliquidWalletAddr)
		if effectiveHyperliquidWalletAddr == "" {
			effectiveHyperliquidWalletAddr = strings.TrimSpace(existing.HyperliquidWalletAddr)
		}
		effectiveAsterUser := strings.TrimSpace(exchangeData.AsterUser)
		if effectiveAsterUser == "" {
			effectiveAsterUser = strings.TrimSpace(existing.AsterUser)
		}
		effectiveAsterSigner := strings.TrimSpace(exchangeData.AsterSigner)
		if effectiveAsterSigner == "" {
			effectiveAsterSigner = strings.TrimSpace(existing.AsterSigner)
		}
		effectiveLighterWalletAddr := strings.TrimSpace(exchangeData.LighterWalletAddr)
		if effectiveLighterWalletAddr == "" {
			effectiveLighterWalletAddr = strings.TrimSpace(existing.LighterWalletAddr)
		}
		effectiveHyperliquidUnifiedAcct := effectiveHyperliquidUnifiedAccount(
			existing.ExchangeType,
			exchangeData.HyperliquidUnifiedAcct,
			existing.HyperliquidUnifiedAcct,
		)

		if missing := store.MissingRequiredExchangeCredentialFields(
			existing.ExchangeType,
			effectiveAPIKey,
			effectiveSecretKey,
			effectivePassphrase,
			effectiveHyperliquidWalletAddr,
			effectiveAsterUser,
			effectiveAsterSigner,
			effectiveAsterPrivateKey,
			effectiveLighterWalletAddr,
			effectiveLighterAPIKeyPrivateKey,
		); len(missing) > 0 {
			c.JSON(http.StatusBadRequest, gin.H{
				"error":          fmt.Sprintf("Missing required exchange fields: %s", strings.Join(missing, ", ")),
				"missing_fields": missing,
			})
			return
		}

		// 更新前查找使用此交易所的交易员
		traders, _ := s.store.Trader().ListByExchangeID(userID, exchangeID)
		for _, t := range traders {
			tradersToReload[t.ID] = true
		}

		err = s.store.Exchange().Update(userID, exchangeID, true, exchangeData.APIKey, exchangeData.SecretKey, exchangeData.Passphrase, exchangeData.Testnet, effectiveHyperliquidWalletAddr, effectiveHyperliquidUnifiedAcct, effectiveAsterUser, effectiveAsterSigner, exchangeData.AsterPrivateKey, effectiveLighterWalletAddr, exchangeData.LighterPrivateKey, exchangeData.LighterAPIKeyPrivateKey, exchangeData.LighterAPIKeyIndex)
		if err != nil {
			SafeInternalError(c, fmt.Sprintf("Update exchange %s", exchangeID), err)
			return
		}
		if existing.ExchangeType == "indodax" && effectiveTAPI2APIKey != "" {
			if err := s.store.Exchange().SetIndodaxTAPI2Credentials(userID, exchangeID, effectiveTAPI2APIKey, effectiveTAPI2Secret); err != nil {
				SafeInternalError(c, fmt.Sprintf("Update Indodax Trade API 2.0 credentials for %s", exchangeID), err)
				return
			}
		}
	}

	s.exchangeAccountStateCache.Invalidate(userID)

	// 重新加载前先从内存移除受影响的交易员，以读取新配置
	for traderID := range tradersToReload {
		logger.Infof("🔄 正在从内存移除交易员 %s，以使用新的交易所配置重新加载", traderID)
		s.traderManager.RemoveTrader(traderID)
	}

	// 重新加载此用户的所有交易员，使新配置立即生效
	err = s.traderManager.LoadUserTradersFromStore(s.store, userID)
	if err != nil {
		logger.Infof("⚠️ 重新加载用户交易员到内存失败：%v", err)
		// 不要在此返回错误，因为交易所配置已成功更新到数据库
	}

	logger.Infof("✓ 交易所配置已更新：%+v", SanitizeExchangeConfigForLog(req.Exchanges))
	c.JSON(http.StatusOK, gin.H{"message": "Exchange configuration updated"})
}

// handleCreateExchange 创建新的交易所账户
func (s *Server) handleCreateExchange(c *gin.Context) {
	userID := c.GetString("user_id")
	cfg := config.Get()

	// 读取原始请求体
	bodyBytes, err := c.GetRawData()
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "Failed to read request body"})
		return
	}

	var req CreateExchangeRequest

	// 检查是否启用了传输加密
	if !cfg.TransportEncryption {
		// 未启用传输加密，接受明文 JSON
		if err := json.Unmarshal(bodyBytes, &req); err != nil {
			logger.Infof("❌ 解析明文 JSON 请求失败：%v", err)
			c.JSON(http.StatusBadRequest, gin.H{"error": "Invalid request format"})
			return
		}
	} else {
		// 已启用传输加密，要求加密载荷
		var encryptedPayload crypto.EncryptedPayload
		if err := json.Unmarshal(bodyBytes, &encryptedPayload); err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": "Invalid request format, encrypted transmission required"})
			return
		}

		if encryptedPayload.WrappedKey == "" {
			c.JSON(http.StatusBadRequest, gin.H{
				"error":   "This endpoint only supports encrypted transmission",
				"code":    "ENCRYPTION_REQUIRED",
				"message": "Encrypted transmission is required for security reasons",
			})
			return
		}

		decrypted, err := s.cryptoHandler.cryptoService.DecryptSensitiveData(&encryptedPayload)
		if err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": "Failed to decrypt data"})
			return
		}

		if err := json.Unmarshal([]byte(decrypted), &req); err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": "Failed to parse decrypted data"})
			return
		}
	}

	// 校验交易所类型
	validTypes := map[string]bool{
		"binance": true, "bybit": true, "okx": true, "bitget": true,
		"hyperliquid": true, "aster": true, "lighter": true, "gate": true, "kucoin": true, "indodax": true,
	}
	if !validTypes[req.ExchangeType] {
		c.JSON(http.StatusBadRequest, gin.H{"error": fmt.Sprintf("Invalid exchange type: %s", req.ExchangeType)})
		return
	}
	if missing := store.MissingRequiredExchangeCredentialFields(
		req.ExchangeType,
		req.APIKey,
		req.SecretKey,
		req.Passphrase,
		req.HyperliquidWalletAddr,
		req.AsterUser,
		req.AsterSigner,
		req.AsterPrivateKey,
		req.LighterWalletAddr,
		req.LighterAPIKeyPrivateKey,
	); len(missing) > 0 {
		c.JSON(http.StatusBadRequest, gin.H{
			"error":          fmt.Sprintf("Missing required exchange fields: %s", strings.Join(missing, ", ")),
			"missing_fields": missing,
		})
		return
	}

	tapi2APIKey := strings.TrimSpace(req.IndodaxTAPI2APIKey)
	tapi2Secret := strings.TrimSpace(req.IndodaxTAPI2SecretKey)
	if req.ExchangeType == "indodax" && (tapi2APIKey == "") != (tapi2Secret == "") {
		SafeBadRequest(c, "Indodax Trade API 2.0 API key and secret key must be configured together")
		return
	}
	// 交易所配置只在完整时持久化；持久化后的配置始终处于启用状态。
	effectiveHyperliquidUnifiedAcct := effectiveHyperliquidUnifiedAccount(req.ExchangeType, req.HyperliquidUnifiedAcct)
	id, err := s.store.Exchange().Create(
		userID, req.ExchangeType, req.AccountName, true,
		req.APIKey, req.SecretKey, req.Passphrase, req.Testnet,
		req.HyperliquidWalletAddr, effectiveHyperliquidUnifiedAcct,
		req.AsterUser, req.AsterSigner, req.AsterPrivateKey,
		req.LighterWalletAddr, req.LighterPrivateKey, req.LighterAPIKeyPrivateKey, req.LighterAPIKeyIndex,
	)
	if err != nil {
		logger.Infof("❌ 创建交易所账户失败：%v", err)
		SafeInternalError(c, "Failed to create exchange account", err)
		return
	}
	if req.ExchangeType == "indodax" && tapi2APIKey != "" {
		if err := s.store.Exchange().SetIndodaxTAPI2Credentials(userID, id, tapi2APIKey, tapi2Secret); err != nil {
			SafeInternalError(c, "Save Indodax Trade API 2.0 credentials", err)
			return
		}
	}

	s.exchangeAccountStateCache.Invalidate(userID)

	logger.Infof("✓ 已创建交易所账户：type=%s，name=%s，id=%s", req.ExchangeType, req.AccountName, id)
	c.JSON(http.StatusOK, gin.H{
		"message": "Exchange account created",
		"id":      id,
	})
}

// handleDeleteExchange 删除交易所账户
func (s *Server) handleDeleteExchange(c *gin.Context) {
	userID := c.GetString("user_id")
	exchangeID := c.Param("id")

	if exchangeID == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "Exchange ID is required"})
		return
	}

	// 检查是否有交易员正在使用此交易所
	traders, err := s.store.Trader().List(userID)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to check traders"})
		return
	}

	for _, trader := range traders {
		if trader.ExchangeID == exchangeID {
			c.JSON(http.StatusBadRequest, gin.H{
				"error":       "Cannot delete exchange account that is in use by traders",
				"trader_id":   trader.ID,
				"trader_name": trader.Name,
			})
			return
		}
	}

	// 删除交易所账户
	err = s.store.Exchange().Delete(userID, exchangeID)
	if err != nil {
		logger.Infof("❌ 删除交易所账户失败：%v", err)
		SafeInternalError(c, "Failed to delete exchange account", err)
		return
	}

	s.exchangeAccountStateCache.Invalidate(userID)

	logger.Infof("✓ 已删除交易所账户：id=%s", exchangeID)
	c.JSON(http.StatusOK, gin.H{"message": "Exchange account deleted"})
}

// handleGetSupportedExchanges 获取系统支持的交易所列表
func (s *Server) handleGetSupportedExchanges(c *gin.Context) {
	// 返回受支持交易所类型的静态列表
	// 注意：受支持交易所的 ID 为空（它们是模板，并非实际账户）
	supportedExchanges := []SafeExchangeConfig{
		{ExchangeType: "binance", Name: "Binance Futures", Type: "cex"},
		{ExchangeType: "bybit", Name: "Bybit Futures", Type: "cex"},
		{ExchangeType: "okx", Name: "OKX Futures", Type: "cex"},
		{ExchangeType: "gate", Name: "Gate.io Futures", Type: "cex"},
		{ExchangeType: "kucoin", Name: "KuCoin Futures", Type: "cex"},
		{ExchangeType: "hyperliquid", Name: "Hyperliquid", Type: "dex"},
		{ExchangeType: "aster", Name: "Aster DEX", Type: "dex"},
		{ExchangeType: "lighter", Name: "LIGHTER DEX", Type: "dex"},
		{ExchangeType: "alpaca", Name: "Alpaca (US Stocks)", Type: "stock"},
		{ExchangeType: "forex", Name: "Forex (TwelveData)", Type: "forex"},
		{ExchangeType: "metals", Name: "Metals (TwelveData)", Type: "metals"},
	}

	c.JSON(http.StatusOK, supportedExchanges)
}

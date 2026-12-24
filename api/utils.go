package api

import "strings"

// MaskSensitiveString 脱敏字符串，仅显示前 4 个和后 4 个字符
// 用于脱敏 API Key、Secret Key、Private Key 等敏感信息
func MaskSensitiveString(s string) string {
	if s == "" {
		return ""
	}
	length := len(s)
	if length <= 8 {
		return "****" // 字符串过短，全部隐藏
	}
	return s[:4] + "****" + s[length-4:]
}

// SanitizeModelConfigForLog 为日志输出脱敏模型配置。
// 使用与请求处理器相同的 ModelConfigUpdate 类型，使两者
// 永远不会失去同步。
func SanitizeModelConfigForLog(models map[string]ModelConfigUpdate) map[string]any {
	safe := make(map[string]any)
	for modelID, cfg := range models {
		safe[modelID] = map[string]any{
			"enabled":           cfg.Enabled,
			"api_key":           MaskSensitiveString(cfg.APIKey),
			"custom_api_url":    cfg.CustomAPIURL,
			"custom_model_name": cfg.CustomModelName,
		}
	}
	return safe
}

// SanitizeExchangeConfigForLog 为日志输出脱敏交易所配置。
// 使用与请求处理器相同的 ExchangeConfigUpdate 类型，确保每个
// 敏感字段都会脱敏 —— 在请求类型中添加字段却不在此处脱敏，
// 虽然不会让此辅助函数编译失败，但更重要的是
// 保持脱敏覆盖完整。
func SanitizeExchangeConfigForLog(exchanges map[string]ExchangeConfigUpdate) map[string]any {
	safe := make(map[string]any)
	for exchangeID, cfg := range exchanges {
		safeExchange := map[string]any{
			"enabled": cfg.Enabled,
			"testnet": cfg.Testnet,
		}

		// 仅在敏感字段有值时添加其脱敏值
		if cfg.APIKey != "" {
			safeExchange["api_key"] = MaskSensitiveString(cfg.APIKey)
		}
		if cfg.SecretKey != "" {
			safeExchange["secret_key"] = MaskSensitiveString(cfg.SecretKey)
		}
		if cfg.Passphrase != "" {
			safeExchange["passphrase"] = MaskSensitiveString(cfg.Passphrase)
		}
		if cfg.AsterPrivateKey != "" {
			safeExchange["aster_private_key"] = MaskSensitiveString(cfg.AsterPrivateKey)
		}
		if cfg.LighterPrivateKey != "" {
			safeExchange["lighter_private_key"] = MaskSensitiveString(cfg.LighterPrivateKey)
		}
		if cfg.LighterAPIKeyPrivateKey != "" {
			safeExchange["lighter_api_key_private_key"] = MaskSensitiveString(cfg.LighterAPIKeyPrivateKey)
		}

		// 直接添加非敏感字段
		if cfg.HyperliquidWalletAddr != "" {
			safeExchange["hyperliquid_wallet_addr"] = cfg.HyperliquidWalletAddr
		}
		if cfg.AsterUser != "" {
			safeExchange["aster_user"] = cfg.AsterUser
		}
		if cfg.AsterSigner != "" {
			safeExchange["aster_signer"] = cfg.AsterSigner
		}
		if cfg.LighterWalletAddr != "" {
			safeExchange["lighter_wallet_addr"] = cfg.LighterWalletAddr
		}

		safe[exchangeID] = safeExchange
	}
	return safe
}

// MaskEmail 脱敏 email 地址，保留前 2 个字符和域名部分
func MaskEmail(email string) string {
	if email == "" {
		return ""
	}
	parts := strings.Split(email, "@")
	if len(parts) != 2 {
		return "****" // 格式不正确
	}
	username := parts[0]
	domain := parts[1]
	if len(username) <= 2 {
		return "**@" + domain
	}
	return username[:2] + "****@" + domain
}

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
type SanitizedModelConfig struct {
	Enabled         bool   `json:"enabled"`
	APIKey          string `json:"api_key"`
	CustomAPIURL    string `json:"custom_api_url"`
	CustomModelName string `json:"custom_model_name"`
}

func SanitizeModelConfigForLog(models map[string]ModelConfigUpdate) map[string]SanitizedModelConfig {
	safe := make(map[string]SanitizedModelConfig, len(models))
	for modelID, cfg := range models {
		safe[modelID] = SanitizedModelConfig{
			Enabled: cfg.Enabled, APIKey: MaskSensitiveString(cfg.APIKey),
			CustomAPIURL: cfg.CustomAPIURL, CustomModelName: cfg.CustomModelName,
		}
	}
	return safe
}

type SanitizedExchangeConfig struct {
	Enabled              bool   `json:"enabled"`
	Testnet              bool   `json:"testnet"`
	APIKey               string `json:"api_key,omitempty"`
	SecretKey            string `json:"secret_key,omitempty"`
	Passphrase           string `json:"passphrase,omitempty"`
	IndodaxTAPI2APIKey   string `json:"indodax_tapi2_api_key,omitempty"`
	IndodaxTAPI2Secret   string `json:"indodax_tapi2_secret_key,omitempty"`
	AsterPrivateKey      string `json:"aster_private_key,omitempty"`
	LighterPrivateKey    string `json:"lighter_private_key,omitempty"`
	LighterAPIKeyPrivate string `json:"lighter_api_key_private_key,omitempty"`
	HyperliquidWallet    string `json:"hyperliquid_wallet_addr,omitempty"`
	AsterUser            string `json:"aster_user,omitempty"`
	AsterSigner          string `json:"aster_signer,omitempty"`
	LighterWallet        string `json:"lighter_wallet_addr,omitempty"`
}

// SanitizeExchangeConfigForLog 为日志输出脱敏交易所配置。
// 使用与请求处理器相同的 ExchangeConfigUpdate 类型，确保每个
// 敏感字段都会脱敏 —— 在请求类型中添加字段却不在此处脱敏，
// 虽然不会让此辅助函数编译失败，但更重要的是
// 保持脱敏覆盖完整。
func SanitizeExchangeConfigForLog(exchanges map[string]ExchangeConfigUpdate) map[string]SanitizedExchangeConfig {
	safe := make(map[string]SanitizedExchangeConfig, len(exchanges))
	for exchangeID, cfg := range exchanges {
		safeExchange := SanitizedExchangeConfig{Enabled: cfg.Enabled, Testnet: cfg.Testnet}

		// 仅在敏感字段有值时添加其脱敏值
		if cfg.APIKey != "" {
			safeExchange.APIKey = MaskSensitiveString(cfg.APIKey)
		}
		if cfg.SecretKey != "" {
			safeExchange.SecretKey = MaskSensitiveString(cfg.SecretKey)
		}
		if cfg.Passphrase != "" {
			safeExchange.Passphrase = MaskSensitiveString(cfg.Passphrase)
		}
		if cfg.IndodaxTAPI2APIKey != "" {
			safeExchange.IndodaxTAPI2APIKey = MaskSensitiveString(cfg.IndodaxTAPI2APIKey)
		}
		if cfg.IndodaxTAPI2SecretKey != "" {
			safeExchange.IndodaxTAPI2Secret = MaskSensitiveString(cfg.IndodaxTAPI2SecretKey)
		}
		if cfg.AsterPrivateKey != "" {
			safeExchange.AsterPrivateKey = MaskSensitiveString(cfg.AsterPrivateKey)
		}
		if cfg.LighterPrivateKey != "" {
			safeExchange.LighterPrivateKey = MaskSensitiveString(cfg.LighterPrivateKey)
		}
		if cfg.LighterAPIKeyPrivateKey != "" {
			safeExchange.LighterAPIKeyPrivate = MaskSensitiveString(cfg.LighterAPIKeyPrivateKey)
		}

		// 直接添加非敏感字段
		if cfg.HyperliquidWalletAddr != "" {
			safeExchange.HyperliquidWallet = cfg.HyperliquidWalletAddr
		}
		if cfg.AsterUser != "" {
			safeExchange.AsterUser = cfg.AsterUser
		}
		if cfg.AsterSigner != "" {
			safeExchange.AsterSigner = cfg.AsterSigner
		}
		if cfg.LighterWalletAddr != "" {
			safeExchange.LighterWallet = cfg.LighterWalletAddr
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

package api

import (
	"net/http"
	"nofx/config"
	"nofx/crypto"

	"github.com/gin-gonic/gin"
)

// CryptoHandler 加密 API 处理器
type CryptoHandler struct {
	cryptoService *crypto.CryptoService
}

// NewCryptoHandler 创建加密处理器
func NewCryptoHandler(cryptoService *crypto.CryptoService) *CryptoHandler {
	return &CryptoHandler{
		cryptoService: cryptoService,
	}
}

// ==================== 加密配置端点 ====================

// HandleGetCryptoConfig 获取加密配置
func (h *CryptoHandler) HandleGetCryptoConfig(c *gin.Context) {
	cfg := config.Get()
	c.JSON(http.StatusOK, gin.H{
		"transport_encryption": cfg.TransportEncryption,
	})
}

// ==================== 公钥端点 ====================

// HandleGetPublicKey 获取服务器公钥
func (h *CryptoHandler) HandleGetPublicKey(c *gin.Context) {
	cfg := config.Get()
	if !cfg.TransportEncryption {
		c.JSON(http.StatusOK, gin.H{
			"public_key":           "",
			"algorithm":            "",
			"transport_encryption": false,
		})
		return
	}

	publicKey := h.cryptoService.GetPublicKeyPEM()
	c.JSON(http.StatusOK, gin.H{
		"public_key":           publicKey,
		"algorithm":            "RSA-OAEP-2048",
		"transport_encryption": true,
	})
}

// ==================== 加密数据解密 ====================
//
// 安全：特意不提供公开解密端点。传输
// 加密是单向的 —— 客户端用服务器 RSA 公钥加密敏感字段，
// 由已认证的配置更新处理器
// （即 handleUpdateModelConfigs / handleUpdateExchangeConfigs / handleCreateExchange 等处理器）
// 在服务端通过 cryptoService.DecryptSensitiveData 解密。如果暴露
// 通用解密路由，服务器会成为解密预言机，任何未认证调用方都能
// 用它恢复截获密文的明文，从而彻底破坏整个传输加密层。
// （传输加密因此失效。）

// ==================== 审计日志查询端点 ====================

// 审计日志功能已移除，当前简化实现不需要

// ==================== 工具函数 ====================

// isValidPrivateKey 校验私钥格式
func isValidPrivateKey(key string) bool {
	// EVM 私钥：64 个十六进制字符（可选 0x 前缀）
	if len(key) == 64 || (len(key) == 66 && key[:2] == "0x") {
		return true
	}
	// TODO：为其他链添加校验
	return false
}

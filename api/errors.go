package api

import (
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"
	"nofx/logger"
)

type APIErrorResponse struct {
	Error       string            `json:"error"`
	ErrorKey    string            `json:"error_key,omitempty"`
	ErrorParams map[string]string `json:"error_params,omitempty"`
}

func writeAPIError(c *gin.Context, statusCode int, publicMsg, errorKey string, errorParams map[string]string) {
	resp := APIErrorResponse{
		Error: publicMsg,
	}
	if errorKey != "" {
		resp.ErrorKey = errorKey
	}
	if len(errorParams) > 0 {
		resp.ErrorParams = errorParams
	}
	c.JSON(statusCode, resp)
}

// SafeError 返回安全错误消息，不暴露内部细节
// 它记录实际错误以供调试，但向客户端返回通用消息
func SafeError(c *gin.Context, statusCode int, publicMsg string, internalErr error) {
	// 在内部记录实际错误
	if internalErr != nil {
		logger.Errorf("[API Error] %s: %v", publicMsg, internalErr)
	}

	writeAPIError(c, statusCode, publicMsg, "", nil)
}

func SafeErrorWithDetails(c *gin.Context, statusCode int, publicMsg, errorKey string, errorParams map[string]string, internalErr error) {
	if internalErr != nil {
		logger.Errorf("[API Error] %s: %v", publicMsg, internalErr)
	}

	writeAPIError(c, statusCode, publicMsg, errorKey, errorParams)
}

// SafeInternalError 记录内部错误并返回通用消息
func SafeInternalError(c *gin.Context, operation string, err error) {
	logger.Errorf("[Internal Error] %s: %v", operation, err)
	writeAPIError(c, http.StatusInternalServerError, operation+" failed", "", nil)
}

// SafeBadRequest 返回安全的错误请求错误
// 对于校验错误，可以更具体，因为它们涉及用户输入
func SafeBadRequest(c *gin.Context, msg string) {
	writeAPIError(c, http.StatusBadRequest, msg, "", nil)
}

func SafeBadRequestWithDetails(c *gin.Context, msg, errorKey string, errorParams map[string]string) {
	writeAPIError(c, http.StatusBadRequest, msg, errorKey, errorParams)
}

// SafeNotFound 返回通用未找到错误
func SafeNotFound(c *gin.Context, resource string) {
	writeAPIError(c, http.StatusNotFound, resource+" not found", "", nil)
}

// SafeUnauthorized 返回未授权错误
func SafeUnauthorized(c *gin.Context) {
	writeAPIError(c, http.StatusUnauthorized, "Unauthorized", "", nil)
}

// SafeForbidden 返回禁止访问错误
func SafeForbidden(c *gin.Context, msg string) {
	writeAPIError(c, http.StatusForbidden, msg, "", nil)
}

// IsSensitiveError 检查错误消息是否包含敏感信息
func IsSensitiveError(err error) bool {
	if err == nil {
		return false
	}
	errMsg := strings.ToLower(err.Error())

	sensitivePatterns := []string{
		// Database
		"postgres", "mysql", "sqlite", "database", "sql",
		"connection", "connect", "failed to connect",
		// Network
		"dial", "tcp", "udp", "socket", "timeout",
		// 服务器信息
		"127.0.0.1", "localhost", "0.0.0.0",
		// 文件系统
		"no such file", "permission denied", "open /",
		// Credentials
		"password", "user=", "host=", "port=",
		// Internal
		"panic", "runtime error", "stack trace",
	}

	for _, pattern := range sensitivePatterns {
		if strings.Contains(errMsg, pattern) {
			return true
		}
	}

	// 检查 IP 地址（简单模式）
	if strings.Contains(errMsg, ":") && (strings.Contains(errMsg, ".") || strings.Contains(errMsg, "::")) {
		return true
	}

	return false
}

// SanitizeError 在安全时返回错误消息，否则返回通用消息
func SanitizeError(err error, fallbackMsg string) string {
	if err == nil {
		return fallbackMsg
	}
	if IsSensitiveError(err) {
		return fallbackMsg
	}
	return err.Error()
}

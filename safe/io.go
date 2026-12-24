// safe 包提供安全的 I/O 辅助函数。
package safe

import (
	"fmt"
	"io"
)

// MaxResponseBody 是 HTTP 响应体的默认最大大小（10MB）。
const MaxResponseBody = 10 * 1024 * 1024

// ReadAllLimited 从 r 读取最多 maxBytes 字节。
// 如果 maxBytes <= 0，则默认使用 MaxResponseBody（10MB）。
// 响应超过限制时返回错误。
func ReadAllLimited(r io.Reader, maxBytes ...int64) ([]byte, error) {
	limit := int64(MaxResponseBody)
	if len(maxBytes) > 0 && maxBytes[0] > 0 {
		limit = maxBytes[0]
	}
	lr := io.LimitReader(r, limit+1)
	data, err := io.ReadAll(lr)
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > limit {
		return nil, fmt.Errorf("response body exceeds %d bytes limit", limit)
	}
	return data, nil
}

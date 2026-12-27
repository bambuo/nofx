// Package apidocs 维护 HTTP 路由文档注册表，供 LLM 系统提示词注入等场景使用。
//
// 独立于 api 包，避免通道适配器（如 telegram）为了读取文档而反向依赖 HTTP 层。
// api 包在注册路由时写入，其他层只读。
package apidocs

import (
	"fmt"
	"strings"
	"sync"
)

// RouteDoc 保存单个 API 路由的文档。
type RouteDoc struct {
	Method      string
	Path        string
	Description string
	Schema      string // 可选：完整参数/请求体 schema 文档
}

var (
	mu       sync.RWMutex
	registry []RouteDoc
)

// Register 追加一条路由文档（由 api 包在注册路由时调用）。
func Register(doc RouteDoc) {
	mu.Lock()
	registry = append(registry, doc)
	mu.Unlock()
}

// Reset 清空路由文档注册表（供测试隔离使用）。
func Reset() {
	mu.Lock()
	registry = nil
	mu.Unlock()
}

// GetAPIDocs 返回格式化后的 API 文档（明文路由表 + schema）。
func GetAPIDocs() string {
	mu.RLock()
	defer mu.RUnlock()

	var sb strings.Builder
	for _, r := range registry {
		sb.WriteString(fmt.Sprintf("%-8s %s\n", r.Method, r.Path))
		sb.WriteString(fmt.Sprintf("         %s\n", r.Description))
		if r.Schema != "" {
			// 为提升可读性缩进 schema 的每一行
			for line := range strings.SplitSeq(strings.TrimSpace(r.Schema), "\n") {
				sb.WriteString("         ")
				sb.WriteString(line)
				sb.WriteByte('\n')
			}
		}
		sb.WriteByte('\n')
	}
	return sb.String()
}

package api

import (
	"fmt"
	"strings"

	"github.com/gin-gonic/gin"
)

// RouteDoc 保存单个 API 路由的文档。
type RouteDoc struct {
	Method      string
	Path        string
	Description string
	Schema      string // 可选：完整参数/请求体 schema 文档
}

// routeRegistry 存储所有已记录路由，通过 setupRoutes 中的 s.route() 调用填充。
var routeRegistry []RouteDoc

// route 注册 HTTP 路由并提供单行描述。
func (s *Server) route(g *gin.RouterGroup, method, path, description string, h gin.HandlerFunc) {
	s.routeWithSchema(g, method, path, description, "", h)
}

// routeWithSchema 注册 HTTP 路由并提供完整参数 schema 文档。
// schema 会原样注入 LLM 看到的 API 文档。
func (s *Server) routeWithSchema(g *gin.RouterGroup, method, path, description, schema string, h gin.HandlerFunc) {
	fullPath := strings.TrimSuffix(g.BasePath(), "/") + "/" + strings.TrimPrefix(path, "/")
	routeRegistry = append(routeRegistry, RouteDoc{
		Method:      method,
		Path:        fullPath,
		Description: description,
		Schema:      schema,
	})
	switch method {
	case "GET":
		g.GET(path, h)
	case "POST":
		g.POST(path, h)
	case "PUT":
		g.PUT(path, h)
	case "DELETE":
		g.DELETE(path, h)
	}
}

// routeConfirmable 注册一条需要双阶段确认的高风险写路由：确认中间件
// 在处理器之前执行，注册文档保持与普通路由一致（LLM schema 不变，
// 确认语义由 confirmation_required 响应承载）。
func (s *Server) routeConfirmable(g *gin.RouterGroup, method, path, description, schema string, spec *confirmationSpec, h gin.HandlerFunc) {
	fullPath := strings.TrimSuffix(g.BasePath(), "/") + "/" + strings.TrimPrefix(path, "/")
	routeRegistry = append(routeRegistry, RouteDoc{
		Method:      method,
		Path:        fullPath,
		Description: description + " (server-side confirmation)",
		Schema:      schema,
	})
	switch method {
	case "POST":
		g.POST(path, s.confirmable(spec), h)
	case "PUT":
		g.PUT(path, s.confirmable(spec), h)
	case "DELETE":
		g.DELETE(path, s.confirmable(spec), h)
	default:
		panic(fmt.Sprintf("routeConfirmable only supports write methods, got %s %s", method, path))
	}
}

// GetAPIDocs 返回格式化 API 文档，供注入 LLM 系统提示词。
// 带 schema 文档的路由包含完整参数详情。
func GetAPIDocs() string {
	var sb strings.Builder
	for _, r := range routeRegistry {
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

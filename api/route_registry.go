package api

import (
	"fmt"
	"strings"

	"nofx/apidocs"

	"github.com/gin-gonic/gin"
)

// route 注册 HTTP 路由并提供单行描述。
func (s *Server) route(g *gin.RouterGroup, method, path, description string, h gin.HandlerFunc) {
	s.routeWithSchema(g, method, path, description, "", h)
}

// routeWithSchema 注册 HTTP 路由并提供完整参数 schema 文档。
// schema 会原样注入 LLM 看到的 API 文档（路由文档注册表由 apidocs 包承载）。
func (s *Server) routeWithSchema(g *gin.RouterGroup, method, path, description, schema string, h gin.HandlerFunc) {
	fullPath := strings.TrimSuffix(g.BasePath(), "/") + "/" + strings.TrimPrefix(path, "/")
	apidocs.Register(apidocs.RouteDoc{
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
	apidocs.Register(apidocs.RouteDoc{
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

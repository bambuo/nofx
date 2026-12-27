package apidocs

import (
	"strings"
	"sync"
	"testing"
)

func TestRegisterAndGetAPIDocs(t *testing.T) {
	Reset()
	t.Cleanup(Reset)

	Register(RouteDoc{Method: "GET", Path: "/api/health", Description: "健康检查"})
	Register(RouteDoc{
		Method:      "POST",
		Path:        "/api/traders",
		Description: "Create trader",
		Schema:      "Body: {\n  \"name\": \"<string>\"\n}",
	})

	docs := GetAPIDocs()
	for _, want := range []string{
		"GET      /api/health",
		"健康检查",
		"POST     /api/traders",
		"Create trader",
		"         Body: {",
		"           \"name\": \"<string>\"",
		"         }",
	} {
		if !strings.Contains(docs, want) {
			t.Fatalf("API 文档缺少 %q：\n%s", want, docs)
		}
	}

	Reset()
	if got := GetAPIDocs(); got != "" {
		t.Fatalf("Reset 后应为空文档，实际：%q", got)
	}
}

func TestConcurrentRegisterAndRead(t *testing.T) {
	Reset()
	t.Cleanup(Reset)

	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			Register(RouteDoc{Method: "GET", Path: "/api/x", Description: "d"})
			_ = GetAPIDocs()
		}()
	}
	wg.Wait()
	if !strings.Contains(GetAPIDocs(), "/api/x") {
		t.Fatal("并发注册后文档应可读")
	}
}

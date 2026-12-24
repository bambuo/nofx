package mcp

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestCallWithMessagesContextCancelsInFlightHTTPRequest(t *testing.T) {
	started := make(chan struct{}, 1)
	release := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case started <- struct{}{}:
		default:
		}
		select {
		case <-r.Context().Done():
		case <-release:
		}
	}))
	defer server.Close()
	defer close(release)

	client := NewClient(
		WithLogger(NewMockLogger()),
		WithHTTPClient(server.Client()),
		WithAPIKey("test-key"),
		WithProvider(ProviderCustom),
		WithBaseURL(server.URL),
		WithUseFullURL(true),
		WithMaxRetries(1),
	)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	result := make(chan error, 1)
	contextual, ok := client.(ContextAIClient)
	if !ok {
		t.Fatal("默认客户端应实现 ContextAIClient")
	}
	go func() {
		_, err := contextual.CallWithMessagesContext(ctx, "system", "user")
		result <- err
	}()

	select {
	case <-started:
	case earlyErr := <-result:
		t.Fatalf("请求在到达服务器前失败：%v", earlyErr)
	case <-time.After(time.Second):
		t.Fatal("请求未到达测试服务器")
	}
	cancel()
	select {
	case err := <-result:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("取消后应返回 context.Canceled，实际：%v", err)
		}
	case <-time.After(time.Second):
		t.Fatal("MCP 请求未随 context 取消返回")
	}
}

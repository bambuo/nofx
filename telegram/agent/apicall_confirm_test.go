package agent

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
)

// TestAPICallToolPassesConfirmToken：确认重放必须携带 X-Confirm-Token 头，
// 普通调用不得携带。
func TestAPICallToolPassesConfirmToken(t *testing.T) {
	var gotToken string
	var plainCallToken string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/traders/tr-1/start" {
			if r.Header.Get("X-Confirm-Token") != "" {
				gotToken = r.Header.Get("X-Confirm-Token")
			} else {
				plainCallToken = "<empty>"
			}
		}
		w.WriteHeader(http.StatusOK)
		w.Write([]byte(`{"message":"Trader started"}`)) //nolint:errcheck
	}))
	defer srv.Close()

	var port int
	if _, err := fmt.Sscanf(srv.Listener.Addr().String(), "127.0.0.1:%d", &port); err != nil {
		t.Fatalf("parse port: %v", err)
	}
	tool := newAPICallTool(port, "tok")

	// 无令牌的首次调用。
	tool.execute(&apiRequest{Method: "POST", Path: "/api/traders/tr-1/start"})
	if plainCallToken != "<empty>" {
		t.Fatalf("first call must not carry a confirmation token, got %q", plainCallToken)
	}

	// 用户确认后的重放。
	tool.execute(&apiRequest{Method: "POST", Path: "/api/traders/tr-1/start", ConfirmToken: "preview-123"})
	if gotToken != "preview-123" {
		t.Fatalf("replay must forward X-Confirm-Token, got %q", gotToken)
	}
}

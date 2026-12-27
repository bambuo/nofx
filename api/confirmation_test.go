package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"nofx/assistant"
	"nofx/store"

	"github.com/gin-gonic/gin"
)

func newConfirmTestServer(t *testing.T, enabled bool) (*Server, *store.Store) {
	t.Helper()
	st, err := store.New(filepath.Join(t.TempDir(), "confirm.db"))
	if err != nil {
		t.Fatalf("store.New: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	svc, err := assistant.NewService(st, nil)
	if err != nil {
		t.Fatalf("assistant.NewService: %v", err)
	}
	return &Server{
		store:                st,
		assistant:            svc,
		requireConfirmations: func() bool { return enabled },
	}, st
}

func newConfirmRouter(s *Server, calls *int) *gin.Engine {
	gin.SetMode(gin.TestMode)
	router := gin.New()
	// 生产环境由 authMiddleware 注入 user_id；测试里直接模拟。
	router.Use(func(c *gin.Context) {
		c.Set("user_id", "user-1")
		c.Next()
	})
	spec := traderConfirmSpec(assistant.ActionStartTrader, func(s *Server, c *gin.Context, targetID string) (string, string, error) {
		return "Start trader test-preview.", "Real orders will be placed.", nil
	})
	router.POST("/api/traders/:id/start", s.confirmable(spec), func(c *gin.Context) {
		*calls++
		c.JSON(http.StatusOK, gin.H{"message": "Trader started"})
	})
	bodySpec := traderConfirmSpec(assistant.ActionClosePosition, func(s *Server, c *gin.Context, targetID string) (string, string, error) {
		return "Close BTCUSDT long.", "Real market order.", nil
	})
	router.POST("/api/traders/:id/close-position", s.confirmable(bodySpec), func(c *gin.Context) {
		*calls++
		c.JSON(http.StatusOK, gin.H{"message": "closed"})
	})
	return router
}

func decodeConfirmationResponse(t *testing.T, body []byte) (code string, previewID string) {
	t.Helper()
	var payload struct {
		Code    string `json:"code"`
		Preview struct {
			ID string `json:"id"`
		} `json:"preview"`
	}
	if err := json.Unmarshal(body, &payload); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	return payload.Code, payload.Preview.ID
}

func TestConfirmationDisabledKeepsLegacyBehavior(t *testing.T) {
	s, _ := newConfirmTestServer(t, false)
	calls := 0
	router := newConfirmRouter(s, &calls)

	w := httptest.NewRecorder()
	router.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/api/traders/tr-1/start", nil))
	if w.Code != http.StatusOK || calls != 1 {
		t.Fatalf("flag off should execute directly: status=%d calls=%d body=%s", w.Code, calls, w.Body.String())
	}
}

func TestConfirmationTwoPhaseFlow(t *testing.T) {
	s, st := newConfirmTestServer(t, true)
	calls := 0
	router := newConfirmRouter(s, &calls)

	// 第一阶段：无令牌请求只产生预览，不执行。
	w := httptest.NewRecorder()
	router.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/api/traders/tr-1/start", nil))
	if w.Code != http.StatusConflict || calls != 0 {
		t.Fatalf("expected 409 preview without execution: status=%d calls=%d", w.Code, calls)
	}
	code, previewID := decodeConfirmationResponse(t, w.Body.Bytes())
	if code != "confirmation_required" || previewID == "" {
		t.Fatalf("missing confirmation payload: %s", w.Body.String())
	}

	// 无令牌重复请求生成新预览并作废旧预览。
	w2 := httptest.NewRecorder()
	router.ServeHTTP(w2, httptest.NewRequest(http.MethodPost, "/api/traders/tr-1/start", nil))
	if w2.Code != http.StatusConflict {
		t.Fatalf("second preview request: %d", w2.Code)
	}
	_, secondID := decodeConfirmationResponse(t, w2.Body.Bytes())
	if secondID == previewID {
		t.Fatal("expected a fresh preview id")
	}

	// 旧令牌已被作废，不能执行。
	w3 := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/traders/tr-1/start", nil)
	req.Header.Set(confirmHeaderName, previewID)
	router.ServeHTTP(w3, req)
	if w3.Code != http.StatusConflict || calls != 0 {
		t.Fatalf("stale token must not execute: status=%d calls=%d", w3.Code, calls)
	}

	// 新令牌重放同一请求：执行一次。
	w4 := httptest.NewRecorder()
	req4 := httptest.NewRequest(http.MethodPost, "/api/traders/tr-1/start", nil)
	req4.Header.Set(confirmHeaderName, secondID)
	router.ServeHTTP(w4, req4)
	if w4.Code != http.StatusOK || calls != 1 {
		t.Fatalf("confirmed replay should execute: status=%d calls=%d body=%s", w4.Code, calls, w4.Body.String())
	}

	// 同一令牌再次重放被拒绝，处理器不再次执行。
	w5 := httptest.NewRecorder()
	req5 := httptest.NewRequest(http.MethodPost, "/api/traders/tr-1/start", nil)
	req5.Header.Set(confirmHeaderName, secondID)
	router.ServeHTTP(w5, req5)
	if w5.Code != http.StatusConflict || calls != 1 {
		t.Fatalf("token must be single-use: status=%d calls=%d", w5.Code, calls)
	}

	// 审计状态落库：第一次执行成功记 completed，重放未消费。
	var completed, executing int64
	st.GormDB().Table("assistant_pending_actions").
		Where("status = ?", "completed").Count(&completed)
	st.GormDB().Table("assistant_pending_actions").
		Where("status = ?", "executing").Count(&executing)
	if completed != 1 || executing != 0 {
		t.Fatalf("audit state wrong: completed=%d executing=%d", completed, executing)
	}
}

func TestConfirmationBindsRequestBodyHash(t *testing.T) {
	s, _ := newConfirmTestServer(t, true)
	calls := 0
	router := newConfirmRouter(s, &calls)

	bodyA := `{"symbol":"BTCUSDT","side":"LONG"}`
	bodyB := `{"symbol":"ETHUSDT","side":"LONG"}`

	// 预览 body A。
	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/traders/tr-1/close-position", strings.NewReader(bodyA))
	req.Header.Set("Content-Type", "application/json")
	router.ServeHTTP(w, req)
	if w.Code != http.StatusConflict || calls != 0 {
		t.Fatalf("preview with body: status=%d calls=%d", w.Code, calls)
	}
	_, previewID := decodeConfirmationResponse(t, w.Body.Bytes())

	// 换了请求体的重放必须被拒（参数与预览不一致）。
	w2 := httptest.NewRecorder()
	req2 := httptest.NewRequest(http.MethodPost, "/api/traders/tr-1/close-position", strings.NewReader(bodyB))
	req2.Header.Set("Content-Type", "application/json")
	req2.Header.Set(confirmHeaderName, previewID)
	router.ServeHTTP(w2, req2)
	if w2.Code != http.StatusConflict || calls != 0 {
		t.Fatalf("changed body must not execute: status=%d calls=%d", w2.Code, calls)
	}
	if code, _ := decodeConfirmationResponse(t, w2.Body.Bytes()); code != "confirmation_required" {
		t.Fatalf("mismatch should map to confirmation_required: %s", w2.Body.String())
	}

	// 与预览一致的请求体重放：执行，且处理器能正常绑定到原始请求体。
	w3 := httptest.NewRecorder()
	req3 := httptest.NewRequest(http.MethodPost, "/api/traders/tr-1/close-position", strings.NewReader(bodyA))
	req3.Header.Set("Content-Type", "application/json")
	req3.Header.Set(confirmHeaderName, previewID)
	router.ServeHTTP(w3, req3)
	if w3.Code != http.StatusOK || calls != 1 {
		t.Fatalf("matching body should execute: status=%d calls=%d", w3.Code, calls)
	}
}

func TestConfirmationRejectsUnknownToken(t *testing.T) {
	s, _ := newConfirmTestServer(t, true)
	calls := 0
	router := newConfirmRouter(s, &calls)

	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/traders/tr-1/start", nil)
	req.Header.Set(confirmHeaderName, "does-not-exist")
	router.ServeHTTP(w, req)
	if w.Code != http.StatusNotFound || calls != 0 {
		t.Fatalf("unknown token: status=%d calls=%d", w.Code, calls)
	}
}

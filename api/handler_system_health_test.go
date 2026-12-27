package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
	"time"

	"nofx/metrics"
	"nofx/store"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestHandleSystemHealth(t *testing.T) {
	metrics.Reset()
	t.Cleanup(func() { metrics.Reset() })

	st, err := store.New(filepath.Join(t.TempDir(), "health.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = st.Close() })

	metrics.Default().RecordCycle("tr-1", "交易员A", time.Now().UTC(), 1200, true)
	metrics.Default().SetMarketDataAge("tr-1", 600000, true)
	metrics.Default().SetOpenOrders("tr-1", 2, 30000)

	s := &Server{store: st}
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.GET("/api/system/health", s.handleSystemHealth)

	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/system/health", nil))
	require.Equal(t, http.StatusOK, w.Code)

	var body struct {
		Status      string                 `json:"status"`
		Database    string                 `json:"database"`
		GeneratedAt string                 `json:"generated_at"`
		Traders     []metrics.TraderHealth `json:"traders"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &body))
	require.Equal(t, "degraded", body.Status, "行情陈旧应判定为 degraded")
	require.Equal(t, "ok", body.Database)
	require.NotEmpty(t, body.GeneratedAt)
	require.Len(t, body.Traders, 1)
	require.Equal(t, "tr-1", body.Traders[0].TraderID)
	require.Equal(t, "交易员A", body.Traders[0].TraderName)
	require.Equal(t, int64(1200), body.Traders[0].LastCycleDurationMs)
	require.Equal(t, 2, body.Traders[0].OpenOrders)
}

func TestHandleSystemHealthHealthy(t *testing.T) {
	metrics.Reset()
	t.Cleanup(func() { metrics.Reset() })

	st, err := store.New(filepath.Join(t.TempDir(), "health2.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = st.Close() })

	metrics.Default().RecordCycle("tr-1", "交易员A", time.Now().UTC(), 900, true)
	// 本进程未跟踪任何仓位时，unprotected 不应被判定为缺保护异常。
	metrics.Default().SetProtectionCoverage("tr-1", 0, 0, 2)

	s := &Server{store: st}
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.GET("/api/system/health", s.handleSystemHealth)

	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/system/health", nil))
	require.Equal(t, http.StatusOK, w.Code)

	var body struct {
		Status string `json:"status"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &body))
	require.Equal(t, "ok", body.Status)
}

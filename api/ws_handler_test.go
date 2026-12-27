package api

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"nofx/auth"
	"nofx/realtime"
	"nofx/store"

	"github.com/gin-gonic/gin"
	"github.com/gorilla/websocket"
)

const (
	wsTestUser   = "user-1"
	wsTestTrader = "tr-e2e"
	wsTestSecret = "ws-push-test-secret-key-0123456789abc"
)

func newWSTestServer(t *testing.T, withTrader bool) *httptest.Server {
	t.Helper()
	st, err := store.New(filepath.Join(t.TempDir(), "ws-push.db"))
	if err != nil {
		t.Fatalf("store.New: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	auth.SetJWTSecret(wsTestSecret)
	t.Cleanup(func() { auth.SetJWTSecret("") })

	if withTrader {
		if err := st.GormDB().Create(&store.AIModel{
			ID: "model-1", UserID: wsTestUser, Name: "测试模型", Provider: "deepseek", Enabled: true,
		}).Error; err != nil {
			t.Fatalf("create model: %v", err)
		}
		if err := st.GormDB().Create(&store.Exchange{
			ID: "ex-1", UserID: wsTestUser, ExchangeType: "binance", AccountName: "E2E",
		}).Error; err != nil {
			t.Fatalf("create exchange: %v", err)
		}
		if err := st.Trader().Create(&store.Trader{
			ID: wsTestTrader, UserID: wsTestUser, Name: "WS测试交易员",
			AIModelID: "model-1", ExchangeID: "ex-1",
		}); err != nil {
			t.Fatalf("create trader: %v", err)
		}
	}

	hub := realtime.NewHub()
	hub.SetFetcher(realtime.ChannelPositions, func(ctx context.Context, traderID string) (any, error) {
		return map[string]any{"trader_id": traderID, "symbols": []string{"BTCUSDT"}}, nil
	})
	hub.SetFetcher(realtime.ChannelOrders, func(ctx context.Context, traderID string) (any, error) {
		return []string{"order-1"}, nil
	})
	realtime.SetSink(hub.Enqueue)
	t.Cleanup(func() { realtime.SetSink(nil) })

	s := &Server{store: st, wsHub: hub}
	gin.SetMode(gin.TestMode)
	router := gin.New()
	router.GET("/api/ws", s.handleWebSocket)
	srv := httptest.NewServer(router)
	t.Cleanup(srv.Close)
	return srv
}

func dialWS(t *testing.T, url string) *websocket.Conn {
	t.Helper()
	conn, resp, err := websocket.DefaultDialer.Dial(strings.Replace(url, "http://", "ws://", 1), nil)
	if err != nil {
		t.Fatalf("连接失败: %v (http=%v)", err, resp)
	}
	t.Cleanup(func() { _ = conn.Close() })
	return conn
}

func readFrame(t *testing.T, conn *websocket.Conn, timeout time.Duration) map[string]any {
	t.Helper()
	_ = conn.SetReadDeadline(time.Now().Add(timeout))
	_, raw, err := conn.ReadMessage()
	if err != nil {
		t.Fatalf("读取帧失败: %v", err)
	}
	var frame map[string]any
	if err := json.Unmarshal(raw, &frame); err != nil {
		t.Fatalf("解析帧失败: %v (%s)", err, string(raw))
	}
	return frame
}

func TestWSHandlerRejectsInvalidToken(t *testing.T) {
	srv := newWSTestServer(t, false)
	conn := dialWS(t, srv.URL+"/api/ws")

	_ = conn.WriteJSON(map[string]any{"type": "auth", "token": "not-a-jwt"})
	_ = conn.SetReadDeadline(time.Now().Add(3 * time.Second))
	_, _, err := conn.ReadMessage()
	if err == nil {
		t.Fatal("无效令牌应导致连接关闭，实际收到了帧")
	}
}

func TestWSHandlerRequiresAuthFrame(t *testing.T) {
	srv := newWSTestServer(t, false)
	conn := dialWS(t, srv.URL+"/api/ws")

	// 首帧不是 auth → 直接断开。
	_ = conn.WriteJSON(map[string]any{"type": "subscribe", "trader_id": wsTestTrader})
	_ = conn.SetReadDeadline(time.Now().Add(3 * time.Second))
	if _, _, err := conn.ReadMessage(); err == nil {
		t.Fatal("未认证就发订阅应被断开")
	}
}

func TestWSHandlerFullFlow(t *testing.T) {
	srv := newWSTestServer(t, true)
	token, err := auth.GenerateJWT(wsTestUser, "user-1@test.local")
	if err != nil {
		t.Fatalf("生成 JWT: %v", err)
	}
	conn := dialWS(t, srv.URL+"/api/ws")

	// 认证。
	_ = conn.WriteJSON(map[string]any{"type": "auth", "token": token})
	if frame := readFrame(t, conn, 3*time.Second); frame["type"] != "auth_ok" {
		t.Fatalf("预期 auth_ok，实际 %v", frame)
	}

	// 订阅其他用户的交易员 → 拒绝且不泄露存在性。
	_ = conn.WriteJSON(map[string]any{"type": "subscribe", "trader_id": "tr-other", "channels": []string{"positions"}})
	if frame := readFrame(t, conn, 3*time.Second); frame["type"] != "error" {
		t.Fatalf("越权订阅应返回 error，实际 %v", frame)
	}

	// 订阅自己的交易员。
	_ = conn.WriteJSON(map[string]any{"type": "subscribe", "trader_id": wsTestTrader, "channels": []string{"positions"}})
	frame := readFrame(t, conn, 3*time.Second)
	if frame["type"] != "subscribed" {
		t.Fatalf("预期 subscribed，实际 %v", frame)
	}

	// 事件信号触发取数与推送。
	realtime.Emit(realtime.Event{TraderID: wsTestTrader, Domain: realtime.ChannelPositions})
	frame = readFrame(t, conn, 3*time.Second)
	if frame["type"] != "event" || frame["channel"] != "positions" || frame["trader_id"] != wsTestTrader {
		t.Fatalf("事件帧错误: %v", frame)
	}
	data, ok := frame["data"].(map[string]any)
	if !ok || data["trader_id"] != wsTestTrader {
		t.Fatalf("事件载荷错误: %v", frame["data"])
	}

	// 退订后不再收到事件。
	_ = conn.WriteJSON(map[string]any{"type": "unsubscribe", "trader_id": wsTestTrader, "channels": []string{"positions"}})
	frame = readFrame(t, conn, 3*time.Second)
	if frame["type"] != "unsubscribed" {
		t.Fatalf("预期 unsubscribed，实际 %v", frame)
	}
	realtime.Emit(realtime.Event{TraderID: wsTestTrader, Domain: realtime.ChannelPositions})
	_ = conn.SetReadDeadline(time.Now().Add(700 * time.Millisecond))
	if _, _, err := conn.ReadMessage(); err == nil {
		t.Fatal("退订后不应收到事件帧")
	}
}

func TestWSHandlerRejectsConnectionOverLimit(t *testing.T) {
	srv := newWSTestServer(t, true)
	token, err := auth.GenerateJWT(wsTestUser, "user-1@test.local")
	if err != nil {
		t.Fatalf("生成 JWT: %v", err)
	}

	var conns []*websocket.Conn
	for i := 0; i < realtime.MaxConnectionsPerUser; i++ {
		conn := dialWS(t, srv.URL+"/api/ws")
		conns = append(conns, conn)
		_ = conn.WriteJSON(map[string]any{"type": "auth", "token": token})
		if frame := readFrame(t, conn, 3*time.Second); frame["type"] != "auth_ok" {
			t.Fatalf("第 %d 条连接应认证成功: %v", i+1, frame)
		}
	}

	// 第 4 条连接：认证通过但超过单用户上限，被服务端关闭。
	extra := dialWS(t, srv.URL+"/api/ws")
	defer extra.Close()
	_ = extra.WriteJSON(map[string]any{"type": "auth", "token": token})
	_ = extra.SetReadDeadline(time.Now().Add(3 * time.Second))
	if _, _, err := extra.ReadMessage(); err == nil {
		t.Fatal("超限连接应被关闭，实际收到了帧")
	}
}

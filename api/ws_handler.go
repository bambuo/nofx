package api

import (
	"encoding/json"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"

	"nofx/auth"
	"nofx/logger"
	"nofx/realtime"

	"github.com/gin-gonic/gin"
	"github.com/gorilla/websocket"
)

// wsConn 把 gorilla 连接包装成 realtime.Conn。
// 所有写操作经独立 goroutine 串行执行，避免并发写 panic；
// 发送队列满时判定为慢消费者，直接断开。
type wsConn struct {
	conn    *websocket.Conn
	writeMu sync.Mutex
	out     chan []byte
	closed  chan struct{}
	once    sync.Once
}

const (
	wsOutBuffer    = 64
	wsWriteTimeout = 5 * time.Second
	wsPingInterval = 25 * time.Second
	// 协议帧只有 auth/subscribe/unsubscribe/ping 等小对象，限制入站帧长防止大帧耗尽内存。
	wsMaxReadBytes = 4 << 10
)

func newWSConn(conn *websocket.Conn) *wsConn {
	w := &wsConn{
		conn:   conn,
		out:    make(chan []byte, wsOutBuffer),
		closed: make(chan struct{}),
	}
	go w.writeLoop()
	return w
}

func (w *wsConn) writeLoop() {
	ticker := time.NewTicker(wsPingInterval)
	defer ticker.Stop()
	for {
		select {
		case payload := <-w.out:
			w.writeMu.Lock()
			_ = w.conn.SetWriteDeadline(time.Now().Add(wsWriteTimeout))
			err := w.conn.WriteMessage(websocket.TextMessage, payload)
			w.writeMu.Unlock()
			if err != nil {
				w.close()
				return
			}
		case <-ticker.C:
			w.writeMu.Lock()
			_ = w.conn.SetWriteDeadline(time.Now().Add(wsWriteTimeout))
			err := w.conn.WriteMessage(websocket.PingMessage, nil)
			w.writeMu.Unlock()
			if err != nil {
				w.close()
				return
			}
		case <-w.closed:
			return
		}
	}
}

// Send 非阻塞投递；队列满说明消费慢于生产，断开慢客户端。
func (w *wsConn) Send(payload []byte) error {
	select {
	case w.out <- payload:
		return nil
	case <-w.closed:
		return websocket.ErrCloseSent
	default:
		w.close()
		return websocket.ErrCloseSent
	}
}

func (w *wsConn) close() {
	w.once.Do(func() {
		close(w.closed)
		w.writeMu.Lock()
		_ = w.conn.SetWriteDeadline(time.Now().Add(wsWriteTimeout))
		_ = w.conn.WriteMessage(websocket.CloseMessage,
			websocket.FormatCloseMessage(websocket.CloseNormalClosure, ""))
		w.writeMu.Unlock()
		_ = w.conn.Close()
	})
}

func (w *wsConn) Close() { w.close() }

// wsAllowedOrigin 复用 CORS 允许清单（含本地开发默认值）；
// 空 Origin 为非浏览器客户端（令牌仍需首帧校验）。
func wsAllowedOrigin(origin string) bool {
	if origin == "" {
		return true
	}
	raw := strings.TrimSpace(os.Getenv("CORS_ALLOWED_ORIGINS"))
	if raw == "*" {
		return true
	}
	allowed := map[string]struct{}{}
	for _, o := range strings.Split(raw, ",") {
		if o = strings.TrimSpace(o); o != "" {
			allowed[o] = struct{}{}
		}
	}
	if len(allowed) == 0 {
		for _, o := range []string{
			"http://localhost:3000", "http://127.0.0.1:3000",
			"http://localhost:5173", "http://127.0.0.1:5173",
		} {
			allowed[o] = struct{}{}
		}
	}
	_, ok := allowed[origin]
	return ok
}

// upgrader 校验 Origin 白名单；跨站页面拿不到首帧 JWT，
// 仍无法完成认证，但显式收紧握手来源以消除 CSWSH 面。
var wsUpgrader = websocket.Upgrader{
	ReadBufferSize:  1024,
	WriteBufferSize: 4096,
	CheckOrigin: func(r *http.Request) bool {
		return wsAllowedOrigin(r.Header.Get("Origin"))
	},
}

// handleWebSocket 是 /api/ws 的入口。认证不依赖 Authorization 头
// （浏览器 WebSocket 无法自定义头），采用首帧 JWT：连接后 2 秒内
// 必须发送 {"type":"auth","token":"..."}，失败即断开。
func (s *Server) handleWebSocket(c *gin.Context) {
	if s.wsHub == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "Realtime push is not enabled"})
		return
	}
	rawConn, err := wsUpgrader.Upgrade(c.Writer, c.Request, nil)
	if err != nil {
		return
	}
	rawConn.SetReadLimit(wsMaxReadBytes)
	conn := newWSConn(rawConn)

	// 首帧认证。
	_ = rawConn.SetReadDeadline(time.Now().Add(2 * time.Second))
	var authFrame struct {
		Type  string `json:"type"`
		Token string `json:"token"`
	}
	if err := rawConn.ReadJSON(&authFrame); err != nil || authFrame.Type != "auth" {
		conn.Close()
		return
	}
	if auth.IsTokenBlacklisted(authFrame.Token) {
		conn.Close()
		return
	}
	claims, err := auth.ValidateJWT(authFrame.Token)
	if err != nil {
		logger.Infof("[WS推送] 认证失败：%v", err)
		conn.Close()
		return
	}
	userID := claims.UserID
	clientHandle, err := s.wsHub.AddClient(userID, conn)
	if err != nil {
		logger.Infof("[WS推送] 连接数超限 user=%s: %v", userID, err)
		conn.Close()
		return
	}
	logger.Infof("[WS推送] 连接建立 user=%s", userID)
	_ = conn.Send([]byte(`{"type":"auth_ok"}`))

	// 认证通过后放宽读截止时间，由 pong 心跳续期。
	_ = rawConn.SetReadDeadline(time.Now().Add(60 * time.Second))
	rawConn.SetPongHandler(func(string) error {
		return rawConn.SetReadDeadline(time.Now().Add(60 * time.Second))
	})

	hc := &hubClientBridge{hub: s.wsHub, conn: conn, userID: userID, client: clientHandle}
	defer func() {
		s.wsHub.RemoveClient(hc.client)
		conn.Close()
	}()

	for {
		var frame struct {
			Type     string   `json:"type"`
			TraderID string   `json:"trader_id"`
			Channels []string `json:"channels"`
		}
		if err := rawConn.ReadJSON(&frame); err != nil {
			return
		}
		switch frame.Type {
		case "subscribe":
			channels, ok := s.subscribeTraderFrames(hc, userID, frame.TraderID, frame.Channels)
			if !ok {
				continue
			}
			_ = conn.Send(mustJSON(mustSubscribeFrame(frame.TraderID, channels)))
		case "unsubscribe":
			channels := validChannels(frame.Channels)
			s.wsHub.Unsubscribe(hc.client, frame.TraderID, channels)
			_ = conn.Send(mustJSON(map[string]any{
				"type": "unsubscribed", "trader_id": frame.TraderID, "channels": channels,
			}))
		case "ping":
			_ = conn.Send([]byte(`{"type":"pong"}`))
		default:
			_ = conn.Send([]byte(`{"type":"error","error":"unknown frame type"}`))
		}
	}
}

// hubClientBridge 保存 hub 分配的客户端句柄，供订阅操作使用。
type hubClientBridge struct {
	hub    *realtime.Hub
	conn   *wsConn
	userID string
	client *realtime.Client
}

// subscribeTraderFrames 校验归属后登记订阅；返回实际生效的频道。
func (s *Server) subscribeTraderFrames(hc *hubClientBridge, userID, traderID string, rawChannels []string) ([]realtime.Channel, bool) {
	traderID = strings.TrimSpace(traderID)
	if traderID == "" {
		_ = hc.conn.Send([]byte(`{"type":"error","error":"trader_id is required"}`))
		return nil, false
	}
	channels := validChannels(rawChannels)
	if len(channels) == 0 {
		_ = hc.conn.Send([]byte(`{"type":"error","error":"no valid channels"}`))
		return nil, false
	}
	// 归属校验：订阅其他用户的交易员一律拒绝，不泄露存在性。
	if _, err := s.store.Trader().GetFullConfig(userID, traderID); err != nil {
		logger.Infof("[WS推送] 拒绝订阅 user=%s trader=%s（无归属）", userID, traderID)
		_ = hc.conn.Send([]byte(`{"type":"error","error":"trader not found"}`))
		return nil, false
	}
	added := s.wsHub.Subscribe(hc.client, traderID, channels)
	if len(added) > 0 {
		logger.Infof("[WS推送] user=%s 订阅 trader=%s 频道=%v", userID, traderID, added)
	}
	return added, true
}

func validChannels(raw []string) []realtime.Channel {
	out := make([]realtime.Channel, 0, len(raw))
	for _, ch := range raw {
		c := realtime.Channel(strings.ToLower(strings.TrimSpace(ch)))
		if realtime.ValidChannel(c) {
			out = append(out, c)
		}
	}
	return out
}

func mustSubscribeFrame(traderID string, channels []realtime.Channel) map[string]any {
	return map[string]any{
		"type": "subscribed", "trader_id": traderID, "channels": channels,
	}
}

func mustJSON(v any) []byte {
	data, err := json.Marshal(v)
	if err != nil {
		return []byte(`{"type":"error","error":"marshal failed"}`)
	}
	return data
}

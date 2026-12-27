package realtime

import (
	"context"
	"encoding/json"
	"fmt"
	"sync"
	"time"

	"nofx/logger"
)

// Conn 是传输层连接抽象，由 api 层用 WebSocket 实现；
// realtime 包不依赖具体协议。
type Conn interface {
	// Send 原子发送一条 JSON 文本帧；返回错误表示连接已不可用。
	Send(payload []byte) error
	Close()
}

// Fetcher 按数据域拉取最新载荷；返回值将被序列化后推送。
type Fetcher func(ctx context.Context, traderID string) (any, error)

// MaxConnectionsPerUser 限制单用户并发连接数，防止连接风暴。
const MaxConnectionsPerUser = 3

// flushDelay 是同域变化信号的合并窗口：同步突发期间的多次写入
// 只触发一次取数与广播。
const flushDelay = 500 * time.Millisecond

// maxConcurrentFetches 限制单轮 flush 的并发取数上限，
// 避免某个慢取数（如交易所 API）拖累同轮其他数据域。
const maxConcurrentFetches = 8

// Client 是 hub 内的一条已认证连接：订阅关系挂在客户端上。
type Client struct {
	UserID string
	conn   Conn
	subs   map[string]map[Channel]bool // traderID -> channels
}

type dirtyKey struct {
	traderID string
	domain   Channel
}

// Hub 管理订阅客户端，合并变化信号，取数后按订阅广播。
// 取数器由服务端装配注入；归属校验在 api 层完成。
type Hub struct {
	mu           sync.Mutex
	clients      map[*Client]struct{}
	userConns    map[string]int
	fetchers     map[Channel]Fetcher
	pending      map[dirtyKey]struct{}
	flushTimer   *time.Timer
	fetchTimeout time.Duration
}

func NewHub() *Hub {
	return &Hub{
		clients:      make(map[*Client]struct{}),
		userConns:    make(map[string]int),
		fetchers:     make(map[Channel]Fetcher),
		pending:      make(map[dirtyKey]struct{}),
		fetchTimeout: 5 * time.Second,
	}
}

// SetFetcher 注册某数据域的载荷取数器；未注册的频道事件被丢弃。
func (h *Hub) SetFetcher(domain Channel, fn Fetcher) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.fetchers[domain] = fn
}

// AddClient 注册一条已通过认证的连接并返回句柄。超过单用户上限时拒绝。
func (h *Hub) AddClient(userID string, conn Conn) (*Client, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.userConns[userID] >= MaxConnectionsPerUser {
		return nil, fmt.Errorf("too many connections for user")
	}
	c := &Client{UserID: userID, conn: conn, subs: make(map[string]map[Channel]bool)}
	h.clients[c] = struct{}{}
	h.userConns[userID]++
	return c, nil
}

// RemoveClient 注销连接并清理订阅。
func (h *Hub) RemoveClient(c *Client) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if _, ok := h.clients[c]; !ok {
		return
	}
	delete(h.clients, c)
	if h.userConns[c.UserID] > 0 {
		h.userConns[c.UserID]--
	}
}

// Subscribe 为客户端登记 (traderID, channels) 订阅；归属校验由调用方完成。
func (h *Hub) Subscribe(c *Client, traderID string, channels []Channel) []Channel {
	h.mu.Lock()
	defer h.mu.Unlock()
	if c.subs[traderID] == nil {
		c.subs[traderID] = make(map[Channel]bool)
	}
	added := make([]Channel, 0, len(channels))
	for _, ch := range channels {
		if !ValidChannel(ch) || c.subs[traderID][ch] {
			continue
		}
		c.subs[traderID][ch] = true
		added = append(added, ch)
	}
	return added
}

// Unsubscribe 移除客户端对某交易员指定频道的订阅。
func (h *Hub) Unsubscribe(c *Client, traderID string, channels []Channel) {
	h.mu.Lock()
	defer h.mu.Unlock()
	subs := c.subs[traderID]
	if subs == nil {
		return
	}
	for _, ch := range channels {
		delete(subs, ch)
	}
	if len(subs) == 0 {
		delete(c.subs, traderID)
	}
}

// Enqueue 接收一个变化信号：合并去重后延迟刷新。
// 由 realtime.SetSink 安装为事件出口。
func (h *Hub) Enqueue(ev Event) {
	if ev.TraderID == "" || !ValidChannel(ev.Domain) {
		return
	}
	h.mu.Lock()
	if _, ok := h.fetchers[ev.Domain]; !ok {
		h.mu.Unlock()
		return
	}
	h.pending[dirtyKey{ev.TraderID, ev.Domain}] = struct{}{}
	if h.flushTimer == nil {
		h.flushTimer = time.AfterFunc(flushDelay, h.flush)
	}
	h.mu.Unlock()
}

// flush 取出全部待推送域，逐域取数并广播给订阅者。
func (h *Hub) flush() {
	h.mu.Lock()
	pending := h.pending
	h.pending = make(map[dirtyKey]struct{})
	h.flushTimer = nil
	fetchers := make(map[Channel]Fetcher, len(h.fetchers))
	for k, v := range h.fetchers {
		fetchers[k] = v
	}
	// 快照订阅关系，广播阶段不再持锁。
	targets := make(map[dirtyKey][]*Client)
	for c := range h.clients {
		for traderID, channels := range c.subs {
			for ch := range channels {
				key := dirtyKey{traderID, ch}
				if _, dirty := pending[key]; !dirty {
					continue
				}
				targets[key] = append(targets[key], c)
			}
		}
	}
	h.mu.Unlock()

	if len(targets) == 0 {
		return
	}
	ctx := context.Background()
	sem := make(chan struct{}, maxConcurrentFetches)
	var wg sync.WaitGroup
	for key, refs := range targets {
		fetcher := fetchers[key.domain]
		if fetcher == nil {
			continue
		}
		wg.Add(1)
		go func(key dirtyKey, refs []*Client, fetcher Fetcher) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			fetchCtx, cancel := context.WithTimeout(ctx, h.fetchTimeout)
			payload, err := fetcher(fetchCtx, key.traderID)
			cancel()
			if err != nil {
				logger.Infof("[WS推送] 取数失败 trader=%s domain=%s: %v", key.traderID, key.domain, err)
				return
			}
			frame, marshalErr := marshalEvent(key.traderID, string(key.domain), payload)
			if marshalErr != nil {
				logger.Infof("[WS推送] 序列化失败 trader=%s domain=%s: %v", key.traderID, key.domain, marshalErr)
				return
			}
			for _, c := range refs {
				if err := c.conn.Send(frame); err != nil {
					// 发送失败说明连接已断开；由读循环负责清理。
					c.conn.Close()
				}
			}
		}(key, refs, fetcher)
	}
	wg.Wait()
}

// marshalEvent 构造推送给客户端的事件帧。
func marshalEvent(traderID, domain string, payload any) ([]byte, error) {
	data, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}
	frame := struct {
		Type     string          `json:"type"`
		TraderID string          `json:"trader_id"`
		Channel  string          `json:"channel"`
		Data     json.RawMessage `json:"data"`
	}{Type: "event", TraderID: traderID, Channel: domain, Data: data}
	return json.Marshal(frame)
}

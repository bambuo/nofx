package realtime

import (
	"context"
	"encoding/json"
	"errors"
	"sync"
	"testing"
	"time"
)

// mockConn 记录收到的帧，供断言使用。
type mockConn struct {
	mu    sync.Mutex
	sent  [][]byte
	calls int
}

func (m *mockConn) Send(payload []byte) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.calls++
	m.sent = append(m.sent, payload)
	return nil
}

func (m *mockConn) Close() {}

func (m *mockConn) frameCount() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.calls
}

func waitFor(t *testing.T, timeout time.Duration, cond func() bool, label string) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("等待超时：%s", label)
}

func TestEmitWithoutSinkIsNoop(t *testing.T) {
	SetSink(nil)
	// 不应 panic。
	Emit(Event{TraderID: "tr-1", Domain: ChannelPositions})
}

func TestHubCoalescesAndBroadcasts(t *testing.T) {
	hub := NewHub()
	var fetchCalls int
	hub.SetFetcher(ChannelPositions, func(ctx context.Context, traderID string) (any, error) {
		fetchCalls++
		return map[string]any{"trader": traderID, "n": fetchCalls}, nil
	})

	connA := &mockConn{}
	connB := &mockConn{}
	clientA, err := hub.AddClient("user-a", connA)
	if err != nil {
		t.Fatalf("AddClient A: %v", err)
	}
	clientB, err := hub.AddClient("user-b", connB)
	if err != nil {
		t.Fatalf("AddClient B: %v", err)
	}
	hub.Subscribe(clientA, "tr-1", []Channel{ChannelPositions})
	hub.Subscribe(clientB, "tr-1", []Channel{ChannelOrders}) // 未订阅 positions

	SetSink(hub.Enqueue)
	t.Cleanup(func() { SetSink(nil) })

	// 同一 trader+domain 的多次突发只取数并广播一次。
	Emit(Event{TraderID: "tr-1", Domain: ChannelPositions})
	Emit(Event{TraderID: "tr-1", Domain: ChannelPositions})
	Emit(Event{TraderID: "tr-1", Domain: ChannelPositions})

	waitFor(t, 2*time.Second, func() bool { return connA.frameCount() == 1 }, "A 收到 1 帧")
	if fetchCalls != 1 {
		t.Fatalf("取数应合并为 1 次，实际 %d", fetchCalls)
	}
	if connB.frameCount() != 0 {
		t.Fatalf("未订阅者不应收到帧，实际 %d", connB.frameCount())
	}

	var frame struct {
		Type     string          `json:"type"`
		TraderID string          `json:"trader_id"`
		Channel  string          `json:"channel"`
		Data     json.RawMessage `json:"data"`
	}
	if err := json.Unmarshal(connA.sent[0], &frame); err != nil {
		t.Fatalf("解析帧: %v", err)
	}
	if frame.Type != "event" || frame.TraderID != "tr-1" || frame.Channel != "positions" {
		t.Fatalf("帧结构错误: %+v", frame)
	}
}

func TestHubUnsubscribeStopsDelivery(t *testing.T) {
	hub := NewHub()
	hub.SetFetcher(ChannelOrders, func(ctx context.Context, traderID string) (any, error) {
		return "orders-payload", nil
	})
	conn := &mockConn{}
	client, err := hub.AddClient("user-1", conn)
	if err != nil {
		t.Fatalf("AddClient: %v", err)
	}
	hub.Subscribe(client, "tr-2", []Channel{ChannelOrders})

	SetSink(hub.Enqueue)
	t.Cleanup(func() { SetSink(nil) })

	Emit(Event{TraderID: "tr-2", Domain: ChannelOrders})
	waitFor(t, 2*time.Second, func() bool { return conn.frameCount() == 1 }, "首帧到达")

	hub.Unsubscribe(client, "tr-2", []Channel{ChannelOrders})
	Emit(Event{TraderID: "tr-2", Domain: ChannelOrders})
	time.Sleep(700 * time.Millisecond) // 越过合并窗口
	if conn.frameCount() != 1 {
		t.Fatalf("退订后不应再收到帧，实际 %d", conn.frameCount())
	}
}

func TestHubFetchFailureSkipsBroadcast(t *testing.T) {
	hub := NewHub()
	hub.SetFetcher(ChannelDecisions, func(ctx context.Context, traderID string) (any, error) {
		return nil, errors.New("store unavailable")
	})
	conn := &mockConn{}
	client, err := hub.AddClient("user-1", conn)
	if err != nil {
		t.Fatalf("AddClient: %v", err)
	}
	hub.Subscribe(client, "tr-3", []Channel{ChannelDecisions})

	SetSink(hub.Enqueue)
	t.Cleanup(func() { SetSink(nil) })

	Emit(Event{TraderID: "tr-3", Domain: ChannelDecisions})
	time.Sleep(700 * time.Millisecond)
	if conn.frameCount() != 0 {
		t.Fatalf("取数失败不应广播，实际 %d 帧", conn.frameCount())
	}
}

func TestHubRejectsConnectionOverLimit(t *testing.T) {
	hub := NewHub()
	var conns []*mockConn
	for i := 0; i < MaxConnectionsPerUser; i++ {
		c := &mockConn{}
		conns = append(conns, c)
		if _, err := hub.AddClient("user-heavy", c); err != nil {
			t.Fatalf("第 %d 条连接不应被拒: %v", i+1, err)
		}
	}
	if _, err := hub.AddClient("user-heavy", &mockConn{}); err == nil {
		t.Fatal("超出单用户上限的连接应被拒绝")
	}
	// 其他用户不受影响。
	if _, err := hub.AddClient("user-other", &mockConn{}); err != nil {
		t.Fatalf("其他用户连接被误拒: %v", err)
	}
}

func TestHubIgnoresInvalidEvents(t *testing.T) {
	hub := NewHub()
	hub.SetFetcher(ChannelEquity, func(ctx context.Context, traderID string) (any, error) {
		return "x", nil
	})
	conn := &mockConn{}
	client, _ := hub.AddClient("user-1", conn)
	hub.Subscribe(client, "tr-4", []Channel{ChannelEquity})

	SetSink(hub.Enqueue)
	t.Cleanup(func() { SetSink(nil) })

	Emit(Event{TraderID: "", Domain: ChannelEquity})      // 缺 traderID
	Emit(Event{TraderID: "tr-4", Domain: Channel("bad")}) // 非法频道
	Emit(Event{TraderID: "tr-4", Domain: ChannelPositions})
	time.Sleep(700 * time.Millisecond)
	if conn.frameCount() != 0 {
		t.Fatalf("非法事件不应产生帧，实际 %d", conn.frameCount())
	}
}

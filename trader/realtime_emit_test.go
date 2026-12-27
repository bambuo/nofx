package trader

import (
	"path/filepath"
	"sync"
	"testing"

	"nofx/kernel"
	"nofx/realtime"
	"nofx/store"
)

func TestTraderPersistenceEmitsRealtimeEvents(t *testing.T) {
	st, err := store.New(filepath.Join(t.TempDir(), "realtime-emit.db"))
	if err != nil {
		t.Fatalf("store.New: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })

	var mu sync.Mutex
	var events []realtime.Event
	realtime.SetSink(func(ev realtime.Event) {
		mu.Lock()
		events = append(events, ev)
		mu.Unlock()
	})
	t.Cleanup(func() { realtime.SetSink(nil) })

	at := &AutoTrader{id: "tr-emit", name: "实时事件测试", store: st}
	at.saveEquitySnapshot(&kernel.Context{Account: kernel.AccountInfo{TotalEquity: 1234.5}})
	if err := at.saveDecision(&store.DecisionRecord{Success: true}); err != nil {
		t.Fatalf("saveDecision: %v", err)
	}
	at.saveGridDecisionRecord(&kernel.FullDecision{})

	mu.Lock()
	defer mu.Unlock()
	if len(events) != 3 {
		t.Fatalf("应发出 3 个实时事件，实际 %d: %+v", len(events), events)
	}
	want := []realtime.Event{
		{TraderID: "tr-emit", Domain: realtime.ChannelEquity},
		{TraderID: "tr-emit", Domain: realtime.ChannelDecisions},
		{TraderID: "tr-emit", Domain: realtime.ChannelDecisions},
	}
	for i, w := range want {
		if events[i] != w {
			t.Fatalf("第 %d 个事件错误：期望 %+v，实际 %+v", i, w, events[i])
		}
	}
}

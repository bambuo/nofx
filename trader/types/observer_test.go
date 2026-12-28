package types

import (
	"context"
	"testing"
	"time"
)

type testObserver struct{}

func (testObserver) RecordCycle(string, string, time.Time, int64, bool) {}
func (testObserver) RecordAISuccess(string, bool)                       {}
func (testObserver) RecordAIFailure(string, int, bool)                  {}
func (testObserver) RecordOrderSync(string, int64, error)               {}
func (testObserver) SetMarketDataAge(string, int64, bool)               {}
func (testObserver) SetProtectionCoverage(string, int, int, int)        {}
func (testObserver) SetOpenOrders(string, int, int64)                   {}
func (testObserver) EmitEquity(string)                                  {}
func (testObserver) EmitDecisions(string)                               {}
func (testObserver) EmitOrders(string)                                  {}
func (testObserver) EmitPositions(string)                               {}
func (testObserver) TrackTrade(TradeTelemetry)                          {}

func TestRuntimeObserverContextRoundTrip(t *testing.T) {
	if got := RuntimeObserverFromContext(nil); got != nil {
		t.Fatalf("nil context 应返回 nil，实际 %T", got)
	}
	if got := RuntimeObserverFromContext(context.Background()); got != nil {
		t.Fatalf("未设置观察者时应返回 nil，实际 %T", got)
	}

	observer := testObserver{}
	ctx := WithRuntimeObserver(context.Background(), observer)
	if got := RuntimeObserverFromContext(ctx); got != observer {
		t.Fatalf("context 应返回注入的观察者，实际 %T", got)
	}

	nilCtx := WithRuntimeObserver(nil, nil)
	if got := RuntimeObserverFromContext(nilCtx); got != nil {
		t.Fatalf("nil 观察者不应注入，实际 %T", got)
	}
}

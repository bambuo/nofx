package kernel

import (
	"context"
	"errors"
	"testing"

	strategyDomain "nofx/domain/strategy"
	"nofx/market"
)

func TestStrategyEngineMarketDataFetcherInjection(t *testing.T) {
	engine := NewStrategyEngine(&strategyDomain.StrategyConfig{})
	var gotSymbol, gotPrimary string
	var gotCount int
	calls := 0
	engine.SetMarketDataFetcher(func(ctx context.Context, symbol string, timeframes []string, primaryTimeframe string, count int) (*market.Data, error) {
		calls++
		gotSymbol, gotPrimary, gotCount = symbol, primaryTimeframe, count
		return &market.Data{Symbol: symbol, CurrentPrice: 123.45}, nil
	})

	data, err := engine.getMarketDataWithTimeframes(context.Background(), "BTCUSDT", []string{"15m"}, "15m", 30)
	if err != nil {
		t.Fatalf("注入取数器后应走注入实现：%v", err)
	}
	if data == nil || data.CurrentPrice != 123.45 || data.Symbol != "BTCUSDT" {
		t.Fatalf("取数结果不符：%+v", data)
	}
	if calls != 1 || gotSymbol != "BTCUSDT" || gotPrimary != "15m" || gotCount != 30 {
		t.Fatalf("取数器入参不符：calls=%d symbol=%q primary=%q count=%d", calls, gotSymbol, gotPrimary, gotCount)
	}

	// 取数失败应原样传播
	fetchErr := errors.New("market unavailable")
	engine.SetMarketDataFetcher(func(context.Context, string, []string, string, int) (*market.Data, error) {
		return nil, fetchErr
	})
	if _, err := engine.getMarketDataWithTimeframes(context.Background(), "BTCUSDT", []string{"15m"}, "15m", 30); !errors.Is(err, fetchErr) {
		t.Fatalf("取数错误应传播，实际：%v", err)
	}

	// nil 引擎安全兜底：回退真实行情源前不应 panic（用已取消 ctx 避免网络）
	canceled, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := (*StrategyEngine)(nil).getMarketDataWithTimeframes(canceled, "BTCUSDT", []string{"15m"}, "15m", 1); err == nil {
		t.Fatal("已取消的 ctx 应返回错误")
	}
}

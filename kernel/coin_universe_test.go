package kernel

import (
	"context"
	"errors"
	"strings"
	"testing"

	strategyDomain "nofx/domain/strategy"
	"nofx/market"
)

type fakeCoinUniverse struct {
	allSymbols   []string
	mainSymbols  []string
	listings     []strategyDomain.CoinListing
	errAll       error
	errMain      error
	errList      error
	lastCategory string
	lastLimit    int
	calls        int
}

func (f *fakeCoinUniverse) AllSymbols(context.Context) ([]string, error) {
	f.calls++
	if f.errAll != nil {
		return nil, f.errAll
	}
	return f.allSymbols, nil
}

func (f *fakeCoinUniverse) MainSymbols(_ context.Context, limit int) ([]string, error) {
	f.calls++
	f.lastLimit = limit
	if f.errMain != nil {
		return nil, f.errMain
	}
	return f.mainSymbols, nil
}

func (f *fakeCoinUniverse) Listings(_ context.Context, category string) ([]strategyDomain.CoinListing, error) {
	f.calls++
	f.lastCategory = category
	if f.errList != nil {
		return nil, f.errList
	}
	return append([]strategyDomain.CoinListing(nil), f.listings...), nil
}

func TestStaticCoinSourceDoesNotRequireUniverse(t *testing.T) {
	engine := NewStrategyEngine(&strategyDomain.StrategyConfig{
		CoinSource: strategyDomain.CoinSourceConfig{
			SourceType:    "static",
			StaticCoins:   []string{"btc", "ETH"},
			ExcludedCoins: []string{"ETH"},
		},
	})
	candidates, err := engine.GetCandidateCoinsContext(context.Background())
	if err != nil {
		t.Fatalf("static 候选不应依赖 CoinUniverse：%v", err)
	}
	if len(candidates) != 1 || candidates[0].Symbol != "BTCUSDT" ||
		len(candidates[0].Sources) != 1 || candidates[0].Sources[0] != "static" {
		t.Fatalf("static 候选结果错误：%+v", candidates)
	}
}

func TestCoinSourceRequiresUniverseConfigured(t *testing.T) {
	origDefault := defaultCoinUniverse
	defaultCoinUniverse = nil
	t.Cleanup(func() { defaultCoinUniverse = origDefault })

	engine := NewStrategyEngine(&strategyDomain.StrategyConfig{
		CoinSource: strategyDomain.CoinSourceConfig{SourceType: "hyper_all", UseHyperAll: true},
	})
	if _, err := engine.GetCandidateCoinsContext(context.Background()); err == nil ||
		!strings.Contains(err.Error(), "coin universe provider is not configured") {
		t.Fatalf("未注入 CoinUniverse 时应明确报错，实际：%v", err)
	}
}

func TestHyperAllAndMainCandidates(t *testing.T) {
	fake := &fakeCoinUniverse{
		allSymbols:  []string{"BTC", "ETH"},
		mainSymbols: []string{"SOL", "DOGE"},
	}

	t.Run("hyper_all", func(t *testing.T) {
		engine := NewStrategyEngine(&strategyDomain.StrategyConfig{
			CoinSource: strategyDomain.CoinSourceConfig{SourceType: "hyper_all", UseHyperAll: true},
		})
		engine.SetCoinUniverse(fake)
		candidates, err := engine.GetCandidateCoinsContext(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		if len(candidates) != 2 || candidates[0].Symbol != "BTCUSDT" || candidates[1].Symbol != "ETHUSDT" {
			t.Fatalf("hyper_all 候选错误：%+v", candidates)
		}
		if candidates[0].Sources[0] != "hyper_all" {
			t.Fatalf("来源标签错误：%+v", candidates[0].Sources)
		}
	})

	t.Run("hyper_all fallback to static when disabled", func(t *testing.T) {
		engine := NewStrategyEngine(&strategyDomain.StrategyConfig{
			CoinSource: strategyDomain.CoinSourceConfig{SourceType: "hyper_all", UseHyperAll: false, StaticCoins: []string{"SOL"}},
		})
		engine.SetCoinUniverse(fake)
		candidates, err := engine.GetCandidateCoinsContext(context.Background())
		if err != nil || len(candidates) != 1 || candidates[0].Symbol != "SOLUSDT" || candidates[0].Sources[0] != "static" {
			t.Fatalf("未启用 hyper_all 应回退静态币种：%+v err=%v", candidates, err)
		}
	})

	t.Run("hyper_main passes limit", func(t *testing.T) {
		engine := NewStrategyEngine(&strategyDomain.StrategyConfig{
			CoinSource: strategyDomain.CoinSourceConfig{SourceType: "hyper_main", UseHyperMain: true, HyperMainLimit: 15},
		})
		engine.SetCoinUniverse(fake)
		candidates, err := engine.GetCandidateCoinsContext(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		if fake.lastLimit != 15 {
			t.Fatalf("MainSymbols limit = %d，期望 15", fake.lastLimit)
		}
		if len(candidates) != 2 || candidates[0].Symbol != "SOLUSDT" || candidates[0].Sources[0] != "hyper_main" {
			t.Fatalf("hyper_main 候选错误：%+v", candidates)
		}
	})

	t.Run("hyper_main default limit 20", func(t *testing.T) {
		engine := NewStrategyEngine(&strategyDomain.StrategyConfig{
			CoinSource: strategyDomain.CoinSourceConfig{SourceType: "hyper_main", UseHyperMain: true},
		})
		engine.SetCoinUniverse(fake)
		if _, err := engine.GetCandidateCoinsContext(context.Background()); err != nil {
			t.Fatal(err)
		}
		if fake.lastLimit != 20 {
			t.Fatalf("limit<=0 应默认 20，实际 %d", fake.lastLimit)
		}
	})

	t.Run("universe error propagates", func(t *testing.T) {
		broken := &fakeCoinUniverse{errAll: errors.New("catalog down")}
		engine := NewStrategyEngine(&strategyDomain.StrategyConfig{
			CoinSource: strategyDomain.CoinSourceConfig{SourceType: "hyper_all", UseHyperAll: true},
		})
		engine.SetCoinUniverse(broken)
		if _, err := engine.GetCandidateCoinsContext(context.Background()); err == nil || !strings.Contains(err.Error(), "catalog down") {
			t.Fatalf("应传播 CoinUniverse 错误，实际：%v", err)
		}
	})
}

func TestHyperRankCandidates(t *testing.T) {
	newListings := func() []strategyDomain.CoinListing {
		return []strategyDomain.CoinListing{
			{Symbol: "COIN1", Category: "crypto", Change24hPct: 5, Volume24h: 100},
			{Symbol: "COIN2", Category: "crypto", Change24hPct: -3, Volume24h: 300},
			{Symbol: "COIN3", Category: "crypto", Change24hPct: 8, Volume24h: 200},
		}
	}

	t.Run("default category stock and gainers direction", func(t *testing.T) {
		fake := &fakeCoinUniverse{listings: newListings()}
		engine := NewStrategyEngine(&strategyDomain.StrategyConfig{
			CoinSource: strategyDomain.CoinSourceConfig{SourceType: "hyper_rank"},
		})
		engine.SetCoinUniverse(fake)
		candidates, err := engine.GetCandidateCoinsContext(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		if fake.lastCategory != "stock" {
			t.Fatalf("默认 category 应为 stock，实际 %q", fake.lastCategory)
		}
		if len(candidates) != 3 || candidates[0].Symbol != "COIN3USDT" || candidates[1].Symbol != "COIN1USDT" || candidates[2].Symbol != "COIN2USDT" {
			t.Fatalf("涨幅排序错误：%+v", candidates)
		}
		if candidates[0].Sources[0] != "hyper_rank_stock_gainers" {
			t.Fatalf("来源标签错误：%+v", candidates[0].Sources)
		}
	})

	t.Run("losers direction", func(t *testing.T) {
		fake := &fakeCoinUniverse{listings: newListings()}
		engine := NewStrategyEngine(&strategyDomain.StrategyConfig{
			CoinSource: strategyDomain.CoinSourceConfig{SourceType: "hyper_rank", HyperRankCategory: "crypto", HyperRankDirection: "losers", HyperRankLimit: 2},
		})
		engine.SetCoinUniverse(fake)
		candidates, err := engine.GetCandidateCoinsContext(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		if fake.lastCategory != "crypto" {
			t.Fatalf("category 应传给 universe：%q", fake.lastCategory)
		}
		if len(candidates) != 2 || candidates[0].Symbol != "COIN2USDT" || candidates[1].Symbol != "COIN1USDT" {
			t.Fatalf("跌幅排序/限流错误：%+v", candidates)
		}
	})

	t.Run("volume direction", func(t *testing.T) {
		fake := &fakeCoinUniverse{listings: newListings()}
		engine := NewStrategyEngine(&strategyDomain.StrategyConfig{
			CoinSource: strategyDomain.CoinSourceConfig{SourceType: "hyper_rank", HyperRankCategory: "all", HyperRankDirection: "volume", HyperRankLimit: 99},
		})
		engine.SetCoinUniverse(fake)
		candidates, err := engine.GetCandidateCoinsContext(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		if len(candidates) != 3 || candidates[0].Symbol != "COIN2USDT" || candidates[2].Symbol != "COIN1USDT" {
			t.Fatalf("成交额排序错误：%+v", candidates)
		}
		if candidates[0].Sources[0] != "hyper_rank_all_volume" {
			t.Fatalf("来源标签错误：%+v", candidates[0].Sources)
		}
	})

	t.Run("limit clamps to 10 and defaults to 5", func(t *testing.T) {
		many := make([]strategyDomain.CoinListing, 12)
		for i := range many {
			many[i] = strategyDomain.CoinListing{Symbol: "COIN", Category: "crypto", Change24hPct: float64(i)}
		}
		for _, tc := range []struct {
			limit int
			want  int
		}{{0, 5}, {99, 10}, {3, 3}} {
			fake := &fakeCoinUniverse{listings: many}
			engine := NewStrategyEngine(&strategyDomain.StrategyConfig{
				CoinSource: strategyDomain.CoinSourceConfig{SourceType: "hyper_rank", HyperRankCategory: "crypto", HyperRankLimit: tc.limit},
			})
			engine.SetCoinUniverse(fake)
			candidates, err := engine.GetCandidateCoinsContext(context.Background())
			if err != nil {
				t.Fatal(err)
			}
			if len(candidates) != tc.want {
				t.Fatalf("limit=%d 应返回 %d 个候选，实际 %d", tc.limit, tc.want, len(candidates))
			}
		}
	})

	t.Run("universe error propagates", func(t *testing.T) {
		engine := NewStrategyEngine(&strategyDomain.StrategyConfig{
			CoinSource: strategyDomain.CoinSourceConfig{SourceType: "hyper_rank", HyperRankCategory: "stock"},
		})
		engine.SetCoinUniverse(&fakeCoinUniverse{errList: errors.New("rank unavailable")})
		if _, err := engine.GetCandidateCoinsContext(context.Background()); err == nil || !strings.Contains(err.Error(), "rank unavailable") {
			t.Fatalf("应传播 universe 错误，实际：%v", err)
		}
	})
}

func TestMixedCoinSourceAndDefaultUniverse(t *testing.T) {
	origDefault := defaultCoinUniverse
	t.Cleanup(func() { defaultCoinUniverse = origDefault })

	fake := &fakeCoinUniverse{allSymbols: []string{"AAA"}, mainSymbols: []string{"AAA", "BBB"}}
	// 包级默认实现生效（模拟 main 的装配）
	SetDefaultCoinUniverse(fake)
	engine := NewStrategyEngine(&strategyDomain.StrategyConfig{
		CoinSource: strategyDomain.CoinSourceConfig{
			SourceType:    "mixed",
			UseHyperAll:   true,
			UseHyperMain:  true,
			StaticCoins:   []string{"SOL"},
			ExcludedCoins: []string{"BBB"}, // 排除应作用于所有来源
		},
	})
	candidates, err := engine.GetCandidateCoinsContext(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	bySymbol := make(map[string][]string, len(candidates))
	for _, c := range candidates {
		bySymbol[c.Symbol] = c.Sources
	}
	if strings.Join(bySymbol["AAAUSDT"], ",") != "hyper_all,hyper_main" {
		t.Fatalf("同名标的应合并多来源：%+v", bySymbol)
	}
	if _, ok := bySymbol["BBBUSDT"]; ok {
		t.Fatal("排除币种应被过滤")
	}
	if strings.Join(bySymbol["SOLUSDT"], ",") != "static" {
		t.Fatalf("静态币种应并入：%+v", bySymbol)
	}
}

func TestUnknownCoinSourceType(t *testing.T) {
	engine := NewStrategyEngine(&strategyDomain.StrategyConfig{
		CoinSource: strategyDomain.CoinSourceConfig{SourceType: "bogus"},
	})
	if _, err := engine.GetCandidateCoinsContext(context.Background()); err == nil || !strings.Contains(err.Error(), "unknown coin source type") {
		t.Fatalf("未知币种源应报错，实际：%v", err)
	}
}

func TestFetchMarketDataUsesInjectedFetcher(t *testing.T) {
	engine := NewStrategyEngine(&strategyDomain.StrategyConfig{})
	engine.SetMarketDataFetcher(func(ctx context.Context, symbol string, timeframes []string, primary string, count int) (*market.Data, error) {
		if symbol != "SOLUSDT" || primary != "3m" || count != 100 {
			t.Fatalf("取数器入参不符：symbol=%s primary=%s count=%d", symbol, primary, count)
		}
		return &market.Data{Symbol: symbol, CurrentPrice: 42}, nil
	})
	data, err := engine.FetchMarketData("SOLUSDT")
	if err != nil || data == nil || data.CurrentPrice != 42 {
		t.Fatalf("FetchMarketData 应走注入取数器：data=%+v err=%v", data, err)
	}
}

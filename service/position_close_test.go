package service

import (
	"context"
	"errors"
	"path/filepath"
	"testing"

	"github.com/shopspring/decimal"

	tradingdomain "nofx/domain/trading"
	"nofx/store"
	"nofx/trader"
)

type fakeCloseVenue struct {
	positions      []tradingdomain.PositionSnapshot
	positionsErr   error
	submitReport   tradingdomain.OrderReport
	submitErr      error
	balances       []tradingdomain.SpotBalance
	balancesErr    error
	marketPrice    tradingdomain.Price
	priceErr       error
	spotReport     tradingdomain.OrderReport
	spotErr        error
	syncErr        error
	syncCalls      int
	lastOrder      tradingdomain.OrderIntent
	lastSpotIntent tradingdomain.SpotOrderIntent
}

func (f *fakeCloseVenue) Positions(context.Context) ([]tradingdomain.PositionSnapshot, error) {
	return f.positions, f.positionsErr
}

func (f *fakeCloseVenue) SubmitOrder(_ context.Context, intent tradingdomain.OrderIntent) (tradingdomain.OrderReport, error) {
	f.lastOrder = intent
	return f.submitReport, f.submitErr
}

func (f *fakeCloseVenue) SpotBalances(context.Context) ([]tradingdomain.SpotBalance, error) {
	return f.balances, f.balancesErr
}

func (f *fakeCloseVenue) MarketPrice(context.Context, tradingdomain.InstrumentID) (tradingdomain.Price, error) {
	return f.marketPrice, f.priceErr
}

func (f *fakeCloseVenue) SubmitSpotOrder(_ context.Context, intent tradingdomain.SpotOrderIntent) (tradingdomain.OrderReport, error) {
	f.lastSpotIntent = intent
	return f.spotReport, f.spotErr
}

func (f *fakeCloseVenue) SyncOrdersOnce(context.Context, string, string, string, *store.Store) error {
	f.syncCalls++
	return f.syncErr
}

func mustTestQuantity(t *testing.T, value string) tradingdomain.Quantity {
	t.Helper()
	d, err := decimal.NewFromString(value)
	if err != nil {
		t.Fatalf("decimal %q: %v", value, err)
	}
	q, err := tradingdomain.NewQuantity(d)
	if err != nil {
		t.Fatalf("NewQuantity %q: %v", value, err)
	}
	return q
}

func mustTestPrice(t *testing.T, value string) tradingdomain.Price {
	t.Helper()
	d, err := decimal.NewFromString(value)
	if err != nil {
		t.Fatalf("decimal %q: %v", value, err)
	}
	p, err := tradingdomain.NewPrice(d)
	if err != nil {
		t.Fatalf("NewPrice %q: %v", value, err)
	}
	return p
}

func newPositionCloseFixture(t *testing.T, exchangeType string, enabled bool) (*store.Store, *PositionCloseService, *fakeCloseVenue) {
	t.Helper()
	st, err := store.New(filepath.Join(t.TempDir(), "position-close.db"))
	if err != nil {
		t.Fatalf("store.New: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	if err := st.GormDB().Create(&store.AIModel{
		ID: "model-1", UserID: "u1", Name: "测试模型", Provider: "deepseek", Enabled: true,
	}).Error; err != nil {
		t.Fatalf("create model: %v", err)
	}
	if err := st.GormDB().Create(&store.Exchange{
		ID: "ex-1", UserID: "u1", ExchangeType: exchangeType, AccountName: "acc", Name: "ex", Type: "cex", Enabled: enabled,
	}).Error; err != nil {
		t.Fatalf("create exchange: %v", err)
	}
	if err := st.Trader().Create(&store.Trader{
		ID: "tr-1", UserID: "u1", Name: "trader", AIModelID: "model-1", ExchangeID: "ex-1", InitialBalance: 1000,
	}); err != nil {
		t.Fatalf("create trader: %v", err)
	}

	venue := &fakeCloseVenue{}
	svc := NewPositionCloseService(st)
	svc.syncRetryDelay = 0
	svc.buildClient = func(cfg *store.Exchange, userID string) (*trader.ExchangeClient, error) {
		return trader.NewExchangeClient(venue, cfg.ExchangeType), nil
	}
	return st, svc, venue
}

func assertClosePositionError(t *testing.T, err error, kind ClosePositionErrorKind, want string) *ClosePositionError {
	t.Helper()
	var closeErr *ClosePositionError
	if !errors.As(err, &closeErr) {
		t.Fatalf("期望 *ClosePositionError，实际 %T: %v", err, err)
	}
	if closeErr.Kind != kind {
		t.Fatalf("错误类别错误：期望 %d，实际 %d（%v）", kind, closeErr.Kind, err)
	}
	if kind == ClosePositionInternal {
		if closeErr.Operation != want {
			t.Fatalf("内部操作名错误：期望 %q，实际 %q", want, closeErr.Operation)
		}
	} else if closeErr.Message != want {
		t.Fatalf("错误文案错误：期望 %q，实际 %q", want, closeErr.Message)
	}
	return closeErr
}

func TestClosePositionDerivativeSuccess(t *testing.T) {
	_, svc, venue := newPositionCloseFixture(t, "indodax", true)
	venue.positions = []tradingdomain.PositionSnapshot{{
		Instrument: tradingdomain.InstrumentID{Venue: "indodax", Symbol: "BTCUSDT"},
		Side:       tradingdomain.PositionLong,
		Quantity:   mustTestQuantity(t, "0.5"),
		EntryPrice: mustTestPrice(t, "100"),
	}}
	venue.submitReport = tradingdomain.OrderReport{
		VenueOrderID:     "o-1",
		State:            tradingdomain.OrderFilled,
		FilledQuantity:   mustTestQuantity(t, "0.5"),
		AverageFillPrice: mustTestPrice(t, "110"),
	}

	outcome, err := svc.ClosePosition(context.Background(), "u1", "tr-1", "BTCUSDT", "LONG")
	if err != nil {
		t.Fatalf("ClosePosition: %v", err)
	}
	if outcome.Position == nil || outcome.Spot != nil {
		t.Fatalf("应返回衍生品平仓结果：%+v", outcome)
	}
	pos := outcome.Position
	if pos.Symbol != "BTCUSDT" || pos.Side != "LONG" || pos.OrderID != "o-1" ||
		pos.Status != "FILLED" || pos.ExecutedQty != 0.5 || pos.AvgPrice != 110 {
		t.Fatalf("平仓结果错误：%+v", pos)
	}
	if venue.lastOrder.Instrument.Symbol != "BTCUSDT" || venue.lastOrder.Side != tradingdomain.OrderSell {
		t.Fatalf("平仓指令错误：%+v", venue.lastOrder)
	}
	if venue.syncCalls != 1 {
		t.Fatalf("同步成功应只调用一次，实际 %d", venue.syncCalls)
	}
}

func TestClosePositionSyncFailureRecordsFallbackOrder(t *testing.T) {
	st, svc, venue := newPositionCloseFixture(t, "indodax", true)
	venue.syncErr = errors.New("sync failed")
	venue.positions = []tradingdomain.PositionSnapshot{{
		Instrument: tradingdomain.InstrumentID{Venue: "indodax", Symbol: "ETHUSDT"},
		Side:       tradingdomain.PositionShort,
		Quantity:   mustTestQuantity(t, "1"),
		EntryPrice: mustTestPrice(t, "150"),
	}}
	venue.submitReport = tradingdomain.OrderReport{
		VenueOrderID:     "o-2",
		State:            tradingdomain.OrderFilled,
		FilledQuantity:   mustTestQuantity(t, "0.25"),
		AverageFillPrice: mustTestPrice(t, "200"),
	}

	outcome, err := svc.ClosePosition(context.Background(), "u1", "tr-1", "ETHUSDT", "SHORT")
	if err != nil {
		t.Fatalf("ClosePosition: %v", err)
	}
	if outcome.Position == nil || outcome.Position.OrderID != "o-2" {
		t.Fatalf("平仓结果错误：%+v", outcome)
	}
	if venue.syncCalls != 4 {
		t.Fatalf("手动平仓同步应重试 4 次，实际 %d", venue.syncCalls)
	}

	var order store.TraderOrder
	if err := st.GormDB().Where("exchange_order_id = ?", "o-2").First(&order).Error; err != nil {
		t.Fatalf("未找到回填订单：%v", err)
	}
	if order.Side != "BUY" || order.OrderAction != "close_short" || order.Status != "FILLED" ||
		order.Quantity != 0.25 || order.AvgFillPrice != 200 || order.Symbol != "ETHUSDT" {
		t.Fatalf("回填订单字段错误：%+v", order)
	}
	var fills int64
	if err := st.GormDB().Model(&store.TraderFill{}).Where("exchange_order_id = ?", "o-2").Count(&fills).Error; err != nil {
		t.Fatalf("统计成交失败：%v", err)
	}
	if fills != 1 {
		t.Fatalf("应创建 1 条成交记录，实际 %d", fills)
	}
}

func TestClosePositionSpotFallback(t *testing.T) {
	_, svc, venue := newPositionCloseFixture(t, "indodax", true)
	venue.positionsErr = tradingdomain.ErrUnsupportedCapability
	venue.balances = []tradingdomain.SpotBalance{{
		Asset:     tradingdomain.Currency("BTC"),
		Available: mustTestQuantity(t, "2"),
	}}
	venue.marketPrice = mustTestPrice(t, "500")
	venue.spotReport = tradingdomain.OrderReport{
		VenueOrderID:      "s-1",
		State:             tradingdomain.OrderSubmitted,
		RequestedQuantity: mustTestQuantity(t, "2"),
		LimitPrice:        mustTestPrice(t, "500"),
	}

	outcome, err := svc.ClosePosition(context.Background(), "u1", "tr-1", "BTCIDR", "LONG")
	if err != nil {
		t.Fatalf("ClosePosition: %v", err)
	}
	if outcome.Spot == nil || outcome.Position != nil {
		t.Fatalf("应返回现货卖出结果：%+v", outcome)
	}
	spot := outcome.Spot
	if spot.OrderID != "s-1" || spot.Status != "SUBMITTED" || spot.Quantity != "2" || spot.LimitPrice != "500" {
		t.Fatalf("现货卖出结果错误：%+v", spot)
	}
	if venue.lastSpotIntent.Side != tradingdomain.OrderSell ||
		venue.lastSpotIntent.Quantity.String() != "2" || venue.lastSpotIntent.Price.String() != "500" {
		t.Fatalf("现货卖出指令错误：%+v", venue.lastSpotIntent)
	}

	// 现货回退时拒绝 SHORT。
	_, err = svc.ClosePosition(context.Background(), "u1", "tr-1", "BTCIDR", "SHORT")
	assertClosePositionError(t, err, ClosePositionBadRequest, "spot holdings cannot close a short position")
}

func TestClosePositionValidationErrors(t *testing.T) {
	t.Run("交易员不存在", func(t *testing.T) {
		_, svc, _ := newPositionCloseFixture(t, "indodax", true)
		_, err := svc.ClosePosition(context.Background(), "u1", "missing", "BTCUSDT", "LONG")
		assertClosePositionError(t, err, ClosePositionNotFound, "Trader does not exist")
	})

	t.Run("交易所未启用", func(t *testing.T) {
		_, svc, _ := newPositionCloseFixture(t, "indodax", false)
		_, err := svc.ClosePosition(context.Background(), "u1", "tr-1", "BTCUSDT", "LONG")
		assertClosePositionError(t, err, ClosePositionBadRequest, "Exchange not configured or not enabled")
	})

	t.Run("非法方向", func(t *testing.T) {
		_, svc, _ := newPositionCloseFixture(t, "indodax", true)
		_, err := svc.ClosePosition(context.Background(), "u1", "tr-1", "BTCUSDT", "sideways")
		assertClosePositionError(t, err, ClosePositionBadRequest, "side must be LONG or SHORT")
	})

	t.Run("构建交易所客户端失败", func(t *testing.T) {
		_, svc, _ := newPositionCloseFixture(t, "indodax", true)
		buildErr := errors.New("build failed")
		svc.buildClient = func(*store.Exchange, string) (*trader.ExchangeClient, error) {
			return nil, buildErr
		}
		_, err := svc.ClosePosition(context.Background(), "u1", "tr-1", "BTCUSDT", "LONG")
		closeErr := assertClosePositionError(t, err, ClosePositionInternal, "Failed to connect to exchange")
		if !errors.Is(closeErr, buildErr) {
			t.Fatalf("内部错误应保留原始原因：%v", closeErr.Err)
		}
	})

	t.Run("非法平仓请求", func(t *testing.T) {
		_, svc, _ := newPositionCloseFixture(t, "indodax", true)
		_, err := svc.ClosePosition(context.Background(), "u1", "tr-1", "", "LONG")
		assertClosePositionError(t, err, ClosePositionBadRequest, "Invalid close request")
	})

	t.Run("下单失败", func(t *testing.T) {
		_, svc, venue := newPositionCloseFixture(t, "indodax", true)
		venue.submitErr = errors.New("venue down")
		_, err := svc.ClosePosition(context.Background(), "u1", "tr-1", "BTCUSDT", "LONG")
		closeErr := assertClosePositionError(t, err, ClosePositionInternal, "Close position")
		if !errors.Is(closeErr, venue.submitErr) {
			t.Fatalf("内部错误应保留原始原因：%v", closeErr.Err)
		}
	})

	t.Run("现货无可用余额", func(t *testing.T) {
		_, svc, venue := newPositionCloseFixture(t, "indodax", true)
		venue.positionsErr = tradingdomain.ErrUnsupportedCapability
		_, err := svc.ClosePosition(context.Background(), "u1", "tr-1", "BTCIDR", "LONG")
		assertClosePositionError(t, err, ClosePositionBadRequest, "No available spot balance to sell")
	})

	t.Run("现货行情失败", func(t *testing.T) {
		_, svc, venue := newPositionCloseFixture(t, "indodax", true)
		venue.positionsErr = tradingdomain.ErrUnsupportedCapability
		venue.balances = []tradingdomain.SpotBalance{{Asset: "BTC", Available: mustTestQuantity(t, "1")}}
		venue.priceErr = errors.New("quote down")
		_, err := svc.ClosePosition(context.Background(), "u1", "tr-1", "BTCIDR", "LONG")
		assertClosePositionError(t, err, ClosePositionInternal, "Read spot market price")
	})

	t.Run("现货卖出失败", func(t *testing.T) {
		_, svc, venue := newPositionCloseFixture(t, "indodax", true)
		venue.positionsErr = tradingdomain.ErrUnsupportedCapability
		venue.balances = []tradingdomain.SpotBalance{{Asset: "BTC", Available: mustTestQuantity(t, "1")}}
		venue.marketPrice = mustTestPrice(t, "500")
		venue.spotErr = errors.New("spot down")
		_, err := svc.ClosePosition(context.Background(), "u1", "tr-1", "BTCIDR", "LONG")
		assertClosePositionError(t, err, ClosePositionInternal, "Close spot holding")
	})

	t.Run("服务未配置", func(t *testing.T) {
		var svc *PositionCloseService
		_, err := svc.ClosePosition(context.Background(), "u1", "tr-1", "BTCUSDT", "LONG")
		assertClosePositionError(t, err, ClosePositionInternal, "Close position")
	})
}

func TestRecordClosePositionOrderSkips(t *testing.T) {
	report := tradingdomain.OrderReport{
		VenueOrderID:     "o-3",
		State:            tradingdomain.OrderFilled,
		FilledQuantity:   mustTestQuantity(t, "1"),
		AverageFillPrice: mustTestPrice(t, "100"),
	}

	t.Run("支持订单同步的交易所跳过", func(t *testing.T) {
		st, svc, _ := newPositionCloseFixture(t, "binance", true)
		svc.recordClosePositionOrder("tr-1", "ex-1", "binance", "BTCUSDT", "LONG", 1, 100, report)
		var count int64
		st.GormDB().Model(&store.TraderOrder{}).Count(&count)
		if count != 0 {
			t.Fatalf("不应记录订单，实际 %d", count)
		}
	})

	t.Run("NO_POSITION 跳过", func(t *testing.T) {
		st, svc, _ := newPositionCloseFixture(t, "indodax", true)
		noPos := report
		noPos.Reason = "NO_POSITION"
		svc.recordClosePositionOrder("tr-1", "ex-1", "indodax", "BTCUSDT", "LONG", 1, 100, noPos)
		var count int64
		st.GormDB().Model(&store.TraderOrder{}).Count(&count)
		if count != 0 {
			t.Fatalf("不应记录订单，实际 %d", count)
		}
	})

	t.Run("空订单号跳过", func(t *testing.T) {
		st, svc, _ := newPositionCloseFixture(t, "indodax", true)
		empty := report
		empty.VenueOrderID = " "
		svc.recordClosePositionOrder("tr-1", "ex-1", "indodax", "BTCUSDT", "LONG", 1, 100, empty)
		var count int64
		st.GormDB().Model(&store.TraderOrder{}).Count(&count)
		if count != 0 {
			t.Fatalf("不应记录订单，实际 %d", count)
		}
	})

	t.Run("订单方向映射", func(t *testing.T) {
		cases := map[string]string{
			"open_long": "BUY", "close_short": "BUY",
			"open_short": "SELL", "close_long": "SELL",
			"unknown": "BUY",
		}
		for action, want := range cases {
			if got := closeSideFromAction(action); got != want {
				t.Fatalf("closeSideFromAction(%q)=%q，期望 %q", action, got, want)
			}
		}
	})
}

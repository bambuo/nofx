package service

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	tradingdomain "nofx/domain/trading"
	"nofx/logger"
	"nofx/market"
	"nofx/store"
	"nofx/trader"
)

// ClosePositionErrorKind 描述手动平仓失败类别，供入口层映射 HTTP 响应。
type ClosePositionErrorKind int

const (
	ClosePositionBadRequest ClosePositionErrorKind = iota
	ClosePositionNotFound
	ClosePositionInternal
)

// ClosePositionError 是手动平仓用例返回的类型化错误。
type ClosePositionError struct {
	Kind      ClosePositionErrorKind
	Message   string // BadRequest/NotFound 面向调用方的文案
	Operation string // Internal 时由入口层记录并返回 "<Operation> failed"
	Err       error
}

func (e *ClosePositionError) Error() string {
	if e == nil {
		return "<nil>"
	}
	if e.Err != nil {
		return e.Err.Error()
	}
	return e.Message
}

func (e *ClosePositionError) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.Err
}

func closePositionBadRequest(msg string) error {
	return &ClosePositionError{Kind: ClosePositionBadRequest, Message: msg}
}

func closePositionNotFound(msg string) error {
	return &ClosePositionError{Kind: ClosePositionNotFound, Message: msg}
}

func closePositionInternal(operation string, err error) error {
	return &ClosePositionError{Kind: ClosePositionInternal, Operation: operation, Err: err}
}

// ClosedPosition 是衍生品一键平仓成功后的订单摘要。
type ClosedPosition struct {
	Symbol      string
	Side        string
	OrderID     string
	Status      string
	ExecutedQty float64
	AvgPrice    float64
}

// SpotSellResult 是现货卖出成功后的结果。
type SpotSellResult struct {
	OrderID    string
	Status     string
	Quantity   string
	LimitPrice string
	Report     tradingdomain.OrderReport
}

// ClosePositionOutcome 是手动平仓成功结果（衍生品平仓或现货卖出二选一）。
type ClosePositionOutcome struct {
	Position *ClosedPosition
	Spot     *SpotSellResult
}

// PositionCloseService 编排手动平仓用例（交易所客户端构建、下单与同步回填）。
type PositionCloseService struct {
	store          *store.Store
	buildClient    func(exchangeCfg *store.Exchange, userID string) (*trader.ExchangeClient, error)
	syncRetryDelay time.Duration
}

func NewPositionCloseService(st *store.Store) *PositionCloseService {
	return &PositionCloseService{
		store:          st,
		buildClient:    BuildExchangeProbeTrader,
		syncRetryDelay: 500 * time.Millisecond,
	}
}

// SyncOrdersFromExchange 立即从交易所拉取一次订单/仓位同步。
func SyncOrdersFromExchange(ctx context.Context, client *trader.ExchangeClient, traderID, exchangeID, exchangeType string, st *store.Store) error {
	return client.SyncOrdersOnce(ctx, traderID, exchangeID, exchangeType, st)
}

// ClosePosition 执行一键平仓；合约场所走市价平仓，不支持仓位的场所回退现货卖出。
func (s *PositionCloseService) ClosePosition(ctx context.Context, userID, traderID, symbol, side string) (ClosePositionOutcome, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if s == nil || s.store == nil {
		return ClosePositionOutcome{}, closePositionInternal("Close position", fmt.Errorf("position close service is not configured"))
	}

	fullConfig, err := s.store.Trader().GetFullConfig(userID, traderID)
	if err != nil {
		return ClosePositionOutcome{}, closePositionNotFound("Trader does not exist")
	}
	exchangeCfg := fullConfig.Exchange
	if exchangeCfg == nil || !exchangeCfg.Enabled {
		return ClosePositionOutcome{}, closePositionBadRequest("Exchange not configured or not enabled")
	}

	build := s.buildClient
	if build == nil {
		build = BuildExchangeProbeTrader
	}
	client, createErr := build(exchangeCfg, userID)
	if createErr != nil {
		logger.Infof("⚠️ 创建临时交易员失败：%v", createErr)
		return ClosePositionOutcome{}, closePositionInternal("Failed to connect to exchange", createErr)
	}

	requestedSide, sideErr := tradingdomain.ParsePositionSide(side)
	if sideErr != nil {
		return ClosePositionOutcome{}, closePositionBadRequest("side must be LONG or SHORT")
	}

	positions, err := client.Positions(ctx)
	if errors.Is(err, tradingdomain.ErrUnsupportedCapability) {
		return s.closeSpot(ctx, client, traderID, exchangeCfg, symbol, requestedSide)
	}
	if err != nil {
		logger.Infof("⚠️ 获取仓位失败：%v", err)
	}

	var posQty, entryPrice float64
	for _, pos := range positions {
		if strings.EqualFold(market.Normalize(pos.Instrument.Symbol), market.Normalize(symbol)) && pos.Side == requestedSide {
			posQty = pos.Quantity.Decimal().InexactFloat64()
			entryPrice = pos.EntryPrice.Decimal().InexactFloat64()
			break
		}
	}

	key := tradingdomain.DeriveIdempotencyKey("manual-close", traderID, symbol, requestedSide.String(), fmt.Sprintf("%d", time.Now().UTC().UnixNano()))
	intent, intentErr := tradingdomain.NewMarketCloseIntent(exchangeCfg.ExchangeType, symbol, key.String(), requestedSide, tradingdomain.ZeroQuantity())
	if intentErr != nil {
		return ClosePositionOutcome{}, closePositionBadRequest("Invalid close request")
	}
	report, closeErr := client.SubmitOrder(ctx, intent)
	if closeErr != nil {
		logger.Infof("❌ 平仓失败：symbol=%s，side=%s，error=%v", symbol, side, closeErr)
		return ClosePositionOutcome{}, closePositionInternal("Close position", closeErr)
	}

	closed := &ClosedPosition{
		Symbol:      symbol,
		Side:        side,
		OrderID:     report.VenueOrderID,
		Status:      report.State.String(),
		ExecutedQty: report.FilledQuantity.Decimal().InexactFloat64(),
		AvgPrice:    report.AverageFillPrice.Decimal().InexactFloat64(),
	}
	logger.Infof("✅ 平仓成功：symbol=%s，side=%s，qty=%.6f，order=%s，status=%s", symbol, side, posQty, closed.OrderID, closed.Status)

	// 手动平仓可能发生在机器人停止期间，必须立即回填成交与仓位。
	if syncErr := s.syncOrdersAfterManualClose(ctx, client, traderID, exchangeCfg.ID, exchangeCfg.ExchangeType); syncErr != nil {
		logger.Infof("  ⚠️ 手动平仓同步失败：%v", syncErr)
		s.recordClosePositionOrder(traderID, exchangeCfg.ID, exchangeCfg.ExchangeType, symbol, side, posQty, entryPrice, report)
	}

	return ClosePositionOutcome{Position: closed}, nil
}

func (s *PositionCloseService) syncOrdersAfterManualClose(ctx context.Context, exchangeTrader *trader.ExchangeClient, traderID, exchangeID, exchangeType string) error {
	var lastErr error
	for attempt := 1; attempt <= 4; attempt++ {
		if attempt > 1 {
			timer := time.NewTimer(time.Duration(attempt-1) * s.syncRetryDelay)
			select {
			case <-ctx.Done():
				timer.Stop()
				return ctx.Err()
			case <-timer.C:
			}
		}
		if err := SyncOrdersFromExchange(ctx, exchangeTrader, traderID, exchangeID, exchangeType, s.store); err != nil {
			lastErr = err
			continue
		}
		return nil
	}
	if lastErr != nil {
		return lastErr
	}
	return fmt.Errorf("manual close sync did not run")
}

// recordClosePositionOrder 将平仓订单记录到数据库（直接使用 FILLED 状态）
func (s *PositionCloseService) recordClosePositionOrder(traderID, exchangeID, exchangeType, symbol, side string, quantity, exitPrice float64, report tradingdomain.OrderReport) {
	// 对支持 OrderSync 的交易所跳过 —— 由后台同步处理，避免重复
	switch exchangeType {
	case "binance", "lighter", "hyperliquid", "bybit", "okx", "bitget", "aster", "gate":
		logger.Infof("  📝 平仓订单将由 OrderSync 同步，跳过即时记录")
		return
	}

	// NO_POSITION 不产生订单记录。
	if strings.EqualFold(report.Reason, "NO_POSITION") {
		logger.Infof("  ⚠️ 没有可平仓位，跳过订单记录")
		return
	}
	orderID := strings.TrimSpace(report.VenueOrderID)
	if report.FilledQuantity.Decimal().IsPositive() {
		quantity = report.FilledQuantity.Decimal().InexactFloat64()
	}
	if report.AverageFillPrice.IsPositive() {
		exitPrice = report.AverageFillPrice.Decimal().InexactFloat64()
	}

	if orderID == "" || orderID == "0" {
		logger.Infof("  ⚠️ 订单 ID 为空，跳过记录")
		return
	}

	var orderAction string
	if side == "LONG" {
		orderAction = "close_long"
	} else {
		orderAction = "close_short"
	}

	// 如果没有平仓价，使用入场价
	if exitPrice == 0 {
		exitPrice = quantity * 100 // 如果没有价格则粗略估算
	}

	// 估算手续费（Lighter taker 为 0.04%）
	fee := exitPrice * quantity * 0.0004

	orderRecord := &store.TraderOrder{
		TraderID:        traderID,
		ExchangeID:      exchangeID,
		ExchangeType:    exchangeType,
		ExchangeOrderID: orderID,
		Symbol:          symbol,
		PositionSide:    side,
		OrderAction:     orderAction,
		Type:            "MARKET",
		Side:            closeSideFromAction(orderAction),
		Quantity:        quantity,
		Price:           0,
		Status:          "FILLED",
		FilledQuantity:  quantity,
		AvgFillPrice:    exitPrice,
		Commission:      fee,
		FilledAt:        time.Now().UTC().UnixMilli(),
		CreatedAt:       time.Now().UTC().UnixMilli(),
		UpdatedAt:       time.Now().UTC().UnixMilli(),
	}

	if err := s.store.Order().CreateOrder(orderRecord); err != nil {
		logger.Infof("  ⚠️ 记录订单失败：%v", err)
		return
	}

	logger.Infof("  ✅ 订单已记录为 FILLED：%s [%s] %s qty=%.6f price=%.6f", orderID, orderAction, symbol, quantity, exitPrice)

	tradeID := fmt.Sprintf("%s-%d", orderID, time.Now().UnixNano())
	fillRecord := &store.TraderFill{
		TraderID:        traderID,
		ExchangeID:      exchangeID,
		ExchangeType:    exchangeType,
		OrderID:         orderRecord.ID,
		ExchangeOrderID: orderID,
		ExchangeTradeID: tradeID,
		Symbol:          symbol,
		Side:            closeSideFromAction(orderAction),
		Price:           exitPrice,
		Quantity:        quantity,
		QuoteQuantity:   exitPrice * quantity,
		Commission:      fee,
		CommissionAsset: "USDT",
		RealizedPnL:     0,
		IsMaker:         false,
		CreatedAt:       time.Now().UTC().UnixMilli(),
	}

	if err := s.store.Order().CreateFill(fillRecord); err != nil {
		logger.Infof("  ⚠️ 记录成交失败：%v", err)
	} else {
		logger.Infof("  ✅ 已创建成交记录：price=%.6f qty=%.6f", exitPrice, quantity)
	}
}

func closeSideFromAction(action string) string {
	switch action {
	case "open_long", "close_short":
		return "BUY"
	case "open_short", "close_long":
		return "SELL"
	default:
		return "BUY"
	}
}

// closeSpot 通过场所现货角色卖出可用现货持仓，不创建也不平掉杠杆仓位。
func (s *PositionCloseService) closeSpot(ctx context.Context, client *trader.ExchangeClient, traderID string, exchangeCfg *store.Exchange, symbol string, side tradingdomain.PositionSide) (ClosePositionOutcome, error) {
	if side != tradingdomain.PositionLong {
		return ClosePositionOutcome{}, closePositionBadRequest("spot holdings cannot close a short position")
	}
	balances, err := client.SpotBalances(ctx)
	if err != nil {
		return ClosePositionOutcome{}, closePositionInternal("Read spot balances", err)
	}
	instrument, err := tradingdomain.NewInstrumentID(exchangeCfg.ExchangeType, symbol)
	if err != nil {
		return ClosePositionOutcome{}, closePositionBadRequest("Invalid spot instrument")
	}
	var available tradingdomain.Quantity
	for _, balance := range balances {
		if strings.EqualFold(string(balance.Asset)+"IDR", instrument.Symbol) {
			available = balance.Available
			break
		}
	}
	if available.IsZero() {
		return ClosePositionOutcome{}, closePositionBadRequest("No available spot balance to sell")
	}
	price, err := client.MarketPrice(ctx, instrument)
	if err != nil {
		return ClosePositionOutcome{}, closePositionInternal("Read spot market price", err)
	}
	key := tradingdomain.DeriveIdempotencyKey("manual-spot-close", traderID, instrument.Symbol, fmt.Sprintf("%d", time.Now().UTC().UnixNano()))
	intent, err := tradingdomain.NewSpotLimitIntent(instrument.Venue, instrument.Symbol, key.String(), tradingdomain.OrderSell, available, price)
	if err != nil {
		return ClosePositionOutcome{}, closePositionBadRequest("Invalid spot sell request")
	}
	report, err := client.SubmitSpotOrder(ctx, intent)
	if err != nil {
		logger.Infof("❌ 现货卖出失败：symbol=%s，error=%v", instrument.Symbol, err)
		return ClosePositionOutcome{}, closePositionInternal("Close spot holding", err)
	}
	return ClosePositionOutcome{
		Spot: &SpotSellResult{
			OrderID:    report.VenueOrderID,
			Status:     report.State.String(),
			Quantity:   report.RequestedQuantity.String(),
			LimitPrice: report.LimitPrice.String(),
			Report:     report,
		},
	}, nil
}

package okx

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	tradingdomain "nofx/domain/trading"
	"nofx/logger"

	"github.com/shopspring/decimal"
)

func okxPositionKey(instrument tradingdomain.InstrumentID, side tradingdomain.PositionSide) string {
	return instrument.Key() + ":" + side.String()
}

// Positions 获取全部仓位。
func (t *OKXTrader) Positions(ctx context.Context) ([]tradingdomain.PositionSnapshot, error) {
	t.positionsCacheMutex.RLock()
	if t.cachedPositions != nil && time.Since(t.positionsCacheTime) < t.cacheDuration {
		cached := append([]tradingdomain.PositionSnapshot(nil), t.cachedPositions...)
		t.positionsCacheMutex.RUnlock()
		logger.Infof("✓ 使用缓存的 OKX 仓位")
		return cached, nil
	}
	t.positionsCacheMutex.RUnlock()
	return t.freshPositions(ctx)
}

// freshPositions 绕过缓存获取最新仓位。
func (t *OKXTrader) freshPositions(ctx context.Context) ([]tradingdomain.PositionSnapshot, error) {
	logger.Infof("🔄 正在调用 OKX API 获取仓位...")
	data, err := t.doRequestContext(ctx, "GET", okxPositionPath+"?instType=SWAP", nil)
	if err != nil {
		return nil, fmt.Errorf("failed to get positions: %w", err)
	}
	var positions []struct {
		InstID  string `json:"instId"`
		PosSide string `json:"posSide"`
		Pos     string `json:"pos"`
		AvgPx   string `json:"avgPx"`
		MarkPx  string `json:"markPx"`
		Upl     string `json:"upl"`
		Lever   string `json:"lever"`
		LiqPx   string `json:"liqPx"`
		Margin  string `json:"margin"`
		MgnMode string `json:"mgnMode"`
		CTime   string `json:"cTime"`
		UTime   string `json:"uTime"`
	}
	if err := json.Unmarshal(data, &positions); err != nil {
		return nil, fmt.Errorf("failed to parse position data: %w", err)
	}
	result := make([]tradingdomain.PositionSnapshot, 0, len(positions))
	marginModes := make(map[string]tradingdomain.MarginMode, len(positions))
	observedAt := time.Now().UTC()
	for _, pos := range positions {
		contractCount, err := okxDecimal(pos.Pos)
		if err != nil {
			return nil, err
		}
		if contractCount.IsZero() {
			continue
		}
		entryRaw, err := okxDecimal(pos.AvgPx)
		if err != nil {
			return nil, err
		}
		markRaw, err := okxDecimal(pos.MarkPx)
		if err != nil {
			return nil, err
		}
		upl, err := okxDecimal(pos.Upl)
		if err != nil {
			return nil, err
		}
		leverageRaw, err := okxDecimal(pos.Lever)
		if err != nil {
			return nil, err
		}
		liqRaw, err := okxDecimal(pos.LiqPx)
		if err != nil {
			return nil, err
		}
		marginRaw, err := okxDecimal(pos.Margin)
		if err != nil {
			return nil, err
		}
		cTime, err := okxDecimal(pos.CTime)
		if err != nil {
			return nil, err
		}
		symbol := t.convertSymbolBack(pos.InstID)
		instrument, err := tradingdomain.NewInstrumentID("okx", symbol)
		if err != nil {
			return nil, err
		}
		contractsAbs := contractCount.Abs()
		side := tradingdomain.PositionLong
		if strings.EqualFold(pos.PosSide, "short") || contractCount.IsNegative() {
			side = tradingdomain.PositionShort
		}
		inst, err := t.getInstrumentContext(ctx, symbol)
		if err != nil {
			return nil, fmt.Errorf("get instrument for position %s: %w", pos.InstID, err)
		}
		ctVal, err := okxCtValDecimal(inst)
		if err != nil {
			return nil, err
		}
		quantity, err := tradingdomain.NewQuantity(contractsAbs.Mul(ctVal))
		if err != nil {
			return nil, err
		}
		entryPrice, err := tradingdomain.NewPrice(entryRaw)
		if err != nil {
			return nil, err
		}
		markPrice, err := tradingdomain.NewPrice(markRaw)
		if err != nil {
			return nil, err
		}
		liquidation, err := tradingdomain.NewPrice(liqRaw)
		if err != nil {
			return nil, err
		}
		leverage := int(leverageRaw.IntPart())
		if !marginRaw.IsPositive() && markRaw.IsPositive() && leverage > 0 {
			marginRaw = contractsAbs.Mul(ctVal).Mul(markRaw).Div(decimal.NewFromInt(int64(leverage)))
		}
		mode := tradingdomain.MarginCross
		if strings.EqualFold(pos.MgnMode, "isolated") {
			mode = tradingdomain.MarginIsolated
		}
		marginModes[okxPositionKey(instrument, side)] = mode
		var openedAt time.Time
		if !cTime.IsZero() {
			openedAt = time.UnixMilli(cTime.IntPart()).UTC()
		}
		result = append(result, tradingdomain.PositionSnapshot{
			Instrument:       instrument,
			Side:             side,
			Quantity:         quantity,
			EntryPrice:       entryPrice,
			MarkPrice:        markPrice,
			Leverage:         leverage,
			UnrealizedPnL:    tradingdomain.NewMoney(upl, "USDT"),
			LiquidationPrice: liquidation,
			MarginUsed:       tradingdomain.NewMoney(marginRaw, "USDT"),
			OpenedAt:         openedAt,
			ObservedAt:       observedAt,
		})
	}
	t.positionsCacheMutex.Lock()
	t.cachedPositions = append([]tradingdomain.PositionSnapshot(nil), result...)
	t.positionMarginModes = marginModes
	t.positionsCacheTime = time.Now()
	t.positionsCacheMutex.Unlock()
	return result, nil
}

func (t *OKXTrader) positionMarginMode(instrument tradingdomain.InstrumentID, side tradingdomain.PositionSide) tradingdomain.MarginMode {
	t.positionsCacheMutex.RLock()
	mode, ok := t.positionMarginModes[okxPositionKey(instrument, side)]
	t.positionsCacheMutex.RUnlock()
	if ok {
		return mode
	}
	return tradingdomain.MarginCross
}

// InvalidatePositionCache 清除仓位缓存，使下次调用强制获取最新数据。
func (t *OKXTrader) InvalidatePositionCache() {
	t.positionsCacheMutex.Lock()
	t.cachedPositions = nil
	t.positionMarginModes = nil
	t.positionsCacheTime = time.Time{}
	t.positionsCacheMutex.Unlock()
}

// getInstrument 获取合约信息。
func (t *OKXTrader) getInstrument(symbol string) (*OKXInstrument, error) {
	return t.getInstrumentContext(context.Background(), symbol)
}

func (t *OKXTrader) getInstrumentContext(ctx context.Context, symbol string) (*OKXInstrument, error) {
	instID := t.convertSymbol(symbol)
	t.instrumentsCacheMutex.RLock()
	if inst, ok := t.instrumentsCache[instID]; ok && time.Since(t.instrumentsCacheTime) < 5*time.Minute {
		t.instrumentsCacheMutex.RUnlock()
		return inst, nil
	}
	t.instrumentsCacheMutex.RUnlock()

	path := fmt.Sprintf("%s?instType=SWAP&instId=%s", okxInstrumentsPath, instID)
	data, err := t.doRequestContext(ctx, "GET", path, nil)
	if err != nil {
		return nil, err
	}
	var instruments []struct {
		InstID   string `json:"instId"`
		CtVal    string `json:"ctVal"`
		CtMult   string `json:"ctMult"`
		LotSz    string `json:"lotSz"`
		MinSz    string `json:"minSz"`
		MaxMktSz string `json:"maxMktSz"`
		TickSz   string `json:"tickSz"`
		CtType   string `json:"ctType"`
	}
	if err := json.Unmarshal(data, &instruments); err != nil {
		return nil, err
	}
	if len(instruments) == 0 {
		return nil, fmt.Errorf("instrument info not found: %s", instID)
	}
	inst := instruments[0]
	ctVal, _ := okxDecimal(inst.CtVal)
	ctMult, _ := okxDecimal(inst.CtMult)
	lotSz, _ := okxDecimal(inst.LotSz)
	minSz, _ := okxDecimal(inst.MinSz)
	maxMktSz, _ := okxDecimal(inst.MaxMktSz)
	tickSz, _ := okxDecimal(inst.TickSz)
	instrument := &OKXInstrument{
		InstID:   inst.InstID,
		CtVal:    ctVal.InexactFloat64(),
		CtMult:   ctMult.InexactFloat64(),
		LotSz:    lotSz.InexactFloat64(),
		MinSz:    minSz.InexactFloat64(),
		MaxMktSz: maxMktSz.InexactFloat64(),
		TickSz:   tickSz.InexactFloat64(),
		CtType:   inst.CtType,
	}
	t.instrumentsCacheMutex.Lock()
	if t.instrumentsCache == nil {
		t.instrumentsCache = make(map[string]*OKXInstrument)
	}
	t.instrumentsCache[instID] = instrument
	t.instrumentsCacheTime = time.Now()
	t.instrumentsCacheMutex.Unlock()
	return instrument, nil
}

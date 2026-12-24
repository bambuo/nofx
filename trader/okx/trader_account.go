package okx

import (
	"encoding/json"
	"fmt"
	"nofx/logger"
	"nofx/trader/types"
	"strconv"
	"strings"
	"time"
)

// GetBalance 获取账户余额
func (t *OKXTrader) GetBalance() (map[string]any, error) {
	// 检查缓存
	t.balanceCacheMutex.RLock()
	if t.cachedBalance != nil && time.Since(t.balanceCacheTime) < t.cacheDuration {
		t.balanceCacheMutex.RUnlock()
		logger.Infof("✓ Using cached OKX account balance")
		return t.cachedBalance, nil
	}
	t.balanceCacheMutex.RUnlock()

	logger.Infof("🔄 Calling OKX API to get account balance...")
	data, err := t.doRequest("GET", okxAccountPath, nil)
	if err != nil {
		return nil, fmt.Errorf("failed to get account balance: %w", err)
	}

	var balances []struct {
		TotalEq string `json:"totalEq"`
		AdjEq   string `json:"adjEq"`
		IsoEq   string `json:"isoEq"`
		OrdFroz string `json:"ordFroz"`
		Details []struct {
			Ccy      string `json:"ccy"`
			Eq       string `json:"eq"`
			CashBal  string `json:"cashBal"`
			AvailBal string `json:"availBal"`
			UPL      string `json:"upl"`
		} `json:"details"`
	}

	if err := json.Unmarshal(data, &balances); err != nil {
		return nil, fmt.Errorf("failed to parse balance data: %w", err)
	}

	if len(balances) == 0 {
		return nil, fmt.Errorf("no balance data received")
	}

	balance := balances[0]

	// 查找 USDT 余额
	var usdtAvail, usdtUPL float64
	for _, detail := range balance.Details {
		if detail.Ccy == "USDT" {
			if usdtAvail, err = types.ParseFloatField("availBal", detail.AvailBal); err != nil {
				return nil, err
			}
			if usdtUPL, err = types.ParseFloatField("upl", detail.UPL); err != nil {
				return nil, err
			}
			break
		}
	}

	totalEq, err := types.ParseFloatField("totalEq", balance.TotalEq)
	if err != nil {
		return nil, err
	}

	result := map[string]any{
		"totalWalletBalance":    totalEq,
		"availableBalance":      usdtAvail,
		"totalUnrealizedProfit": usdtUPL,
	}

	logger.Infof("✓ OKX balance: Total equity=%.2f, Available=%.2f, Unrealized PnL=%.2f", totalEq, usdtAvail, usdtUPL)

	// 更新缓存
	t.balanceCacheMutex.Lock()
	t.cachedBalance = result
	t.balanceCacheTime = time.Now()
	t.balanceCacheMutex.Unlock()

	return result, nil
}

// SetMarginMode 配置将应用于此交易员实例之后
// 所有杠杆和订单请求的保证金模式（全仓/逐仓）。
//
// OKX V5 统一账户没有可可靠工作的按 symbol 切换模式端点 ——
// 可可靠工作的按 symbol 切换模式端点 —— 旧版 /api/v5/account/set-isolated-mode 端点在统一账户上调用时返回
// 错误 51000（"Parameter isoMode error"）。
// 相反，OKX 对每个请求通过 /api/v5/account/set-leverage 上的 mgnMode
// 字段和下单时的 tdMode 字段应用模式。
//
// 因此，此实现将配置的模式保存在本地并注入
// 之后每个 API 请求，而不在此处调用 API。
// 注意：与此接口的 Binance/Bybit 实现不同，本方法不发起网络调用
// —— 仅更新本地状态。
func (t *OKXTrader) SetMarginMode(symbol string, isCrossMargin bool) error {
	t.isCrossMargin = isCrossMargin
	mgnMode := t.marginMode()

	// OKX V5 统一账户通过 tdMode 按订单应用全仓/逐仓，
	// 而杠杆通过 /account/set-leverage 上的 mgnMode 设置。
	// 将配置的模式保存在本地，使后续杠杆/订单调用使用它，
	// 而不再调用返回 51000 错误的旧版 isolated-mode 端点。
	logger.Infof("  ✓ %s margin mode configured as %s (applied via tdMode/mgnMode on subsequent requests)", symbol, mgnMode)
	return nil
}

// SetLeverage 设置杠杆
func (t *OKXTrader) SetLeverage(symbol string, leverage int) error {
	instId := t.convertSymbol(symbol)
	marginMode := t.marginMode()

	// 同时设置多头和空头杠杆
	for _, posSide := range []string{"long", "short"} {
		body := map[string]any{
			"instId":  instId,
			"lever":   strconv.Itoa(leverage),
			"mgnMode": marginMode,
			"posSide": posSide,
		}

		_, err := t.doRequest("POST", okxLeveragePath, body)
		if err != nil {
			// 如果已是目标杠杆则忽略
			if strings.Contains(err.Error(), "same") {
				continue
			}
			logger.Infof("  ⚠️ Failed to set %s %s leverage: %v", symbol, posSide, err)
		}
	}

	logger.Infof("  ✓ %s leverage set to %dx (%s)", symbol, leverage, marginMode)
	return nil
}

// GetMarketPrice 获取市场价格
func (t *OKXTrader) GetMarketPrice(symbol string) (float64, error) {
	instId := t.convertSymbol(symbol)
	path := fmt.Sprintf("%s?instId=%s", okxTickerPath, instId)

	data, err := t.doRequest("GET", path, nil)
	if err != nil {
		return 0, fmt.Errorf("failed to get price: %w", err)
	}

	var tickers []struct {
		Last string `json:"last"`
	}

	if err := json.Unmarshal(data, &tickers); err != nil {
		return 0, err
	}

	if len(tickers) == 0 {
		return 0, fmt.Errorf("no price data received")
	}

	price, err := strconv.ParseFloat(tickers[0].Last, 64)
	if err != nil {
		return 0, err
	}

	return price, nil
}

// GetClosedPnL 从 OKX 获取已平仓仓位的 PnL 记录
// OKX API 地址：/api/v5/account/positions-history
func (t *OKXTrader) GetClosedPnL(startTime time.Time, limit int) ([]types.ClosedPnLRecord, error) {
	if limit <= 0 {
		limit = 100
	}
	if limit > 100 {
		limit = 100
	}

	// 构建带参数的查询路径
	path := fmt.Sprintf("/api/v5/account/positions-history?instType=SWAP&limit=%d", limit)
	if !startTime.IsZero() {
		path += fmt.Sprintf("&after=%d", startTime.UnixMilli())
	}

	data, err := t.doRequest("GET", path, nil)
	if err != nil {
		return nil, fmt.Errorf("failed to get positions history: %w", err)
	}

	var resp struct {
		Code string `json:"code"`
		Msg  string `json:"msg"`
		Data []struct {
			InstID        string `json:"instId"`        // 合约 ID（例如 "BTC-USDT-SWAP"）
			Direction     string `json:"direction"`     // 仓位方向："long" 或 "short"
			OpenAvgPx     string `json:"openAvgPx"`     // 平均开仓价
			CloseAvgPx    string `json:"closeAvgPx"`    // 平均平仓价
			CloseTotalPos string `json:"closeTotalPos"` // 已平仓数量
			RealizedPnl   string `json:"realizedPnl"`   // 已实现 PnL
			Fee           string `json:"fee"`           // 总手续费
			FundingFee    string `json:"fundingFee"`    // 资金费
			Lever         string `json:"lever"`         // Leverage
			CTime         string `json:"cTime"`         // 仓位开仓时间
			UTime         string `json:"uTime"`         // 仓位平仓时间
			Type          string `json:"type"`          // 平仓类型：1=平仓，2=部分平仓，3=强平，4=部分强平
			PosId         string `json:"posId"`         // 仓位 ID
		} `json:"data"`
	}

	if err := json.Unmarshal(data, &resp); err != nil {
		return nil, fmt.Errorf("failed to parse response: %w", err)
	}

	if resp.Code != "0" {
		return nil, fmt.Errorf("OKX API error: %s - %s", resp.Code, resp.Msg)
	}

	records := make([]types.ClosedPnLRecord, 0, len(resp.Data))

	for _, pos := range resp.Data {
		record := types.ClosedPnLRecord{}

		// 将合约 ID 转换为标准格式（BTC-USDT-SWAP -> BTCUSDT）
		parts := strings.Split(pos.InstID, "-")
		if len(parts) >= 2 {
			record.Symbol = parts[0] + parts[1]
		} else {
			record.Symbol = pos.InstID
		}

		// Side
		record.Side = pos.Direction // OKX 已返回 "long" 或 "short"

		// Prices
		record.EntryPrice, _ = strconv.ParseFloat(pos.OpenAvgPx, 64)
		record.ExitPrice, _ = strconv.ParseFloat(pos.CloseAvgPx, 64)

		// Quantity
		record.Quantity, _ = strconv.ParseFloat(pos.CloseTotalPos, 64)

		// PnL
		record.RealizedPnL, _ = strconv.ParseFloat(pos.RealizedPnl, 64)

		// Fee
		fee, _ := strconv.ParseFloat(pos.Fee, 64)
		fundingFee, _ := strconv.ParseFloat(pos.FundingFee, 64)
		record.Fee = -fee + fundingFee // OKX 中手续费为负值

		// Leverage
		lev, _ := strconv.ParseFloat(pos.Lever, 64)
		record.Leverage = int(lev)

		// Times
		cTime, _ := strconv.ParseInt(pos.CTime, 10, 64)
		uTime, _ := strconv.ParseInt(pos.UTime, 10, 64)
		record.EntryTime = time.UnixMilli(cTime).UTC()
		record.ExitTime = time.UnixMilli(uTime).UTC()

		// 平仓类型
		switch pos.Type {
		case "1", "2":
			record.CloseType = "unknown" // 可能是手动或 AI，需要交叉核对
		case "3", "4":
			record.CloseType = "liquidation"
		default:
			record.CloseType = "unknown"
		}

		// 交易所 ID
		record.ExchangeID = pos.PosId

		records = append(records, record)
	}

	return records, nil
}

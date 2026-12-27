// Package service 承载 HTTP/渠道层之外的应用用例编排（薄 service 层）。
// 入口层（api 等）只做参数校验与响应，业务编排与外部访问逻辑放在本包。
package service

import (
	"context"
	"fmt"
	"maps"
	"strconv"
	"strings"
	"sync"
	"time"

	"nofx/logger"
	"nofx/store"
	"nofx/trader"
	"nofx/trader/aster"
	"nofx/trader/binance"
	"nofx/trader/bitget"
	"nofx/trader/bybit"
	"nofx/trader/gate"
	hyperliquidtrader "nofx/trader/hyperliquid"
	"nofx/trader/indodax"
	"nofx/trader/kucoin"
	"nofx/trader/lighter"
	"nofx/trader/okx"
)

const exchangeAccountStateCacheTTL = 30 * time.Second

const (
	exchangeAccountStatusOK                 = "ok"
	exchangeAccountStatusDisabled           = "disabled"
	exchangeAccountStatusMissingCredentials = "missing_credentials"
	exchangeAccountStatusInvalidCredentials = "invalid_credentials"
	exchangeAccountStatusPermissionDenied   = "permission_denied"
	exchangeAccountStatusUnavailable        = "unavailable"
)

// ExchangeAccountState 是单个交易所配置的连通性与余额摘要。
type ExchangeAccountState struct {
	ExchangeID       string    `json:"exchange_id"`
	Status           string    `json:"status"`
	DisplayBalance   string    `json:"display_balance,omitempty"`
	Asset            string    `json:"asset,omitempty"`
	TotalEquity      float64   `json:"total_equity,omitempty"`
	AvailableBalance float64   `json:"available_balance,omitempty"`
	CheckedAt        time.Time `json:"checked_at"`
	ErrorCode        string    `json:"error_code,omitempty"`
	ErrorMessage     string    `json:"error_message,omitempty"`
}

type cachedExchangeAccountStates struct {
	states   map[string]ExchangeAccountState
	cachedAt time.Time
}

type exchangeAccountStateCache struct {
	entries map[string]cachedExchangeAccountStates
	mu      sync.RWMutex
}

func newExchangeAccountStateCache() *exchangeAccountStateCache {
	return &exchangeAccountStateCache{
		entries: make(map[string]cachedExchangeAccountStates),
	}
}

func (c *exchangeAccountStateCache) get(userID string) (map[string]ExchangeAccountState, bool) {
	c.mu.RLock()
	entry, ok := c.entries[userID]
	c.mu.RUnlock()
	if !ok || time.Since(entry.cachedAt) >= exchangeAccountStateCacheTTL {
		return nil, false
	}
	return cloneExchangeAccountStates(entry.states), true
}

func (c *exchangeAccountStateCache) set(userID string, states map[string]ExchangeAccountState) {
	c.mu.Lock()
	c.entries[userID] = cachedExchangeAccountStates{
		states:   cloneExchangeAccountStates(states),
		cachedAt: time.Now(),
	}
	c.mu.Unlock()
}

func (c *exchangeAccountStateCache) invalidate(userID string) {
	c.mu.Lock()
	delete(c.entries, userID)
	c.mu.Unlock()
}

func cloneExchangeAccountStates(states map[string]ExchangeAccountState) map[string]ExchangeAccountState {
	cloned := make(map[string]ExchangeAccountState, len(states))
	maps.Copy(cloned, states)
	return cloned
}

// ExchangeAccountStateService 探测用户各交易所账户配置的连通性与余额摘要（30s 缓存）。
type ExchangeAccountStateService struct {
	store *store.Store
	cache *exchangeAccountStateCache
}

func NewExchangeAccountStateService(st *store.Store) *ExchangeAccountStateService {
	return &ExchangeAccountStateService{store: st, cache: newExchangeAccountStateCache()}
}

// Invalidate 清除指定用户的账户状态缓存（交易所配置变更后调用）。
func (s *ExchangeAccountStateService) Invalidate(userID string) {
	if s == nil || s.cache == nil {
		return
	}
	s.cache.invalidate(userID)
}

// List 返回用户所有交易所账户的探测结果；并发探测各账户并写入缓存。
func (s *ExchangeAccountStateService) List(ctx context.Context, userID string) (map[string]ExchangeAccountState, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if s == nil || s.store == nil {
		return nil, fmt.Errorf("exchange account state service is not configured")
	}
	if cached, ok := s.cache.get(userID); ok {
		return cached, nil
	}

	exchanges, err := s.store.Exchange().List(userID)
	if err != nil {
		return nil, err
	}

	states := make(map[string]ExchangeAccountState, len(exchanges))
	if len(exchanges) == 0 {
		return states, nil
	}

	var wg sync.WaitGroup
	var mu sync.Mutex

	for _, exchangeCfg := range exchanges {
		wg.Go(func() {
			state := probeExchangeAccountState(ctx, exchangeCfg, userID)
			mu.Lock()
			states[exchangeCfg.ID] = state
			mu.Unlock()
		})
	}

	wg.Wait()
	s.cache.set(userID, states)

	return cloneExchangeAccountStates(states), nil
}

func probeExchangeAccountState(ctx context.Context, exchangeCfg *store.Exchange, userID string) ExchangeAccountState {
	state := ExchangeAccountState{
		ExchangeID: exchangeCfg.ID,
		CheckedAt:  time.Now().UTC(),
		Asset:      AccountAssetForExchange(exchangeCfg.ExchangeType),
	}

	if !exchangeCfg.Enabled {
		state.Status = exchangeAccountStatusDisabled
		state.ErrorCode = "EXCHANGE_DISABLED"
		state.ErrorMessage = "Exchange account is disabled"
		return state
	}

	if status, code, message, missing := missingExchangeCredentials(exchangeCfg); missing {
		state.Status = status
		state.ErrorCode = code
		state.ErrorMessage = message
		return state
	}

	tempTrader, err := BuildExchangeProbeTrader(exchangeCfg, userID)
	if err != nil {
		status, code, message := classifyExchangeProbeError(err)
		state.Status = status
		state.ErrorCode = code
		state.ErrorMessage = message
		return state
	}

	account, err := tempTrader.AccountSnapshot(ctx)
	if err != nil {
		status, code, message := classifyExchangeProbeError(err)
		state.Status = status
		state.ErrorCode = code
		state.ErrorMessage = message
		logger.Infof("⚠️ 探测交易所账户 %s（%s）失败：%v", exchangeCfg.ID, exchangeCfg.ExchangeType, err)
		return state
	}

	totalEquity := account.TotalEquity.InexactFloat64()
	if totalEquity <= 0 {
		totalEquity = account.WalletBalance.InexactFloat64() + account.UnrealizedPnL.InexactFloat64()
	}
	if totalEquity <= 0 {
		totalEquity = account.AvailableBalance.InexactFloat64()
	}
	availableBalance := account.AvailableBalance.InexactFloat64()
	totalFound := totalEquity > 0
	availableFound := availableBalance > 0

	if !totalFound && availableFound {
		totalEquity = availableBalance
		totalFound = true
	}

	if !availableFound && totalFound {
		availableBalance = totalEquity
		availableFound = true
	}

	if !totalFound && !availableFound {
		state.Status = exchangeAccountStatusUnavailable
		state.ErrorCode = "BALANCE_NOT_FOUND"
		state.ErrorMessage = "Connected but no balance fields were returned"
		return state
	}

	state.Status = exchangeAccountStatusOK
	if totalFound {
		state.TotalEquity = totalEquity
		state.DisplayBalance = formatDisplayBalance(totalEquity, state.Asset)
	}
	if availableFound {
		state.AvailableBalance = availableBalance
		if state.DisplayBalance == "" {
			state.DisplayBalance = formatDisplayBalance(availableBalance, state.Asset)
		}
	}

	return state
}

// BuildExchangeProbeTrader 按交易所配置构造用于账户探测的交易所客户端。
func BuildExchangeProbeTrader(exchangeCfg *store.Exchange, userID string) (*trader.ExchangeClient, error) {
	switch exchangeCfg.ExchangeType {
	case "binance":
		return trader.NewExchangeClient(binance.NewFuturesTrader(string(exchangeCfg.APIKey), string(exchangeCfg.SecretKey), userID), "binance"), nil
	case "bybit":
		return trader.NewExchangeClient(bybit.NewBybitTrader(string(exchangeCfg.APIKey), string(exchangeCfg.SecretKey)), "bybit"), nil
	case "okx":
		return trader.NewExchangeClient(okx.NewOKXTrader(string(exchangeCfg.APIKey), string(exchangeCfg.SecretKey), string(exchangeCfg.Passphrase)), "okx"), nil
	case "bitget":
		return trader.NewExchangeClient(bitget.NewBitgetTrader(string(exchangeCfg.APIKey), string(exchangeCfg.SecretKey), string(exchangeCfg.Passphrase)), "bitget"), nil
	case "gate":
		return trader.NewExchangeClient(gate.NewGateTrader(string(exchangeCfg.APIKey), string(exchangeCfg.SecretKey)), "gate"), nil
	case "kucoin":
		return trader.NewExchangeClient(kucoin.NewKuCoinTrader(string(exchangeCfg.APIKey), string(exchangeCfg.SecretKey), string(exchangeCfg.Passphrase)), "kucoin"), nil
	case "indodax":
		spot := indodax.NewIndodaxTrader(string(exchangeCfg.APIKey), string(exchangeCfg.SecretKey))
		spot.ConfigureTAPI2(string(exchangeCfg.IndodaxTAPI2APIKey), string(exchangeCfg.IndodaxTAPI2SecretKey))
		return trader.NewExchangeClient(spot, "indodax"), nil
	case "hyperliquid":
		raw, err := hyperliquidtrader.NewHyperliquidTrader(
			string(exchangeCfg.APIKey),
			exchangeCfg.HyperliquidWalletAddr,
			exchangeCfg.Testnet,
			exchangeCfg.HyperliquidUnifiedAcct,
		)
		if err != nil {
			return nil, err
		}
		return trader.NewExchangeClient(raw, "hyperliquid"), nil
	case "aster":
		raw, err := aster.NewAsterTrader(
			exchangeCfg.AsterUser,
			exchangeCfg.AsterSigner,
			string(exchangeCfg.AsterPrivateKey),
		)
		if err != nil {
			return nil, err
		}
		return trader.NewExchangeClient(raw, "aster"), nil
	case "lighter":
		raw, err := lighter.NewLighterTraderV2(
			exchangeCfg.LighterWalletAddr,
			string(exchangeCfg.LighterAPIKeyPrivateKey),
			exchangeCfg.LighterAPIKeyIndex,
			false,
		)
		if err != nil {
			return nil, err
		}
		return trader.NewExchangeClient(raw, "lighter"), nil
	default:
		return nil, fmt.Errorf("unsupported exchange type: %s", exchangeCfg.ExchangeType)
	}
}

func formatDisplayBalance(value float64, asset string) string {
	formatted := strconv.FormatFloat(value, 'f', 4, 64)
	formatted = strings.TrimRight(strings.TrimRight(formatted, "0"), ".")
	if formatted == "" {
		formatted = "0"
	}
	if asset == "" {
		return formatted
	}
	return fmt.Sprintf("%s %s", formatted, asset)
}

// AccountAssetForExchange 返回交易所对应的结算资产（DEX 系为 USDC，其余为 USDT）。
func AccountAssetForExchange(exchangeType string) string {
	switch exchangeType {
	case "hyperliquid", "aster", "lighter":
		return "USDC"
	default:
		return "USDT"
	}
}

func missingExchangeCredentials(exchangeCfg *store.Exchange) (status string, code string, message string, missing bool) {
	missingFields := store.MissingRequiredExchangeCredentialFields(
		exchangeCfg.ExchangeType,
		string(exchangeCfg.APIKey),
		string(exchangeCfg.SecretKey),
		string(exchangeCfg.Passphrase),
		exchangeCfg.HyperliquidWalletAddr,
		exchangeCfg.AsterUser,
		exchangeCfg.AsterSigner,
		string(exchangeCfg.AsterPrivateKey),
		exchangeCfg.LighterWalletAddr,
		string(exchangeCfg.LighterAPIKeyPrivateKey),
	)
	if len(missingFields) > 0 {
		if len(missingFields) == 1 && missingFields[0] == "exchange_type" {
			return exchangeAccountStatusUnavailable, "UNSUPPORTED_EXCHANGE", "Unsupported exchange type", true
		}
		return exchangeAccountStatusMissingCredentials, "MISSING_REQUIRED_FIELDS", "Missing required fields: " + strings.Join(missingFields, ", "), true
	}

	return "", "", "", false
}

func classifyExchangeProbeError(err error) (status string, code string, message string) {
	if err == nil {
		return exchangeAccountStatusOK, "", ""
	}

	rawMessage := err.Error()
	msg := strings.ToLower(rawMessage)

	switch {
	case strings.Contains(msg, "unsupported exchange type"):
		return exchangeAccountStatusUnavailable, "UNSUPPORTED_EXCHANGE", "Unsupported exchange type"
	case strings.Contains(msg, "requires ") || strings.Contains(msg, "missing") || strings.Contains(msg, "empty"):
		return exchangeAccountStatusMissingCredentials, "MISSING_REQUIRED_FIELDS", "Exchange credentials are incomplete"
	case strings.Contains(msg, "permission") || strings.Contains(msg, "forbidden") || strings.Contains(msg, "no authority") || strings.Contains(msg, "not allowed"):
		return exchangeAccountStatusPermissionDenied, "PERMISSION_DENIED", "Exchange account has no permission to read balances"
	case strings.Contains(msg, "invalid") || strings.Contains(msg, "signature") || strings.Contains(msg, "unauthorized") || strings.Contains(msg, "api key") || strings.Contains(msg, "api-key") || strings.Contains(msg, "auth"):
		return exchangeAccountStatusInvalidCredentials, "INVALID_CREDENTIALS", "Exchange credentials are invalid"
	default:
		return exchangeAccountStatusUnavailable, "EXCHANGE_UNAVAILABLE", limitErrorMessage(rawMessage)
	}
}

func limitErrorMessage(message string) string {
	message = strings.TrimSpace(message)
	if message == "" {
		return "Unable to fetch exchange balance right now"
	}
	if len(message) <= 160 {
		return message
	}
	return message[:157] + "..."
}

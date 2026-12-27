package api

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"

	"nofx/assistant"
	"nofx/config"
	"nofx/logger"
	"nofx/market"
	"nofx/service"
	"nofx/store"

	"github.com/gin-gonic/gin"
)

// confirmHeaderName 是确认重放请求携带预览令牌的头。
const confirmHeaderName = "X-Confirm-Token"

// confirmationSpec 描述一条需要双阶段确认的写路由：动作类型、目标提取
// 与预览构造。预览只做只读查询，不得产生副作用。
type confirmationSpec struct {
	kind       string
	targetKind string
	targetID   func(c *gin.Context) string
	preview    func(s *Server, c *gin.Context, targetID string) (summary, riskNotice string, err error)
}

// confirmationEnabled 返回服务端确认开关；默认读取全局配置，测试可注入。
func (s *Server) confirmationEnabled() bool {
	if s.requireConfirmations != nil {
		return s.requireConfirmations()
	}
	return config.Get().ConfirmationRequired
}

// confirmable 是高风险写操作的确认中间件。开关关闭时直接放行（与历史
// 行为一致）；开启时无令牌的请求只生成预览并返回 409 confirmation_required，
// 携带 X-Confirm-Token 的重放请求必须与预览的动作、目标和请求体摘要完全
// 一致才能原子占用令牌并执行。
func (s *Server) confirmable(spec *confirmationSpec) gin.HandlerFunc {
	return func(c *gin.Context) {
		if !s.confirmationEnabled() {
			c.Next()
			return
		}
		if s.assistant == nil {
			SafeInternalError(c, "Confirmation backend unavailable", errors.New("assistant service not initialized"))
			c.Abort()
			return
		}
		userID := c.GetString("user_id")
		if userID == "" {
			SafeUnauthorized(c)
			c.Abort()
			return
		}
		bodyHash, err := bindRequestBody(c)
		if err != nil {
			SafeBadRequest(c, "Failed to read request body")
			c.Abort()
			return
		}
		targetID := strings.TrimSpace(spec.targetID(c))
		token := strings.TrimSpace(c.GetHeader(confirmHeaderName))
		if token == "" {
			s.issueConfirmationPreview(c, userID, spec, targetID, bodyHash)
			c.Abort()
			return
		}
		if err := s.assistant.ClaimForExecution(c.Request.Context(), userID, token, assistant.ClaimExpectation{
			Kind: spec.kind, TargetID: targetID, BodyHash: bodyHash,
		}); err != nil {
			s.rejectConfirmation(c, err)
			c.Abort()
			return
		}
		c.Next()
		status := c.Writer.Status()
		var execErr error
		if status >= http.StatusBadRequest {
			execErr = fmt.Errorf("operation rejected with HTTP %d", status)
		}
		s.assistant.FinishExecution(c.Request.Context(), userID, token, execErr)
	}
}

// bindRequestBody 读取并缓存请求体，返回其摘要；无请求体返回空串。
// gin 只允许读取一次 Body，这里读完后必须还原供后续处理器绑定。
func bindRequestBody(c *gin.Context) (string, error) {
	if c.Request.Body == nil || c.Request.ContentLength == 0 {
		return "", nil
	}
	raw, err := c.GetRawData()
	if err != nil {
		return "", err
	}
	c.Request.Body = io.NopCloser(bytes.NewReader(raw))
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:]), nil
}

// issueConfirmationPreview 构造预览并返回 409 confirmation_required。
func (s *Server) issueConfirmationPreview(c *gin.Context, userID string, spec *confirmationSpec, targetID, bodyHash string) {
	summary, riskNotice, err := spec.preview(s, c, targetID)
	if err != nil {
		SafeBadRequestWithDetails(c, err.Error(), "confirmation.preview_failed", mapStringPairs("action", spec.kind))
		return
	}
	view, err := s.assistant.CreatePreview(c.Request.Context(), userID, assistant.PreviewInput{
		Kind: spec.kind, TargetKind: spec.targetKind, TargetID: targetID,
		Summary: summary, RiskNotice: riskNotice, BodyHash: bodyHash,
	})
	if err != nil {
		logger.Errorf("[Confirm] 创建预览失败 user=%s kind=%s: %v", userID, spec.kind, err)
		SafeInternalError(c, "Failed to create confirmation preview", err)
		return
	}
	c.JSON(http.StatusConflict, gin.H{
		"error":   "This operation requires confirmation. Replay the same request with the X-Confirm-Token header set to preview.id.",
		"code":    "confirmation_required",
		"preview": view,
	})
}

// rejectConfirmation 把令牌校验失败映射为明确的响应，不执行任何写操作。
func (s *Server) rejectConfirmation(c *gin.Context, err error) {
	switch {
	case errors.Is(err, assistant.ErrActionNotFound):
		c.JSON(http.StatusNotFound, gin.H{"error": "Confirmation token not found", "code": "confirmation_required"})
	case errors.Is(err, assistant.ErrActionMismatch):
		c.JSON(http.StatusConflict, gin.H{"error": "Request parameters changed since the preview; request a new confirmation", "code": "confirmation_required"})
	case errors.Is(err, assistant.ErrActionExpired), errors.Is(err, assistant.ErrActionNotPending):
		c.JSON(http.StatusConflict, gin.H{"error": "Confirmation has expired or was already used; request a new confirmation", "code": "confirmation_required"})
	default:
		SafeInternalError(c, "Failed to verify confirmation token", err)
	}
}

// ============================================================================
// A 级高风险操作的预览构造
// ============================================================================

func traderConfirmSpec(kind string, preview func(s *Server, c *gin.Context, targetID string) (string, string, error)) *confirmationSpec {
	return &confirmationSpec{
		kind: kind, targetKind: "trader",
		targetID: func(c *gin.Context) string { return c.Param("id") },
		preview:  preview,
	}
}

// confirmSpecFor 构造非交易员目标的确认规格（exchange、strategy 等）。
func confirmSpecFor(kind, targetKind string, targetIDFn func(*gin.Context) string, preview func(s *Server, c *gin.Context, targetID string) (string, string, error)) *confirmationSpec {
	return &confirmationSpec{kind: kind, targetKind: targetKind, targetID: targetIDFn, preview: preview}
}

// shortTraderID 缩短交易员 ID 用于预览文案展示。
func shortTraderID(id string) string {
	if len(id) <= 12 {
		return id
	}
	return id[:8] + "…"
}

const stopTraderRiskNotice = "This stops the live trading loop. Existing exchange positions and exchange-side protective orders are left unchanged and should be checked separately."

func previewStartTrader(s *Server, c *gin.Context, traderID string) (string, string, error) {
	full, err := s.store.Trader().GetFullConfig(c.GetString("user_id"), traderID)
	if err != nil || full == nil || full.Trader == nil {
		return "", "", errors.New("trader does not exist or no access permission")
	}
	parts := []string{fmt.Sprintf("Start trader %q and begin live trading now.", full.Trader.Name)}
	if full.Exchange != nil {
		parts = append(parts, fmt.Sprintf("Exchange account: %s.", exchangeDisplayName(full.Exchange)))
	}
	if full.AIModel != nil {
		parts = append(parts, fmt.Sprintf("AI model: %s.", full.AIModel.Name))
	}
	return strings.Join(parts, " "), "Starting makes the AI place real orders automatically according to the strategy. Review the exchange account, leverage and risk control before confirming.", nil
}

func previewStopTrader(s *Server, c *gin.Context, traderID string) (string, string, error) {
	full, err := s.store.Trader().GetFullConfig(c.GetString("user_id"), traderID)
	if err != nil || full == nil || full.Trader == nil {
		return "", "", errors.New("trader does not exist or no access permission")
	}
	summary := fmt.Sprintf("Stop trader %q (%s). New trading cycles will be halted.", full.Trader.Name, shortTraderID(full.Trader.ID))
	return summary, stopTraderRiskNotice, nil
}

func previewDeleteTrader(s *Server, c *gin.Context, traderID string) (string, string, error) {
	full, err := s.store.Trader().GetFullConfig(c.GetString("user_id"), traderID)
	if err != nil || full == nil || full.Trader == nil {
		return "", "", errors.New("trader does not exist or no access permission")
	}
	state := "stopped"
	if trader, _ := s.traderManager.GetTrader(traderID); trader != nil && trader.GetStatus().IsRunning {
		state = "running (it will be stopped as part of the deletion)"
	}
	summary := fmt.Sprintf("Permanently delete trader %q (%s), currently %s.", full.Trader.Name, shortTraderID(full.Trader.ID), state)
	risk := "Deletion removes the trader and all of its data (orders, fills, positions, decisions, equity history) permanently and cannot be undone. This does not close any exchange positions or cancel exchange-side protective orders; reconcile them separately before deleting."
	return summary, risk, nil
}

func previewClosePosition(s *Server, c *gin.Context, traderID string) (string, string, error) {
	userID := c.GetString("user_id")
	var req struct {
		Symbol string `json:"symbol"`
		Side   string `json:"side"`
	}
	if err := c.ShouldBindJSON(&req); err != nil || strings.TrimSpace(req.Symbol) == "" || strings.TrimSpace(req.Side) == "" {
		return "", "", errors.New("symbol and side are required to preview a close")
	}
	requestedSide, sideErr := parsePreviewSide(req.Side)
	if sideErr != nil {
		return "", "", sideErr
	}
	symbol := market.Normalize(strings.TrimSpace(req.Symbol))
	summary := closePositionSummaryFromStore(s, traderID, symbol, requestedSide)
	full, err := s.store.Trader().GetFullConfig(userID, traderID)
	if err != nil || full == nil || full.Exchange == nil {
		return "", "", errors.New("trader does not exist or has no exchange account")
	}
	if client, createErr := service.BuildExchangeProbeTrader(full.Exchange, userID); createErr == nil {
		if positions, posErr := client.Positions(c.Request.Context()); posErr == nil {
			for _, pos := range positions {
				if market.Normalize(pos.Instrument.Symbol) != symbol || pos.Side.String() != requestedSide {
					continue
				}
				summary = fmt.Sprintf("Market-close %s %s position: quantity %s, entry price %s (live exchange snapshot).",
					symbol, requestedSide, pos.Quantity.String(), pos.EntryPrice.String())
				break
			}
		} else {
			summary += " (live position unavailable, showing local record)"
		}
	}
	risk := "This submits a real market order on the exchange immediately after confirmation. Partial fills and price movement between preview and confirmation are possible."
	return summary, risk, nil
}

func closePositionSummaryFromStore(s *Server, traderID, symbol, side string) string {
	summary := fmt.Sprintf("Market-close %s %s position.", symbol, side)
	if open, err := s.store.Position().GetOpenPositionBySymbol(traderID, symbol, strings.ToUpper(side)); err == nil && open != nil {
		summary = fmt.Sprintf("Market-close %s %s position: local quantity %.8f, entry %.2f.",
			symbol, side, open.Quantity, open.EntryPrice)
	}
	return summary
}

func previewUpdateTrader(s *Server, c *gin.Context, traderID string) (string, string, error) {
	userID := c.GetString("user_id")
	var req UpdateTraderRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		return "", "", errors.New("invalid trader update payload")
	}
	existing, err := s.store.Trader().GetFullConfig(userID, traderID)
	if err != nil || existing == nil || existing.Trader == nil {
		return "", "", errors.New("trader does not exist or no access permission")
	}
	traderRecord := existing.Trader
	var changes []string
	if req.Name != "" && req.Name != traderRecord.Name {
		changes = append(changes, "name")
	}
	if req.AIModelID != "" && req.AIModelID != traderRecord.AIModelID {
		changes = append(changes, "AI model")
	}
	if req.ExchangeID != "" && req.ExchangeID != traderRecord.ExchangeID {
		changes = append(changes, "exchange account")
	}
	if req.StrategyID != "" && req.StrategyID != traderRecord.StrategyID {
		changes = append(changes, "strategy")
	}
	if req.IsCrossMargin != nil && *req.IsCrossMargin != traderRecord.IsCrossMargin {
		changes = append(changes, "margin mode")
	}
	if req.BTCETHLeverage > 0 && req.BTCETHLeverage != traderRecord.BTCETHLeverage {
		changes = append(changes, "BTC/ETH leverage")
	}
	if req.AltcoinLeverage > 0 && req.AltcoinLeverage != traderRecord.AltcoinLeverage {
		changes = append(changes, "altcoin leverage")
	}
	if req.TradingSymbols != "" && req.TradingSymbols != traderRecord.TradingSymbols {
		changes = append(changes, "trading symbols")
	}
	if len(changes) == 0 {
		changes = []string{"no trading-relevant fields"}
	}
	running := false
	if trader, _ := s.traderManager.GetTrader(traderID); trader != nil && trader.GetStatus().IsRunning {
		running = true
	}
	summary := fmt.Sprintf("Update trader %q: %s.", traderRecord.Name, strings.Join(changes, ", "))
	risk := "Saving applies the new configuration immediately"
	if running {
		risk += "; the trader is currently running and will be restarted with the new configuration, resuming live trading"
	}
	risk += "."
	return summary, risk, nil
}

func previewUpdateTraderPrompt(s *Server, c *gin.Context, traderID string) (string, string, error) {
	userID := c.GetString("user_id")
	var req struct {
		CustomPrompt       string `json:"custom_prompt"`
		OverrideBasePrompt bool   `json:"override_base_prompt"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		return "", "", errors.New("invalid prompt payload")
	}
	existing, err := s.store.Trader().GetFullConfig(userID, traderID)
	if err != nil || existing == nil || existing.Trader == nil {
		return "", "", errors.New("trader does not exist or no access permission")
	}
	state := "stopped"
	if trader, _ := s.traderManager.GetTrader(traderID); trader != nil && trader.GetStatus().IsRunning {
		state = "running"
	}
	summary := fmt.Sprintf("Override the AI system prompt of trader %q (currently %s). The new prompt takes effect on the next decision cycle without restart.",
		existing.Trader.Name, state)
	risk := "The prompt steers every subsequent AI trading decision. The full prompt text is applied immediately after confirmation."
	return summary, risk, nil
}

func parsePreviewSide(value string) (string, error) {
	switch strings.ToLower(strings.TrimSpace(value)) {
	case "long", "buy":
		return "long", nil
	case "short", "sell":
		return "short", nil
	default:
		return "", errors.New("side must be LONG or SHORT")
	}
}

func previewDeleteExchange(s *Server, c *gin.Context, exchangeID string) (string, string, error) {
	userID := c.GetString("user_id")
	exchanges, err := s.store.Exchange().List(userID)
	if err != nil {
		return "", "", errors.New("failed to load exchange accounts")
	}
	var found *store.Exchange
	for _, e := range exchanges {
		if e != nil && e.ID == exchangeID {
			found = e
			break
		}
	}
	if found == nil {
		return "", "", errors.New("exchange account does not exist or no access permission")
	}
	summary := fmt.Sprintf("Permanently delete exchange account %q (%s).", found.AccountName, found.ExchangeType)
	risk := "Deletion cannot be undone. The server rejects deletion while any trader still references the account. Exchange-side positions and orders are not affected."
	return summary, risk, nil
}

func previewDeleteStrategy(s *Server, c *gin.Context, strategyID string) (string, string, error) {
	existing, err := s.store.Strategy().Get(c.GetString("user_id"), strategyID)
	if err != nil || existing == nil {
		return "", "", errors.New("strategy does not exist or no access permission")
	}
	summary := fmt.Sprintf("Permanently delete strategy %q.", existing.Name)
	risk := "Deletion cannot be undone. The server rejects deletion while the strategy is the active or system default strategy or is still referenced by any trader."
	return summary, risk, nil
}

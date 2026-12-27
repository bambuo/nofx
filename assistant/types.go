package assistant

import (
	"errors"
	"time"
)

const (
	AppName   = "nofxi_assistant"
	AgentName = "nofxi_assistant"
	// 动作类型：stop_trader 由助手会话预览使用；其余由 HTTP 双阶段确认使用。
	actionStop = "stop_trader"
	// ActionStopTrader 供 HTTP 确认路由与助手预览共用同一种动作标识。
	ActionStopTrader      = actionStop
	ActionStartTrader     = "start_trader"
	ActionDeleteTrader    = "delete_trader"
	ActionClosePosition   = "close_position"
	ActionUpdateTrader    = "update_trader"
	ActionUpdateTraderPrm = "update_trader_prompt"
	ActionDeleteExchange  = "delete_exchange"
	ActionDeleteStrategy  = "delete_strategy"
	statusPending         = "pending"
	statusExecuting       = "executing"
	statusCompleted       = "completed"
	statusCanceled        = "canceled"
	statusFailed          = "failed"
	actionTTL             = 5 * time.Minute
)

var (
	ErrAssistantUnavailable = errors.New("assistant unavailable")
	ErrSessionNotFound      = errors.New("assistant session not found")
	ErrModelNotFound        = errors.New("assistant model not found")
	ErrModelNotUsable       = errors.New("assistant model is not enabled or has no credentials")
	ErrTraderNotFound       = errors.New("trader not found")
	ErrTraderAlreadyStopped = errors.New("trader is already stopped")
	ErrActionNotFound       = errors.New("assistant action not found")
	ErrActionNotPending     = errors.New("assistant action is no longer pending")
	ErrActionExpired        = errors.New("assistant action has expired")
	// ErrActionMismatch 表示确认请求的参数与创建预览时不一致，必须重新预览。
	ErrActionMismatch = errors.New("confirmation request does not match the previewed action")
)

// ModelOption 是展示给聊天界面的安全模型元数据，任何凭证都不会离开服务层。
type ModelOption struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	Provider string `json:"provider"`
	Model    string `json:"model,omitempty"`
}

type Config struct {
	Enabled        bool          `json:"enabled"`
	Runtime        string        `json:"runtime"`
	Models         []ModelOption `json:"models"`
	DefaultModelID string        `json:"default_model_id,omitempty"`
}

type ChatRequest struct {
	SessionID string `json:"session_id"`
	ModelID   string `json:"model_id"`
	Message   string `json:"message"`
}

type ChatResult struct {
	SessionID      string              `json:"session_id"`
	Reply          string              `json:"reply"`
	ToolCalls      []string            `json:"tool_calls,omitempty"`
	PendingActions []PendingActionView `json:"pending_actions,omitempty"`
}

type SessionSummary struct {
	ID           string `json:"id"`
	Title        string `json:"title"`
	MessageCount int    `json:"message_count"`
	UpdatedAt    string `json:"updated_at"`
}

type ChatMessage struct {
	Role      string `json:"role"`
	Content   string `json:"content"`
	Timestamp string `json:"timestamp,omitempty"`
}

type PendingActionView struct {
	ID          string `json:"id"`
	SessionID   string `json:"session_id"`
	Kind        string `json:"kind"`
	TraderID    string `json:"trader_id"`
	TraderName  string `json:"trader_name"`
	Summary     string `json:"summary"`
	RiskNotice  string `json:"risk_notice"`
	Status      string `json:"status"`
	ExpiresAt   string `json:"expires_at"`
	CreatedAt   string `json:"created_at"`
	CompletedAt string `json:"completed_at,omitempty"`
	Error       string `json:"error,omitempty"`
}

type pendingAction struct {
	ID          string    `gorm:"primaryKey;size:64"`
	UserID      string    `gorm:"column:user_id;not null;index"`
	SessionID   string    `gorm:"column:session_id;not null;index"`
	Kind        string    `gorm:"column:kind;not null"`
	TraderID    string    `gorm:"column:trader_id;not null;index"`
	TraderName  string    `gorm:"column:trader_name;not null"`
	Summary     string    `gorm:"column:summary;not null"`
	RiskNotice  string    `gorm:"column:risk_notice;not null"`
	Status      string    `gorm:"column:status;not null;index"`
	ExpiresAt   time.Time `gorm:"column:expires_at;not null;index"`
	CreatedAt   time.Time `gorm:"column:created_at;not null"`
	CompletedAt time.Time `gorm:"column:completed_at"`
	Error       string    `gorm:"column:error;not null;default:''"`
	// TargetKind/TargetID 是 HTTP 双阶段确认使用的通用目标定位，
	// 与 assistant 会话预览（TraderID/TraderName）并存；历史数据回填为空。
	TargetKind string `gorm:"column:target_kind;not null;default:''"`
	TargetID   string `gorm:"column:target_id;not null;default:'';index"`
	// BodyHash 是确认请求体的 SHA-256 摘要，保证令牌只对创建预览时的
	// 同一参数生效；无请求体的操作为空串。
	BodyHash string `gorm:"column:body_hash;not null;default:''"`
}

func (pendingAction) TableName() string { return "assistant_pending_actions" }

func (a *pendingAction) view() PendingActionView {
	v := PendingActionView{
		ID:         a.ID,
		SessionID:  a.SessionID,
		Kind:       a.Kind,
		TraderID:   a.TraderID,
		TraderName: a.TraderName,
		Summary:    a.Summary,
		RiskNotice: a.RiskNotice,
		Status:     a.Status,
		ExpiresAt:  a.ExpiresAt.UTC().Format(time.RFC3339),
		CreatedAt:  a.CreatedAt.UTC().Format(time.RFC3339),
		Error:      a.Error,
	}
	if !a.CompletedAt.IsZero() {
		v.CompletedAt = a.CompletedAt.UTC().Format(time.RFC3339)
	}
	return v
}

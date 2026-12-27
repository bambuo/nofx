package assistant

import (
	"context"

	"github.com/google/uuid"
	"gorm.io/gorm"
)

// PreviewInput 描述一次 HTTP 高风险写操作的预览。凭据类内容不得进入
// Summary/RiskNotice，只能使用字段名等脱敏描述。
type PreviewInput struct {
	Kind       string // 动作类型，如 start_trader / delete_trader
	TargetKind string // 目标域：trader / exchange / model / strategy
	TargetID   string // 目标标识
	Summary    string
	RiskNotice string
	BodyHash   string // 确认请求体的 SHA-256；无请求体为空串
}

// CreatePreview 为用户创建一条待确认预览。同一用户同一动作同一目标的
// 旧 pending 预览在同一事务内作废，保证任意时刻每个目标只有一个有效确认。
// 与会话预览不同，HTTP 预览不绑定 assistant 会话（session_id 为空）。
func (s *Service) CreatePreview(ctx context.Context, userID string, in PreviewInput) (PendingActionView, error) {
	now := s.now().UTC()
	action := &pendingAction{
		ID:         uuid.NewString(),
		UserID:     userID,
		SessionID:  "",
		Kind:       in.Kind,
		TargetKind: in.TargetKind,
		TargetID:   in.TargetID,
		TraderID:   targetTraderID(in.TargetKind, in.TargetID),
		Summary:    in.Summary,
		RiskNotice: in.RiskNotice,
		Status:     statusPending,
		ExpiresAt:  now.Add(actionTTL),
		CreatedAt:  now,
		BodyHash:   in.BodyHash,
	}
	err := s.store.GormDB().WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := tx.Where("user_id = ? AND kind = ? AND target_kind = ? AND target_id = ? AND status = ?", userID, in.Kind, in.TargetKind, in.TargetID, statusPending).
			Model(&pendingAction{}).Updates(map[string]any{"status": statusCanceled, "completed_at": now}).Error; err != nil {
			return err
		}
		return tx.Create(action).Error
	})
	if err != nil {
		return PendingActionView{}, err
	}
	return action.view(), nil
}

// ClaimExpectation 是确认重放时必须与预览一致的绑定条件。
type ClaimExpectation struct {
	Kind     string
	TargetID string
	BodyHash string
}

// ClaimForExecution 校验预览令牌并把状态原子推进到 executing。
// 任何不一致（参数变化、已消费、已过期）都返回错误，调用方不得执行。
func (s *Service) ClaimForExecution(ctx context.Context, userID, actionID string, expect ClaimExpectation) error {
	var row pendingAction
	if err := s.store.GormDB().WithContext(ctx).Where("id = ? AND user_id = ?", actionID, userID).First(&row).Error; err != nil {
		return ErrActionNotFound
	}
	now := s.now().UTC()
	if row.Status != statusPending {
		return ErrActionNotPending
	}
	if !row.ExpiresAt.After(now) {
		_ = s.store.GormDB().WithContext(ctx).Model(&pendingAction{}).Where("id = ? AND status = ?", row.ID, statusPending).
			Updates(map[string]any{"status": statusCanceled, "completed_at": now, "error": "expired"}).Error
		return ErrActionExpired
	}
	if row.Kind != expect.Kind || row.TargetID != expect.TargetID || row.BodyHash != expect.BodyHash {
		return ErrActionMismatch
	}
	result := s.store.GormDB().WithContext(ctx).Model(&pendingAction{}).
		Where("id = ? AND user_id = ? AND status = ?", actionID, userID, statusPending).
		Updates(map[string]any{"status": statusExecuting})
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected != 1 {
		return ErrActionNotPending
	}
	return nil
}

// FinishExecution 在被确认的处理器结束后回写最终状态，形成可审计的执行记录。
func (s *Service) FinishExecution(ctx context.Context, userID, actionID string, execErr error) {
	status := statusCompleted
	errText := ""
	if execErr != nil {
		status = statusFailed
		errText = execErr.Error()
	}
	_ = s.store.GormDB().WithContext(ctx).Model(&pendingAction{}).
		Where("id = ? AND user_id = ? AND status = ?", actionID, userID, statusExecuting).
		Updates(map[string]any{"status": status, "completed_at": s.now().UTC(), "error": errText})
}

// targetTraderID 让 HTTP 预览复用交易员目标列，保持与助手 stop 预览的
// 数据兼容；非交易员目标返回空串。
func targetTraderID(targetKind, targetID string) string {
	if targetKind == "trader" {
		return targetID
	}
	return ""
}

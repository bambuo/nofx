package assistant

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"nofx/logger"
	"nofx/manager"
	"nofx/store"

	"github.com/google/uuid"
	"google.golang.org/adk/v2/model"
	"google.golang.org/adk/v2/session"
	sessiondb "google.golang.org/adk/v2/session/database"
	"gorm.io/gorm"
)

// Service owns the ADK runtime and its persistent conversation store. The
// trading domain remains authoritative: tools call existing store/manager
// services and sensitive actions are executed only from Confirmed endpoints.
type Service struct {
	store         *store.Store
	traderManager *manager.TraderManager
	sessions      session.Service
	now           func() time.Time
	newModel      func(context.Context, *store.AIModel) (model.LLM, error)
	stopTrader    func(context.Context, string, string) error
}

func NewService(st *store.Store, tm *manager.TraderManager) (*Service, error) {
	if st == nil || st.GormDB() == nil {
		return nil, fmt.Errorf("assistant requires a database-backed store")
	}
	sessions, err := sessiondb.NewSessionServiceFromDB(st.GormDB())
	if err != nil {
		return nil, fmt.Errorf("create ADK session service: %w", err)
	}
	if err := sessiondb.AutoMigrate(sessions); err != nil {
		return nil, fmt.Errorf("migrate ADK session tables: %w", err)
	}
	if err := st.GormDB().AutoMigrate(&pendingAction{}); err != nil {
		return nil, fmt.Errorf("migrate assistant action table: %w", err)
	}
	svc := &Service{
		store:         st,
		traderManager: tm,
		sessions:      sessions,
		now:           func() time.Time { return time.Now().UTC() },
		newModel:      newConfiguredModel,
	}
	svc.stopTrader = svc.executeStopTrader
	return svc, nil
}

func (s *Service) Config(userID string) Config {
	cfg := Config{Enabled: true, Runtime: "google-adk-go/v2", Models: []ModelOption{}}
	models, err := s.store.AIModel().List(userID)
	if err != nil {
		return cfg
	}
	for _, m := range models {
		if !modelUsable(m) {
			continue
		}
		cfg.Models = append(cfg.Models, ModelOption{
			ID:       m.ID,
			Name:     m.Name,
			Provider: m.Provider,
			Model:    modelNameFor(m),
		})
	}
	if def, err := s.store.AIModel().GetDefault(userID); err == nil && modelUsable(def) {
		cfg.DefaultModelID = def.ID
	}
	if cfg.DefaultModelID == "" && len(cfg.Models) > 0 {
		cfg.DefaultModelID = cfg.Models[0].ID
	}
	return cfg
}

func (s *Service) selectModel(userID, modelID string) (*store.AIModel, error) {
	var (
		m   *store.AIModel
		err error
	)
	if strings.TrimSpace(modelID) == "" {
		m, err = s.store.AIModel().GetDefault(userID)
	} else {
		m, err = s.store.AIModel().Get(userID, strings.TrimSpace(modelID))
	}
	if err != nil {
		return nil, ErrModelNotFound
	}
	if !modelUsable(m) {
		return nil, ErrModelNotUsable
	}
	return m, nil
}

func (s *Service) ListSessions(ctx context.Context, userID string) ([]SessionSummary, error) {
	resp, err := s.sessions.List(ctx, &session.ListRequest{AppName: AppName, UserID: userID})
	if err != nil {
		return nil, err
	}
	out := make([]SessionSummary, 0, len(resp.Sessions))
	for _, sess := range resp.Sessions {
		detail, err := s.sessions.Get(ctx, &session.GetRequest{AppName: AppName, UserID: userID, SessionID: sess.ID()})
		if err != nil || detail == nil || detail.Session == nil {
			continue
		}
		msgs := messagesFromSession(detail.Session)
		title := "New conversation"
		for _, msg := range msgs {
			if msg.Role == "user" && strings.TrimSpace(msg.Content) != "" {
				title = truncateRunes(strings.TrimSpace(msg.Content), 64)
				break
			}
		}
		out = append(out, SessionSummary{
			ID:           detail.Session.ID(),
			Title:        title,
			MessageCount: len(msgs),
			UpdatedAt:    detail.Session.LastUpdateTime().UTC().Format(time.RFC3339),
		})
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].UpdatedAt > out[j].UpdatedAt })
	if len(out) > 30 {
		out = out[:30]
	}
	return out, nil
}

func (s *Service) SessionMessages(ctx context.Context, userID, sessionID string) ([]ChatMessage, error) {
	resp, err := s.sessions.Get(ctx, &session.GetRequest{AppName: AppName, UserID: userID, SessionID: sessionID})
	if err != nil {
		if errors.Is(err, session.ErrNotFound) {
			return nil, ErrSessionNotFound
		}
		return nil, err
	}
	if resp == nil || resp.Session == nil {
		return nil, ErrSessionNotFound
	}
	return messagesFromSession(resp.Session), nil
}

func (s *Service) DeleteSession(ctx context.Context, userID, sessionID string) error {
	_, err := s.sessions.Get(ctx, &session.GetRequest{AppName: AppName, UserID: userID, SessionID: sessionID})
	if err != nil {
		if errors.Is(err, session.ErrNotFound) {
			return ErrSessionNotFound
		}
		return err
	}
	if err := s.sessions.Delete(ctx, &session.DeleteRequest{AppName: AppName, UserID: userID, SessionID: sessionID}); err != nil {
		return err
	}
	return s.store.GormDB().Where("user_id = ? AND session_id = ?", userID, sessionID).Delete(&pendingAction{}).Error
}

func messagesFromSession(sess session.Session) []ChatMessage {
	messages := make([]ChatMessage, 0)
	for ev := range sess.Events().All() {
		if ev == nil || ev.Content == nil || ev.Partial {
			continue
		}
		role := ev.Content.Role
		if ev.Author == "user" || role == "user" {
			role = "user"
		} else if role == "model" {
			role = "assistant"
		} else {
			continue
		}
		var text strings.Builder
		for _, part := range ev.Content.Parts {
			if part != nil && part.FunctionCall == nil && part.FunctionResponse == nil && strings.TrimSpace(part.Text) != "" {
				text.WriteString(part.Text)
			}
		}
		if strings.TrimSpace(text.String()) == "" {
			continue
		}
		messages = append(messages, ChatMessage{
			Role:      role,
			Content:   strings.TrimSpace(text.String()),
			Timestamp: ev.Timestamp.UTC().Format(time.RFC3339),
		})
	}
	return messages
}

func truncateRunes(value string, max int) string {
	if utf8.RuneCountInString(value) <= max {
		return value
	}
	runes := []rune(value)
	return string(runes[:max-1]) + "…"
}

func (s *Service) CreateStopProposal(ctx context.Context, userID, sessionID, traderID string) (PendingActionView, error) {
	full, err := s.store.Trader().GetFullConfig(userID, strings.TrimSpace(traderID))
	if err != nil || full == nil || full.Trader == nil {
		return PendingActionView{}, ErrTraderNotFound
	}
	if !s.isTraderRunning(userID, full.Trader.ID) {
		return PendingActionView{}, ErrTraderAlreadyStopped
	}
	now := s.now().UTC()
	action := &pendingAction{
		ID:         uuid.NewString(),
		UserID:     userID,
		SessionID:  sessionID,
		Kind:       actionStop,
		TraderID:   full.Trader.ID,
		TraderName: full.Trader.Name,
		Summary:    fmt.Sprintf("Stop trader %q (%s). New trading cycles will be halted.", full.Trader.Name, shortID(full.Trader.ID)),
		RiskNotice: "This stops the live trading loop. Existing exchange positions and exchange-side protective orders are left unchanged and should be checked separately.",
		Status:     statusPending,
		ExpiresAt:  now.Add(actionTTL),
		CreatedAt:  now,
	}
	if err := s.store.GormDB().Transaction(func(tx *gorm.DB) error {
		if err := tx.Where("user_id = ? AND session_id = ? AND trader_id = ? AND kind = ? AND status = ?", userID, sessionID, full.Trader.ID, actionStop, statusPending).
			Model(&pendingAction{}).Updates(map[string]any{"status": statusCanceled, "completed_at": now}).Error; err != nil {
			return err
		}
		return tx.Create(action).Error
	}); err != nil {
		return PendingActionView{}, err
	}
	return action.view(), nil
}

func (s *Service) ListPendingActions(userID, sessionID string) []PendingActionView {
	var rows []pendingAction
	now := s.now().UTC()
	_ = s.store.GormDB().Where("user_id = ? AND session_id = ? AND status = ? AND expires_at > ?", userID, sessionID, statusPending, now).
		Order("created_at DESC").Find(&rows).Error
	out := make([]PendingActionView, 0, len(rows))
	for i := range rows {
		out = append(out, rows[i].view())
	}
	return out
}

// ListSessionActions returns recent action previews and their execution state
// so the UI can restore confirmation cards across page reloads.
func (s *Service) ListSessionActions(userID, sessionID string) []PendingActionView {
	var rows []pendingAction
	_ = s.store.GormDB().Where("user_id = ? AND session_id = ?", userID, sessionID).
		Order("created_at DESC").Limit(20).Find(&rows).Error
	out := make([]PendingActionView, 0, len(rows))
	now := s.now().UTC()
	for i := range rows {
		if rows[i].Status == statusPending && !rows[i].ExpiresAt.After(now) {
			rows[i].Status = "expired"
		}
		out = append(out, rows[i].view())
	}
	return out
}

func (s *Service) Action(ctx context.Context, userID, actionID string) (PendingActionView, error) {
	var row pendingAction
	if err := s.store.GormDB().WithContext(ctx).Where("id = ? AND user_id = ?", actionID, userID).First(&row).Error; err != nil {
		return PendingActionView{}, ErrActionNotFound
	}
	return row.view(), nil
}

func (s *Service) ConfirmAction(ctx context.Context, userID, actionID string) (PendingActionView, error) {
	var row pendingAction
	if err := s.store.GormDB().WithContext(ctx).Where("id = ? AND user_id = ?", actionID, userID).First(&row).Error; err != nil {
		return PendingActionView{}, ErrActionNotFound
	}
	now := s.now().UTC()
	if row.Status != statusPending {
		return PendingActionView{}, ErrActionNotPending
	}
	if !row.ExpiresAt.After(now) {
		_ = s.store.GormDB().Model(&pendingAction{}).Where("id = ? AND status = ?", row.ID, statusPending).
			Updates(map[string]any{"status": statusCanceled, "completed_at": now, "error": "expired"}).Error
		return PendingActionView{}, ErrActionExpired
	}
	result := s.store.GormDB().Model(&pendingAction{}).
		Where("id = ? AND user_id = ? AND status = ?", actionID, userID, statusPending).
		Updates(map[string]any{"status": statusExecuting})
	if result.Error != nil {
		return PendingActionView{}, result.Error
	}
	if result.RowsAffected != 1 {
		return PendingActionView{}, ErrActionNotPending
	}
	var execErr error
	if row.Kind == actionStop {
		execErr = s.stopTrader(ctx, userID, row.TraderID)
	} else {
		execErr = fmt.Errorf("unsupported action kind %q", row.Kind)
	}
	if execErr != nil {
		_ = s.store.GormDB().Model(&pendingAction{}).Where("id = ?", row.ID).Updates(map[string]any{
			"status": statusFailed, "completed_at": s.now().UTC(), "error": execErr.Error(),
		}).Error
		return PendingActionView{}, execErr
	}
	if err := s.store.GormDB().Model(&pendingAction{}).Where("id = ?", row.ID).Updates(map[string]any{
		"status": statusCompleted, "completed_at": s.now().UTC(), "error": "",
	}).Error; err != nil {
		return PendingActionView{}, err
	}
	return s.Action(ctx, userID, actionID)
}

func (s *Service) CancelAction(ctx context.Context, userID, actionID string) (PendingActionView, error) {
	now := s.now().UTC()
	result := s.store.GormDB().WithContext(ctx).Model(&pendingAction{}).
		Where("id = ? AND user_id = ? AND status = ?", actionID, userID, statusPending).
		Updates(map[string]any{"status": statusCanceled, "completed_at": now})
	if result.Error != nil {
		return PendingActionView{}, result.Error
	}
	if result.RowsAffected != 1 {
		if _, err := s.Action(ctx, userID, actionID); err != nil {
			return PendingActionView{}, err
		}
		return PendingActionView{}, ErrActionNotPending
	}
	return s.Action(ctx, userID, actionID)
}

func (s *Service) executeStopTrader(ctx context.Context, userID, traderID string) error {
	full, err := s.store.Trader().GetFullConfig(userID, traderID)
	if err != nil || full == nil || full.Trader == nil {
		return ErrTraderNotFound
	}
	if s.traderManager == nil {
		return fmt.Errorf("trader manager unavailable")
	}
	trader, err := s.traderManager.GetTrader(traderID)
	if err != nil {
		// A database flag can be stale after a restart or crash. Normalize it so
		// the action completes idempotently without pretending a live trader ran.
		if full.Trader.IsRunning {
			return s.store.Trader().UpdateStatus(userID, traderID, false)
		}
		return ErrTraderAlreadyStopped
	}
	if running := trader.GetStatus()["is_running"]; running != true {
		return s.store.Trader().UpdateStatus(userID, traderID, false)
	}
	trader.Stop()
	if err := s.store.Trader().UpdateStatus(userID, traderID, false); err != nil {
		return fmt.Errorf("trader stopped in memory but status persistence failed: %w", err)
	}
	logger.Infof("[Assistant] confirmed stop for trader %s by user %s", traderID, userID)
	return nil
}

func (s *Service) isTraderRunning(userID, traderID string) bool {
	if s.traderManager != nil {
		if trader, err := s.traderManager.GetTrader(traderID); err == nil {
			if running, ok := trader.GetStatus()["is_running"].(bool); ok {
				return running
			}
		}
	}
	full, err := s.store.Trader().GetFullConfig(userID, traderID)
	return err == nil && full != nil && full.Trader != nil && full.Trader.IsRunning
}

func shortID(id string) string {
	if len(id) <= 8 {
		return id
	}
	return id[:8] + "…"
}

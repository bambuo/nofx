package assistant

import (
	"context"
	"errors"
	"iter"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"nofx/manager"
	"nofx/store"

	"google.golang.org/adk/v2/model"
	"google.golang.org/genai"
)

type scriptedModel struct {
	responses []*model.LLMResponse
	index     int
}

func (m *scriptedModel) Name() string                     { return "scripted-test-model" }
func (m *scriptedModel) Capabilities() model.Capabilities { return model.Capabilities{} }

func (m *scriptedModel) GenerateContent(_ context.Context, _ *model.LLMRequest, _ bool) iter.Seq2[*model.LLMResponse, error] {
	return func(yield func(*model.LLMResponse, error) bool) {
		if m.index >= len(m.responses) {
			yield(nil, errors.New("script exhausted"))
			return
		}
		resp := m.responses[m.index]
		m.index++
		yield(resp, nil)
	}
}

func newTestService(t *testing.T) (*Service, *store.Store) {
	t.Helper()
	st, err := store.New(filepath.Join(t.TempDir(), "assistant.db"))
	if err != nil {
		t.Fatalf("store.New: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	if err := st.GormDB().Create(&store.AIModel{
		ID: "model-1", UserID: "user-1", Name: "Test model", Provider: "openai", Enabled: true, APIKey: "test-key",
	}).Error; err != nil {
		t.Fatalf("create model: %v", err)
	}
	if err := st.GormDB().Create(&store.Exchange{
		ID: "exchange-1", UserID: "user-1", ExchangeType: "binance", AccountName: "Paper", Name: "Paper", Type: "cex", Enabled: true,
	}).Error; err != nil {
		t.Fatalf("create exchange: %v", err)
	}
	if err := st.GormDB().Create(&store.Trader{
		ID: "trader-1", UserID: "user-1", Name: "Momentum", AIModelID: "model-1", ExchangeID: "exchange-1", ScanIntervalMinutes: 15, IsRunning: true, IsCrossMargin: true,
	}).Error; err != nil {
		t.Fatalf("create trader: %v", err)
	}
	svc, err := NewService(st, manager.NewTraderManager())
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	return svc, st
}

func TestChatUsesADKToolsAndPersistsSession(t *testing.T) {
	svc, st := newTestService(t)
	svc.newModel = func(context.Context, *store.AIModel) (model.LLM, error) {
		return &scriptedModel{responses: []*model.LLMResponse{
			{Content: &genai.Content{Role: "model", Parts: []*genai.Part{{
				FunctionCall: &genai.FunctionCall{ID: "call-1", Name: "list_resources", Args: map[string]any{}},
			}}}},
			{Content: genai.NewContentFromText("You have one trader: Momentum.", "model")},
		}}, nil
	}
	result, err := svc.Chat(context.Background(), "user-1", ChatRequest{ModelID: "model-1", Message: "What traders do I have?"})
	if err != nil {
		t.Fatalf("Chat: %v", err)
	}
	if result.SessionID == "" {
		t.Fatal("expected a persisted session ID")
	}
	if !slices.Contains(result.ToolCalls, "list_resources") {
		t.Fatalf("tool calls = %v, want list_resources", result.ToolCalls)
	}
	if result.Reply != "You have one trader: Momentum." {
		t.Fatalf("reply = %q", result.Reply)
	}

	// A fresh runtime reads the same ADK events from SQL, proving conversation
	// continuity does not depend on process memory.
	reloaded, err := NewService(st, manager.NewTraderManager())
	if err != nil {
		t.Fatalf("reload service: %v", err)
	}
	messages, err := reloaded.SessionMessages(context.Background(), "user-1", result.SessionID)
	if err != nil {
		t.Fatalf("SessionMessages: %v", err)
	}
	if len(messages) != 2 || messages[0].Role != "user" || messages[0].Content != "What traders do I have?" {
		t.Fatalf("persisted messages = %#v", messages)
	}
	if messages[1].Role != "assistant" || messages[1].Content != result.Reply {
		t.Fatalf("persisted assistant message = %#v", messages[1])
	}
	if _, err := reloaded.SessionMessages(context.Background(), "user-2", result.SessionID); !errors.Is(err, ErrSessionNotFound) {
		t.Fatalf("cross-user session read err = %v, want ErrSessionNotFound", err)
	}
}

func TestStopActionRequiresOwnedUnexpiredSingleConfirmation(t *testing.T) {
	svc, st := newTestService(t)
	action, err := svc.CreateStopProposal(context.Background(), "user-1", "session-1", "trader-1")
	if err != nil {
		t.Fatalf("CreateStopProposal: %v", err)
	}
	if action.Status != statusPending {
		t.Fatalf("status = %q, want pending", action.Status)
	}
	if _, err := svc.CreateStopProposal(context.Background(), "user-2", "session-2", "trader-1"); !errors.Is(err, ErrTraderNotFound) {
		t.Fatalf("cross-user proposal err = %v, want ErrTraderNotFound", err)
	}
	if _, err := svc.ConfirmAction(context.Background(), "user-2", action.ID); !errors.Is(err, ErrActionNotFound) {
		t.Fatalf("cross-user confirm err = %v, want ErrActionNotFound", err)
	}
	done, err := svc.ConfirmAction(context.Background(), "user-1", action.ID)
	if err != nil {
		t.Fatalf("ConfirmAction: %v", err)
	}
	if done.Status != statusCompleted {
		t.Fatalf("confirmed status = %q", done.Status)
	}
	var trader store.Trader
	if err := st.GormDB().First(&trader, "id = ?", "trader-1").Error; err != nil {
		t.Fatalf("read trader: %v", err)
	}
	if trader.IsRunning {
		t.Fatal("trader should be stopped after confirmation")
	}
	if _, err := svc.ConfirmAction(context.Background(), "user-1", action.ID); !errors.Is(err, ErrActionNotPending) {
		t.Fatalf("second confirmation err = %v, want ErrActionNotPending", err)
	}

	// Restore the trader and prove an expired preview cannot execute.
	if err := st.Trader().UpdateStatus("user-1", "trader-1", true); err != nil {
		t.Fatalf("restore trader: %v", err)
	}
	pending, err := svc.CreateStopProposal(context.Background(), "user-1", "session-2", "trader-1")
	if err != nil {
		t.Fatalf("second proposal: %v", err)
	}
	svc.now = func() time.Time { return time.Now().UTC().Add(actionTTL + time.Second) }
	if _, err := svc.ConfirmAction(context.Background(), "user-1", pending.ID); !errors.Is(err, ErrActionExpired) {
		t.Fatalf("expired confirm err = %v, want ErrActionExpired", err)
	}
}

func TestStopActionConcurrentConfirmExecutesOnce(t *testing.T) {
	svc, _ := newTestService(t)
	action, err := svc.CreateStopProposal(context.Background(), "user-1", "session-1", "trader-1")
	if err != nil {
		t.Fatalf("CreateStopProposal: %v", err)
	}
	started := make(chan struct{})
	release := make(chan struct{})
	svc.stopTrader = func(context.Context, string, string) error {
		close(started)
		<-release
		return nil
	}
	firstDone := make(chan error, 1)
	go func() {
		_, err := svc.ConfirmAction(context.Background(), "user-1", action.ID)
		firstDone <- err
	}()
	<-started
	if _, err := svc.ConfirmAction(context.Background(), "user-1", action.ID); !errors.Is(err, ErrActionNotPending) {
		t.Fatalf("concurrent confirm err = %v, want ErrActionNotPending", err)
	}
	close(release)
	if err := <-firstDone; err != nil {
		t.Fatalf("first confirm failed: %v", err)
	}
}

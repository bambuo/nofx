package assistant

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"google.golang.org/adk/v2/agent"
	"google.golang.org/adk/v2/agent/llmagent"
	"google.golang.org/adk/v2/runner"
	"google.golang.org/adk/v2/session"
	"google.golang.org/genai"
)

const assistantInstruction = `You are NOFXi, the trading operations assistant for NOFX.

Your job is to help the signed-in user understand their configured AI traders and safely operate them.

Rules:
1. Reply in the same language as the user.
2. Never invent IDs, balances, positions, statuses, or completed actions. Use tools for current facts.
3. When a user names a trader instead of an ID, call list_resources first and disambiguate if needed.
4. You may inspect resources and propose stopping a running trader. Never claim a stop has happened after propose_stop_trader: it only creates a preview. Tell the user to click Confirm on the action card. The backend will execute and verify the stop separately.
5. Do not request API keys, exchange secrets, passwords, private keys, or seed phrases. Never repeat credentials.
6. You do not place orders. If the user asks for an order, explain that this assistant currently supports inspection and confirmed trader-stop actions.
7. Separate observed facts from suggestions. Trading analysis must be conditional and must not promise returns.
8. Be concise. Show the important facts and one clear next step.`

func (s *Service) Chat(ctx context.Context, userID string, req ChatRequest) (ChatResult, error) {
	message := strings.TrimSpace(req.Message)
	if message == "" {
		return ChatResult{}, fmt.Errorf("message is required")
	}
	configuredModel, err := s.selectModel(userID, req.ModelID)
	if err != nil {
		return ChatResult{}, err
	}
	llm, err := s.newModel(ctx, configuredModel)
	if err != nil {
		return ChatResult{}, fmt.Errorf("%w: create assistant model: %v", ErrAssistantUnavailable, err)
	}
	tools, err := s.assistantTools()
	if err != nil {
		return ChatResult{}, fmt.Errorf("create assistant tools: %w", err)
	}
	root, err := llmagent.New(llmagent.Config{
		Name:        AgentName,
		Description: "NOFX trading operations assistant with typed read-only inspection tools and human-confirmed trader stop actions.",
		Model:       llm,
		Instruction: assistantInstruction,
		Tools:       tools,
	})
	if err != nil {
		return ChatResult{}, fmt.Errorf("create ADK agent: %w", err)
	}
	runnerInstance, err := runner.New(runner.Config{
		AppName:        AppName,
		Agent:          root,
		SessionService: s.sessions,
	})
	if err != nil {
		return ChatResult{}, fmt.Errorf("create ADK runner: %w", err)
	}

	sessionID := strings.TrimSpace(req.SessionID)
	if sessionID == "" {
		created, err := s.sessions.Create(ctx, &session.CreateRequest{AppName: AppName, UserID: userID})
		if err != nil {
			return ChatResult{}, fmt.Errorf("create assistant session: %w", err)
		}
		sessionID = created.Session.ID()
	} else if _, err := s.sessions.Get(ctx, &session.GetRequest{AppName: AppName, UserID: userID, SessionID: sessionID}); err != nil {
		if errors.Is(err, session.ErrNotFound) {
			return ChatResult{}, ErrSessionNotFound
		}
		return ChatResult{}, err
	}

	var reply strings.Builder
	toolCalls := make([]string, 0)
	seenTools := make(map[string]struct{})
	var runErr error
	msg := genai.NewContentFromText(message, genai.RoleUser)
	for ev, err := range runnerInstance.Run(ctx, userID, sessionID, msg, agent.RunConfig{
		StreamingMode: agent.StreamingModeNone,
		MaxLLMCalls:   8,
	}) {
		if err != nil {
			runErr = err
			break
		}
		if ev == nil {
			continue
		}
		for call := range ev.FunctionCalls() {
			if call == nil || call.Name == "" {
				continue
			}
			if _, exists := seenTools[call.Name]; !exists {
				seenTools[call.Name] = struct{}{}
				toolCalls = append(toolCalls, call.Name)
			}
		}
		if ev.Content == nil || ev.Partial {
			continue
		}
		for _, part := range ev.Content.Parts {
			if part != nil && part.FunctionCall == nil && part.FunctionResponse == nil && part.Text != "" {
				reply.WriteString(part.Text)
			}
		}
	}
	if runErr != nil {
		return ChatResult{SessionID: sessionID, ToolCalls: toolCalls}, fmt.Errorf("%w: %v", ErrAssistantUnavailable, runErr)
	}
	text := strings.TrimSpace(reply.String())
	if text == "" {
		text = "The request completed, but the model returned no text response."
	}
	return ChatResult{
		SessionID:      sessionID,
		Reply:          text,
		ToolCalls:      toolCalls,
		PendingActions: s.ListPendingActions(userID, sessionID),
	}, nil
}

package api

import (
	"context"
	"errors"
	"net/http"
	"strings"

	"nofx/assistant"
	"nofx/logger"

	"github.com/gin-gonic/gin"
)

const maxAssistantMessageChars = 8000

func (s *Server) requireAssistant(c *gin.Context) *assistant.Service {
	if s.assistant == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "The assistant is not available. Check the server logs for initialization errors."})
		return nil
	}
	return s.assistant
}

func (s *Server) handleAssistantConfig(c *gin.Context) {
	svc := s.requireAssistant(c)
	if svc == nil {
		return
	}
	c.JSON(http.StatusOK, svc.Config(c.GetString("user_id")))
}

func (s *Server) handleAssistantSessions(c *gin.Context) {
	svc := s.requireAssistant(c)
	if svc == nil {
		return
	}
	sessions, err := svc.ListSessions(c.Request.Context(), c.GetString("user_id"))
	if err != nil {
		logger.Errorf("[Assistant] list sessions failed: %v", err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to load conversations"})
		return
	}
	c.JSON(http.StatusOK, sessions)
}

func (s *Server) handleAssistantSessionMessages(c *gin.Context) {
	svc := s.requireAssistant(c)
	if svc == nil {
		return
	}
	messages, err := svc.SessionMessages(c.Request.Context(), c.GetString("user_id"), c.Param("id"))
	if err != nil {
		if errors.Is(err, assistant.ErrSessionNotFound) {
			c.JSON(http.StatusNotFound, gin.H{"error": "Conversation not found"})
			return
		}
		logger.Errorf("[Assistant] load session failed: %v", err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to load conversation"})
		return
	}
	c.JSON(http.StatusOK, messages)
}

func (s *Server) handleAssistantSessionDelete(c *gin.Context) {
	svc := s.requireAssistant(c)
	if svc == nil {
		return
	}
	err := svc.DeleteSession(c.Request.Context(), c.GetString("user_id"), c.Param("id"))
	if err != nil {
		if errors.Is(err, assistant.ErrSessionNotFound) {
			c.JSON(http.StatusNotFound, gin.H{"error": "Conversation not found"})
			return
		}
		logger.Errorf("[Assistant] delete session failed: %v", err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to delete conversation"})
		return
	}
	c.JSON(http.StatusOK, gin.H{"message": "Conversation deleted"})
}

func (s *Server) handleAssistantSessionActions(c *gin.Context) {
	svc := s.requireAssistant(c)
	if svc == nil {
		return
	}
	// Verify ownership/existence through the persisted session.
	if _, err := svc.SessionMessages(c.Request.Context(), c.GetString("user_id"), c.Param("id")); err != nil {
		if errors.Is(err, assistant.ErrSessionNotFound) {
			c.JSON(http.StatusNotFound, gin.H{"error": "Conversation not found"})
			return
		}
		logger.Errorf("[Assistant] verify session for actions failed: %v", err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to load actions"})
		return
	}
	c.JSON(http.StatusOK, svc.ListSessionActions(c.GetString("user_id"), c.Param("id")))
}

func (s *Server) handleAssistantChat(c *gin.Context) {
	svc := s.requireAssistant(c)
	if svc == nil {
		return
	}
	var req assistant.ChatRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "Invalid request"})
		return
	}
	req.Message = strings.TrimSpace(req.Message)
	if req.Message == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "Message is required"})
		return
	}
	if len([]rune(req.Message)) > maxAssistantMessageChars {
		c.JSON(http.StatusBadRequest, gin.H{"error": "Message is too long"})
		return
	}
	result, err := svc.Chat(c.Request.Context(), c.GetString("user_id"), req)
	if err != nil {
		c.JSON(assistantErrorStatus(err), gin.H{"error": assistantPublicError(err)})
		if status := assistantErrorStatus(err); status >= 500 {
			logger.Errorf("[Assistant] chat failed: %v", err)
		}
		return
	}
	c.JSON(http.StatusOK, result)
}

func (s *Server) handleAssistantAction(c *gin.Context) {
	svc := s.requireAssistant(c)
	if svc == nil {
		return
	}
	action, err := svc.Action(c.Request.Context(), c.GetString("user_id"), c.Param("id"))
	if err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "Action not found"})
		return
	}
	c.JSON(http.StatusOK, action)
}

func (s *Server) handleAssistantActionConfirm(c *gin.Context) {
	svc := s.requireAssistant(c)
	if svc == nil {
		return
	}
	action, err := svc.ConfirmAction(c.Request.Context(), c.GetString("user_id"), c.Param("id"))
	if err != nil {
		status := assistantErrorStatus(err)
		if status >= 500 {
			logger.Errorf("[Assistant] confirm action failed: %v", err)
		}
		c.JSON(status, gin.H{"error": assistantPublicError(err)})
		return
	}
	c.JSON(http.StatusOK, action)
}

func (s *Server) handleAssistantActionCancel(c *gin.Context) {
	svc := s.requireAssistant(c)
	if svc == nil {
		return
	}
	action, err := svc.CancelAction(c.Request.Context(), c.GetString("user_id"), c.Param("id"))
	if err != nil {
		c.JSON(assistantErrorStatus(err), gin.H{"error": assistantPublicError(err)})
		return
	}
	c.JSON(http.StatusOK, action)
}

func assistantErrorStatus(err error) int {
	switch {
	case errors.Is(err, assistant.ErrSessionNotFound), errors.Is(err, assistant.ErrTraderNotFound), errors.Is(err, assistant.ErrActionNotFound):
		return http.StatusNotFound
	case errors.Is(err, assistant.ErrModelNotFound), errors.Is(err, assistant.ErrModelNotUsable):
		return http.StatusBadRequest
	case errors.Is(err, assistant.ErrActionNotPending), errors.Is(err, assistant.ErrActionExpired), errors.Is(err, assistant.ErrTraderAlreadyStopped):
		return http.StatusConflict
	case errors.Is(err, assistant.ErrAssistantUnavailable):
		return http.StatusBadGateway
	case errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded):
		return http.StatusRequestTimeout
	default:
		return http.StatusInternalServerError
	}
}

func assistantPublicError(err error) string {
	switch {
	case errors.Is(err, assistant.ErrSessionNotFound):
		return "Conversation not found"
	case errors.Is(err, assistant.ErrModelNotFound), errors.Is(err, assistant.ErrModelNotUsable):
		return "Select an enabled AI model with valid credentials before using the assistant"
	case errors.Is(err, assistant.ErrTraderNotFound):
		return "Trader not found"
	case errors.Is(err, assistant.ErrTraderAlreadyStopped):
		return "Trader is already stopped"
	case errors.Is(err, assistant.ErrActionNotFound):
		return "Action not found"
	case errors.Is(err, assistant.ErrActionNotPending):
		return "This action was already handled"
	case errors.Is(err, assistant.ErrActionExpired):
		return "This action expired. Ask the assistant to create a new preview."
	case errors.Is(err, assistant.ErrAssistantUnavailable):
		return "The assistant could not complete the request. Check the model configuration and try again."
	default:
		return "The assistant could not complete the request. Please try again."
	}
}

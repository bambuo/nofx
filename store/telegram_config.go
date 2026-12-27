package store

import (
	"errors"
	"fmt"
	"nofx/crypto"
	"sync"
	"time"

	"gorm.io/gorm"
)

// TelegramConfig 存储 Telegram 机器人绑定（单行，始终 ID=1）
type TelegramConfig struct {
	ID        uint                   `gorm:"primaryKey"`
	BotToken  crypto.EncryptedString `gorm:"column:bot_token"` // Telegram BotFather 令牌，落库自动加密
	ChatID    int64                  `gorm:"column:chat_id"`
	Username  string                 `gorm:"column:username"` // 用于显示的 @username
	BoundAt   time.Time              `gorm:"column:bound_at"`
	ModelID   string                 `gorm:"column:model_id;default:''"` // Telegram 回复所使用的 AI 模型
	Language  string                 `gorm:"column:language;default:''"` // "zh" 或 "en"；空值表示尚未选择
	CreatedAt time.Time
	UpdatedAt time.Time
}

// String 返回 TelegramConfig 的安全字符串表示，其中令牌已脱敏。
func (tc TelegramConfig) String() string {
	token := "***"
	if tc.BotToken == "" {
		token = "<not set>"
	}
	return fmt.Sprintf("TelegramConfig{ID:%d, ChatID:%d, Username:%q, BotToken:%s, BoundAt:%v}",
		tc.ID, tc.ChatID, tc.Username, token, tc.BoundAt)
}

// TelegramConfigStore 定义 Telegram 机器人绑定操作的接口
type TelegramConfigStore interface {
	Get() (*TelegramConfig, error)                // 获取当前配置（可能不存在）
	SaveToken(botToken string) error              // 仅保存机器人令牌（由 Web UI 设置）
	Save(botToken, modelID string) error          // 保存机器人令牌和所选 AI 模型
	BindUser(chatID int64, username string) error // 首次 /start 时调用
	IsBound() (bool, error)                       // 检查是否有用户已绑定
	GetBoundChatID() (int64, error)               // 获取已绑定的 chat ID（未绑定则为 0）
	Unbind() error                                // 移除绑定
	SetLanguage(lang string) error                // 设置界面语言（"en" 或 "zh"）
	GetLanguage() string                          // 获取界面语言；未设置时返回 "en"
}

type telegramConfigStore struct {
	db *gorm.DB
	mu sync.RWMutex
}

// NewTelegramConfigStore 创建新的 TelegramConfigStore
func NewTelegramConfigStore(db *gorm.DB) TelegramConfigStore {
	return &telegramConfigStore{db: db}
}

func (s *telegramConfigStore) initTables() error {
	return s.db.AutoMigrate(&TelegramConfig{})
}

func (s *telegramConfigStore) Get() (*TelegramConfig, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var cfg TelegramConfig
	if err := s.db.First(&cfg, 1).Error; err != nil {
		return nil, err
	}
	return &cfg, nil
}

func (s *telegramConfigStore) SaveToken(botToken string) error {
	return s.Save(botToken, "")
}

func (s *telegramConfigStore) Save(botToken, modelID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	var cfg TelegramConfig
	result := s.db.First(&cfg, 1)
	if result.Error != nil && !errors.Is(result.Error, gorm.ErrRecordNotFound) {
		return result.Error
	}
	cfg.ID = 1
	cfg.BotToken = crypto.EncryptedString(botToken)
	cfg.ModelID = modelID
	return s.db.Save(&cfg).Error
}

func (s *telegramConfigStore) BindUser(chatID int64, username string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	var cfg TelegramConfig
	result := s.db.First(&cfg, 1)
	if result.Error != nil && !errors.Is(result.Error, gorm.ErrRecordNotFound) {
		return result.Error
	}
	cfg.ID = 1
	cfg.ChatID = chatID
	cfg.Username = username
	cfg.BoundAt = time.Now()
	return s.db.Save(&cfg).Error
}

func (s *telegramConfigStore) IsBound() (bool, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var cfg TelegramConfig
	if err := s.db.First(&cfg, 1).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return false, nil
		}
		return false, err
	}
	return cfg.ChatID != 0, nil
}

func (s *telegramConfigStore) GetBoundChatID() (int64, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var cfg TelegramConfig
	if err := s.db.First(&cfg, 1).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return 0, nil
		}
		return 0, err
	}
	return cfg.ChatID, nil
}

func (s *telegramConfigStore) Unbind() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.db.Model(&TelegramConfig{}).Where("id = 1").Updates(map[string]any{
		"chat_id":  0,
		"username": "",
	}).Error
}

func (s *telegramConfigStore) SetLanguage(lang string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	var cfg TelegramConfig
	result := s.db.First(&cfg, 1)
	if result.Error != nil && !errors.Is(result.Error, gorm.ErrRecordNotFound) {
		return result.Error
	}
	cfg.ID = 1
	cfg.Language = lang
	return s.db.Save(&cfg).Error
}

func (s *telegramConfigStore) GetLanguage() string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var cfg TelegramConfig
	if err := s.db.First(&cfg, 1).Error; err != nil {
		return "en" // 默认：英文
	}
	if cfg.Language == "" {
		return "en"
	}
	return cfg.Language
}

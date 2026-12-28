package store

import (
	"encoding/json"
	"fmt"
	"time"

	strategyDomain "nofx/domain/strategy"

	"gorm.io/gorm"
)

// 策略配置模型与纯规则位于 domain/strategy；store 通过别名保持既有调用方兼容，
// 自身只负责策略的持久化与查询。
type StrategyConfig = strategyDomain.StrategyConfig
type AIStrategyConfig = strategyDomain.AIStrategyConfig
type PublishStrategyConfig = strategyDomain.PublishStrategyConfig
type GridStrategyConfig = strategyDomain.GridStrategyConfig
type PromptSectionsConfig = strategyDomain.PromptSectionsConfig
type CoinSourceConfig = strategyDomain.CoinSourceConfig
type IndicatorConfig = strategyDomain.IndicatorConfig
type KlineConfig = strategyDomain.KlineConfig
type ExternalDataSource = strategyDomain.ExternalDataSource
type RiskControlConfig = strategyDomain.RiskControlConfig
type TokenEstimate = strategyDomain.TokenEstimate
type TokenBreakdown = strategyDomain.TokenBreakdown
type ModelLimit = strategyDomain.ModelLimit

// 产品级限制常量（领域值转发）。
const (
	MaxCandidateCoins = strategyDomain.MaxCandidateCoins
	MaxPositions      = strategyDomain.MaxPositions
	MaxTimeframes     = strategyDomain.MaxTimeframes
	MinKlineCount     = strategyDomain.MinKlineCount
	MaxKlineCount     = strategyDomain.MaxKlineCount
	MinLeverage       = strategyDomain.MinLeverage
	MaxBTCETHLeverage = strategyDomain.MaxBTCETHLeverage
	MaxAltLeverage    = strategyDomain.MaxAltLeverage
	MinPositionRatio  = strategyDomain.MinPositionRatio
	MaxPositionRatio  = strategyDomain.MaxPositionRatio
	MinRiskReward     = strategyDomain.MinRiskReward
	MaxRiskReward     = strategyDomain.MaxRiskReward
	MinMarginUsage    = strategyDomain.MinMarginUsage
	MaxMarginUsage    = strategyDomain.MaxMarginUsage
	MinPositionSize   = strategyDomain.MinPositionSize
	MaxPositionSize   = strategyDomain.MaxPositionSize
	MinConfidence     = strategyDomain.MinConfidence
	MaxConfidence     = strategyDomain.MaxConfidence
)

// ModelContextLimits 将 provider 名称映射到其上下文窗口大小（token）。
var ModelContextLimits = strategyDomain.ModelContextLimits

// MergeStrategyConfig 将部分 JSON 风格的补丁应用到完整策略配置上。
func MergeStrategyConfig(base StrategyConfig, patch map[string]json.RawMessage) (StrategyConfig, error) {
	return strategyDomain.MergeStrategyConfig(base, patch)
}

func DefaultGridStrategyConfig() GridStrategyConfig {
	return strategyDomain.DefaultGridStrategyConfig()
}

func StrategyClampWarnings(before, after StrategyConfig, lang string) []string {
	return strategyDomain.StrategyClampWarnings(before, after, lang)
}

// GetDefaultStrategyConfig 返回指定语言的默认策略配置。
func GetDefaultStrategyConfig(lang string) StrategyConfig {
	return strategyDomain.GetDefaultStrategyConfig(lang)
}

func GetContextLimit(provider string) int {
	return strategyDomain.GetContextLimit(provider)
}

func GetContextLimitForClient(provider, model string) int {
	return strategyDomain.GetContextLimitForClient(provider, model)
}

// StrategyStore 策略存储
type StrategyStore struct {
	db *gorm.DB
}

// Strategy 策略配置
type Strategy struct {
	ID            string    `gorm:"primaryKey" json:"id"`
	UserID        string    `gorm:"column:user_id;not null;default:'';index" json:"user_id"`
	Name          string    `gorm:"not null" json:"name"`
	Description   string    `gorm:"default:''" json:"description"`
	IsActive      bool      `gorm:"column:is_active;default:false;index" json:"is_active"`
	IsDefault     bool      `gorm:"column:is_default;default:false" json:"is_default"`
	IsPublic      bool      `gorm:"column:is_public;default:false;index" json:"is_public"`    // 是否在策略市场可见
	ConfigVisible bool      `gorm:"column:config_visible;default:true" json:"config_visible"` // 是否公开配置详情
	Config        string    `gorm:"not null;default:'{}'" json:"config"`
	CreatedAt     time.Time `json:"created_at"`
	UpdatedAt     time.Time `json:"updated_at"`
}

func (Strategy) TableName() string { return "strategies" }

// NewStrategyStore 创建新的 StrategyStore
func NewStrategyStore(db *gorm.DB) *StrategyStore {
	return &StrategyStore{db: db}
}

func (s *StrategyStore) initTables() error {
	// AutoMigrate 会添加缺失的列，不会丢弃现有数据
	return s.db.AutoMigrate(&Strategy{})
}

func (s *StrategyStore) initDefaultData() error {
	// 不再预置策略 —— 在用户配置时按需创建
	return nil
}

// Create 创建策略
func (s *StrategyStore) Create(strategy *Strategy) error {
	return s.db.Create(strategy).Error
}

// Update 更新策略
func (s *StrategyStore) Update(strategy *Strategy) error {
	return s.db.Model(&Strategy{}).
		Where("id = ? AND user_id = ?", strategy.ID, strategy.UserID).
		Updates(map[string]any{
			"name":           strategy.Name,
			"description":    strategy.Description,
			"config":         strategy.Config,
			"is_public":      strategy.IsPublic,
			"config_visible": strategy.ConfigVisible,
			"updated_at":     time.Now().UTC(),
		}).Error
}

// Delete 删除策略
func (s *StrategyStore) Delete(userID, id string) error {
	// 不允许删除系统默认策略
	var st Strategy
	if err := s.db.Where("id = ?", id).First(&st).Error; err == nil {
		if st.IsDefault {
			return fmt.Errorf("cannot delete system default strategy")
		}
		if st.IsActive {
			return fmt.Errorf("cannot delete active strategy")
		}
	}

	// 检查是否有交易员引用此策略
	var count int64
	if err := s.db.Model(&Trader{}).
		Where("user_id = ? AND strategy_id = ?", userID, id).
		Count(&count).Error; err == nil && count > 0 {
		return fmt.Errorf("cannot delete strategy in use by %d trader(s) - reassign those traders first", count)
	}

	return s.db.Where("id = ? AND user_id = ?", id, userID).Delete(&Strategy{}).Error
}

// List 获取用户的策略列表
func (s *StrategyStore) List(userID string) ([]*Strategy, error) {
	var strategies []*Strategy
	err := s.db.Where("user_id = ? OR is_default = ?", userID, true).
		Order("is_default DESC, created_at DESC").
		Find(&strategies).Error
	if err != nil {
		return nil, err
	}
	return strategies, nil
}

// ListPublic 获取策略市场中的所有公开策略
func (s *StrategyStore) ListPublic() ([]*Strategy, error) {
	var strategies []*Strategy
	err := s.db.Where("is_public = ?", true).
		Order("created_at DESC").
		Find(&strategies).Error
	if err != nil {
		return nil, err
	}
	return strategies, nil
}

// Get 获取单个策略
func (s *StrategyStore) Get(userID, id string) (*Strategy, error) {
	var st Strategy
	err := s.db.Where("id = ? AND (user_id = ? OR is_default = ?)", id, userID, true).
		First(&st).Error
	if err != nil {
		return nil, err
	}
	return &st, nil
}

// GetActive 获取用户当前激活的策略
func (s *StrategyStore) GetActive(userID string) (*Strategy, error) {
	var st Strategy
	err := s.db.Where("user_id = ? AND is_active = ?", userID, true).First(&st).Error
	if err == gorm.ErrRecordNotFound {
		// 没有激活的策略时，返回系统默认策略
		return s.GetDefault()
	}
	if err != nil {
		return nil, err
	}
	return &st, nil
}

// GetDefault 获取系统默认策略
func (s *StrategyStore) GetDefault() (*Strategy, error) {
	var st Strategy
	err := s.db.Where("is_default = ?", true).First(&st).Error
	if err != nil {
		return nil, err
	}
	return &st, nil
}

// SetActive 设置激活策略（会先停用其他策略）
func (s *StrategyStore) SetActive(userID, strategyID string) error {
	return s.db.Transaction(func(tx *gorm.DB) error {
		// 先停用该用户的所有策略
		if err := tx.Model(&Strategy{}).Where("user_id = ?", userID).
			Update("is_active", false).Error; err != nil {
			return err
		}

		// 激活指定策略
		return tx.Model(&Strategy{}).
			Where("id = ? AND (user_id = ? OR is_default = ?)", strategyID, userID, true).
			Update("is_active", true).Error
	})
}

// Duplicate 复制策略（用于基于默认策略创建自定义策略）
func (s *StrategyStore) Duplicate(userID, sourceID, newID, newName string) error {
	// 获取源策略
	source, err := s.Get(userID, sourceID)
	if err != nil {
		return fmt.Errorf("failed to get source strategy: %w", err)
	}

	// 创建新策略
	newStrategy := &Strategy{
		ID:          newID,
		UserID:      userID,
		Name:        newName,
		Description: "Created based on [" + source.Name + "]",
		IsActive:    false,
		IsDefault:   false,
		Config:      source.Config,
	}

	return s.Create(newStrategy)
}

// ParseConfig 解析策略配置 JSON
func (s *Strategy) ParseConfig() (*StrategyConfig, error) {
	var config StrategyConfig
	if err := json.Unmarshal([]byte(s.Config), &config); err != nil {
		return nil, fmt.Errorf("failed to parse strategy configuration: %w", err)
	}
	return &config, nil
}

// SetConfig 设置策略配置
func (s *Strategy) SetConfig(config *StrategyConfig) error {
	data, err := json.Marshal(config)
	if err != nil {
		return fmt.Errorf("failed to serialize strategy configuration: %w", err)
	}
	s.Config = string(data)
	return nil
}

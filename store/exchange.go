package store

import (
	"fmt"
	"nofx/crypto"
	"nofx/logger"
	"strings"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"
)

// ExchangeStore 交易所存储
type ExchangeStore struct {
	db *gorm.DB
}

// Exchange 交易所配置
type Exchange struct {
	ID                      string                 `gorm:"primaryKey" json:"id"`
	ExchangeType            string                 `gorm:"column:exchange_type;not null;default:''" json:"exchange_type"`
	AccountName             string                 `gorm:"column:account_name;not null;default:''" json:"account_name"`
	UserID                  string                 `gorm:"column:user_id;not null;default:default;index" json:"user_id"`
	Name                    string                 `gorm:"not null" json:"name"`
	Type                    string                 `gorm:"not null" json:"type"` // "cex" 或 "dex"
	Enabled                 bool                   `gorm:"default:false" json:"enabled"`
	APIKey                  crypto.EncryptedString `gorm:"column:api_key;default:''" json:"apiKey"`
	SecretKey               crypto.EncryptedString `gorm:"column:secret_key;default:''" json:"secretKey"`
	IndodaxTAPI2APIKey      crypto.EncryptedString `gorm:"column:indodax_tapi2_api_key;default:''" json:"-"`
	IndodaxTAPI2SecretKey   crypto.EncryptedString `gorm:"column:indodax_tapi2_secret_key;default:''" json:"-"`
	Passphrase              crypto.EncryptedString `gorm:"column:passphrase;default:''" json:"passphrase"`
	Testnet                 bool                   `gorm:"default:false" json:"testnet"`
	HyperliquidWalletAddr   string                 `gorm:"column:hyperliquid_wallet_addr;default:''" json:"hyperliquidWalletAddr"`
	HyperliquidUnifiedAcct  bool                   `gorm:"column:hyperliquid_unified_account;default:true" json:"hyperliquidUnifiedAccount"` // 统一账户模式（现货作为保证金）
	AsterUser               string                 `gorm:"column:aster_user;default:''" json:"asterUser"`
	AsterSigner             string                 `gorm:"column:aster_signer;default:''" json:"asterSigner"`
	AsterPrivateKey         crypto.EncryptedString `gorm:"column:aster_private_key;default:''" json:"asterPrivateKey"`
	LighterWalletAddr       string                 `gorm:"column:lighter_wallet_addr;default:''" json:"lighterWalletAddr"`
	LighterPrivateKey       crypto.EncryptedString `gorm:"column:lighter_private_key;default:''" json:"lighterPrivateKey"`
	LighterAPIKeyPrivateKey crypto.EncryptedString `gorm:"column:lighter_api_key_private_key;default:''" json:"lighterAPIKeyPrivateKey"`
	LighterAPIKeyIndex      int                    `gorm:"column:lighter_api_key_index;default:0" json:"lighterAPIKeyIndex"`
	CreatedAt               time.Time              `json:"created_at"`
	UpdatedAt               time.Time              `json:"updated_at"`
}

func (Exchange) TableName() string { return "exchanges" }

// NewExchangeStore 创建新的 ExchangeStore
func NewExchangeStore(db *gorm.DB) *ExchangeStore {
	return &ExchangeStore{db: db}
}

func (s *ExchangeStore) initTables() error {
	// PostgreSQL 已存在表时跳过 AutoMigrate
	if s.db.Dialector.Name() == "postgres" {
		var tableExists int64
		s.db.Raw(`SELECT COUNT(*) FROM information_schema.tables WHERE table_name = 'exchanges'`).Scan(&tableExists)
		if tableExists > 0 {
			// 仍执行 schema/数据迁移
			for _, field := range []string{"IndodaxTAPI2APIKey", "IndodaxTAPI2SecretKey"} {
				if !s.db.Migrator().HasColumn(&Exchange{}, field) {
					if err := s.db.Migrator().AddColumn(&Exchange{}, field); err != nil {
						return err
					}
				}
			}
			s.migrateToMultiAccount()
			s.db.Model(&Exchange{}).Where("account_name = '' OR account_name IS NULL").Update("account_name", "Default")
			if err := s.cleanupIncompleteExchangeConfigs(); err != nil {
				logger.Warnf("交易所清理迁移警告：%v", err)
			}
			return nil
		}
	}

	if err := s.db.AutoMigrate(&Exchange{}); err != nil {
		return err
	}

	// 必要时迁移到多账户结构
	if err := s.migrateToMultiAccount(); err != nil {
		logger.Warnf("多账户迁移警告：%v", err)
	}

	// 修复现有记录中为空的 account_name
	s.db.Model(&Exchange{}).Where("account_name = '' OR account_name IS NULL").Update("account_name", "Default")
	if err := s.cleanupIncompleteExchangeConfigs(); err != nil {
		logger.Warnf("交易所清理迁移警告：%v", err)
	}

	return nil
}

// SetIndodaxTAPI2Credentials 保存独立的 Trade API 2.0 只读成交历史密钥。
func (s *ExchangeStore) SetIndodaxTAPI2Credentials(userID, id, apiKey, secretKey string) error {
	result := s.db.Model(&Exchange{}).Where("id = ? AND user_id = ?", id, userID).Updates(map[string]any{
		"indodax_tapi2_api_key":    crypto.EncryptedString(strings.TrimSpace(apiKey)),
		"indodax_tapi2_secret_key": crypto.EncryptedString(strings.TrimSpace(secretKey)),
		"updated_at":               time.Now().UTC(),
	})
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected == 0 {
		return fmt.Errorf("exchange not found: id=%s, userID=%s", id, userID)
	}
	return nil
}

func (s *ExchangeStore) cleanupIncompleteExchangeConfigs() error {
	var exchanges []Exchange
	if err := s.db.Find(&exchanges).Error; err != nil {
		return err
	}
	for _, exchange := range exchanges {
		missing := MissingRequiredExchangeCredentialFields(
			exchange.ExchangeType,
			string(exchange.APIKey),
			string(exchange.SecretKey),
			string(exchange.Passphrase),
			exchange.HyperliquidWalletAddr,
			exchange.AsterUser,
			exchange.AsterSigner,
			string(exchange.AsterPrivateKey),
			exchange.LighterWalletAddr,
			string(exchange.LighterAPIKeyPrivateKey),
		)
		if len(missing) > 0 {
			if err := s.db.Delete(&Exchange{}, "id = ? AND user_id = ?", exchange.ID, exchange.UserID).Error; err != nil {
				return err
			}
			logger.Infof("🧹 迁移期间移除了不完整的交易所配置：id=%s，user=%s，missing=%s", exchange.ID, exchange.UserID, strings.Join(missing, ","))
			continue
		}
		if !exchange.Enabled {
			if err := s.db.Model(&Exchange{}).Where("id = ? AND user_id = ?", exchange.ID, exchange.UserID).Update("enabled", true).Error; err != nil {
				return err
			}
			logger.Infof("🧹 迁移期间启用了完整交易所配置：id=%s，user=%s", exchange.ID, exchange.UserID)
		}
	}
	return nil
}

// migrateToMultiAccount 将旧 schema（id=exchange_type）迁移到新 schema（id=UUID）
func (s *ExchangeStore) migrateToMultiAccount() error {
	// 通过查找旧式 ID（非 UUID）检查是否需要迁移
	var count int64
	err := s.db.Model(&Exchange{}).
		Where("exchange_type = '' AND id IN ?", []string{"binance", "bybit", "okx", "bitget", "hyperliquid", "aster", "lighter"}).
		Count(&count).Error
	if err != nil {
		return err
	}

	if count == 0 {
		return nil
	}

	logger.Infof("🔄 正在将 %d 条交易所记录迁移到多账户 schema...", count)

	// 获取所有旧记录
	var records []Exchange
	err = s.db.Where("exchange_type = '' AND id IN ?", []string{"binance", "bybit", "okx", "bitget", "hyperliquid", "aster", "lighter"}).
		Find(&records).Error
	if err != nil {
		return err
	}

	// 开始事务
	return s.db.Transaction(func(tx *gorm.DB) error {
		for _, r := range records {
			newID := uuid.New().String()
			oldID := r.ID // 这是交易所类型（例如 "binance"）

			// 更新 traders 表以使用新的 UUID
			if err := tx.Exec("UPDATE traders SET exchange_id = ? WHERE exchange_id = ? AND user_id = ?",
				newID, oldID, r.UserID).Error; err != nil {
				logger.Errorf("更新使用交易所 %s 的交易员失败：%v", oldID, err)
				return err
			}

			// 更新交易所记录
			if err := tx.Model(&Exchange{}).
				Where("id = ? AND user_id = ?", oldID, r.UserID).
				Updates(map[string]any{
					"id":            newID,
					"exchange_type": oldID,
					"account_name":  "Default",
				}).Error; err != nil {
				logger.Errorf("迁移交易所 %s 失败：%v", oldID, err)
				return err
			}

			logger.Infof("✅ 已将交易所 %s 迁移为 UUID %s（用户 %s）", oldID, newID, r.UserID)
		}
		return nil
	})
}

func (s *ExchangeStore) initDefaultData() error {
	// 不再预置交易所 —— 在用户配置时按需创建
	return nil
}

// List 获取用户的交易所列表
func (s *ExchangeStore) List(userID string) ([]*Exchange, error) {
	var exchanges []*Exchange
	err := s.db.Where("user_id = ?", userID).Order("exchange_type, account_name").Find(&exchanges).Error
	if err != nil {
		return nil, err
	}
	return exchanges, nil
}

// GetByID 按 UUID 获取指定交易所
func (s *ExchangeStore) GetByID(userID, id string) (*Exchange, error) {
	var exchange Exchange
	err := s.db.Where("id = ? AND user_id = ?", id, userID).First(&exchange).Error
	if err != nil {
		return nil, err
	}
	return &exchange, nil
}

// getExchangeNameAndType 返回交易所类型的显示名称和类型
func getExchangeNameAndType(exchangeType string) (name string, typ string) {
	switch exchangeType {
	case "binance":
		return "Binance Futures", "cex"
	case "bybit":
		return "Bybit Futures", "cex"
	case "okx":
		return "OKX Futures", "cex"
	case "bitget":
		return "Bitget Futures", "cex"
	case "hyperliquid":
		return "Hyperliquid", "dex"
	case "aster":
		return "Aster DEX", "dex"
	case "lighter":
		return "LIGHTER DEX", "dex"
	case "indodax":
		return "Indodax", "cex"
	default:
		return exchangeType + " Exchange", "cex"
	}
}

// Create 使用 UUID 创建新的交易所账户
func (s *ExchangeStore) Create(userID, exchangeType, accountName string, enabled bool,
	apiKey, secretKey, passphrase string, testnet bool,
	hyperliquidWalletAddr string, hyperliquidUnifiedAcct bool,
	asterUser, asterSigner, asterPrivateKey,
	lighterWalletAddr, lighterPrivateKey, lighterApiKeyPrivateKey string, lighterApiKeyIndex int) (string, error) {

	if missing := MissingRequiredExchangeCredentialFields(exchangeType, apiKey, secretKey, passphrase, hyperliquidWalletAddr, asterUser, asterSigner, asterPrivateKey, lighterWalletAddr, lighterApiKeyPrivateKey); len(missing) > 0 {
		return "", fmt.Errorf("missing required exchange fields: %s", strings.Join(missing, ", "))
	}

	id := uuid.New().String()
	name, typ := getExchangeNameAndType(exchangeType)

	if accountName == "" {
		accountName = "Default"
	}

	logger.Debugf("🔧 ExchangeStore.Create：用户=%s，交易所类型=%s，账户名=%s，id=%s",
		userID, exchangeType, accountName, id)

	exchange := &Exchange{
		ID:                      id,
		ExchangeType:            exchangeType,
		AccountName:             accountName,
		UserID:                  userID,
		Name:                    name,
		Type:                    typ,
		Enabled:                 true,
		APIKey:                  crypto.EncryptedString(apiKey),
		SecretKey:               crypto.EncryptedString(secretKey),
		Passphrase:              crypto.EncryptedString(passphrase),
		Testnet:                 testnet,
		HyperliquidWalletAddr:   hyperliquidWalletAddr,
		HyperliquidUnifiedAcct:  hyperliquidUnifiedAcct,
		AsterUser:               asterUser,
		AsterSigner:             asterSigner,
		AsterPrivateKey:         crypto.EncryptedString(asterPrivateKey),
		LighterWalletAddr:       lighterWalletAddr,
		LighterPrivateKey:       crypto.EncryptedString(lighterPrivateKey),
		LighterAPIKeyPrivateKey: crypto.EncryptedString(lighterApiKeyPrivateKey),
		LighterAPIKeyIndex:      lighterApiKeyIndex,
	}

	if err := s.db.Create(exchange).Error; err != nil {
		return "", err
	}
	return id, nil
}

// Update 按 UUID 更新交易所配置
func (s *ExchangeStore) Update(userID, id string, enabled bool, apiKey, secretKey, passphrase string, testnet bool,
	hyperliquidWalletAddr string, hyperliquidUnifiedAcct bool,
	asterUser, asterSigner, asterPrivateKey, lighterWalletAddr, lighterPrivateKey, lighterApiKeyPrivateKey string, lighterApiKeyIndex int) error {

	logger.Debugf("🔧 ExchangeStore.Update：用户=%s，id=%s", userID, id)

	updates := map[string]any{
		"enabled":                     true,
		"testnet":                     testnet,
		"hyperliquid_wallet_addr":     hyperliquidWalletAddr,
		"hyperliquid_unified_account": hyperliquidUnifiedAcct,
		"aster_user":                  asterUser,
		"aster_signer":                asterSigner,
		"lighter_wallet_addr":         lighterWalletAddr,
		"lighter_api_key_index":       lighterApiKeyIndex,
		"updated_at":                  time.Now().UTC(),
	}

	// 仅在非空时更新加密字段
	if apiKey != "" {
		updates["api_key"] = crypto.EncryptedString(apiKey)
	}
	if secretKey != "" {
		updates["secret_key"] = crypto.EncryptedString(secretKey)
	}
	if passphrase != "" {
		updates["passphrase"] = crypto.EncryptedString(passphrase)
	}
	if asterPrivateKey != "" {
		updates["aster_private_key"] = crypto.EncryptedString(asterPrivateKey)
	}
	if lighterPrivateKey != "" {
		updates["lighter_private_key"] = crypto.EncryptedString(lighterPrivateKey)
	}
	if lighterApiKeyPrivateKey != "" {
		updates["lighter_api_key_private_key"] = crypto.EncryptedString(lighterApiKeyPrivateKey)
	}

	result := s.db.Model(&Exchange{}).Where("id = ? AND user_id = ?", id, userID).Updates(updates)
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected == 0 {
		return fmt.Errorf("exchange not found: id=%s, userID=%s", id, userID)
	}
	return nil
}

// UpdateAccountName 更新交易所的账户名称
func (s *ExchangeStore) UpdateAccountName(userID, id, accountName string) error {
	result := s.db.Model(&Exchange{}).
		Where("id = ? AND user_id = ?", id, userID).
		Updates(map[string]any{
			"account_name": accountName,
			"updated_at":   time.Now().UTC(),
		})
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected == 0 {
		return fmt.Errorf("exchange not found: id=%s, userID=%s", id, userID)
	}
	return nil
}

// Delete 删除交易所账户
func (s *ExchangeStore) Delete(userID, id string) error {
	result := s.db.Where("id = ? AND user_id = ?", id, userID).Delete(&Exchange{})
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected == 0 {
		return fmt.Errorf("exchange not found: id=%s, userID=%s", id, userID)
	}
	logger.Infof("🗑️ 已删除交易所：id=%s，userID=%s", id, userID)
	return nil
}

// CreateLegacy 创建交易所配置（用于向后兼容的旧版 API）
// 此方法已弃用，请改用 Create
func (s *ExchangeStore) CreateLegacy(userID, id, name, typ string, enabled bool, apiKey, secretKey string, testnet bool,
	hyperliquidWalletAddr, asterUser, asterSigner, asterPrivateKey string) error {

	// 检查是否为旧式 ID（以交易所类型作为 ID）
	if id == "binance" || id == "bybit" || id == "okx" || id == "bitget" || id == "hyperliquid" || id == "aster" || id == "lighter" {
		_, err := s.Create(userID, id, "Default", enabled, apiKey, secretKey, "", testnet,
			hyperliquidWalletAddr, true, // 默认使用统一账户模式
			asterUser, asterSigner, asterPrivateKey, "", "", "", 0)
		return err
	}

	// 否则假定它已经是 UUID
	exchange := &Exchange{
		ID:                    id,
		UserID:                userID,
		Name:                  name,
		Type:                  typ,
		Enabled:               enabled,
		APIKey:                crypto.EncryptedString(apiKey),
		SecretKey:             crypto.EncryptedString(secretKey),
		Testnet:               testnet,
		HyperliquidWalletAddr: hyperliquidWalletAddr,
		AsterUser:             asterUser,
		AsterSigner:           asterSigner,
		AsterPrivateKey:       crypto.EncryptedString(asterPrivateKey),
	}
	return s.db.Where("id = ?", id).FirstOrCreate(exchange).Error
}

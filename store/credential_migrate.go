package store

import (
	"nofx/crypto"
	"nofx/logger"
)

// credentialColumn 是需要「存量明文 → ENC:v1 密文」迁移的一张表的一个敏感列。
type credentialColumn struct {
	table  string
	idCol  string
	column string
}

// plaintextCredentialColumns 覆盖所有声明为 crypto.EncryptedString 但历史上
// 可能以明文写入过的列（EncryptedString 只在写入时加密，升级前的旧行仍是明文）。
var plaintextCredentialColumns = []credentialColumn{
	{table: "exchanges", idCol: "id", column: "api_key"},
	{table: "exchanges", idCol: "id", column: "secret_key"},
	{table: "exchanges", idCol: "id", column: "passphrase"},
	{table: "exchanges", idCol: "id", column: "indodax_tapi2_api_key"},
	{table: "exchanges", idCol: "id", column: "indodax_tapi2_secret_key"},
	{table: "exchanges", idCol: "id", column: "aster_private_key"},
	{table: "exchanges", idCol: "id", column: "lighter_private_key"},
	{table: "exchanges", idCol: "id", column: "lighter_api_key_private_key"},
	{table: "ai_models", idCol: "id", column: "api_key"},
	{table: "telegram_configs", idCol: "id", column: "bot_token"},
}

type credentialRow struct {
	ID    string `gorm:"column:id"`
	Value string `gorm:"column:val"`
}

// encryptExistingPlaintextCredentials 把升级前以明文存储的凭据重新加密落库。
// 幂等：已是 ENC: 前缀的值跳过；单行失败只记录并继续（下次启动自动重试）。
//
// SQL 中的表/列名全部来自上方 plaintextCredentialColumns 硬编码常量，
// 拼接仅构造标识符；用户可控的只有参数化的 id 值，无注入面。
func (s *Store) encryptExistingPlaintextCredentials() {
	if !crypto.HasGlobalCryptoService() {
		// 未安装加密服务（如测试内嵌库）：无密钥可用，跳过。
		return
	}
	for _, cc := range plaintextCredentialColumns {
		if !s.gdb.Migrator().HasColumn(cc.table, cc.column) {
			continue
		}
		var rows []credentialRow
		if err := s.gdb.Table(cc.table).
			Select(cc.idCol + " AS id, " + cc.column + " AS val").
			Where(cc.column + " <> ''").
			Find(&rows).Error; err != nil {
			logger.Warnf("🔐 存量凭据扫描失败 %s.%s：%v", cc.table, cc.column, err)
			continue
		}
		var migrated, failed int
		for _, row := range rows {
			if crypto.IsEncryptedValue(row.Value) {
				continue
			}
			if err := s.gdb.Table(cc.table).
				Where(cc.idCol+" = ?", row.ID).
				Update(cc.column, crypto.EncryptedString(row.Value)).Error; err != nil {
				failed++
				logger.Warnf("🔐 存量凭据加密失败 %s.%s id=%s：%v", cc.table, cc.column, row.ID, err)
				continue
			}
			migrated++
		}
		if migrated > 0 {
			logger.Infof("🔐 存量明文凭据已加密：%s.%s 共 %d 条", cc.table, cc.column, migrated)
		}
		if failed > 0 {
			logger.Warnf("🔐 存量明文凭据加密有 %d 条失败（将在下次启动重试）：%s.%s", failed, cc.table, cc.column)
		}
	}
}

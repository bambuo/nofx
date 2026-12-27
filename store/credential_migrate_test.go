package store

import (
	"crypto/rand"
	"encoding/base64"
	"path/filepath"
	"testing"

	"nofx/crypto"

	"gorm.io/gorm"
)

func TestEncryptExistingPlaintextCredentials(t *testing.T) {
	privPEM, _, err := crypto.GenerateKeyPair()
	if err != nil {
		t.Fatalf("GenerateKeyPair: %v", err)
	}
	key := make([]byte, 32)
	if _, err := rand.Read(key); err != nil {
		t.Fatal(err)
	}
	t.Setenv(crypto.EnvRSAPrivateKey, privPEM)
	t.Setenv(crypto.EnvDataEncryptionKey, base64.StdEncoding.EncodeToString(key))
	cs, err := crypto.NewCryptoService()
	if err != nil {
		t.Fatalf("NewCryptoService: %v", err)
	}
	crypto.SetGlobalCryptoService(cs)
	t.Cleanup(func() { crypto.SetGlobalCryptoService(nil) })

	st, err := New(filepath.Join(t.TempDir(), "migrate.db"))
	if err != nil {
		t.Fatalf("store.New: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })

	db := st.GormDB()
	// 绕过 Valuer，模拟升级前以明文写入的历史行。
	mustExec(t, db, `INSERT INTO exchanges (id, user_id, name, type, exchange_type, account_name, api_key, secret_key, passphrase)
		VALUES ('e1', 'u1', '测试账户', 'cex', 'binance', '主账户', 'plain-api-key-123', 'plain-secret-456', 'plain-pass')`)
	mustExec(t, db, `INSERT INTO ai_models (id, user_id, name, provider, api_key)
		VALUES ('m1', 'u1', '测试模型', 'deepseek', 'plain-model-key-789')`)
	mustExec(t, db, `INSERT INTO telegram_configs (id, bot_token) VALUES (1, 'plain:bot:token')`)

	st.encryptExistingPlaintextCredentials()

	for _, c := range []struct{ table, idCol, idVal, column string }{
		{"exchanges", "id", "e1", "api_key"},
		{"exchanges", "id", "e1", "secret_key"},
		{"exchanges", "id", "e1", "passphrase"},
		{"ai_models", "id", "m1", "api_key"},
		{"telegram_configs", "id", "1", "bot_token"},
	} {
		var raw string
		if err := db.Raw("SELECT "+c.column+" FROM "+c.table+" WHERE "+c.idCol+" = ?", c.idVal).Scan(&raw).Error; err != nil {
			t.Fatalf("读取 %s.%s: %v", c.table, c.column, err)
		}
		if !crypto.IsEncryptedValue(raw) {
			t.Fatalf("%s.%s 应已加密，实际存的是 %q", c.table, c.column, raw)
		}
	}

	// GORM 读取路径应还原明文。
	var ex Exchange
	if err := db.First(&ex, "id = ?", "e1").Error; err != nil {
		t.Fatal(err)
	}
	if string(ex.APIKey) != "plain-api-key-123" || string(ex.SecretKey) != "plain-secret-456" || string(ex.Passphrase) != "plain-pass" {
		t.Fatalf("迁移后解密错误：%q / %q / %q", ex.APIKey, ex.SecretKey, ex.Passphrase)
	}
	var tc TelegramConfig
	if err := db.First(&tc, 1).Error; err != nil {
		t.Fatal(err)
	}
	if string(tc.BotToken) != "plain:bot:token" {
		t.Fatalf("bot_token 解密错误：%q", tc.BotToken)
	}

	// 幂等：重复执行不再改变密文。
	var before string
	if err := db.Raw("SELECT api_key FROM exchanges WHERE id = 'e1'").Scan(&before).Error; err != nil {
		t.Fatal(err)
	}
	st.encryptExistingPlaintextCredentials()
	var after string
	if err := db.Raw("SELECT api_key FROM exchanges WHERE id = 'e1'").Scan(&after).Error; err != nil {
		t.Fatal(err)
	}
	if before != after {
		t.Fatal("重复迁移不应改变已加密值")
	}
}

func mustExec(t *testing.T, db *gorm.DB, sql string, args ...interface{}) {
	t.Helper()
	if err := db.Exec(sql, args...).Error; err != nil {
		t.Fatalf("exec %q: %v", sql, err)
	}
}

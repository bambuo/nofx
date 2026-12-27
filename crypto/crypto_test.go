package crypto

import (
	"crypto/rand"
	"encoding/base64"
	"strings"
	"testing"
)

func newTestService(t *testing.T) *CryptoService {
	t.Helper()
	privPEM, _, err := GenerateKeyPair()
	if err != nil {
		t.Fatalf("生成 RSA 密钥对：%v", err)
	}
	key := make([]byte, 32)
	if _, err := rand.Read(key); err != nil {
		t.Fatalf("生成数据密钥：%v", err)
	}
	t.Setenv(EnvRSAPrivateKey, privPEM)
	t.Setenv(EnvDataEncryptionKey, base64.StdEncoding.EncodeToString(key))
	cs, err := NewCryptoService()
	if err != nil {
		t.Fatalf("NewCryptoService: %v", err)
	}
	return cs
}

func TestLoadDataKeyStrictFormats(t *testing.T) {
	privPEM, _, err := GenerateKeyPair()
	if err != nil {
		t.Fatalf("GenerateKeyPair: %v", err)
	}
	t.Setenv(EnvRSAPrivateKey, privPEM)

	// 合法：Base64 解码为 32/24/16 字节。
	for _, size := range []int{32, 24, 16} {
		raw := make([]byte, size)
		if _, err := rand.Read(raw); err != nil {
			t.Fatal(err)
		}
		t.Setenv(EnvDataEncryptionKey, base64.StdEncoding.EncodeToString(raw))
		if _, err := NewCryptoService(); err != nil {
			t.Fatalf("%d 字节密钥应被接受：%v", size, err)
		}
	}

	// 非法：非标准字符串（包括 .env.example 占位符）不得再走 SHA-256 兜底。
	for _, bad := range []string{
		"your-base64-encoded-32-byte-key",
		"shortweak",
		"not base64 at all!!",
	} {
		t.Setenv(EnvDataEncryptionKey, bad)
		if _, err := NewCryptoService(); err == nil {
			t.Fatalf("非法密钥 %q 应启动失败", bad)
		}
	}
}

func TestEncryptedStringRoundTripAndFailFast(t *testing.T) {
	cs1 := newTestService(t)
	SetGlobalCryptoService(cs1)
	t.Cleanup(func() { SetGlobalCryptoService(nil) })

	original := "AK-plain-secret-1234567890"
	value, err := EncryptedString(original).Value()
	if err != nil {
		t.Fatalf("Value: %v", err)
	}
	stored, ok := value.(string)
	if !ok || !IsEncryptedValue(stored) {
		t.Fatalf("落库值应为 ENC: 前缀密文，实际 %v", value)
	}

	var back EncryptedString
	if err := back.Scan(stored); err != nil {
		t.Fatalf("Scan 正常解密失败：%v", err)
	}
	if string(back) != original {
		t.Fatalf("解密结果 %q != 原文", back)
	}

	// 密钥换掉后：带前缀但无法解密必须显式报错，不得静默返回密文。
	cs2 := newTestService(t)
	SetGlobalCryptoService(cs2)
	var wrong EncryptedString
	if err := wrong.Scan(stored); err == nil {
		t.Fatal("密钥不匹配时 Scan 应返回错误（fail-fast）")
	}
}

func TestEncryptForStorageIdempotent(t *testing.T) {
	cs := newTestService(t)
	first, err := cs.EncryptForStorage("abc")
	if err != nil {
		t.Fatal(err)
	}
	second, err := cs.EncryptForStorage(first)
	if err != nil {
		t.Fatal(err)
	}
	if second != first {
		t.Fatal("对已加密值再加密应原样返回（迁移幂等）")
	}
	if !strings.HasPrefix(first, storagePrefix) {
		t.Fatalf("密文缺少前缀：%s", first)
	}
}

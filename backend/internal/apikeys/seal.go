package apikeys

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

const sealFileName = ".api-key-seal"

// ErrSealUnavailable 表示本机封存密钥缺失/损坏,旧密文无法解密。
var ErrSealUnavailable = errors.New("seal key missing or changed")

func (s *Service) sealPath() string {
	if strings.TrimSpace(s.DataDir) == "" {
		return ""
	}
	return filepath.Join(s.DataDir, sealFileName)
}

func (s *Service) sealKey(create bool) ([]byte, error) {
	s.sealMu.Lock()
	defer s.sealMu.Unlock()
	if len(s.seal) == 32 {
		return append([]byte(nil), s.seal...), nil
	}
	p := s.sealPath()
	if p == "" {
		return nil, ErrSealUnavailable
	}
	if b, err := os.ReadFile(p); err == nil {
		if len(b) != 32 {
			return nil, ErrSealUnavailable
		}
		s.seal = append([]byte(nil), b...)
		return append([]byte(nil), s.seal...), nil
	} else if !os.IsNotExist(err) {
		return nil, err
	}
	if !create {
		return nil, ErrSealUnavailable
	}
	key := make([]byte, 32)
	if _, err := rand.Read(key); err != nil {
		return nil, err
	}
	if err := os.MkdirAll(s.DataDir, 0o700); err != nil {
		return nil, err
	}
	if err := os.WriteFile(p, key, 0o600); err != nil {
		return nil, err
	}
	s.seal = append([]byte(nil), key...)
	return key, nil
}

func sealSecret(key []byte, secret string) (string, error) {
	block, err := aes.NewCipher(key)
	if err != nil {
		return "", err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return "", err
	}
	nonce := make([]byte, gcm.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return "", err
	}
	ct := gcm.Seal(nil, nonce, []byte(secret), nil)
	return "v1." + base64.RawURLEncoding.EncodeToString(append(nonce, ct...)), nil
}

func openSecret(key []byte, cipherText string) (string, error) {
	if !strings.HasPrefix(cipherText, "v1.") {
		return "", ErrSealUnavailable
	}
	raw, err := base64.RawURLEncoding.DecodeString(strings.TrimPrefix(cipherText, "v1."))
	if err != nil {
		return "", ErrSealUnavailable
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return "", ErrSealUnavailable
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return "", ErrSealUnavailable
	}
	if len(raw) < gcm.NonceSize() {
		return "", ErrSealUnavailable
	}
	plain, err := gcm.Open(nil, raw[:gcm.NonceSize()], raw[gcm.NonceSize():], nil)
	if err != nil {
		return "", ErrSealUnavailable
	}
	return string(plain), nil
}

func randomHexID(nBytes int, prefix string) string {
	b := make([]byte, nBytes)
	if _, err := rand.Read(b); err != nil {
		panic(fmt.Sprintf("读随机数失败: %v", err))
	}
	return prefix + hex.EncodeToString(b)
}

func randomSecret() (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return "obk_" + base64.RawURLEncoding.EncodeToString(b), nil
}

func keyPrefixOf(secret string) string {
	if len(secret) <= 12 {
		return secret
	}
	return secret[:8] + "••••••••" + secret[len(secret)-4:]
}

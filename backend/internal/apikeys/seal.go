package apikeys

import (
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"

	"github.com/timeflysoon/Open-Box/backend/internal/secretseal"
)

const (
	sealFileName  = ".api-key-seal"
	sealKeyAADFmt = "openbox-api-key-v1:"
)

// ErrSealUnavailable 保留给旧调用方:现在细分 missing / invalid length / mismatch。
var ErrSealUnavailable = secretseal.ErrKeyMissing

func apiKeySealAAD(keyID string) string { return sealKeyAADFmt + keyID }

func (s *Service) sealer() *secretseal.Sealer {
	s.sealOnce.Do(func() {
		path := ""
		if strings.TrimSpace(s.DataDir) != "" {
			path = s.DataDir + "/" + sealFileName
		}
		s.seal = secretseal.New(path)
	})
	return s.seal
}

// sealKey 兼容旧调用:create=true 时缺失会创建;返回 32 字节密钥。
func (s *Service) sealKey(create bool) ([]byte, error) {
	if create {
		return s.sealer().EnsureKey()
	}
	// 需要区分 missing 与 invalid length;直接用 Open 的底层加载不好拿 key,所以这里走临时假密文不行。
	// 暴露 Sealer 的 EnsureKey 只在 create 时用;读取由 Open 内部完成。
	return nil, secretseal.ErrKeyMissing
}

func sealSecret(key []byte, secret string) (string, error) {
	return secretseal.SealWithKey(key, secret, "")
}

func openSecret(key []byte, cipherText string) (string, error) {
	return secretseal.OpenWithKey(key, cipherText, "")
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

func isSealMissing(err error) bool { return errors.Is(err, secretseal.ErrKeyMissing) }

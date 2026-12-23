// Package secretseal 提供本机文件封存(AES-256-GCM + AAD)的通用实现。
//
// 密文格式: "v1." + base64url_raw(nonce(12) || ciphertext || tag),AAD 由调用方给出。
// 密钥文件固定 32 字节,权限 0600;文件缺失时 Seal 会生成新密钥,Open 不会创建。
package secretseal

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"
)

var (
	// ErrKeyMissing 表示本机封存密钥文件不存在。
	ErrKeyMissing = errors.New("seal key file missing")
	// ErrKeyMismatch 表示密钥不一致或密文被篡改(含格式非法)。
	ErrKeyMismatch = errors.New("seal key mismatch or tampered ciphertext")
	// ErrInvalidKeyLength 表示密钥文件不是 32 字节。
	ErrInvalidKeyLength = errors.New("invalid seal key length")
)

// Sealer 绑定一个密钥文件。并发安全;读到的密钥会缓存。
type Sealer struct {
	Path string

	mu  sync.Mutex
	key []byte
}

// New 创建 Sealer。
func New(path string) *Sealer { return &Sealer{Path: path} }

// ResetCache 清掉缓存(测试/更换密钥路径时用)。
func (s *Sealer) ResetCache() {
	s.mu.Lock()
	s.key = nil
	s.mu.Unlock()
}

func (s *Sealer) load(create bool) ([]byte, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.key) == 32 {
		return append([]byte(nil), s.key...), nil
	}
	if strings.TrimSpace(s.Path) == "" {
		return nil, ErrKeyMissing
	}
	b, err := os.ReadFile(s.Path)
	if err == nil {
		if len(b) != 32 {
			return nil, ErrInvalidKeyLength
		}
		s.key = append([]byte(nil), b...)
		return append([]byte(nil), s.key...), nil
	}
	if !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	if !create {
		return nil, ErrKeyMissing
	}
	key := make([]byte, 32)
	if _, err := rand.Read(key); err != nil {
		return nil, err
	}
	dir := filepath.Dir(s.Path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	// 先写临时文件再 link 到目标,避免并发创建时互相覆盖或读到半截文件。
	tmp, err := os.CreateTemp(dir, ".seal-*")
	if err != nil {
		return nil, err
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)
	if err := tmp.Chmod(0o600); err != nil {
		tmp.Close()
		return nil, err
	}
	if _, err := tmp.Write(key); err != nil {
		tmp.Close()
		return nil, err
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return nil, err
	}
	if err := tmp.Close(); err != nil {
		return nil, err
	}
	if err := os.Link(tmpName, s.Path); err != nil {
		if errors.Is(err, fs.ErrExist) {
			// 别的进程先创建了:读它的。
			b, rerr := os.ReadFile(s.Path)
			if rerr != nil {
				return nil, rerr
			}
			if len(b) != 32 {
				return nil, ErrInvalidKeyLength
			}
			s.key = append([]byte(nil), b...)
			return append([]byte(nil), s.key...), nil
		}
		return nil, err
	}
	if d, derr := os.Open(dir); derr == nil {
		_ = d.Sync()
		_ = d.Close()
	}
	s.key = append([]byte(nil), key...)
	return key, nil
}

// EnsureKey 返回 32 字节密钥;文件不存在时创建。
func (s *Sealer) EnsureKey() ([]byte, error) { return s.load(true) }

// Seal 用本机密钥加密明文;文件不存在会创建新密钥。
func (s *Sealer) Seal(plain, aad string) (string, error) {
	key, err := s.load(true)
	if err != nil {
		return "", err
	}
	return SealWithKey(key, plain, aad)
}

// Open 解密本机密文;文件缺失返回 ErrKeyMissing,解密失败返回 ErrKeyMismatch。
func (s *Sealer) Open(cipherText, aad string) (string, error) {
	key, err := s.load(false)
	if err != nil {
		return "", err
	}
	return OpenWithKey(key, cipherText, aad)
}

// SealWithKey 用给定 32 字节密钥加密。
func SealWithKey(key []byte, plain, aad string) (string, error) {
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
	ct := gcm.Seal(nil, nonce, []byte(plain), []byte(aad))
	return "v1." + base64.RawURLEncoding.EncodeToString(append(nonce, ct...)), nil
}

// OpenWithKey 用给定 32 字节密钥解密;任何格式/校验错误都归为 ErrKeyMismatch。
func OpenWithKey(key []byte, cipherText, aad string) (string, error) {
	if !strings.HasPrefix(cipherText, "v1.") {
		return "", ErrKeyMismatch
	}
	raw, err := base64.RawURLEncoding.DecodeString(strings.TrimPrefix(cipherText, "v1."))
	if err != nil {
		return "", ErrKeyMismatch
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return "", ErrKeyMismatch
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return "", ErrKeyMismatch
	}
	if len(raw) < gcm.NonceSize()+gcm.Overhead() {
		return "", ErrKeyMismatch
	}
	plain, err := gcm.Open(nil, raw[:gcm.NonceSize()], raw[gcm.NonceSize():], []byte(aad))
	if err != nil {
		return "", ErrKeyMismatch
	}
	return string(plain), nil
}

// RandomHexID 生成 prefix + 随机十六进制串。
func RandomHexID(nBytes int, prefix string) string {
	b := make([]byte, nBytes)
	if _, err := rand.Read(b); err != nil {
		panic(fmt.Sprintf("读随机数失败: %v", err))
	}
	return prefix + fmt.Sprintf("%x", b)
}

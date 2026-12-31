package subs

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"encoding/base64"
	"errors"
	"strings"
)

// 530 的「查看已保存登录密码」:只有原密码用当前封存密钥解得开才返回明文。
// 密钥缺失 / 变更分别给独立错误码,面板据此提示重新填写并登录保存。
var (
	ErrLoginPasswordMissing = errors.New("no saved password")
	ErrLoginSealKeyMissing  = errors.New("SEAL_KEY_MISSING")
	ErrLoginSealKeyMismatch = errors.New("SEAL_KEY_MISMATCH")
)

// RevealLoginPassword 返回订阅 id 对应登录会话里加密保存的密码。
// body 里带了 loginId 时优先用它(编辑弹窗刚登录的新会话);否则用订阅记录上的账号 id。
func (s *Service) RevealLoginPassword(ctx context.Context, subID, loginID string) (string, error) {
	recs, _, err := s.loadAll()
	if err != nil {
		return "", err
	}
	var rec *Record
	for i := range recs {
		if recs[i].ID == subID {
			r := recs[i]
			rec = &r
			break
		}
	}
	if rec == nil {
		return "", ErrNotFound
	}
	loginID = strings.TrimSpace(loginID)
	if loginID == "" {
		loginID = rec.loginIDOf()
	}
	if loginID == "" {
		return "", ErrLoginPasswordMissing
	}
	sess, _, err := s.sessionEntry(loginID)
	if err != nil {
		return "", err
	}
	if sess.SealedPassword == "" {
		return "", ErrLoginPasswordMissing
	}
	key, err := s.revealLoginKey()
	if err != nil {
		return "", err
	}
	return openPasswordWithKey(key, sess.SealedPassword)
}

func (s *Service) revealLoginKey() ([]byte, error) {
	raw, ok, err := s.st.SettingRaw(loginSecretKey)
	if err != nil {
		return nil, err
	}
	if !ok || strings.TrimSpace(raw) == "" {
		return nil, ErrLoginSealKeyMissing
	}
	k, derr := base64.StdEncoding.DecodeString(strings.TrimSpace(raw))
	if derr != nil || len(k) != 32 {
		return nil, ErrLoginSealKeyMismatch
	}
	return k, nil
}

func openPasswordWithKey(key []byte, sealed string) (string, error) {
	raw, err := base64.StdEncoding.DecodeString(sealed)
	if err != nil {
		return "", ErrLoginSealKeyMismatch
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return "", ErrLoginSealKeyMismatch
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return "", ErrLoginSealKeyMismatch
	}
	if len(raw) < gcm.NonceSize() {
		return "", ErrLoginSealKeyMismatch
	}
	plain, err := gcm.Open(nil, raw[:gcm.NonceSize()], raw[gcm.NonceSize():], nil)
	if err != nil {
		return "", ErrLoginSealKeyMismatch
	}
	return string(plain), nil
}

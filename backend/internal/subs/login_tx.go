package subs

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/timeflysoon/Open-Box/backend/internal/store"
)

type savedLoginSession struct {
	sess    *loginSession
	changed bool
}

type sessionWrite struct {
	sess *loginSession
}

func sessionWriteFromResolved(r *resolved) *sessionWrite {
	if r == nil || r.loginSess == nil || r.loginID == "" {
		return nil
	}
	if r.loginChanged || r.loginPending {
		return &sessionWrite{sess: r.loginSess}
	}
	return nil
}

// saveLoginSessionInTx 在订阅写入的同一个 SQLite 事务里落盘登录凭据。
// 新会话(登录后还没保存)直接写入;已有会话按传入字段更新,空字段沿用已存的旧值,
// 这样重登只改凭据时不会把密码密文/API 地址丢掉。内容没变时不重复写库。
// sealPassword:本次保存的订阅是否开启了定期更新;只有开启时才把 pending 的明文密码
// 加密成密码密文落盘(对齐 526,不在登录时无条件保存密码)。
func (s *Service) saveLoginSessionInTx(ctx context.Context, tx *store.Tx, sess *loginSession, sealPassword bool) (*savedLoginSession, error) {
	if sess == nil || !validLoginID(sess.ID) {
		return nil, fmt.Errorf("登录会话 id 无效")
	}
	key := loginKeyPrefix + sess.ID
	raw, ok, err := tx.SettingRaw(key)
	if err != nil {
		return nil, fmt.Errorf("读取登录凭据失败: %w", err)
	}
	out := *sess
	if ok && raw != "" {
		var old loginSession
		if err := json.Unmarshal([]byte(raw), &old); err != nil {
			return nil, fmt.Errorf("读取登录凭据失败: %w", err)
		}
		if old.ID != "" && old.ID != out.ID {
			return nil, fmt.Errorf("登录凭据 id 不一致")
		}
		if out.URL == "" {
			out.URL = old.URL
		}
		if out.APIURL == "" {
			out.APIURL = old.APIURL
		}
		if out.UserAgent == "" {
			out.UserAgent = old.UserAgent
		}
		if out.Username == "" {
			out.Username = old.Username
		}
		if out.Authorization == "" {
			out.Authorization = old.Authorization
		}
		if out.SealedPassword == "" {
			out.SealedPassword = old.SealedPassword
			out.PasswordLength = old.PasswordLength
		}
	}
	if out.Password != "" {
		if sealPassword {
			key, kerr := s.loginKeyTx(tx)
			if kerr != nil {
				return nil, fmt.Errorf("保存登录密码失败:%w", kerr)
			}
			sealed, serr := sealPasswordWithKey(key, out.Password)
			if serr != nil {
				return nil, fmt.Errorf("保存登录密码失败:%w", serr)
			}
			out.SealedPassword = sealed
			out.PasswordLength = utf8.RuneCountInString(out.Password)
		}
		out.Password = ""
	}
	if out.Authorization == "" {
		return nil, fmt.Errorf("登录凭据缺少授权信息")
	}
	b, err := json.Marshal(&out)
	if err != nil {
		return nil, fmt.Errorf("序列化登录凭据失败: %w", err)
	}
	next := string(b)
	changed := !ok || raw != next
	if changed {
		if err := tx.PutSettingRaw(key, next); err != nil {
			return nil, fmt.Errorf("保存登录凭据失败: %w", err)
		}
	}
	return &savedLoginSession{sess: &out, changed: changed}, nil
}

func (s *Service) hasSavedLoginPasswordInTx(tx *store.Tx, loginID string) (bool, error) {
	if !validLoginID(loginID) {
		return false, nil
	}
	raw, ok, err := tx.SettingRaw(loginKeyPrefix + loginID)
	if err != nil {
		return false, fmt.Errorf("读取登录凭据失败: %w", err)
	}
	if !ok || raw == "" {
		return false, nil
	}
	var sess loginSession
	if err := json.Unmarshal([]byte(raw), &sess); err != nil {
		return false, nil
	}
	return sess.SealedPassword != "", nil
}

func (s *Service) applySavedLoginSession(saved *savedLoginSession) {
	if saved == nil || saved.sess == nil {
		return
	}
	s.installSessionInMemory(saved.sess, false)
}

// finishReadResolved 处理只读路径(预览/测速等)里由自动重登产生的会话变化:
// pending 会话只更新内存;已保存的会话单独开一个事务原子更新,失败则明确报错。
func (s *Service) finishReadResolved(ctx context.Context, r *resolved) error {
	if r == nil || r.loginSess == nil || !r.loginChanged {
		return nil
	}
	if r.loginPending {
		s.installSessionInMemory(r.loginSess, true)
		return nil
	}
	starter, ok := s.st.(interface{ BeginTx() (*store.Tx, error) })
	if !ok {
		raw, err := json.Marshal(r.loginSess)
		if err != nil {
			return fmt.Errorf("保存登录凭据失败: %w", err)
		}
		if err := s.st.PutSettingRaw(loginKeyPrefix+r.loginSess.ID, string(raw)); err != nil {
			return fmt.Errorf("保存登录凭据失败: %w", err)
		}
		s.installSessionInMemory(r.loginSess, false)
		return nil
	}
	tx, err := starter.BeginTx()
	if err != nil {
		return fmt.Errorf("开启登录凭据事务失败: %w", err)
	}
	saved, err := s.saveLoginSessionInTx(ctx, tx, r.loginSess, false)
	if err != nil {
		_ = tx.Rollback()
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	s.applySavedLoginSession(saved)
	return nil
}

// updateLoginSessionProxyInTx 在订阅写入事务里同步登录会话的 proxyOutbound；
// 会话还没落盘（pending）或已不存在时什么都不做。
func (s *Service) updateLoginSessionProxyInTx(tx *store.Tx, loginID, proxy string) (*savedLoginSession, error) {
	if !validLoginID(loginID) {
		return nil, nil
	}
	key := loginKeyPrefix + loginID
	raw, ok, err := tx.SettingRaw(key)
	if err != nil {
		return nil, fmt.Errorf("读取登录凭据失败: %w", err)
	}
	if !ok || raw == "" {
		return nil, nil
	}
	var sess loginSession
	if err := json.Unmarshal([]byte(raw), &sess); err != nil {
		return nil, fmt.Errorf("读取登录凭据失败: %w", err)
	}
	proxy = strings.TrimSpace(proxy)
	if strings.TrimSpace(sess.ProxyOutbound) == proxy {
		return nil, nil
	}
	sess.ProxyOutbound = proxy
	b, err := json.Marshal(&sess)
	if err != nil {
		return nil, fmt.Errorf("保存登录凭据失败: %w", err)
	}
	if err := tx.PutSettingRaw(key, string(b)); err != nil {
		return nil, fmt.Errorf("保存登录凭据失败: %w", err)
	}
	return &savedLoginSession{sess: &sess, changed: true}, nil
}

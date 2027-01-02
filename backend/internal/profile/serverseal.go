package profile

import (
	"context"
	"errors"
	"strings"

	"github.com/timeflysoon/Open-Box/backend/internal/secretseal"
	"github.com/timeflysoon/Open-Box/backend/internal/shareservers"
)

const (
	serverSealFileName = ".server-secret-seal"
	serverAADPrefix    = "openbox-server:"
)

// ServerSecret 是共享服务器明文凭据的查看结果(reveal 接口)。
type ServerSecret struct {
	ID        string
	Name      string
	Password  string
	Obfs      string
	ShareLink string
}

func serverAAD(id, field string) string {
	return serverAADPrefix + strings.TrimSpace(id) + ":" + field
}

// loadProfileInto 读取存储并解封 servers 里的本机密文凭据(明文旧档案原样保留)。
func (s *Service) loadProfileInto(dst *map[string]any) error {
	if _, err := s.st.Load(storeName, dst); err != nil {
		return err
	}
	return s.unsealServersInPlace(*dst)
}

// updateProfileStorage 在存储锁里读改写:开始前解封,成功返回前封存后再交给存储层落库。
func (s *Service) updateProfileStorage(dst *map[string]any, fn func() error) error {
	return s.st.Update(storeName, dst, func() error {
		if err := s.unsealServersInPlace(*dst); err != nil {
			return err
		}
		if err := fn(); err != nil {
			return err
		}
		StripExcludedFields(*dst)
		sealed := Clone(*dst).(map[string]any)
		if err := s.sealServersInPlace(sealed); err != nil {
			return err
		}
		*dst = sealed
		return nil
	})
}

// updateIfChangedStore 是 store.Store / store.Tx 的可选能力:fn 报告无变化时不落库、不通知。
type updateIfChangedStore interface {
	UpdateIfChanged(name string, v any, fn func() (changed bool, err error)) (bool, error)
}

// updateProfileStorageIfChanged 与 updateProfileStorage 同义,但 fn 返回 false 时不写库也不触发 OnChange。
// 写回默认出口 / 组改名这类「可能没有变化」的路径必须用它:否则原样写回 profile 会触发在线热更新,
// 热更新又写回默认出口,形成磁盘写入放大与热更新死循环(还会把在线切换的选择重置)。
func (s *Service) updateProfileStorageIfChanged(dst *map[string]any, fn func() (changed bool, err error)) (bool, error) {
	if u, ok := s.st.(updateIfChangedStore); ok {
		return u.UpdateIfChanged(storeName, dst, func() (bool, error) {
			if err := s.unsealServersInPlace(*dst); err != nil {
				return false, err
			}
			changed, err := fn()
			if err != nil || !changed {
				return false, err
			}
			StripExcludedFields(*dst)
			sealed := Clone(*dst).(map[string]any)
			if err := s.sealServersInPlace(sealed); err != nil {
				return false, err
			}
			*dst = sealed
			return true, nil
		})
	}
	// 旧 fake / 自定义存储没有 UpdateIfChanged:保留原写入行为,只把 changed 带回给调用方。
	var out bool
	err := s.updateProfileStorage(dst, func() error {
		changed, err := fn()
		if err != nil {
			return err
		}
		out = changed
		if changed {
			StripExcludedFields(*dst)
		}
		return nil
	})
	return out, err
}

func (s *Service) sealServersInPlace(p map[string]any) error {
	list, ok := p["servers"].([]any)
	if !ok {
		return nil
	}
	for _, e := range list {
		m, ok := e.(map[string]any)
		if !ok {
			continue
		}
		id, _ := m["id"].(string)
		if err := s.sealServerField(m, "password", "passwordSealed", serverAAD(id, "password")); err != nil {
			return err
		}
		if err := s.sealServerField(m, "obfs", "obfsSealed", serverAAD(id, "obfs")); err != nil {
			return err
		}
	}
	return nil
}

func (s *Service) sealServerField(m map[string]any, plainKey, sealedKey, aad string) error {
	v, has := m[plainKey]
	if !has {
		return nil
	}
	plain, _ := v.(string)
	delete(m, plainKey)
	if plain == "" {
		delete(m, sealedKey)
		return nil
	}
	if s.serverSealer == nil {
		return secretseal.ErrKeyMissing
	}
	sealed, err := s.serverSealer.Seal(plain, aad)
	if err != nil {
		return err
	}
	m[sealedKey] = sealed
	return nil
}

// unsealServersInPlace 尽力解封:某台服务器封存密钥缺失/不匹配时保留 sealed 字段,
// 让档案读取/脱敏接口照常工作(reveal 用严格版本报错)。
func (s *Service) unsealServersInPlace(p map[string]any) error {
	list, ok := p["servers"].([]any)
	if !ok {
		return nil
	}
	for _, e := range list {
		m, ok := e.(map[string]any)
		if !ok {
			continue
		}
		id, _ := m["id"].(string)
		_ = s.unsealServerField(m, "password", "passwordSealed", serverAAD(id, "password"))
		_ = s.unsealServerField(m, "obfs", "obfsSealed", serverAAD(id, "obfs"))
	}
	return nil
}

// unsealServersStrict 解封失败时返回原始错误(secretseal.ErrKeyMissing / ErrKeyMismatch)。
func (s *Service) unsealServersStrict(p map[string]any) error {
	list, ok := p["servers"].([]any)
	if !ok {
		return nil
	}
	for _, e := range list {
		m, ok := e.(map[string]any)
		if !ok {
			continue
		}
		id, _ := m["id"].(string)
		if err := s.unsealServerField(m, "password", "passwordSealed", serverAAD(id, "password")); err != nil {
			return err
		}
		if err := s.unsealServerField(m, "obfs", "obfsSealed", serverAAD(id, "obfs")); err != nil {
			return err
		}
	}
	return nil
}

func (s *Service) unsealServerField(m map[string]any, plainKey, sealedKey, aad string) error {
	v, has := m[sealedKey]
	if !has {
		return nil
	}
	cipherText, _ := v.(string)
	if cipherText == "" {
		delete(m, sealedKey)
		return nil
	}
	if s.serverSealer == nil {
		return secretseal.ErrKeyMissing
	}
	plain, err := s.serverSealer.Open(cipherText, aad)
	if err != nil {
		return err
	}
	m[plainKey] = plain
	delete(m, sealedKey)
	return nil
}

// RevealServer 返回一台共享服务器的明文字段与分享链接(供 Web 管理员 reveal 接口使用)。
func (s *Service) RevealServer(ctx context.Context, id string) (ServerSecret, error) {
	_ = ctx
	stored := map[string]any{}
	if _, err := s.st.Load(storeName, &stored); err != nil {
		return ServerSecret{}, err
	}
	if err := s.unsealServersStrict(stored); err != nil {
		return ServerSecret{}, err
	}
	eff := effective(stored)
	list, _ := eff["servers"].([]any)
	for _, e := range list {
		m, ok := e.(map[string]any)
		if !ok {
			continue
		}
		got, _ := m["id"].(string)
		if got != id {
			continue
		}
		password, _ := m["password"].(string)
		obfs, _ := m["obfs"].(string)
		name, _ := m["name"].(string)
		return ServerSecret{
			ID: got, Name: name, Password: password, Obfs: obfs, ShareLink: shareservers.BuildShareLink(m),
		}, nil
	}
	return ServerSecret{}, ErrServerNotFound
}

// MaskedProfile 返回用于 HTTP 响应的档案副本:共享服务器密码与本机封存字段脱敏。
func MaskedProfile(p map[string]any) map[string]any {
	out := Clone(p).(map[string]any)
	list, ok := out["servers"].([]any)
	if !ok {
		return out
	}
	masked := make([]any, 0, len(list))
	for _, e := range list {
		m, ok := e.(map[string]any)
		if !ok {
			masked = append(masked, e)
			continue
		}
		masked = append(masked, maskedServer(m))
	}
	out["servers"] = masked
	return out
}

func maskedServer(m map[string]any) map[string]any {
	out := make(map[string]any, len(m)+3)
	for k, v := range m {
		switch k {
		case "password", "obfs", "passwordSealed", "obfsSealed":
			continue
		}
		out[k] = v
	}
	if pw, _ := m["password"].(string); pw != "" {
		out["hasPassword"] = true
		out["passwordMask"] = maskSecret(pw)
	} else if sealed, _ := m["passwordSealed"].(string); sealed != "" {
		out["hasPassword"] = true
		out["passwordMask"] = "****"
	}
	if ob, _ := m["obfs"].(string); ob != "" {
		out["hasObfs"] = true
		out["obfsMask"] = maskSecret(ob)
	} else if sealed, _ := m["obfsSealed"].(string); sealed != "" {
		out["hasObfs"] = true
		out["obfsMask"] = "****"
	}
	return out
}

func maskSecret(s string) string {
	r := []rune(s)
	if len(r) <= 4 {
		return "****"
	}
	keep := 1
	if len(r) >= 9 {
		keep = 2
	}
	if len(r) <= keep*2 {
		return "****"
	}
	return string(r[:keep]) + "****" + string(r[len(r)-keep:])
}

// IsServerSecretNotFound 报告是否是找不到服务器。
func IsServerSecretNotFound(err error) bool { return errors.Is(err, ErrServerNotFound) }

// ServerSealErrorCode 把本机封存错误翻成上游错误码;ok=false 表示不是封存类错误。
func ServerSealErrorCode(err error) (code, message string, ok bool) {
	switch {
	case errors.Is(err, secretseal.ErrKeyMissing):
		return "SEAL_KEY_MISSING", "本机凭据封存密钥缺失，无法解密查看原密码，请重新设置服务器密码", true
	case errors.Is(err, secretseal.ErrKeyMismatch), errors.Is(err, secretseal.ErrInvalidKeyLength):
		return "SEAL_KEY_MISMATCH", "本机凭据封存密钥不匹配，无法解密查看原密码，请重新设置服务器密码", true
	}
	return "", "", false
}

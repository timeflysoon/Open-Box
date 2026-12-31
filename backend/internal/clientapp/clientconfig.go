package clientapp

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
)

// 本地分流(客户端配置)的同步状态:同步开关、配对码、nonce、最后同步时刻。
// 本文件只管「状态」:读、开关、更换配对码。配置怎么用配对码封起来、App 按 token 取配置,
// 前端没有规定,见 STATUS.md「client-config/file」条目,这里不涉及。对齐上游 v0.1.402 配对码长度与字母表(维护者授权参考上游)。
//
// 配对码属于凭据:只回给已登录的面板,不写日志,响应带 no-store。

const (
	// pairCodeAlphabet 对齐上游 v0.1.402:A-Z 与 0-9 共 36 个字符。
	pairCodeAlphabet = "ABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789"
	pairCodeLen      = 4  // 上游 cS:4 个字符
	nonceBytes       = 12 // 上游 nP:12 字节 → 24 位十六进制
	maxRotateTries   = 16 // 换码时最多重抽几次,保证新旧不同(随机源坏了才会用尽)

	// configEnabledKey 是本地分流同步开关的存储键,与上游同一个 key、同一套语义:
	// 单独一行裸字符串,只有明确写了 "0" 才算关,**没设过 = 开着**(上游 v0.1.462 起如此,
	// v0.1.509 的二进制里仍是这个键)。不带 openbox/ 前缀进导出的那套约定,它自己带前缀、不进导出。
	configEnabledKey = "openbox/client-config-enabled"
	configEnabledOn  = "1"
	configEnabledOff = "0"
)

// configState 只放配对码这一套凭据;同步开关见 configEnabledKey(单独一行)。
// 老版本把 enabled 写在 clientConfig 里,现在不再读也不再写:结构体里没有这个字段,
// 下一次落盘时旧的 "enabled" 就自然消失了。
type configState struct {
	PairCode   string `json:"pairCode"`
	Nonce      string `json:"nonce"`
	LastSyncAt int64  `json:"lastSyncAt,omitempty"` // 毫秒;从没同步过是 0
}

// ClientConfigEnabled 读同步开关。没设过 = 开着(对齐上游:老设备照旧能同步,
// 只有用户在面板上明确点过电源图标才关)。读库失败照实报错,不猜。
func (s *Service) ClientConfigEnabled() (bool, error) {
	v, ok, err := s.Store.SettingRaw(configEnabledKey)
	if err != nil {
		return false, fmt.Errorf("读取本地分流同步开关失败: %w", err)
	}
	return !ok || v != configEnabledOff, nil
}

// Issue 是 GET /api/openbox/client-config 的响应,字段与前端 OpenboxClientConfigIssue 一一对应。
//
// 只有这 8 个键:v0.1.509 实机(192.168.2.5)回的就是这一组,反汇编
// handleClientConfigGet 也只写 enabled / pairCode / nonce / lastSyncAt / routerId /
// routerName / lanAddresses / panelPort。v0.1.462 那版还会回 token / key / device
// (码里带凭据),509 改成配对码那套以后不再从这条接口给凭据 —— token 是配对成功时才发的。
type Issue struct {
	Enabled      bool         `json:"enabled"`
	PairCode     string       `json:"pairCode"`
	Nonce        string       `json:"nonce"`
	LastSyncAt   int64        `json:"lastSyncAt"`
	RouterID     string       `json:"routerId"`
	RouterName   string       `json:"routerName"`
	LanAddresses []string     `json:"lanAddresses"`
	PanelPort    int          `json:"panelPort"`
	Devices      []DeviceView `json:"devices"`
}

// Device 是界面上要看的设备信息(不带 token 和密钥)。
type Device = DeviceView

// DeviceView 是已配对客户端在接口里的外形(v0.1.527 起含自定义名与来源)。
type DeviceView struct {
	ID           string `json:"id"`
	Name         string `json:"name"`
	CustomName   bool   `json:"customName"`
	Origin       string `json:"origin"`
	Via          string `json:"via"`
	ClientID     string `json:"clientId,omitempty"`
	ReportedName string `json:"reportedName,omitempty"`
	DeviceModel  string `json:"deviceModel,omitempty"`
	Platform     string `json:"platform,omitempty"`
	AppVersion   string `json:"appVersion,omitempty"`
	CreatedAt    int64  `json:"createdAt"`
	LastSyncAt   int64  `json:"lastSyncAt"`
	LastSyncFrom string `json:"lastSyncFrom"`
}

// ClientConfig 返回当前状态。第一次读时生成配对码和 nonce 并保存。
// 同步开关默认开着(对齐上游:没设过 = 开着),要关得用户自己点电源图标。
func (s *Service) ClientConfig(ctx context.Context) (Issue, error) {
	return s.configChange(ctx, nil)
}

// SetClientConfigEnabled 打开或关闭同步开关,返回新值。不动配对码和最后同步时刻。
// 先把状态读齐(读不到档案就报错、什么都不写,和读配对码一样),再写开关那一行。
func (s *Service) SetClientConfigEnabled(ctx context.Context, enabled bool) (bool, error) {
	if _, err := s.configChange(ctx, nil); err != nil {
		return false, err
	}
	v := configEnabledOff
	if enabled {
		v = configEnabledOn
	}
	if err := s.Store.PutSettingRaw(configEnabledKey, v); err != nil {
		return false, fmt.Errorf("保存本地分流同步开关失败: %w", err)
	}
	return enabled, nil
}

// RotateClientConfig 更换配对码和 nonce(之前导入的设备、导出的文件随之失效),
// 最后同步时刻清零(那是旧配对的记录),开关保持原样。返回换完的整份。
// 换码与清除已配对设备在同一次 Store.Update 里完成:写库失败时两者一起回滚。
func (s *Service) RotateClientConfig(ctx context.Context) (Issue, error) {
	info, err := s.Info(ctx)
	if err != nil {
		return Issue{}, err
	}
	var st state
	err = s.Store.Update(stateFile, &st, func() error {
		if st.Config == nil {
			st.Config = &configState{}
		}
		if _, err := s.normalizeConfig(st.Config); err != nil {
			return err
		}
		old := st.Config.PairCode
		code := old
		for i := 0; i < maxRotateTries && code == old; i++ {
			if code, err = newPairCode(s.Rand); err != nil {
				return err
			}
		}
		if code == old {
			return errors.New("没能抽出和旧配对码不同的新码")
		}
		n, err := newNonce(s.Rand)
		if err != nil {
			return err
		}
		st.Config.PairCode, st.Config.Nonce, st.Config.LastSyncAt = code, n, 0
		clearDevices(&st)
		return nil
	})
	if err != nil {
		return Issue{}, fmt.Errorf("读写客户端配置状态失败: %w", err)
	}
	return s.issueFor(info, st)
}

// normalizeConfig 补齐缺的 / 坏的配对码和 nonce,返回是否有改动。
func (s *Service) normalizeConfig(c *configState) (bool, error) {
	changed := false
	if !validPairCode(c.PairCode) {
		code, err := newPairCode(s.Rand)
		if err != nil {
			return false, err
		}
		c.PairCode, changed = code, true
	}
	if !validNonce(c.Nonce) {
		n, err := newNonce(s.Rand)
		if err != nil {
			return false, err
		}
		c.Nonce, changed = n, true
	}
	return changed, nil
}

// issueFor 把存储里的状态拼成对外 Issue(开关单独一行,读失败照实报错)。
func (s *Service) issueFor(info Info, st state) (Issue, error) {
	enabled, err := s.ClientConfigEnabled()
	if err != nil {
		return Issue{}, err
	}
	c := st.Config
	devices, err := s.localDeviceViews(&st)
	if err != nil {
		return Issue{}, err
	}
	return Issue{
		Enabled: enabled, PairCode: c.PairCode, Nonce: c.Nonce, LastSyncAt: c.LastSyncAt,
		RouterID: info.RouterID, RouterName: info.RouterName, LanAddresses: info.LanAddresses, PanelPort: info.PanelPort,
		Devices: devices,
	}, nil
}

// configChange 先把路由器标识等不会变的部分读出来(读不到就什么都不改),再在一次 store.Update 里
// 补齐缺的 / 坏的配对码和 nonce,然后应用 mutate。mutate 为 nil 就是只读(必要时补齐)。
func (s *Service) configChange(ctx context.Context, mutate func(*configState) error) (Issue, error) {
	info, err := s.Info(ctx)
	if err != nil {
		return Issue{}, err
	}
	var st state
	err = s.Store.Update(stateFile, &st, func() error {
		if st.Config == nil {
			st.Config = &configState{}
		}
		changed, err := s.normalizeConfig(st.Config)
		if err != nil {
			return err
		}
		if mutate != nil {
			before := *st.Config
			if err := mutate(st.Config); err != nil {
				return err
			}
			if *st.Config != before {
				changed = true
			}
		}
		if !changed {
			return errNoChange
		}
		return nil
	})
	if err != nil && !errors.Is(err, errNoChange) {
		return Issue{}, fmt.Errorf("读写客户端配置状态失败: %w", err)
	}
	return s.issueFor(info, st)
}

// Issued 是面板「本地分流」卡片要的整份。509 起这条接口只给配对码那套,不再带 token / 密钥 /
// 设备(凭据只在配对成功时发给那台 App),所以它就是 ClientConfig,保留名字是为了调用点读起来顺。
func (s *Service) Issued(ctx context.Context) (Issue, error) {
	return s.ClientConfig(ctx)
}

func validPairCode(s string) bool {
	if len(s) != pairCodeLen {
		return false
	}
	for _, c := range s {
		ok := false
		for _, a := range pairCodeAlphabet {
			if c == a {
				ok = true
				break
			}
		}
		if !ok {
			return false
		}
	}
	return true
}

func validNonce(s string) bool {
	if len(s) != nonceBytes*2 {
		return false
	}
	for _, c := range s {
		if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f') {
			return false
		}
	}
	return true
}

func newPairCode(r io.Reader) (string, error) {
	if r == nil {
		r = rand.Reader
	}
	// 拒绝采样,字母表 36 个字符不能用取模偏差。
	out := make([]byte, 0, pairCodeLen)
	for len(out) < pairCodeLen {
		var b [1]byte
		if _, err := io.ReadFull(r, b[:]); err != nil {
			return "", fmt.Errorf("生成随机数失败: %w", err)
		}
		if int(b[0]) >= 252 { // 252 = 7*36,丢掉尾巴保持均匀
			continue
		}
		out = append(out, pairCodeAlphabet[int(b[0])%len(pairCodeAlphabet)])
	}
	return string(out), nil
}

func newNonce(r io.Reader) (string, error) {
	if r == nil {
		r = rand.Reader
	}
	b := make([]byte, nonceBytes)
	if _, err := io.ReadFull(r, b); err != nil {
		return "", fmt.Errorf("生成随机数失败: %w", err)
	}
	return hex.EncodeToString(b), nil
}

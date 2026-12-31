package clientapp

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/hmac"
	"crypto/pbkdf2"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"sync"
	"time"
)

// App 在线配对与按 token 拉配置:对齐上游 v0.1.402
// GET/POST /client/v1/:routerId/pair、GET /client/v1/:routerId/config/:token。
// 面板导出仍用配对码封包;App 配对成功后用设备随机 key 的 {v,iv,data} 拉配置。

const (
	tokenHexLen = 48 // 24 字节
	maxDevices  = 50
	pairFailMax = 10
	pairFailWin = 10 * time.Minute
)

// 设备凭据(库里存 token 哈希与密钥;token 明文另存一份给「统一的那一个码」用,
// 对齐上游 v0.1.462 的 unifiedCredential —— 面板要能随时把同一个码再显示出来)。
type device struct {
	ID           string `json:"id"`
	Name         string `json:"name"`
	CustomName   bool   `json:"customName,omitempty"`
	Origin       string `json:"origin,omitempty"`
	Via          string `json:"via,omitempty"`
	ClientID     string `json:"clientId,omitempty"`
	ReportedName string `json:"reportedName,omitempty"`
	DeviceModel  string `json:"deviceModel,omitempty"`
	Platform     string `json:"platform,omitempty"`
	AppVersion   string `json:"appVersion,omitempty"`
	Token        string `json:"token,omitempty"`
	TokenHash    string `json:"tokenHash"`
	Key          string `json:"key"` // base64url,32 字节
	CreatedAt    int64  `json:"createdAt"`
	LastSyncAt   int64  `json:"lastSyncAt,omitempty"`
	LastSyncFrom string `json:"lastSyncFrom,omitempty"`
}

// DeviceMeta 是 App 配对时上报的设备信息（530 面板用来显示设备名称和平台）。
// 老版本 App 不带这些字段，全部为零值。
type DeviceMeta struct {
	ClientID     string
	ReportedName string
	DeviceModel  string
	Platform     string
	AppVersion   string
}

func trimMeta(s string, max int) string {
	s = strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f {
			return -1
		}
		return r
	}, s)
	s = strings.TrimSpace(s)
	if rs := []rune(s); len(rs) > max {
		s = string(rs[:max])
	}
	return s
}

func (m DeviceMeta) normalized() DeviceMeta {
	return DeviceMeta{
		ClientID:     trimMeta(m.ClientID, 128),
		ReportedName: trimMeta(m.ReportedName, 64),
		DeviceModel:  trimMeta(m.DeviceModel, 80),
		Platform:     trimMeta(m.Platform, 32),
		AppVersion:   trimMeta(m.AppVersion, 32),
	}
}

// TokenBundle 是上游 Pp 的外形:AES-256-GCM,iv/data 为标准 base64。
type TokenBundle struct {
	V    int    `json:"v"`
	IV   string `json:"iv"`
	Data string `json:"data"`
}

var (
	ErrPairUnpaired  = errors.New("unpaired")
	ErrPairDisabled  = errors.New("disabled")
	ErrPairExpired   = errors.New("expired")
	ErrPairBadCode   = errors.New("bad_code")
	ErrPairLocked    = errors.New("locked")
	ErrTokenNotFound = errors.New("not found")
)

// PairLockedError 带重试秒数。
type PairLockedError struct{ After time.Duration }

func (e *PairLockedError) Error() string { return "locked" }

// PairBadCodeError 带剩余次数。
type PairBadCodeError struct{ Remaining int }

func (e *PairBadCodeError) Error() string { return "bad_code" }

type pairLimiter struct {
	mu    sync.Mutex
	fails []int64 // unix ms
}

func (p *pairLimiter) locked(now time.Time) time.Duration {
	p.mu.Lock()
	defer p.mu.Unlock()
	cut := now.Add(-pairFailWin).UnixMilli()
	kept := p.fails[:0]
	for _, t := range p.fails {
		if t >= cut {
			kept = append(kept, t)
		}
	}
	p.fails = kept
	if len(p.fails) < pairFailMax {
		return 0
	}
	return time.UnixMilli(p.fails[0]).Add(pairFailWin).Sub(now)
}

func (p *pairLimiter) fail(now time.Time) int {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.fails = append(p.fails, now.UnixMilli())
	cut := now.Add(-pairFailWin).UnixMilli()
	kept := p.fails[:0]
	for _, t := range p.fails {
		if t >= cut {
			kept = append(kept, t)
		}
	}
	p.fails = kept
	rem := pairFailMax - len(p.fails)
	if rem < 0 {
		rem = 0
	}
	return rem
}

func (p *pairLimiter) reset() {
	p.mu.Lock()
	p.fails = nil
	p.mu.Unlock()
}

// PairGet:GET pair → {nonce}。routerId 不对 404 unpaired;开关关 403 disabled。
func (s *Service) PairGet(ctx context.Context, routerID string) (nonce string, err error) {
	is, err := s.ClientConfig(ctx)
	if err != nil {
		return "", err
	}
	if routerID != is.RouterID {
		return "", ErrPairUnpaired
	}
	if !is.Enabled {
		return "", ErrPairDisabled
	}
	return is.Nonce, nil
}

// PairPost:POST pair {nonce,proof} → {sealed}(内含 token+key)。
func (s *Service) PairPost(ctx context.Context, routerID string, nonce, proof string) (sealed string, err error) {
	return s.PairPostWithMeta(ctx, routerID, nonce, proof, DeviceMeta{})
}

// PairPostWithMeta 是 530 的配对：除 nonce/proof 外还收 App 上报的设备信息。
func (s *Service) PairPostWithMeta(ctx context.Context, routerID string, nonce, proof string, meta DeviceMeta) (sealed string, err error) {
	meta = meta.normalized()
	now := s.now()
	if s.pairLimit == nil {
		s.pairLimit = &pairLimiter{}
	}
	if d := s.pairLimit.locked(now); d > 0 {
		return "", &PairLockedError{After: d}
	}
	is, err := s.ClientConfig(ctx)
	if err != nil {
		return "", err
	}
	if routerID != is.RouterID {
		return "", ErrPairUnpaired
	}
	if !is.Enabled {
		return "", ErrPairDisabled
	}
	if nonce != is.Nonce || !validNonce(nonce) {
		return "", ErrPairExpired
	}
	key, err := pairDeriveKey(is.PairCode, is.RouterID, is.Nonce)
	if err != nil {
		return "", err
	}
	want := pairProof(key, is.Nonce)
	got := []byte(proof)
	if len(got) != len(want) || subtle.ConstantTimeCompare(got, want) != 1 {
		rem := s.pairLimit.fail(now)
		return "", &PairBadCodeError{Remaining: rem}
	}
	s.pairLimit.reset()

	tok, err := randomToken(s.Rand)
	if err != nil {
		return "", err
	}
	devKey, err := randomDeviceKey(s.Rand)
	if err != nil {
		return "", err
	}
	id, err := randomDeviceID(s.Rand)
	if err != nil {
		return "", err
	}
	dev := device{
		ID: id, Name: "", Origin: "new", Via: "pair",
		ClientID: meta.ClientID, ReportedName: meta.ReportedName, DeviceModel: meta.DeviceModel,
		Platform: meta.Platform, AppVersion: meta.AppVersion,
		Token: tok, TokenHash: sha256Hex(tok), Key: devKey,
		CreatedAt: now.UnixMilli(),
	}
	var st state
	err = s.Store.Update(stateFile, &st, func() error {
		list := append([]*device{}, st.Devices...)
		list = append(list, &dev)
		if len(list) > maxDevices {
			list = list[len(list)-maxDevices:]
		}
		st.Devices = list
		return nil
	})
	if err != nil {
		return "", fmt.Errorf("保存设备失败: %w", err)
	}
	plain, _ := json.Marshal(map[string]string{"token": tok, "key": devKey})
	env, err := sealBytes(key, plain, s.Rand)
	if err != nil {
		return "", err
	}
	return env, nil
}

// authDevice 认设备:路由器 ID 不对、token 格式不对、库里没有这个 token,一律 ErrPairUnpaired(404 unpaired,App 据此提示重新配对);
// 认出设备之后同步开关关着才回 ErrPairDisabled(403 disabled)——只有拿着有效 token 的才看得到这个状态,
// 对齐上游 v0.1.402 的设备校验(先认设备、再看开关)。config/:token 和它下面的子资源共用这一处。
func (s *Service) authDevice(ctx context.Context, routerID, token string) (Issue, *device, error) {
	is, err := s.ClientConfig(ctx)
	if err != nil {
		return Issue{}, nil, err
	}
	if routerID != is.RouterID || !validToken(token) {
		return Issue{}, nil, ErrPairUnpaired
	}
	hash := sha256Hex(token)
	var st state
	if _, err := s.Store.Load(stateFile, &st); err != nil {
		return Issue{}, nil, err
	}
	var dev *device
	for _, d := range st.Devices {
		if d != nil && subtle.ConstantTimeCompare([]byte(d.TokenHash), []byte(hash)) == 1 {
			c := *d
			dev = &c
		}
	}
	if dev == nil {
		return Issue{}, nil, ErrPairUnpaired
	}
	if !is.Enabled {
		return Issue{}, nil, ErrPairDisabled
	}
	return is, dev, nil
}

// ConfigByToken:GET config/:token → TokenBundle。
func (s *Service) ConfigByToken(ctx context.Context, routerID, token, ip string) (TokenBundle, error) {
	is, dev, err := s.authDevice(ctx, routerID, token)
	if err != nil {
		return TokenBundle{}, err
	}
	_ = is
	hash := sha256Hex(token)
	var st state
	b, err := s.clientBundle(ctx, "", false)
	if err != nil {
		return TokenBundle{}, err
	}
	plain, err := marshalClientBundle(b)
	if err != nil {
		return TokenBundle{}, fmt.Errorf("编码配置失败: %w", err)
	}
	now := s.now().UnixMilli()
	bundle, err := sealToken(dev.Key, plain, s.Rand)
	if err != nil {
		return TokenBundle{}, err
	}
	if err := s.Store.Update(stateFile, &st, func() error {
		for _, d := range st.Devices {
			if d != nil && d.TokenHash == hash {
				d.LastSyncAt = now
				d.LastSyncFrom = ip
			}
		}
		if st.Config != nil {
			st.Config.LastSyncAt = now
		}
		return nil
	}); err != nil {
		return TokenBundle{}, fmt.Errorf("记录设备同步状态失败: %w", err)
	}
	return bundle, nil
}

// unifiedDevice 返回「统一的那一个码」用的凭据,对齐上游 v0.1.462 的 unifiedCredential:
// 库里存着原码(有 token 明文且哈希对得上)的那条优先、按最近同步时间取;只留这一条,
// 更早的版本只存了摘要、原码拿不回来的,换成新发的一套。
func (s *Service) unifiedDevice(ctx context.Context) (*device, error) {
	var st state
	if _, err := s.Store.Load(stateFile, &st); err != nil {
		return nil, fmt.Errorf("读取设备失败: %w", err)
	}
	var keep *device
	for _, d := range st.Devices {
		if d == nil || !validToken(d.Token) || sha256Hex(d.Token) != d.TokenHash {
			continue
		}
		if keep == nil || d.LastSyncAt > keep.LastSyncAt {
			c := *d
			keep = &c
		}
	}
	if keep != nil && len(st.Devices) == 1 {
		return keep, nil
	}
	if keep == nil {
		tok, err := randomToken(s.Rand)
		if err != nil {
			return nil, err
		}
		key, err := randomDeviceKey(s.Rand)
		if err != nil {
			return nil, err
		}
		id, err := randomDeviceID(s.Rand)
		if err != nil {
			return nil, err
		}
		keep = &device{ID: id, Name: "app", Token: tok, TokenHash: sha256Hex(tok), Key: key, CreatedAt: s.now().UnixMilli()}
	}
	if err := s.Store.Update(stateFile, &st, func() error {
		st.Devices = []*device{keep}
		return nil
	}); err != nil {
		return nil, fmt.Errorf("保存设备失败: %w", err)
	}
	return keep, nil
}

func pairDeriveKey(pairCode, routerID, nonce string) ([]byte, error) {
	salt := []byte(fmt.Sprintf("openbox-pair:%s:%s", routerID, nonce))
	return pbkdf2.Key(sha256.New, pairCode, salt, DefaultSealIter, sealKeyLen)
}

func pairProof(key []byte, nonce string) []byte {
	m := hmac.New(sha256.New, key)
	m.Write([]byte("openbox-pair-v1:" + nonce))
	// 上游: digest("base64url") 再 Buffer.from(string) 按 utf8 比较
	s := base64.RawURLEncoding.EncodeToString(m.Sum(nil))
	return []byte(s)
}

func sealBytes(key, plain []byte, rnd io.Reader) (string, error) {
	if rnd == nil {
		rnd = rand.Reader
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return "", err
	}
	g, err := cipher.NewGCM(block)
	if err != nil {
		return "", err
	}
	iv := make([]byte, g.NonceSize())
	if _, err := io.ReadFull(rnd, iv); err != nil {
		return "", err
	}
	ct := g.Seal(nil, iv, plain, nil)
	out := append(append([]byte{}, iv...), ct...)
	return base64.RawURLEncoding.EncodeToString(out), nil
}

func sealToken(keyB64 string, plain []byte, rnd io.Reader) (TokenBundle, error) {
	if rnd == nil {
		rnd = rand.Reader
	}
	key, err := base64.RawURLEncoding.DecodeString(keyB64)
	if err != nil || len(key) != 32 {
		return TokenBundle{}, errors.New("设备密钥损坏")
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return TokenBundle{}, err
	}
	g, err := cipher.NewGCM(block)
	if err != nil {
		return TokenBundle{}, err
	}
	iv := make([]byte, 12)
	if _, err := io.ReadFull(rnd, iv); err != nil {
		return TokenBundle{}, err
	}
	ct := g.Seal(nil, iv, plain, nil)
	return TokenBundle{
		V:    1,
		IV:   base64.StdEncoding.EncodeToString(iv),
		Data: base64.StdEncoding.EncodeToString(ct),
	}, nil
}

func sha256Hex(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}

func validToken(s string) bool {
	if len(s) != tokenHexLen {
		return false
	}
	for _, c := range s {
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f')) {
			return false
		}
	}
	return true
}

func randomToken(r io.Reader) (string, error) {
	if r == nil {
		r = rand.Reader
	}
	b := make([]byte, 24)
	if _, err := io.ReadFull(r, b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}

func randomDeviceKey(r io.Reader) (string, error) {
	if r == nil {
		r = rand.Reader
	}
	b := make([]byte, 32)
	if _, err := io.ReadFull(r, b); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}

func randomDeviceID(r io.Reader) (string, error) {
	if r == nil {
		r = rand.Reader
	}
	b := make([]byte, 6)
	if _, err := io.ReadFull(r, b); err != nil {
		return "", err
	}
	return "d" + hex.EncodeToString(b), nil
}

// localDeviceViews 把库里的已配对客户端转成接口外形。旧记录没有 origin 时按 legacy 处理。
func (s *Service) localDeviceViews(st *state) ([]DeviceView, error) {
	out := make([]DeviceView, 0, len(st.Devices))
	for _, d := range st.Devices {
		if d == nil || d.ID == "" {
			continue
		}
		out = append(out, toLocalDeviceView(d))
	}
	return out, nil
}

func toLocalDeviceView(d *device) DeviceView {
	name := d.Name
	if name == "app" && !d.CustomName {
		name = ""
	}
	origin := d.Origin
	if origin == "" {
		origin = "legacy"
	}
	return DeviceView{ID: d.ID, Name: name, CustomName: d.CustomName, Origin: origin, Via: d.Via,
		ClientID: d.ClientID, ReportedName: d.ReportedName, DeviceModel: d.DeviceModel,
		Platform: d.Platform, AppVersion: d.AppVersion,
		CreatedAt: d.CreatedAt, LastSyncAt: d.LastSyncAt, LastSyncFrom: d.LastSyncFrom}
}

// LocalDevices 列出本地分流(客户端)的已配对设备。
func (s *Service) LocalDevices(ctx context.Context) ([]DeviceView, error) {
	if _, err := s.ClientConfig(ctx); err != nil {
		return nil, err
	}
	var st state
	if _, err := s.Store.Load(stateFile, &st); err != nil {
		return nil, err
	}
	return s.localDeviceViews(&st)
}

var ErrDeviceNotFound = errors.New("device not found")

// RenameLocalDevice 设置或清除已配对客户端的显示名;name 为空表示恢复默认名。
func (s *Service) RenameLocalDevice(ctx context.Context, id, name string) (DeviceView, error) {
	var view DeviceView
	found := false
	err := s.updateState(func(st *state) error {
		for _, d := range st.Devices {
			if d != nil && d.ID == id {
				d.Name = name
				d.CustomName = name != ""
				if d.Origin == "" {
					d.Origin = "new"
				}
				view = toLocalDeviceView(d)
				found = true
				return nil
			}
		}
		return ErrDeviceNotFound
	})
	if err != nil {
		if errors.Is(err, ErrDeviceNotFound) {
			return DeviceView{}, ErrDeviceNotFound
		}
		return DeviceView{}, err
	}
	if !found {
		return DeviceView{}, ErrDeviceNotFound
	}
	return view, nil
}

// DeleteLocalDevice 删除一个已配对客户端。
func (s *Service) DeleteLocalDevice(ctx context.Context, id string) error {
	found := false
	err := s.updateState(func(st *state) error {
		for i, d := range st.Devices {
			if d != nil && d.ID == id {
				st.Devices = append(st.Devices[:i], st.Devices[i+1:]...)
				found = true
				return nil
			}
		}
		return ErrDeviceNotFound
	})
	if errors.Is(err, ErrDeviceNotFound) || !found {
		return ErrDeviceNotFound
	}
	return err
}

func (s *Service) updateState(fn func(*state) error) error {
	var st state
	return s.Store.Update(stateFile, &st, func() error { return fn(&st) })
}

// clearDevices 换配对码时清掉已配对设备(上游 rotate 时 Ip(t,[])).
func clearDevices(st *state) {
	st.Devices = nil
}

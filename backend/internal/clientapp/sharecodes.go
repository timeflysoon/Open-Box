package clientapp

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"sort"
	"unicode/utf8"

	"github.com/timeflysoon/Open-Box/backend/internal/shareservers"
)

// 共享网络服务器的 App 码:POST /api/openbox/client-app/share-codes(面板出码)、
// GET/POST /client/v1/:routerId/share/:serverId/pair(App 取节点配置)。
// 对齐上游 v0.1.511:
//   - 每台服务器一份配对码(4 位 A-Z0-9)和代数 gen(16 位小写随机十六进制),存于配对状态;
//   - POST share-codes 返回 {pairCode, gen, sealed},sealed = base64url(iv12 || AES-256-GCM(链接原文) || tag16),
//     密钥 = PBKDF2-HMAC-SHA256(配对码, "openbox-share:<routerId>:<sid>", 200000, 32);
//   - 公开 pair 接口按服务器档案现拼节点链接(buildShareLink),GET 返回 nonce=gen,
//     POST 校验 proof 后返回同样方式封起来的 {"gen":..,"link":..}。
// 旧版 /client/v1/share 取回接口在 511 已不存在。

const (
	// MaxShareLinkLen 是单条节点分享链接的字符数上限。
	MaxShareLinkLen = 4096
	maxShareIDLen   = 64
	ShareFormat     = "open-box-share"
	ShareVersion    = 1
	genLen          = 16
)

type shareState struct {
	PairCode       string `json:"pairCode"`
	Gen            string `json:"gen"`
	ConnectionHash string `json:"connectionHash,omitempty"`
	At             int64  `json:"at,omitempty"`
}

// ShareSeal 是 POST share-codes 响应里每台服务器的一项。
type ShareSeal struct {
	PairCode string `json:"pairCode"`
	Gen      string `json:"gen"`
	Sealed   string `json:"sealed"`
}

// ShareResult 保留类型供接口兼容;511 已无公开 GET /client/v1/share 路由。
type ShareResult struct {
	Format     string `json:"format"`
	V          int    `json:"v"`
	RouterID   string `json:"routerId"`
	SID        string `json:"sid"`
	Gen        string `json:"gen"`
	ExportedAt int64  `json:"exportedAt"`
}

// validShareID 与档案里服务器 id 的规则一致。
func validShareID(id string) bool {
	if id == "" || len(id) > maxShareIDLen {
		return false
	}
	for i := 0; i < len(id); i++ {
		c := id[i]
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '_' || c == '-') {
			return false
		}
	}
	return true
}

func validGen(g string) bool {
	if len(g) != genLen {
		return false
	}
	for _, c := range g {
		if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f') {
			return false
		}
	}
	return true
}

func randomShareGen(r io.Reader) (string, error) {
	if r == nil {
		r = rand.Reader
	}
	b := make([]byte, genLen/2)
	if _, err := io.ReadFull(r, b); err != nil {
		return "", fmt.Errorf("生成随机数失败: %w", err)
	}
	return hex.EncodeToString(b), nil
}

// profileServers 读档案里现有服务器 id → 服务器对象。读不到档案就报错。
func (s *Service) profileServers(ctx context.Context) (map[string]map[string]any, error) {
	prof, err := s.Profile(ctx)
	if err != nil {
		return nil, fmt.Errorf("读取档案失败: %w", err)
	}
	out := map[string]map[string]any{}
	list, _ := prof["servers"].([]any)
	for _, it := range list {
		m, ok := it.(map[string]any)
		if !ok || m == nil {
			continue
		}
		if id, _ := m["id"].(string); id != "" {
			out[id] = m
		}
	}
	return out, nil
}

func (s *Service) profileServerIDs(ctx context.Context) (map[string]bool, error) {
	servers, err := s.profileServers(ctx)
	if err != nil {
		return nil, err
	}
	ids := make(map[string]bool, len(servers))
	for id := range servers {
		ids[id] = true
	}
	return ids, nil
}

// serverSharesToClient 530: servers[].shareToClient 只有明确为 false 才不共享给客户端(老档案默认共享)。
func serverSharesToClient(m map[string]any) bool {
	if v, ok := m["shareToClient"].(bool); ok && !v {
		return false
	}
	return true
}

// profileServerForPairing 511 shareServerForPairing:只认 enabled 为真且拼得出节点链接的服务器。
func profileServerForPairing(servers map[string]map[string]any, id string) map[string]any {
	m := servers[id]
	if m == nil {
		return nil
	}
	enabled, _ := m["enabled"].(bool)
	if !enabled || !serverSharesToClient(m) {
		return nil
	}
	if shareservers.BuildShareLink(m) == "" {
		return nil
	}
	return m
}

func (s *Service) sealShareLink(pairCode, routerID, sid, link string) (string, error) {
	key, err := shareDeriveKey(pairCode, routerID, sid)
	if err != nil {
		return "", err
	}
	return sealBytes(key, []byte(link), s.Rand)
}

// ShareCodesByServerIDs 是 v0.1.517 起面板用的出码方式:只交服务器 id,由后端在内存里
// 用已解封的档案凭据现拼分享链接,明文密码不再下发到浏览器。找不到 / 拼不出链接的跳过。
func (s *Service) ShareCodesByServerIDs(ctx context.Context, ids []string) (map[string]ShareSeal, error) {
	servers, err := s.profileServers(ctx)
	if err != nil {
		return nil, err
	}
	links := make(map[string]string, len(ids))
	for _, id := range ids {
		m := servers[id]
		if m == nil || !serverSharesToClient(m) {
			continue
		}
		if link := shareservers.BuildShareLink(m); link != "" {
			links[id] = link
		}
	}
	return s.ShareCodes(ctx, links)
}

// ShareCodes 处理 POST share-codes:links 是服务器 id → 它的节点分享链接。
// 档案里没有的服务器、id 不合格的、链接为空或超过 4096 字符(或不是合法文本)的,回包里没有,也不建状态。
// 每台服务器首次出码时生成配对码和代数;服务器连接信息变了会换新代数(配对码不变)。
func (s *Service) ShareCodes(ctx context.Context, links map[string]string) (map[string]ShareSeal, error) {
	routerID, err := s.RouterID(ctx)
	if err != nil {
		return nil, err
	}
	servers, err := s.profileServers(ctx)
	if err != nil {
		return nil, err
	}
	ids := make([]string, 0, len(links))
	for id, link := range links {
		if validShareID(id) && servers[id] != nil && serverSharesToClient(servers[id]) && link != "" && utf8.ValidString(link) && utf8.RuneCountInString(link) <= MaxShareLinkLen {
			ids = append(ids, id)
		}
	}
	sort.Strings(ids)

	s.shareMu.Lock()
	defer s.shareMu.Unlock()
	var snap state
	if _, err := s.Store.Load(stateFile, &snap); err != nil {
		return nil, fmt.Errorf("读取客户端配置状态失败: %w", err)
	}
	type prep struct {
		sid, pair, gen, hash, sealed string
		at                           int64
	}
	preps := make([]prep, 0, len(ids))
	for _, id := range ids {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		cur := snap.Shares[id]
		hash := shareservers.ConnectionHash(servers[id])
		now := s.now().UnixMilli()
		p := prep{sid: id, hash: hash, at: now}
		if cur != nil && validPairCode(cur.PairCode) && validGen(cur.Gen) {
			p.pair = cur.PairCode
			if cur.ConnectionHash == hash {
				p.gen, p.at = cur.Gen, cur.At
			} else {
				g, err := randomShareGen(s.Rand)
				if err != nil {
					return nil, err
				}
				p.gen = g
			}
		} else {
			code, err := newPairCode(s.Rand)
			if err != nil {
				return nil, err
			}
			g, err := randomShareGen(s.Rand)
			if err != nil {
				return nil, err
			}
			p.pair, p.gen = code, g
		}
		sealed, err := s.sealShareLink(p.pair, routerID, id, links[id])
		if err != nil {
			return nil, fmt.Errorf("封包失败: %w", err)
		}
		p.sealed = sealed
		preps = append(preps, p)
	}

	var st state
	err = s.Store.Update(stateFile, &st, func() error {
		changed := false
		if st.Shares == nil && len(preps) > 0 {
			st.Shares = map[string]*shareState{}
		}
		for _, p := range preps {
			cur := st.Shares[p.sid]
			if cur != nil && cur.PairCode == p.pair && cur.Gen == p.gen && cur.ConnectionHash == p.hash {
				continue
			}
			st.Shares[p.sid] = &shareState{PairCode: p.pair, Gen: p.gen, ConnectionHash: p.hash, At: p.at}
			changed = true
		}
		for id := range st.Shares {
			if servers[id] == nil {
				delete(st.Shares, id)
				changed = true
			}
		}
		if !changed {
			return errNoChange
		}
		return nil
	})
	if err != nil && !errors.Is(err, errNoChange) {
		return nil, fmt.Errorf("保存共享服务器的配对码失败: %w", err)
	}
	out := make(map[string]ShareSeal, len(preps))
	for _, p := range preps {
		out[p.sid] = ShareSeal{PairCode: p.pair, Gen: p.gen, Sealed: p.sealed}
	}
	return out, nil
}

// ensureSharePairing 取(必要时生成 / 随连接变化轮换)某台共享服务器的配对码和代数。
func (s *Service) ensureSharePairing(ctx context.Context, sid string, server map[string]any) (code, gen string, err error) {
	s.shareMu.Lock()
	defer s.shareMu.Unlock()
	hash := shareservers.ConnectionHash(server)
	now := s.now().UnixMilli()
	var st state
	err = s.Store.Update(stateFile, &st, func() error {
		cur := st.Shares[sid]
		if cur != nil && validPairCode(cur.PairCode) && validGen(cur.Gen) {
			code = cur.PairCode
			if cur.ConnectionHash == hash {
				gen = cur.Gen
				return errNoChange
			}
			g, err := randomShareGen(s.Rand)
			if err != nil {
				return err
			}
			gen = g
		} else {
			c, err := newPairCode(s.Rand)
			if err != nil {
				return err
			}
			g, err := randomShareGen(s.Rand)
			if err != nil {
				return err
			}
			code, gen = c, g
		}
		if st.Shares == nil {
			st.Shares = map[string]*shareState{}
		}
		st.Shares[sid] = &shareState{PairCode: code, Gen: gen, ConnectionHash: hash, At: now}
		return nil
	})
	if err != nil && !errors.Is(err, errNoChange) {
		return "", "", fmt.Errorf("保存共享服务器的配对码失败: %w", err)
	}
	return code, gen, nil
}

// Share 不再有公开路由(511 已移除),保留方法满足接口;直接按找不到处理。
func (s *Service) Share(ctx context.Context, sid, gen, ip string) (ShareResult, error) {
	return ShareResult{}, ErrSyncNotFound
}

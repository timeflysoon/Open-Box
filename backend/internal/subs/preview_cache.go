package subs

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"strings"
	"sync"
	"time"

	"github.com/timeflysoon/Open-Box/backend/internal/sub"
)

// 预览快照缓存对齐上游 v0.1.512:
//   - 预览 / 登录成功且没有 warning 时，把原始解析结果与来源/登录元数据按 token 存 15 分钟；
//   - 预览、创建、更新带 previewToken 且来源、直连/代理出口、启用前缀时的名称与改名规则
//     全部一致时直接复用快照，不再拉一次订阅（一次性订阅链接只消耗一次）；
//   - 创建 / 更新成功提交后消费 token；token 失效、过期或指纹不匹配时静默回退正常拉取。
const (
	previewSnapshotTTL = 15 * time.Minute
	previewSnapshotMax = 16
)

type previewSnapshot struct {
	token       string
	fingerprint string
	expires     time.Time
	inserted    time.Time
	resolved    *resolved
	result      *sub.Result
	usage       *sub.Usage
}

type previewSnapshotCache struct {
	mu    sync.Mutex
	items map[string]*previewSnapshot
}

func newPreviewSnapshotCache() *previewSnapshotCache {
	return &previewSnapshotCache{items: map[string]*previewSnapshot{}}
}

// newUUID 生成小写带连字符的 UUID v4，预览 token 与登录会话 id 都用这个格式。
func newUUID() string {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	b[6] = (b[6] & 0x0f) | 0x40
	b[8] = (b[8] & 0x3f) | 0x80
	h := hex.EncodeToString(b)
	return h[0:8] + "-" + h[8:12] + "-" + h[12:16] + "-" + h[16:20] + "-" + h[20:32]
}

func (c *previewSnapshotCache) cleanupLocked(now time.Time) {
	for token, it := range c.items {
		if now.After(it.expires) {
			delete(c.items, token)
		}
	}
}

func (c *previewSnapshotCache) put(now time.Time, fingerprint string, r *resolved, res *sub.Result, usage *sub.Usage) string {
	if fingerprint == "" || r == nil || res == nil {
		return ""
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.cleanupLocked(now)
	if len(c.items) >= previewSnapshotMax {
		var oldestToken string
		var oldest time.Time
		for token, it := range c.items {
			if oldestToken == "" || it.inserted.Before(oldest) || (it.inserted.Equal(oldest) && token < oldestToken) {
				oldestToken, oldest = token, it.inserted
			}
		}
		if oldestToken != "" {
			delete(c.items, oldestToken)
		}
	}
	token := newUUID()
	c.items[token] = &previewSnapshot{
		token:       token,
		fingerprint: fingerprint,
		expires:     now.Add(previewSnapshotTTL),
		inserted:    now,
		resolved:    cloneResolved(r),
		result:      cloneSubResult(res),
		usage:       cloneUsage(usage),
	}
	return token
}

func (c *previewSnapshotCache) peek(now time.Time, token, fingerprint string) *previewSnapshot {
	token = strings.TrimSpace(token)
	if token == "" || fingerprint == "" {
		return nil
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.cleanupLocked(now)
	it := c.items[token]
	if it == nil {
		return nil
	}
	if it.fingerprint != fingerprint {
		return nil
	}
	return &previewSnapshot{
		token:       it.token,
		fingerprint: it.fingerprint,
		expires:     it.expires,
		inserted:    it.inserted,
		resolved:    cloneResolved(it.resolved),
		result:      cloneSubResult(it.result),
		usage:       cloneUsage(it.usage),
	}
}

func (c *previewSnapshotCache) delete(token string) {
	token = strings.TrimSpace(token)
	if token == "" {
		return
	}
	c.mu.Lock()
	delete(c.items, token)
	c.mu.Unlock()
}

func (c *previewSnapshotCache) len() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.items)
}

func (s *Service) previewSnapshots() *previewSnapshotCache {
	s.cacheMu.Lock()
	defer s.cacheMu.Unlock()
	if s.previewCache == nil {
		s.previewCache = newPreviewSnapshotCache()
	}
	return s.previewCache
}

func (s *Service) cachePreviewSnapshot(fingerprint string, r *resolved, res *sub.Result, usage *sub.Usage) string {
	if r == nil || r.warning != "" {
		return ""
	}
	return s.previewSnapshots().put(s.now(), fingerprint, r, res, usage)
}

func (s *Service) peekPreviewSnapshot(fingerprint, token string) *previewSnapshot {
	if fingerprint == "" || strings.TrimSpace(token) == "" {
		return nil
	}
	return s.previewSnapshots().peek(s.now(), token, fingerprint)
}

func (s *Service) deletePreviewSnapshot(token string) {
	if strings.TrimSpace(token) == "" {
		return
	}
	s.previewSnapshots().delete(token)
}

// ---- 指纹 ----

type previewFingerprintDoc struct {
	Mode               string         `json:"mode"`
	URLs               []string       `json:"urls,omitempty"`
	URLEntries         []URLEntry     `json:"urlEntries,omitempty"`
	Content            string         `json:"content,omitempty"`
	LoginID            string         `json:"loginId,omitempty"`
	HasLogin           bool           `json:"hasLogin,omitempty"`
	UserAgent          string         `json:"ua,omitempty"`
	DirectSubscription bool           `json:"directSub"`
	DirectWebsite      bool           `json:"directWebsite"`
	ProxyOutbound      string         `json:"proxyOutbound,omitempty"`
	Source             string         `json:"source,omitempty"`
	PrefixName         string         `json:"prefixName"`
	Rename             map[string]any `json:"renameOptions,omitempty"`
}

func previewRenameValue(rename map[string]any) map[string]any {
	if rename == nil {
		return nil
	}
	out := make(map[string]any, len(rename))
	for k, v := range rename {
		if k == "prefix" {
			continue
		}
		out[k] = v
	}
	return out
}

func canonicalPreviewURLs(src Source) ([]URLEntry, []string) {
	var raw []URLEntry
	if len(src.URLEntries) > 0 {
		raw = src.URLEntries
	} else {
		for _, u := range append([]string{src.URL}, src.URLs...) {
			raw = append(raw, URLEntry{URL: u, Enabled: true})
		}
	}
	seen := map[string]bool{}
	entries := make([]URLEntry, 0, len(raw))
	urls := make([]string, 0, len(raw))
	for _, e := range raw {
		u := strings.TrimSpace(e.URL)
		if u == "" || seen[u] {
			continue
		}
		seen[u] = true
		entries = append(entries, URLEntry{URL: u, Enabled: e.Enabled})
		if e.Enabled {
			urls = append(urls, u)
		}
	}
	return entries, urls
}

func isLoginOnlySource(src Source) bool {
	return strings.TrimSpace(src.LoginID) != "" &&
		strings.TrimSpace(src.URL) == "" &&
		len(src.URLs) == 0 &&
		len(src.URLEntries) == 0 &&
		strings.TrimSpace(src.Content) == ""
}

// previewFingerprint 对应上游 previewSnapshotFingerprint:来源与直连/代理设置 + 启用前缀时的名称
// + renameOptions（不含 prefix）。任何一项变化都让旧 token 失效，回退正常拉取。
func (s *Service) previewFingerprint(ctx context.Context, src Source, name string, rename map[string]any) string {
	_ = ctx
	st := settingsFromSource(src)
	doc := previewFingerprintDoc{
		DirectSubscription: st.directSubscription,
		DirectWebsite:      st.directWebsite,
		ProxyOutbound:      strings.TrimSpace(st.proxyOutbound),
		PrefixName:         "",
		Rename:             previewRenameValue(rename),
	}
	if parseRenameOpts(rename).usePrefix {
		doc.PrefixName = strings.TrimSpace(name)
	}
	if isLoginOnlySource(src) {
		id := strings.TrimSpace(src.LoginID)
		doc.Mode = "login"
		doc.LoginID = id
		doc.HasLogin = true
		// 登录会话被换掉（同一 id 的站点/UA 变化）也要让旧快照失效；读内存/库里的会话即可，不联网。
		if sess, _, err := s.sessionEntry(id); err == nil && sess != nil {
			doc.Source = sess.URL + "\x00" + sess.UserAgent
		}
	} else if content := strings.TrimSpace(src.Content); content != "" {
		doc.Mode = "paste"
		doc.Content = content
		doc.LoginID = strings.TrimSpace(src.LoginID)
		doc.HasLogin = doc.LoginID != ""
		doc.UserAgent = strings.TrimSpace(src.UserAgent)
	} else {
		entries, urls := canonicalPreviewURLs(src)
		doc.Mode = "url"
		doc.URLEntries = entries
		doc.URLs = urls
		doc.LoginID = strings.TrimSpace(src.LoginID)
		doc.HasLogin = doc.LoginID != ""
		doc.UserAgent = strings.TrimSpace(src.UserAgent)
	}
	b, err := json.Marshal(doc)
	if err != nil {
		return ""
	}
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

func loginFingerprintSource(loginID string, st proxySettings) Source {
	dw, ds, dn := st.directWebsite, st.directSubscription, st.directNodes
	return Source{
		LoginID:            loginID,
		DirectWebsite:      &dw,
		DirectSubscription: &ds,
		DirectNodes:        &dn,
		ProxyOutbound:      st.proxyOutbound,
	}
}

func (s *Service) previewFingerprintForLogin(ctx context.Context, loginID string, st proxySettings, name string, rename map[string]any) string {
	return s.previewFingerprint(ctx, loginFingerprintSource(loginID, st), name, rename)
}

// updateFingerprintSource 取更新请求的「有效来源」:显式来源优先，否则沿用记录里的来源；
// 直连/代理出口一律用本次合并后的 candSettings（实际拉取用的就是这一份）。
func updateFingerprintSource(rec *Record, in Input, st proxySettings) Source {
	dw, ds, dn := st.directWebsite, st.directSubscription, st.directNodes
	if in.Source != nil {
		src := *in.Source
		src.UserAgent = rec.UserAgent
		if in.UserAgent != nil {
			src.UserAgent = *in.UserAgent
		}
		if isLoginOnlySource(src) {
			return loginFingerprintSource(strings.TrimSpace(src.LoginID), st)
		}
		src.DirectWebsite = &dw
		src.DirectSubscription = &ds
		src.DirectNodes = &dn
		src.ProxyOutbound = st.proxyOutbound
		return src
	}
	if rec.loginIDOf() != "" && strings.TrimSpace(rec.Content) == "" {
		return loginFingerprintSource(rec.loginIDOf(), st)
	}
	src := Source{
		URLEntries:         rec.source().entries,
		Content:            rec.Content,
		UserAgent:          rec.UserAgent,
		DirectWebsite:      &dw,
		DirectSubscription: &ds,
		DirectNodes:        &dn,
		ProxyOutbound:      st.proxyOutbound,
	}
	if in.UserAgent != nil {
		src.UserAgent = *in.UserAgent
	}
	return src
}

// ---- 克隆 ----

func cloneInt64Ptr(v *int64) *int64 {
	if v == nil {
		return nil
	}
	c := *v
	return &c
}

func cloneAccount(a *Account) *Account {
	if a == nil {
		return nil
	}
	c := *a
	c.ResetAt = cloneInt64Ptr(a.ResetAt)
	c.ResetDays = cloneInt64Ptr(a.ResetDays)
	return &c
}

func cloneResolved(r *resolved) *resolved {
	if r == nil {
		return nil
	}
	c := *r
	c.urls = append([]string(nil), r.urls...)
	c.entries = append([]URLEntry(nil), r.entries...)
	c.account = cloneAccount(r.account)
	if r.rates != nil {
		c.rates = make(map[string]*int64, len(r.rates))
		for k, v := range r.rates {
			c.rates[k] = cloneInt64Ptr(v)
		}
	}
	c.usage = cloneUsage(r.usage)
	if r.loginSess != nil {
		sess := *r.loginSess
		c.loginSess = &sess
	}
	return &c
}

func cloneSubResult(res *sub.Result) *sub.Result {
	if res == nil {
		return nil
	}
	c := *res
	c.Nodes = append([]sub.Node(nil), res.Nodes...)
	c.Skipped = append([]sub.Skipped(nil), res.Skipped...)
	c.DNSHints = append([]string(nil), res.DNSHints...)
	return &c
}

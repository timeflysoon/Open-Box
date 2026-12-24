package subs

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/url"
	"strings"
)

const maxProxyOutboundLen = 128

// ProxySupport 是主程序接进来的订阅代理出口能力。
type ProxySupport struct {
	// Validate 检查 name 是否是启用中的用户节点组或节点；不存在时返回错误文案。
	Validate func(ctx context.Context, name string) error
	// Resolve 按 name 起一个临时本地 HTTP 代理，返回代理地址和清理函数。
	Resolve func(ctx context.Context, name string) (*url.URL, func(), error)
}

// SetProxySupport 接上代理出口校验与临时代理（启动装配时调用）。
func (s *Service) SetProxySupport(p ProxySupport) { s.proxy = &p }

type proxyCtxKey struct{}

// WithProxyURL 把显式代理地址放进 context，订阅拉取和登录请求据此走代理。
func WithProxyURL(ctx context.Context, u *url.URL) context.Context {
	if u == nil {
		return ctx
	}
	return context.WithValue(ctx, proxyCtxKey{}, u)
}

// ProxyURLFromContext 取出 context 里的显式代理地址；没有返回 nil。
func ProxyURLFromContext(ctx context.Context) *url.URL {
	if ctx == nil {
		return nil
	}
	u, _ := ctx.Value(proxyCtxKey{}).(*url.URL)
	return u
}

func isLoopbackHost(rawURL string) bool {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		return false
	}
	h := strings.Trim(strings.ToLower(u.Hostname()), "[]")
	if h == "localhost" {
		return true
	}
	if ip := net.ParseIP(h); ip != nil {
		return ip.IsLoopback()
	}
	return false
}

func clientWithProxy(base *http.Client, proxyURL *url.URL) *http.Client {
	if base == nil || proxyURL == nil {
		return base
	}
	c := *base
	if tr, ok := base.Transport.(*http.Transport); ok && tr != nil {
		nt := tr.Clone()
		nt.Proxy = http.ProxyURL(proxyURL)
		c.Transport = nt
		return &c
	}
	nt := http.DefaultTransport.(*http.Transport).Clone()
	nt.Proxy = http.ProxyURL(proxyURL)
	c.Transport = nt
	return &c
}

type proxySettings struct {
	directWebsite      bool
	directSubscription bool
	directNodes        bool
	proxyOutbound      string
}

func boolOn(v *bool) bool { return v == nil || *v }

func settingsFromSource(src Source) proxySettings {
	return proxySettings{
		directWebsite:      boolOn(src.DirectWebsite),
		directSubscription: boolOn(src.DirectSubscription),
		directNodes:        boolOn(src.DirectNodes),
		proxyOutbound:      strings.TrimSpace(src.ProxyOutbound),
	}
}

func settingsFromRecord(rec *Record) proxySettings {
	if rec == nil {
		return proxySettings{directWebsite: true, directSubscription: true, directNodes: true}
	}
	return proxySettings{
		directWebsite:      boolOn(rec.DirectWebsite),
		directSubscription: boolOn(rec.DirectSubscription),
		directNodes:        boolOn(rec.DirectNodes),
		proxyOutbound:      strings.TrimSpace(rec.ProxyOutbound),
	}
}

func (r *resolved) setSettings(st proxySettings) {
	if r == nil {
		return
	}
	r.directWebsite = st.directWebsite
	r.directSubscription = st.directSubscription
	r.directNodes = st.directNodes
	r.proxyOutbound = strings.TrimSpace(st.proxyOutbound)
}

func (r *resolved) settings() proxySettings {
	if r == nil {
		return proxySettings{directWebsite: true, directSubscription: true, directNodes: true}
	}
	return proxySettings{
		directWebsite:      r.directWebsite,
		directSubscription: r.directSubscription,
		directNodes:        r.directNodes,
		proxyOutbound:      strings.TrimSpace(r.proxyOutbound),
	}
}

func proxyNeeded(st proxySettings, hasWebsite, hasURL bool) bool {
	return (hasWebsite && !st.directWebsite) || (hasURL && !st.directSubscription)
}

func (s *Service) validateProxyName(ctx context.Context, name string, fetchStyle bool) error {
	name = strings.TrimSpace(name)
	if name == "" {
		return nil
	}
	if len([]rune(name)) > maxProxyOutboundLen {
		return bad("proxyOutbound length exceeds limit")
	}
	if s.proxy == nil || s.proxy.Validate == nil {
		return nil
	}
	if err := s.proxy.Validate(ctx, name); err != nil {
		_ = fetchStyle
		return bad("代理出口「%s」已不存在或已停用，请重新选择", name)
	}
	return nil
}

// validateProxyConfig 校验保存/预览/登录时的代理出口设置；返回应保存的 trim 后的出口名。
// 只有关闭直连且存在对应来源(官网/订阅链接)时才必填并校验出口存在;直连开着时允许保存任意
// 非空出口名(与上游 526 一致,真正用到时再报已不存在);粘贴来源没有官网/链接,忽略 proxyOutbound。
func (s *Service) validateProxyConfig(ctx context.Context, st proxySettings, hasWebsite, hasURL bool) (string, error) {
	name := strings.TrimSpace(st.proxyOutbound)
	if len([]rune(name)) > maxProxyOutboundLen {
		return "", bad("proxyOutbound length exceeds limit")
	}
	if !hasWebsite && !hasURL {
		return "", nil
	}
	if proxyNeeded(st, hasWebsite, hasURL) {
		if name == "" {
			return "", bad("关闭官网直连或订阅链接直连时必须选择代理出口")
		}
		if err := s.validateProxyName(ctx, name, true); err != nil {
			return "", err
		}
	}
	return name, nil
}

// openProxy 在需要经代理出口拉取时启动临时代理并返回带代理地址的 context。
// missingMsg 为空时按通用必填文案报错（用于预览/保存/登录）；刷新路径传具体提示。
func (s *Service) openProxy(ctx context.Context, st proxySettings, hasWebsite, hasURL bool, missingMsg string) (context.Context, func(), error) {
	if !proxyNeeded(st, hasWebsite, hasURL) {
		return ctx, func() {}, nil
	}
	name := strings.TrimSpace(st.proxyOutbound)
	if name == "" {
		if missingMsg != "" {
			return nil, nil, bad("%s", missingMsg)
		}
		return nil, nil, bad("关闭官网直连或订阅链接直连时必须选择代理出口")
	}
	if err := s.validateProxyName(ctx, name, true); err != nil {
		return nil, nil, err
	}
	if s.proxy == nil || s.proxy.Resolve == nil {
		return nil, nil, errors.New("代理出口服务未就绪")
	}
	u, cleanup, err := s.proxy.Resolve(ctx, name)
	if err != nil {
		return nil, nil, bad("%s", err.Error())
	}
	if cleanup == nil {
		cleanup = func() {}
	}
	return WithProxyURL(ctx, u), cleanup, nil
}

func fetchMissingProxyMessage(st proxySettings, hasWebsite bool) string {
	if hasWebsite && !st.directWebsite {
		return "已关闭官网直连，但未配置可用代理出口，请编辑订阅选择代理出口"
	}
	return "已关闭订阅链接直连，但未配置可用代理出口，请编辑订阅选择代理出口"
}

func sourceHasWebsite(src Source) bool { return strings.TrimSpace(src.LoginID) != "" }

func sourceHasURL(src Source) bool {
	if strings.TrimSpace(src.LoginID) != "" {
		return true
	}
	if strings.TrimSpace(src.Content) != "" {
		return false
	}
	if len(src.URLEntries) > 0 {
		for _, e := range src.URLEntries {
			if e.Enabled && strings.TrimSpace(e.URL) != "" {
				return true
			}
		}
		return false
	}
	if len(src.URLs) > 0 || strings.TrimSpace(src.URL) != "" {
		return true
	}
	return false
}

func recordHasWebsite(rec *Record) bool {
	if rec == nil {
		return false
	}
	return rec.loginIDOf() != "" || accountFromMap(rec.Account) != nil
}

func recordHasURL(rec *Record) bool {
	if rec == nil {
		return false
	}
	if strings.TrimSpace(rec.Content) != "" {
		return false
	}
	if len(rec.URLEntries) > 0 {
		for _, e := range rec.URLEntries {
			if e.Enabled && strings.TrimSpace(e.URL) != "" {
				return true
			}
		}
		return false
	}
	return len(rec.URLs) > 0 || strings.TrimSpace(rec.URL) != ""
}

func (s *Service) prepareSourceProxy(ctx context.Context, src Source) (context.Context, func(), string, error) {
	st := settingsFromSource(src)
	hasWebsite, hasURL := sourceHasWebsite(src), sourceHasURL(src)
	name, err := s.validateProxyConfig(ctx, st, hasWebsite, hasURL)
	if err != nil {
		return nil, nil, "", err
	}
	st.proxyOutbound = name
	ctx, cleanup, err := s.openProxy(ctx, st, hasWebsite, hasURL, "")
	if err != nil {
		return nil, nil, "", err
	}
	return ctx, cleanup, name, nil
}

// RenameOutboundReferences 在节点组改名后迁移订阅的 proxyOutbound 引用（对齐 512 remap）。
func (s *Service) RenameOutboundReferences(ctx context.Context, renames map[string]string) (bool, error) {
	if len(renames) == 0 {
		return false, nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	recs, nodes, err := s.loadAll()
	if err != nil {
		return false, err
	}
	changed := false
	for i := range recs {
		old := strings.TrimSpace(recs[i].ProxyOutbound)
		if old == "" {
			continue
		}
		if to, ok := renames[old]; ok && to != "" && to != old {
			recs[i].ProxyOutbound = to
			recs[i].UpdatedAt = s.now().UnixMilli()
			changed = true
		}
	}
	if !changed {
		return false, nil
	}
	if err := s.persist(recs, nodes); err != nil {
		return false, err
	}
	return true, nil
}

package clientbuild

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/netip"
	"os"
	"path/filepath"
	"strings"

	"github.com/timeflysoon/Open-Box/backend/internal/dnsdecide"
	"github.com/timeflysoon/Open-Box/backend/internal/geodata"
	"github.com/timeflysoon/Open-Box/backend/internal/policyentries"
	"github.com/timeflysoon/Open-Box/backend/internal/profile"
	"github.com/timeflysoon/Open-Box/backend/internal/routedecide"
	"github.com/timeflysoon/Open-Box/backend/internal/singbox"
	"github.com/timeflysoon/Open-Box/backend/internal/subs"
)

// ChainSubscriptionID 是链式代理那一条「订阅」的 id(和节点组里的写法一致)。
const ChainSubscriptionID = "chain-proxy"

// Policy 是核心 normalizeRouting 返回的一个站点集里本功能用得到的部分。
type Policy struct {
	ID            string   `json:"id"`
	Name          string   `json:"name"`
	Icon          string   `json:"icon"`
	Rulesets      []string `json:"rulesets"`
	RuleUrls      []string `json:"ruleUrls"`
	Domain        []string `json:"domain"`
	DomainSuffix  []string `json:"domainSuffix"`
	DomainKeyword []string `json:"domainKeyword"`
	IPCidr        []string `json:"ipCidr"`
}

// Routing 是核心 normalizeRouting 的返回里本功能用得到的部分。
type Routing struct {
	ActivePolicies []Policy `json:"activePolicies"`
	Fallback       Policy   `json:"fallback"`
	DisplayOrder   []string `json:"displayOrder"`
}

// Built 是「客户端那一份配置」及其附带信息,对应上游 buildClientConfig 的返回。
type Built struct {
	Config    map[string]any
	Flags     []Flag
	RuleSets  []string
	RuleFiles map[string]any
	DirectTag string
	Failover  any
	Source    map[string]any
	// View 是 App「策略 / 节点 / 订阅」页签要的展示信息(不含 server / background,那两项由调用方补)。
	View   map[string]any
	Kernel string
}

// Builder 组装客户端配置。字段都是依赖,测试里换假的。
type Builder struct {
	// Gen 是内核配置生成器(路由器那一份的入口);nil 时 Build 返回 ErrCoreUnavailable。
	Gen *singbox.Generator
	// Profiles 读完整档案;nil 时 Build 返回 ErrCoreUnavailable。
	Profiles func(ctx context.Context) (map[string]any, error)
	// Groups 取节点组;nil = 空。
	Groups func(ctx context.Context) ([]any, error)
	// Catalog 取订阅与节点池;nil = 空。
	Catalog func(ctx context.Context) ([]subs.Record, []subs.CatalogNode, error)
	// Selections 取内核此刻各 selector 的选择;nil = 按档案默认。
	Selections func(ctx context.Context) map[string]any
	// Normalize 调核心的 normalizeRouting(算站点集的名字、图标、规则集);nil = 不列策略。
	Normalize func(ctx context.Context, routing map[string]any) (Routing, error)
	// RuleLists 取规则集链接编出来的形状表;nil = 不传。
	RuleLists func(ctx context.Context) (map[string]singbox.ListShape, error)
	// Kernel 取正在运行的内核版本;nil = 空串。
	Kernel func(ctx context.Context) string
	// Geo 是随包规则库(526 布局,按需解到 <data>/geo-cache),RulesetDir 是用户规则集目录。
	Geo        *geodata.Store
	RulesetDir string
	// SingBox 是 sing-box 可执行文件路径(解码 .srs 规则集给路由判定用);空 = 从 PATH 找。
	SingBox string
	TmpDir  string
	// RouteSets 可选:测试替换规则集匹配器;nil 时用 SingBox 解码配置里的本地规则集。
	RouteSets func(cfg map[string]any) routedecide.Sets
}

// Build 生成客户端配置。对齐上游 buildClientBundle 里「算配置」的那一段。
func (b *Builder) Build(ctx context.Context) (*Built, error) {
	prof, err := b.Profiles(ctx)
	if err != nil {
		return nil, err
	}
	patch := Patch(prof)
	merged := mergeProfile(prof, patch)
	clientFakeIPRange := profile.EffectiveClientFakeIPRange(prof)
	// 511 的 source.profile 与 /api/openbox/profile 一样带 routing 的 5 个旧顶层字段
	// (custom / fallback* / policies);已有顶层值(官方老档案)原样保留,缺了才从 routing 补。
	if routing, ok := merged["routing"].(map[string]any); ok {
		for _, k := range []string{"custom", "fallbackDefault", "fallbackIcon", "fallbackName", "policies"} {
			if _, has := merged[k]; has {
				continue
			}
			if v, has := routing[k]; has {
				merged[k] = v
			}
		}
	}

	var lists map[string]singbox.ListShape
	if b.RuleLists != nil {
		lists, _ = b.RuleLists(ctx)
	}
	gb, err := b.Gen.BuildWith(ctx, &singbox.Override{ProfilePatch: patch, RuleLists: lists})
	if err != nil {
		return nil, err
	}

	var selections map[string]any
	if b.Selections != nil {
		selections = b.Selections(ctx)
	}
	if selections == nil {
		selections = map[string]any{}
	}

	var routing Routing
	if b.Normalize != nil {
		raw, _ := merged["routing"].(map[string]any)
		if raw != nil {
			routing, _ = b.Normalize(ctx, raw)
		}
	}

	upstreamRoutes := b.computeUpstreamRoutes(ctx, gb, routing, selections)

	flagSelectors := map[string]string{}
	for _, p := range routing.ActivePolicies {
		flagSelectors[FlipTag(p.ID, p.Name)] = p.Name
	}
	if routing.Fallback.Name != "" {
		flagSelectors[FlipFallbackTag] = routing.Fallback.Name
	}

	cfg, flags, ruleSets, err := Template(gb.Config, TemplateOptions{
		Selections:    selections,
		FlagState:     gb.FlipFlags,
		FlagSelectors: flagSelectors,
		// 档案里显式写了 false 才算关(没设过 = 开着),与上游一致
		KeepDirect:        isFalse(prof["clientSystemDns"]),
		ClientFakeIPRange: clientFakeIPRange,
	})
	if err != nil {
		return nil, err
	}
	applyUpstreamRoutes(cfg, upstreamRoutes, gb.Builtin.Direct, gb.Builtin.Block)

	outboundTags := map[string]bool{}
	if arr, ok := cfg["outbounds"].([]any); ok {
		for _, it := range arr {
			if m, ok := it.(map[string]any); ok {
				if tag, _ := m["tag"].(string); tag != "" {
					outboundTags[tag] = true
				}
			}
		}
	}

	var records []subs.Record
	var nodes []subs.CatalogNode
	if b.Catalog != nil {
		records, nodes, err = b.Catalog(ctx)
		if err != nil {
			return nil, err
		}
	}
	var groups []any
	if b.Groups != nil {
		groups, err = b.Groups(ctx)
		if err != nil {
			return nil, err
		}
	}

	view := map[string]any{
		"policies":      b.policies(routing, outboundTags),
		"groups":        viewGroups(groups, outboundTags, gb.Failover),
		"builtins":      builtins(groups, outboundTags),
		"subscriptions": viewSubscriptions(records, nodes, prof, outboundTags),
		// 图标原文由 clientapp 在打包时按 policies / groups / builtins 里用到的代码填充;
		// 这里先占位,避免 clientbuild 依赖图标素材。
		"icons": map[string]any{},
	}

	subFormat := make(map[string]string, len(records))
	for _, r := range records {
		subFormat[r.ID] = r.Format
	}
	srcNodes := withNodeSources(gb.Nodes, subFormat)
	srcSubs := make([]any, 0, len(records))
	for _, r := range records {
		m, err := toMap(r)
		if err != nil {
			return nil, err
		}
		srcSubs = append(srcSubs, m)
	}
	ruleListShapes := map[string]any{}
	for tag, s := range lists {
		ruleListShapes[tag] = map[string]any{"domain": s.Domain, "ip": s.IP}
	}
	source := map[string]any{
		"engineVersion":     EngineVersionFor(groups, merged),
		"clientFakeIpRange": clientFakeIPRange,
		"routerFakeIpRange": RouterFakeIPV4,
		"profile":           merged,
		"subscriptions":     srcSubs,
		"nodes":             srcNodes,
		"groups":            groups,
		"ruleLists":         ruleListShapes,
		"selections":        selections,
		"upstreamRoutes":    upstreamRoutes,
	}

	kernel := ""
	if b.Kernel != nil {
		kernel = b.Kernel(ctx)
	}

	ruleFiles := NodeDirectSources(gb.DirectHosts)
	// 511:客户端只下发域名直连表,IP 直连表为空(手机上按当前节点重算)
	ruleFiles[NodeDirectIPTag] = map[string]any{"version": 3, "rules": []any{}}
	return &Built{
		Config: cfg, Flags: flags, RuleSets: ruleSets,
		RuleFiles: ruleFiles,
		DirectTag: gb.Builtin.Direct, Failover: gb.Failover,
		Source: source, View: view, Kernel: kernel,
	}, nil
}

// FlipTag 是站点集的开关 tag:按站点集 id 取(改名、调序都不变),只拼十六进制。
// 对齐上游 flipFlagTag。
func FlipTag(id, name string) string {
	key := id
	if key == "" {
		key = name
	}
	sum := sha256.Sum256([]byte(key))
	return FlipTagPrefix + hex.EncodeToString(sum[:])[:12]
}

// policies 是 App「策略」页签的卡片:顺序同面板(displayOrder 里排过的在前,其余按命中顺序,兜底在其中)。
// 对齐上游 clientView 的 policies。
func (b *Builder) policies(r Routing, outboundTags map[string]bool) []any {
	iconOf := map[string]string{}
	known := []string{}
	for _, p := range r.ActivePolicies {
		iconOf[p.Name] = p.Icon
		if outboundTags[p.Name] {
			known = append(known, p.Name)
		}
	}
	fallback := r.Fallback.Name
	if fallback != "" {
		iconOf[fallback] = r.Fallback.Icon
		if outboundTags[fallback] {
			known = append(known, fallback)
		}
	}
	inKnown := map[string]bool{}
	for _, n := range known {
		inKnown[n] = true
	}
	picked := []string{}
	seen := map[string]bool{}
	for _, n := range r.DisplayOrder {
		if inKnown[n] && !seen[n] {
			picked = append(picked, n)
			seen[n] = true
		}
	}
	order := append([]string{}, picked...)
	for _, n := range known {
		if !seen[n] {
			order = append(order, n)
			seen[n] = true
		}
	}

	byName := map[string]Policy{}
	for _, p := range r.ActivePolicies {
		byName[p.Name] = p
	}
	out := make([]any, 0, len(order))
	for _, name := range order {
		var drill map[string]any
		if name == fallback {
			drill = map[string]any{"fallback": true}
		} else {
			p := byName[name]
			custom := []any{}
			for _, pair := range [][2]any{
				{"domain", p.Domain}, {"domain_suffix", p.DomainSuffix},
				{"domain_keyword", p.DomainKeyword}, {"ip_cidr", p.IPCidr},
			} {
				for _, v := range pair[1].([]string) {
					custom = append(custom, map[string]any{"type": pair[0], "content": v})
				}
			}
			drill = map[string]any{"fallback": false, "custom": custom, "rulesets": b.drillRulesets(p)}
		}
		out = append(out, map[string]any{"tag": name, "name": name, "icon": iconOf[name], "drill": drill})
	}
	return out
}

// drillRulesets 是「域名穿透」在 App 本地展开要用的规则集:每份带 tag、来源和本地实际有的分片。
func (b *Builder) drillRulesets(p Policy) []any {
	urlOfTag := map[string]string{}
	for _, u := range p.RuleUrls {
		urlOfTag[policyentries.ListTagForURL(u)] = u
	}
	out := []any{}
	for _, tag := range p.Rulesets {
		if tag == "" {
			continue
		}
		source := tag
		var candidates []string
		if strings.HasPrefix(tag, "list-") {
			if u, ok := urlOfTag[tag]; ok && u != "" {
				source = u
			}
			candidates = []string{tag, tag + "-ip"}
		} else if strings.HasPrefix(tag, "geosite-") || strings.HasPrefix(tag, "geoip-") {
			candidates = []string{tag}
		}
		parts := []any{}
		for _, c := range candidates {
			if b.hasRuleset(c) {
				parts = append(parts, c)
			}
		}
		out = append(out, map[string]any{"tag": tag, "source": source, "parts": parts})
	}
	return out
}

// hasRuleset 报告本地有没有这份 .srs(随包分类看 manifest.json,用户规则集看磁盘)。
func (b *Builder) hasRuleset(tag string) bool {
	if geodata.ValidTag(tag) {
		return b.Geo.Has(tag)
	}
	if b.RulesetDir == "" {
		return false
	}
	fi, err := os.Stat(filepath.Join(b.RulesetDir, tag+".srs"))
	return err == nil && fi.Mode().IsRegular()
}

// viewGroups 是「节点」页签的节点组(故障转移组带 lanes);只认这份配置里真有的出站。
func viewGroups(groups []any, outboundTags map[string]bool, failover any) []any {
	lanes := map[string]any{}
	if arr, ok := failover.([]any); ok {
		for _, it := range arr {
			if m, ok := it.(map[string]any); ok {
				if tag, _ := m["tag"].(string); tag != "" {
					lanes[tag] = m["lanes"]
				}
			}
		}
	}
	out := []any{}
	for _, it := range groups {
		g, ok := it.(map[string]any)
		if !ok {
			continue
		}
		name, _ := g["name"].(string)
		if kind, _ := g["kind"].(string); kind != "" {
			continue
		}
		if enabled, ok := g["enabled"].(bool); ok && !enabled {
			continue
		}
		if !outboundTags[name] {
			continue
		}
		item := map[string]any{"tag": name, "name": name, "icon": str(g["icon"]), "type": g["type"]}
		if g["type"] == "failover" {
			item["lanes"] = laneView(lanes[name])
		}
		out = append(out, item)
	}
	return out
}

func laneView(v any) []any {
	arr, ok := v.([]any)
	if !ok {
		return []any{}
	}
	out := make([]any, 0, len(arr))
	for _, it := range arr {
		m, ok := it.(map[string]any)
		if !ok {
			continue
		}
		out = append(out, map[string]any{
			"id": m["id"], "name": m["name"], "icon": m["icon"], "mode": m["mode"],
			"ref": m["ref"], "members": m["members"], "valid": m["valid"],
		})
	}
	return out
}

// builtins 是内置直连 / 拒绝各自挑的图标。
func builtins(groups []any, outboundTags map[string]bool) map[string]any {
	out := map[string]any{}
	for _, it := range groups {
		g, ok := it.(map[string]any)
		if !ok {
			continue
		}
		name, _ := g["name"].(string)
		if kind, _ := g["kind"].(string); kind == "" || !outboundTags[name] {
			continue
		}
		out[name] = str(g["icon"])
	}
	return out
}

// viewSubscriptions 是订阅和它进了配置的节点;链式代理单列一份。
func viewSubscriptions(records []subs.Record, nodes []subs.CatalogNode, profile map[string]any, outboundTags map[string]bool) []any {
	count := func(v int64) int64 {
		if v > 0 {
			return v
		}
		return 0
	}
	tagsOf := func(id string) []any {
		out := []any{}
		for _, n := range nodes {
			if n.SubscriptionID != id {
				continue
			}
			tag, _ := nodeTag(n)
			if tag != "" && outboundTags[tag] {
				out = append(out, tag)
			}
		}
		return out
	}
	out := make([]any, 0, len(records)+1)
	for _, r := range records {
		item := map[string]any{
			"id": r.ID, "name": r.Name, "enabled": r.Enabled,
			"nodes": tagsOf(r.ID), "upload": int64(0), "download": int64(0), "total": int64(0),
			"expire": int64(0), "updatedAt": count(r.UpdatedAt),
		}
		if r.Usage != nil {
			item["upload"] = count(deref(r.Usage.Upload))
			item["download"] = count(deref(r.Usage.Download))
			item["total"] = count(deref(r.Usage.Total))
			// 到期是秒,给毫秒;0 = 没有
			item["expire"] = count(deref(r.Usage.Expire)) * 1000
		}
		if len(r.AutoUpdate) > 0 {
			item["autoUpdate"] = r.AutoUpdate
		}
		out = append(out, item)
	}
	// 链式代理:节点在档案的 chainProxies 里,单列一条
	chained := []any{}
	if arr, ok := profile["chainProxies"].([]any); ok {
		for _, it := range arr {
			m, ok := it.(map[string]any)
			if !ok {
				continue
			}
			name, _ := m["name"].(string)
			if name != "" && outboundTags[name] {
				chained = append(chained, name)
			}
		}
	}
	if len(chained) > 0 {
		out = append(out, map[string]any{
			"id": ChainSubscriptionID, "name": "链式代理", "enabled": true, "nodes": chained,
			"upload": int64(0), "download": int64(0), "total": int64(0), "expire": int64(0), "updatedAt": int64(0),
		})
	}
	return out
}

// nodeTag 取节点在配置里的 tag(档案里节点的 tag 字段)。
func nodeTag(n subs.CatalogNode) (string, bool) {
	m, err := toMap(n.Node)
	if err != nil {
		return "", false
	}
	tag, _ := m["tag"].(string)
	return tag, tag != ""
}

// deref 取订阅流量字段的值(档案里是可空的,没设过是 nil)。
func deref(v *int64) int64 {
	if v == nil {
		return 0
	}
	return *v
}

// mergeProfile 把补丁浅合并到档案副本上(嵌套对象整份替换,与上游 {...profile, ...patch} 一致)。
func mergeProfile(prof, patch map[string]any) map[string]any {
	out := make(map[string]any, len(prof)+len(patch))
	for k, v := range prof {
		out[k] = v
	}
	for k, v := range patch {
		out[k] = v
	}
	return out
}

// isFalse 报告 v 是不是显式的布尔 false(没设过、类型不对都算不是)。
func isFalse(v any) bool {
	b, ok := v.(bool)
	return ok && !b
}

func toMap(v any) (map[string]any, error) {
	b, err := json.Marshal(v)
	if err != nil {
		return nil, err
	}
	var m map[string]any
	return m, json.Unmarshal(b, &m)
}

// withNodeSources 给节点补 source(订阅格式):511 source.nodes 里每个节点都带来源,
// clash → "clash"、sing-box → "singbox",分享链接订阅 → "sharelink";已有 source 的节点不动。
func withNodeSources(nodes []any, subFormat map[string]string) []any {
	out := make([]any, 0, len(nodes))
	for _, it := range nodes {
		m, ok := it.(map[string]any)
		if !ok {
			out = append(out, it)
			continue
		}
		if _, has := m["source"]; has {
			out = append(out, m)
			continue
		}
		cp := m
		if f := subFormat[str(m["subscriptionId"])]; f != "" {
			cp = make(map[string]any, len(m)+1)
			for k, v := range m {
				cp[k] = v
			}
			switch f {
			case "clash":
				cp["source"] = "clash"
			case "singbox", "sing-box":
				cp["source"] = "singbox"
			default:
				cp["source"] = "sharelink"
			}
		}
		out = append(out, cp)
	}
	return out
}

// EngineVersionFor 对齐 511 computeEngineVersion:基础 10;分组/档案用到较新特性时抬高:
// 动态组/故障转移页签带 excludeKeywords → 13;故障转移动态页签(无 excludeKeywords) → 12;
// 代理 DNS 上游用 DoT(type=tls) → 11;否则 10。
func EngineVersionFor(groups []any, profile map[string]any) int {
	hasExclude, hasDynamicLane := false, false
	for _, it := range groups {
		g, ok := it.(map[string]any)
		if !ok {
			continue
		}
		if enabled, ok := g["enabled"].(bool); ok && !enabled {
			continue
		}
		typ, _ := g["type"].(string)
		if typ == "failover" {
			lanes, _ := g["lanes"].([]any)
			for _, lit := range lanes {
				lane, ok := lit.(map[string]any)
				if !ok {
					continue
				}
				mode, _ := lane["mode"].(string)
				if mode != "dynamic" {
					continue
				}
				hasDynamicLane = true
				if nonEmptyList(lane["excludeKeywords"]) {
					hasExclude = true
				}
			}
			continue
		}
		mode, _ := g["mode"].(string)
		if mode == "dynamic" && nonEmptyList(g["excludeKeywords"]) {
			hasExclude = true
		}
	}
	if hasExclude {
		return 13
	}
	if hasDynamicLane {
		return 12
	}
	if dns, ok := profile["dns"].(map[string]any); ok {
		if servers, ok := dns["servers"].([]any); ok {
			for _, it := range servers {
				if m, ok := it.(map[string]any); ok {
					if typ, _ := m["type"].(string); typ == "tls" {
						return 11
					}
				}
			}
		}
	}
	return EngineVersion
}

func nonEmptyList(v any) bool {
	switch x := v.(type) {
	case []any:
		return len(x) > 0
	case []string:
		return len(x) > 0
	}
	return false
}

func isDNSProxyTag(tag string) bool {
	if tag == "dns-proxy" {
		return true
	}
	const p = "dns-proxy__alt"
	if !strings.HasPrefix(tag, p) || len(tag) == len(p) {
		return false
	}
	for _, c := range tag[len(p):] {
		if c < '0' || c > '9' {
			return false
		}
	}
	return true
}

func anyInt(v any) (int, bool) {
	switch n := v.(type) {
	case int:
		return n, true
	case int64:
		return int(n), true
	case float64:
		if n == float64(int(n)) {
			return int(n), true
		}
	}
	return 0, false
}

func (b *Builder) computeUpstreamRoutes(ctx context.Context, gb *singbox.Built, routing Routing, selections map[string]any) []any {
	out := []any{}
	if gb == nil || gb.Config == nil {
		return out
	}
	cfg := gb.Config
	dns, _ := cfg["dns"].(map[string]any)
	if dns == nil {
		return out
	}
	servers, _ := dns["servers"].([]any)
	if len(servers) == 0 {
		return out
	}
	view, err := routedecide.FromConfig(cfg)
	if err != nil {
		return out
	}
	var sets routedecide.Sets
	if b.RouteSets != nil {
		sets = b.RouteSets(cfg)
	} else {
		fs := &dnsdecide.FileSets{SingBox: b.SingBox, TmpDir: b.TmpDir}
		sets = fs.Bind(dnsdecide.SetDefsFromConfig(cfg))
	}
	directTag, blockTag := gb.Builtin.Direct, gb.Builtin.Block
	if directTag == "" {
		directTag = "direct"
	}
	if blockTag == "" {
		blockTag = "block"
	}
	for _, it := range servers {
		s, ok := it.(map[string]any)
		if !ok {
			continue
		}
		tag, _ := s["tag"].(string)
		if !isDNSProxyTag(tag) {
			continue
		}
		raw, _ := s["server"].(string)
		raw = strings.TrimSpace(raw)
		if raw == "" {
			continue
		}
		var target routedecide.Target
		if ip, err := netip.ParseAddr(raw); err == nil {
			target = routedecide.Target{IP: ip.Unmap()}
		} else {
			target = routedecide.Target{Domain: strings.ToLower(strings.TrimSuffix(raw, "."))}
		}
		d := routedecide.Decide(ctx, view, sets, target)
		if d.MatchError != "" {
			continue
		}
		var ruleIndex any
		if d.Index != nil {
			ruleIndex = *d.Index
		}
		reject := d.Action == "reject" || d.Outbound == blockTag
		proto, _ := s["type"].(string)
		port := 53
		if p, ok := anyInt(s["server_port"]); ok {
			port = p
		}
		out = append(out, map[string]any{
			"chain":     upstreamChain(selections, d.Outbound, directTag, blockTag, reject),
			"outbound":  d.Outbound,
			"owner":     routeOwner(routing, d.Outbound),
			"port":      port,
			"protocol":  proto,
			"reject":    reject,
			"ruleIndex": ruleIndex,
			"server":    raw,
		})
	}
	return out
}

func upstreamChain(selections map[string]any, outbound, directTag, blockTag string, reject bool) []any {
	chain := []any{}
	cur := outbound
	if reject && cur == "" {
		return []any{"REJECT"}
	}
	seen := map[string]bool{}
	for i := 0; i < 8 && cur != "" && !seen[cur]; i++ {
		if cur == directTag || cur == "DIRECT" {
			chain = append(chain, "DIRECT")
			break
		}
		if cur == blockTag || cur == "REJECT" {
			chain = append(chain, "REJECT")
			break
		}
		seen[cur] = true
		chain = append(chain, cur)
		next, _ := selections[cur].(string)
		if next == "" || next == cur {
			break
		}
		cur = next
	}
	return chain
}

func routeOwner(r Routing, outbound string) map[string]any {
	if outbound == "" {
		return map[string]any{"kind": "", "name": ""}
	}
	if outbound == r.Fallback.Name {
		return map[string]any{"kind": "policy", "name": outbound}
	}
	for _, p := range r.ActivePolicies {
		if p.Name == outbound {
			return map[string]any{"kind": "policy", "name": outbound}
		}
	}
	return map[string]any{"kind": "policy", "name": outbound}
}

func applyUpstreamRoutes(cfg map[string]any, routes []any, directTag, blockTag string) {
	if cfg == nil || len(routes) == 0 {
		return
	}
	type key struct {
		server, proto string
		port          int
	}
	byKey := map[key]map[string]any{}
	for _, it := range routes {
		m, ok := it.(map[string]any)
		if !ok {
			continue
		}
		srv, _ := m["server"].(string)
		proto, _ := m["protocol"].(string)
		port, _ := anyInt(m["port"])
		byKey[key{srv, proto, port}] = m
	}
	dns, _ := cfg["dns"].(map[string]any)
	servers, _ := dns["servers"].([]any)
	for _, it := range servers {
		s, ok := it.(map[string]any)
		if !ok {
			continue
		}
		tag, _ := s["tag"].(string)
		if !isDNSProxyTag(tag) {
			continue
		}
		srv, _ := s["server"].(string)
		proto, _ := s["type"].(string)
		port := 53
		if p, ok := anyInt(s["server_port"]); ok {
			port = p
		}
		r := byKey[key{strings.TrimSpace(srv), proto, port}]
		if r == nil {
			continue
		}
		reject, _ := r["reject"].(bool)
		outbound, _ := r["outbound"].(string)
		switch {
		case reject:
			if blockTag != "" {
				s["detour"] = blockTag
			}
		case outbound == "":
			// 没有结论:保留 core 的兜底
		case outbound == directTag:
			delete(s, "detour")
		default:
			s["detour"] = outbound
		}
	}
}

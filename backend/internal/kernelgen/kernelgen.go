// Package kernelgen 把「档案 + 节点 + 订阅 + 规则集」装配成目标内核的一份配置,并在不碰系统的情况下校验它。
//
// 双内核第 4 步(切换预检)与第 5 步(切换内核)共用这一层:
//   - sing-box 一侧复用 singbox.Generator 生成,再核对配置引用的本地规则集是否就位,最后 `sing-box check`;
//   - Mihomo 一侧先把用户规则集链接同步成 .srs(与 sing-box 共用规则集目录),再装配 mihomo.yaml,
//     最后 `mihomo -t`。
//
// 这里不做落盘部署、不动服务、不改 router-kernel——那些在第 5 步的切换流程里做。
package kernelgen

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/timeflysoon/Open-Box/backend/internal/mihomo"
	"github.com/timeflysoon/Open-Box/backend/internal/policyentries"
	"github.com/timeflysoon/Open-Box/backend/internal/rulelist"
	"github.com/timeflysoon/Open-Box/backend/internal/singbox"
	"github.com/timeflysoon/Open-Box/backend/internal/sub"
	"github.com/timeflysoon/Open-Box/backend/internal/subs"

	"github.com/timeflysoon/Open-Box/backend/internal/geodata"
)

// Profiles / Groups / Catalog 与 singbox.Generator 用的是同一组接口(实现直接复用现有服务)。
type (
	Profiles interface {
		Get(ctx context.Context) (map[string]any, error)
	}
	Groups interface {
		Groups(ctx context.Context) ([]any, error)
	}
	Catalog interface {
		Catalog(ctx context.Context) ([]subs.Record, []subs.CatalogNode, error)
	}
	// ListLoader 拉取一个规则集链接(*rulelist.Service 满足)。
	ListLoader interface {
		Load(ctx context.Context, rawURL string) (*rulelist.Result, error)
	}
)

// Deps 是装配要用到的服务与路径。
type Deps struct {
	Profiles Profiles
	Groups   Groups
	Catalog  Catalog
	Lists    ListLoader
	// Secret 取内核控制密钥(没有就生成并保存);singbox.Generator.ClashSecret 满足。
	Secret func() (string, error)
	// Compiler 调 core 算组 / 规则(两边都用)。
	Compiler *mihomo.Compiler

	Platform string // openwrt / systemd / linux,给 Mihomo 装配判断 dnsmasq
	DataDir  string
	Geo      *geodata.Store // 随包规则库(526 布局:geodata.tar.gz + manifest.json,按需解到 <data>/geo-cache)
	// RulesetDir 是 .srs 目录(<DataDir>/rules),sing-box 与 Mihomo 共用。
	RulesetDir string
	SingBox    string
	Mihomo     string
	// ConfigDir 放证书(<ConfigDir>/certs/server.{crt,key} 给共享网络入口用)。
	ConfigDir string

	SystemDNS    func() []string
	LANIfaces    func() ([]string, error)
	LocalSubnets func() []string
	// Selections 是选中项快照({组名: 节点名});nil = 没有。
	Selections func(ctx context.Context) map[string]any
	// LiveSelections 问正在运行的内核要各组此刻的选择(Mihomo 的 GET /proxies);读不到返回 error,退到快照。
	LiveSelections func(ctx context.Context) (map[string]string, error)
	FS             mihomo.FS
	// LookupHost 注入「装配时现查节点域名」的解析器(测试用);nil 且 FS 是真实文件系统时用默认实现
	// (直接问直连侧上游 DNS,见 lookupDirectHosts)。假 FS 的测试不联网,不会隐式开解析。
	LookupHost func(ctx context.Context, hosts []string, servers []any) ([]string, error)
	// UnlockTokens 返回解锁账本里的 tok​​en(tag → 已解锁平台),给 Mihomo 生成 __uf: 派生组用。
	UnlockTokens func(ctx context.Context) map[string][]string
}

// selections 取装配用的选中项(对齐上游:实时选择优先,读不到用上次切换存下的快照,都没有就是空)。
// Mihomo 的实时选择里内置出站叫 DIRECT / REJECT,要换成我们自己配置里的内置组名字。
func (g *Generator) selections(ctx context.Context, groups []any) map[string]any {
	builtin := mihomo.BuiltinNames{}
	if g.d.Compiler != nil {
		if b, err := g.d.Compiler.BuiltinTags(ctx, groups); err == nil {
			builtin = b
		}
	}
	if g.d.LiveSelections != nil {
		if now, err := g.d.LiveSelections(ctx); err == nil && len(now) > 0 {
			return mihomo.SelectionsToTags(now, builtin)
		}
	}
	if g.d.Selections != nil {
		if sel := g.d.Selections(ctx); len(sel) > 0 {
			// 快照可能是 mihomo 时代的写法(DIRECT / REJECT),换成配置里的内置组名再用
			return mihomo.SelectionsAnyToTags(sel, builtin)
		}
	}
	return map[string]any{}
}

// Generator 按需生成某一侧内核的配置。并发安全靠下层(singbox.Generator / mihomo.Compiler)。
type Generator struct {
	d Deps

	// Mihomo 一侧的常驻对象:规则集转换、已部署 provider 读回、入口形状、直连 IP 段缓存。
	converter  *mihomo.Converter
	deployed   *mihomo.DeployedReader
	shapes     *mihomo.ShapeReader
	entryCache *mihomo.EntryDirectCache
}

// New 创建生成器。
func New(d Deps) *Generator {
	if d.FS == nil {
		d.FS = mihomo.OSFS{}
	}
	if d.Platform == "" {
		d.Platform = "openwrt"
	}
	g := &Generator{d: d}
	if d.Compiler != nil && d.DataDir != "" {
		mihomoDir := filepath.Join(d.DataDir, "mihomo")
		srs := mihomo.RuleSetPathFunc(d.Geo, d.RulesetDir)
		g.converter = &mihomo.Converter{
			FS:        d.FS,
			RulesDir:  filepath.Join(mihomoDir, "rules"),
			SrsPath:   srs,
			Decompile: mihomo.SingBoxDecompiler(d.SingBox),
			MRS:       mihomo.MihomoMRSEncoder(d.Mihomo),
		}
		g.deployed = mihomo.NewDeployedReader(d.FS, mihomoDir)
		g.shapes = &mihomo.ShapeReader{
			FS:          d.FS,
			GeoCacheDir: d.Geo.CacheDir(),
			TmpDir:      filepath.Join(d.DataDir, "tmp"),
			SrsPath:     srs,
			Decompile:   mihomo.SingBoxDecompiler(d.SingBox),
		}
		g.entryCache = mihomo.NewEntryDirectCache(16)
	}
	return g
}

// ---- sing-box 一侧 ----

// SingboxBuild 生成一份 sing-box 配置(不落盘)。
func (g *Generator) SingboxBuild(ctx context.Context, gen *singbox.Generator) (*singbox.Built, error) {
	if gen == nil {
		return nil, fmt.Errorf("没有 sing-box 配置生成器")
	}
	built, err := gen.Build(ctx)
	if err != nil {
		return nil, err
	}
	// 部署时写进 config.meta.json 的 firstLayer(规则路由原样回传它,见 penetration.MetaFirstLayer)。
	if err := g.fillSingboxFirstLayer(ctx, built); err != nil {
		return nil, err
	}
	return built, nil
}

// SingboxRulesets 核对配置引用的本地规则集是否就位。不写文件(部署时才写):
// node-direct / flip-* 这类部署时生成的文件按「稍后会写」算通过,其余不存在就报缺。
func (g *Generator) SingboxRulesets(built *singbox.Built) ([]string, error) {
	if built == nil {
		return nil, fmt.Errorf("没有配置可核对")
	}
	details := []string{}
	var missing []string
	for _, s := range singbox.LocalSets(built.Config) {
		switch singbox.Classify(s) {
		case singbox.KindNodeDirect, singbox.KindFlipDynamic, singbox.KindFlipFlag:
			continue // 部署那一步会写
		}
		if _, err := os.Stat(s.Path); err != nil {
			missing = append(missing, s.Tag)
			details = append(details, fmt.Sprintf("规则集 %s 不可用(%s)", s.Tag, s.Path))
		}
	}
	if len(missing) > 0 {
		return details, fmt.Errorf("配置引用的规则集还没准备好:%s", strings.Join(missing, "、"))
	}
	return details, nil
}

// SingboxValidate 跑 `sing-box check`。
func (g *Generator) SingboxValidate(ctx context.Context, built *singbox.Built) ([]string, error) {
	if built == nil {
		return nil, fmt.Errorf("没有配置可校验")
	}
	data, err := built.JSON()
	if err != nil {
		return nil, fmt.Errorf("序列化配置失败: %w", err)
	}
	dir := g.d.DataDir
	if dir == "" {
		dir = os.TempDir()
	}
	if err := singbox.Check(ctx, g.d.SingBox, dir, data); err != nil {
		return nil, err
	}
	return []string{"sing-box 配置已通过自检"}, nil
}

// ---- Mihomo 一侧 ----

// scanDeployedProviders 扫 <rulesDir> 里已经落好的 provider 文件,还原成 tag → Provider 的表。
//
// 只认 <tag>-<64 位十六进制>.<ext> 与 <tag>.<ext> 两种命名(官方 .mrs 用前者),
// 扩展名决定 format:.mrs / .yaml / .yml / .txt。认不出的文件一律跳过 —— 宁可少复用,
// 也不要把一个来路不明的文件塞进配置里让内核起不来。
func scanDeployedProviders(rulesDir string) map[string]mihomo.Provider {
	entries, err := os.ReadDir(rulesDir)
	if err != nil {
		return nil
	}
	out := map[string]mihomo.Provider{}
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		tag, format, ok := parseProviderFileName(e.Name())
		if !ok {
			continue
		}
		behavior := providerBehaviorOf(tag)
		if behavior == "" {
			continue
		}
		// .yaml / .txt 是明文载荷,行为按内容判:我们自己写出来的 provider 可能是 classical
		// (规则集里含 DOMAIN-REGEX / DOMAIN-KEYWORD 这类写法时就是),只按名字猜成 domain
		// 会让内核拿 domain 的匹配法去比 classical 的条目,一条都对不上(真机实测:geosite-google
		// 里的 `DOMAIN-SUFFIX,google.com` 永远不命中,www.google.com 落进了兜底规则)。
		// .mrs 是编译后的二进制,看不到内容,只能按名字判(官方那批就是按域名 / IP 分两种行为)。
		if format != "mrs" {
			if b, ok := providerBehaviorOfPayload(filepath.Join(rulesDir, e.Name())); ok {
				behavior = b
			}
		}
		// 同名 tag 只留第一份(目录里同一个 tag 理论上只有一个哈希文件)
		if _, dup := out[tag]; dup {
			continue
		}
		out[tag] = mihomo.Provider{Type: "file", Behavior: behavior, Format: format, Path: "./rules/" + e.Name()}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// providerBehaviorOfPayload 读 provider 载荷(或原样的文本规则),按条目判 mihomo 的 provider 行为:
//
//	一行一个网段(1.2.3.0/24、::/0)                → ipcidr
//	出现带规则名的条目(DOMAIN-SUFFIX,xxx、IP-CIDR,...)→ classical
//	其余(纯域名,+ .example.com)                    → domain
//
// 读不到或认不出时返回 false,调用方退回按规则集名猜。判法与 mihomo 自己加载载荷的口径一致。
func providerBehaviorOfPayload(path string) (string, bool) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return "", false
	}
	cidrOnly, plainDomain, classical := true, true, false
	seen := 0
	for _, line := range strings.Split(string(raw), "\n") {
		item := strings.TrimSpace(line)
		item = strings.TrimPrefix(item, "-")
		item = strings.TrimSpace(item)
		item = strings.Trim(item, `'"`)
		if item == "" || item == "payload:" || item == "rules:" || strings.HasPrefix(item, "#") {
			continue
		}
		seen++
		if _, err := netip.ParsePrefix(item); err != nil {
			cidrOnly = false
		}
		upper := strings.ToUpper(item)
		if _, hasType := knownRuleTypes[strings.SplitN(upper, ",", 2)[0]]; hasType && strings.Contains(upper, ",") {
			classical = true
			plainDomain = false
			continue
		}
		if strings.Contains(item, ",") || strings.ContainsAny(item, " \t") {
			plainDomain = false
		}
	}
	switch {
	case seen == 0:
		return "", false
	case cidrOnly:
		return "ipcidr", true
	case classical:
		return "classical", true
	case plainDomain:
		return "domain", true
	}
	return "", false
}

// knownRuleTypes 是 mihomo 载荷里会出现的规则名(大写)。出现任何一个就说明这是 classical 载荷。
var knownRuleTypes = map[string]struct{}{
	"DOMAIN": {}, "DOMAIN-SUFFIX": {}, "DOMAIN-KEYWORD": {}, "DOMAIN-REGEX": {}, "DOMAIN-WILDCARD": {},
	"GEOIP": {}, "GEOSITE": {}, "IP-CIDR": {}, "IP-CIDR6": {}, "IP-SUFFIX": {}, "IP-ASN": {},
	"SRC-IP-CIDR": {}, "SRC-IP-SUFFIX": {}, "SRC-GEOIP": {}, "SRC-IP-ASN": {},
	"DST-PORT": {}, "SRC-PORT": {}, "PROCESS-NAME": {}, "PROCESS-PATH": {}, "PROCESS-NAME-REGEX": {},
	"PROCESS-PATH-REGEX": {}, "RULE-SET": {}, "NETWORK": {}, "IN-TYPE": {}, "IN-USER": {}, "IN-NAME": {},
	"UID": {}, "DSCP": {}, "MATCH": {}, "AND": {}, "OR": {}, "NOT": {}, "SUB-RULE": {},
}

// parseProviderFileName 把 <tag>[-<64 位十六进制>].<ext> 拆成 tag 与 format。
func parseProviderFileName(name string) (tag, format string, ok bool) {
	ext := strings.ToLower(filepath.Ext(name))
	switch ext {
	case ".mrs":
		format = "mrs"
	case ".yaml", ".yml":
		format = "yaml"
	case ".txt":
		format = "text"
	default:
		return "", "", false
	}
	base := strings.TrimSuffix(name, filepath.Ext(name))
	// 去掉末尾的 -<64 位十六进制>
	if i := strings.LastIndex(base, "-"); i > 0 {
		h := base[i+1:]
		if len(h) == 64 && isLowerHex(h) {
			base = base[:i]
		}
	}
	if base == "" {
		return "", "", false
	}
	return base, format, true
}

func isLowerHex(s string) bool {
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f') {
			return false
		}
	}
	return true
}

// providerBehaviorOf 按规则集名判断 provider 行为(domain / ipcidr);
// 不是我们认识的规则集名时返回空串(跳过)。
func providerBehaviorOf(tag string) string {
	switch {
	case strings.HasPrefix(tag, "geoip-"):
		return "ipcidr"
	case strings.HasPrefix(tag, "geosite-"):
		return "domain"
	case strings.HasPrefix(tag, "list-"):
		// 用户规则集 list-<hash>:后缀带 -ip 的是 IP 集合
		if strings.HasSuffix(tag, "-ip") {
			return "ipcidr"
		}
		return "domain"
	case tag == "ob-entry-direct":
		return "ipcidr"
	}
	return ""
}

// MihomoBuild 装配一份 mihomo.yaml。规则集链接先同步成 .srs(与 sing-box 共用目录);
// 已部署的 provider 不在这里复用(每次全量转换),转换结果写进 <DataDir>/mihomo/rules。
func (g *Generator) MihomoBuild(ctx context.Context) (*mihomo.BuildResult, error) {
	return g.mihomoBuild(ctx, nil)
}

// MihomoBuildPatch 与 MihomoBuild 相同,只是把 profilePatch 逐层盖在档案上再装配。
//
// 用途和 sing-box 那条的 BuildPatch 一样:auto_redirect 在 nftables 那层起不来时,关掉它重新
// 生成一份纯 tun 的配置再起一次(上游 system/deploy.mjs 的降级)。不能只删配置里的那个键 ——
// 排除表、DNS 改写、入口旁路都跟着 auto_redirect 变,必须整份重新装配。
func (g *Generator) MihomoBuildPatch(ctx context.Context, profilePatch map[string]any) (*mihomo.BuildResult, error) {
	return g.mihomoBuild(ctx, profilePatch)
}

func (g *Generator) mihomoBuild(ctx context.Context, profilePatch map[string]any) (*mihomo.BuildResult, error) {
	if g.d.Compiler == nil || g.converter == nil {
		return nil, fmt.Errorf("mihomo 装配没有配置完整(缺少 core 编译或数据目录)")
	}
	prof, err := g.d.Profiles.Get(ctx)
	if err != nil {
		return nil, err
	}
	if len(profilePatch) > 0 {
		// 先拷一层再盖:Get 回来的可能是存储里那份,原地改会把降级用的 tun.autoRedirect=false
		// 写回用户的档案(下次正常部署就没有 auto_redirect 了)。sing-box 那条同样先拷再盖。
		p := make(map[string]any, len(prof))
		for k, v := range prof {
			p[k] = v
		}
		singbox.MergePatch(p, profilePatch)
		prof = p
	}
	groups, err := g.d.Groups.Groups(ctx)
	if err != nil {
		return nil, err
	}
	recs, cnodes, err := g.d.Catalog.Catalog(ctx)
	if err != nil {
		return nil, err
	}
	secret, err := g.d.Secret()
	if err != nil {
		return nil, fmt.Errorf("读取内核控制密钥失败: %w", err)
	}

	nodes := make([]map[string]any, 0, len(cnodes))
	for _, cn := range cnodes {
		m, err := toMap(cn.Node)
		if err != nil {
			return nil, err
		}
		m["subscriptionId"] = cn.SubscriptionID // 节点 DNS 靠它找所属订阅
		nodes = append(nodes, m)
	}
	allSubs := make([]map[string]any, 0, len(recs))
	subsList := make([]map[string]any, 0, len(recs))
	for _, r := range recs {
		m, err := toMap(r)
		if err != nil {
			return nil, err
		}
		// 511 MihomoInputsFingerprint 收全部订阅(含停用):停用订阅的 URL/官网/开关仍参与指纹,
		// 节点专用 DNS 则在指纹内部按 enabled===false 跳过。
		allSubs = append(allSubs, m)
		if !r.Enabled {
			continue
		}
		subsList = append(subsList, m)
	}

	rep, err := g.syncLists(ctx, prof)
	if err != nil {
		return nil, err
	}
	ruleLists := map[string]any{}
	for _, u := range singbox.CollectRuleURLs(prof["routing"]) {
		tag := listTag(u)
		if tag == "" {
			continue
		}
		shape := rep.Shapes[tag]
		ruleLists[tag] = map[string]any{"url": u, "domain": shape.Domain, "ip": shape.IP}
	}

	var resolvers []any
	if g.d.SystemDNS != nil {
		for _, s := range g.d.SystemDNS() {
			resolvers = append(resolvers, s)
		}
	}
	var lanIfaces []string
	if g.d.LANIfaces != nil {
		lanIfaces, _ = g.d.LANIfaces()
	}
	var localSubnets []string
	if g.d.LocalSubnets != nil {
		localSubnets = g.d.LocalSubnets()
	}
	selections := g.selections(ctx, groups)
	groupMaps := make([]map[string]any, 0, len(groups))
	for _, v := range groups {
		if m, ok := v.(map[string]any); ok {
			groupMaps = append(groupMaps, m)
		}
	}
	mihomoDir := filepath.Join(g.d.DataDir, "mihomo")
	// 上游 v0.1.493 起把内置规则集落成 .mrs(文件名带 64 位哈希)放在 <DataDir>/mihomo/rules/,
	// 官方安装不会同时留一份 .srs 源文件;而我们这边要按 <geoDir>/<tag>.srs 找源文件再反编译,
	// 于是「官方装过、自研接管」时部署必然报「无法读取现有规则集文件」。
	// 官方那份 .mrs 本身就是合法的 mihomo provider,不需要反编译、直接引用即可 ——
	// 这里把目录里已有的 provider 扫出来交给 BuildInput,BuildConfig 会优先用它、跳过这些 tag 的转换。
	deployedProviders := scanDeployedProviders(filepath.Join(mihomoDir, "rules"))
	// 511 在 .srs 源文件存在时按当前源重新转换（文件名哈希由源内容决定，源更新后会生成新哈希文件）；
	// 只有源文件缺失的官方接管场景才复用已部署 provider。
	if deployedProviders != nil && g.converter != nil && g.d.FS != nil {
		for tag := range deployedProviders {
			srs, err := g.converter.SrsPath(tag)
			if err == nil && g.d.FS.Exists(srs) {
				delete(deployedProviders, tag)
			}
		}
	}

	in := mihomo.BuildInput{
		Platform:              g.d.Platform,
		DeployedProviders:     deployedProviders,
		AllowNewRuleProviders: true,
		DataDir:               g.d.DataDir,
		Profile:               prof,
		Nodes:                 nodes,
		Groups:                groupMaps,
		Subscriptions:         subsList,
		RuleLists:             ruleLists,
		Selections:            selections,
		SystemDNS:             resolvers,
		Secret:                secret,
		ChainNodes:            chainNodes(prof),
		LanIfaces:             lanIfaces,
		LocalSubnets:          localSubnets,
	}
	if g.d.UnlockTokens != nil {
		in.UnlockTokens = g.d.UnlockTokens(ctx)
	}
	deps := mihomo.BuildDeps{
		FS:         g.d.FS,
		Compiler:   g.d.Compiler,
		Converter:  g.converter,
		Deployed:   g.deployed,
		EntryCache: g.entryCache,
		RulesDir:   filepath.Join(mihomoDir, "rules"),
		MihomoDir:  mihomoDir,
		ReadFile:   func(path string) (string, error) { b, err := os.ReadFile(path); return string(b), err },
		TLSCert:    filepath.Join(g.d.ConfigDir, "certs", "server.crt"),
		TLSKey:     filepath.Join(g.d.ConfigDir, "certs", "server.key"),
		Bypass: mihomo.EntryBypassDeps{
			Shape:     g.shapes.Shape,
			UserLists: func() (map[string]mihomo.UserList, error) { return userLists(ruleLists), nil },
			SrsPath:   mihomo.RuleSetPathFunc(g.d.Geo, g.d.RulesetDir),
			FS:        g.d.FS,
		},
	}
	// 解析直接问直连 DNS(和内核自己直连解析用的是同一批:档案里的直连 DNS,否则系统的上游 DNS),
	// 不走路由器的系统 resolver(内核刚停掉时 dnsmasq 的上游已还原成原来的那台,经它解析会超时);
	// 没有上游时才退回系统 resolver。单个域名解析失败 / 超时一律跳过,不能让部署失败。
	deps.ResolveDirectHosts = true
	deps.LookupHost = g.d.LookupHost
	if deps.LookupHost == nil {
		deps.LookupHost = lookupDirectHosts
	}
	res, err := mihomo.BuildConfig(ctx, in, deps)
	if err != nil {
		return nil, err
	}
	// mihomo.inputs 指纹：与 511 kernel.MihomoInputsFingerprint 同样的入参（档案、启用订阅的节点、用户分组、全部订阅）。
	res.Fingerprint = mihomo.Fingerprint(prof, nodes, groupMaps, allSubs, nil)
	return res, nil
}

// MihomoCompat 问 core:Mihomo 表达不了的配置有哪些(空 = 没有)。
// profile 里没登记的规则集由 rulesets 一项单独检查,这里不重复。
func (g *Generator) MihomoCompat(ctx context.Context) ([]string, error) {
	if g.d.Compiler == nil {
		return nil, fmt.Errorf("mihomo 兼容性检查没有 core 编译")
	}
	prof, err := g.d.Profiles.Get(ctx)
	if err != nil {
		return nil, err
	}
	groups, err := g.d.Groups.Groups(ctx)
	if err != nil {
		return nil, err
	}
	recs, cnodes, err := g.d.Catalog.Catalog(ctx)
	if err != nil {
		return nil, err
	}
	nodes := make([]map[string]any, 0, len(cnodes))
	for _, cn := range cnodes {
		m, err := toMap(cn.Node)
		if err != nil {
			return nil, err
		}
		m["subscriptionId"] = cn.SubscriptionID
		nodes = append(nodes, m)
	}
	_ = recs
	selections := g.selections(ctx, groups)
	return g.d.Compiler.Compatibility(ctx, mihomo.CompatInput{
		Profile: prof, Nodes: nodes, Groups: groups, ChainNodes: chainNodes(prof), Selections: selections,
	})
}

// MihomoRulesets 同步规则集链接(.srs)并报告没处理好的链接(有旧文件可沿用的不算失败)。
func (g *Generator) MihomoRulesets(ctx context.Context) ([]string, error) {
	prof, err := g.d.Profiles.Get(ctx)
	if err != nil {
		return nil, err
	}
	rep, err := g.syncLists(ctx, prof)
	if err != nil {
		return nil, err
	}
	details := []string{}
	for _, is := range rep.Issues {
		if is.UsedOld {
			details = append(details, fmt.Sprintf("%s 沿用了上次的文件(%s)", is.Tag, is.Reason))
		}
	}
	details = append(details, fmt.Sprintf("%d 个规则集链接已就绪", len(rep.Shapes)))
	return details, nil
}

// MihomoValidate 把装配结果写成临时配置并跑 `mihomo -t`。
func (g *Generator) MihomoValidate(ctx context.Context, res *mihomo.BuildResult) ([]string, error) {
	if res == nil {
		return nil, fmt.Errorf("没有装配结果可校验")
	}
	text, err := mihomo.MarshalYAML(res.Config)
	if err != nil {
		return nil, fmt.Errorf("写出 mihomo.yaml 失败: %w", err)
	}
	dir := filepath.Join(g.d.DataDir, "mihomo")
	if err := g.d.FS.MkdirAll(dir); err != nil {
		return nil, err
	}
	path := filepath.Join(dir, "preflight.yaml")
	if err := g.d.FS.WriteFile(path, text, 0o600); err != nil {
		return nil, err
	}
	defer os.Remove(path)
	if err := mihomo.Check(ctx, g.d.Mihomo, path, dir, 20*time.Second); err != nil {
		return nil, err
	}
	return []string{fmt.Sprintf("mihomo 配置已通过自检(%d 字节)", len(text))}, nil
}

// preflightNftTable 是校验入口规则时套的外层表名。只用于 `nft -c` 语法检查(不加载),
// 所以不必与服务脚本实际建的那张表同名,取一个不会撞的名字。
const preflightNftTable = "openbox-preflight"

// MihomoFirewall 校验入口防火墙规则(`nft -c -f`)。没有入口 nft 就不适用。
// 返回 applicable=false 表示这次切换不涉及入口防火墙。
func (g *Generator) MihomoFirewall(ctx context.Context, res *mihomo.BuildResult) ([]string, bool, error) {
	if res == nil || strings.TrimSpace(res.Entry) == "" {
		return nil, false, nil
	}
	if _, err := exec.LookPath("nft"); err != nil {
		return nil, false, nil // 没有 nft 的环境(容器 / 桌面)不适用,与上游一致
	}
	dir := filepath.Join(g.d.DataDir, "mihomo")
	if err := g.d.FS.MkdirAll(dir); err != nil {
		return nil, true, err
	}
	path := filepath.Join(dir, "preflight-entry.nft")
	// res.Entry 是**链正文片段,不含 table 外壳**(服务脚本 openbox_apply_nft 会自己
	// `echo "table $NFT_TABLE {"` 包住再加载,见 openwrt/initd/openbox 的注释)。
	// 所以这里也要照那个形状包一层再交给 `nft -c`,否则裸片段必然报
	// `syntax error, unexpected '{', expecting string or last` —— 那是校验方式错了,不是规则错了
	// (2026-11-26 真机:切回 mihomo 被 firewall 这一项拦住,原因就是拿裸片段去 -c)。
	wrapped := "table inet " + preflightNftTable + " {\n" + res.Entry + "\n}\n"
	if err := g.d.FS.WriteFile(path, []byte(wrapped), 0o600); err != nil {
		return nil, true, err
	}
	defer os.Remove(path)
	cctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	cmd := exec.CommandContext(cctx, "nft", "-c", "-f", path)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	cmd.WaitDelay = 2 * time.Second
	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(stderr.String())
		if msg == "" {
			msg = err.Error()
		}
		return nil, true, fmt.Errorf("入口防火墙规则没通过校验:%s", msg)
	}
	return []string{"入口防火墙规则已通过 nft 校验"}, true, nil
}

// SingboxFirewall 校验 sing-box 入口旁路 nft（nft -c -f）。没有入口 nft / 没有 nft 命令时不适用。
func (g *Generator) SingboxFirewall(ctx context.Context, res *singbox.Built) ([]string, bool, error) {
	if res == nil || strings.TrimSpace(res.Entry) == "" {
		return nil, false, nil
	}
	if _, err := exec.LookPath("nft"); err != nil {
		return nil, false, nil
	}
	dir := filepath.Join(g.d.DataDir, "preflight")
	if err := g.d.FS.MkdirAll(dir); err != nil {
		return nil, true, err
	}
	path := filepath.Join(dir, "preflight-entry.nft")
	wrapped := "table inet " + preflightNftTable + " {\n" + res.Entry + "\n}\n"
	if err := g.d.FS.WriteFile(path, []byte(wrapped), 0o600); err != nil {
		return nil, true, err
	}
	defer os.Remove(path)
	cctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	cmd := exec.CommandContext(cctx, "nft", "-c", "-f", path)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	cmd.WaitDelay = 2 * time.Second
	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(stderr.String())
		if msg == "" {
			msg = err.Error()
		}
		return nil, true, fmt.Errorf("入口防火墙规则没通过校验:%s", msg)
	}
	return []string{"入口防火墙规则已通过 nft 校验"}, true, nil
}

// syncLists 把档案里引用的规则集链接同步成 .srs,并给出 BuildInput.RuleLists 要的形状。
// 链接没处理好但没有旧文件可沿用时报错(原因与 sing-box 一侧同一句文案)。
func (g *Generator) syncLists(ctx context.Context, prof map[string]any) (*singbox.ListReport, error) {
	urls := singbox.CollectRuleURLs(prof["routing"])
	files := singbox.ListFiles{Rules: g.d.Lists, SingBox: g.d.SingBox, Dir: g.d.RulesetDir}
	rep, err := files.Sync(ctx, urls)
	if err != nil {
		return nil, err
	}
	var bad []string
	for _, is := range rep.Issues {
		if !is.UsedOld {
			bad = append(bad, is.Tag+"("+is.Reason+")")
		}
	}
	if len(bad) > 0 {
		return nil, fmt.Errorf("规则集链接还没准备好:%s", strings.Join(bad, "、"))
	}
	return rep, nil
}

// listTag 与 core / sing-box 用的名字一致:list-<fnv1a 8 位>。
func listTag(rawURL string) string {
	return policyentries.ListTagForURL(strings.TrimSpace(rawURL))
}

// userLists 把规则集链接的形状摊成入口旁路要的 UserLists。
func userLists(ruleLists map[string]any) map[string]mihomo.UserList {
	out := make(map[string]mihomo.UserList, len(ruleLists))
	for tag, v := range ruleLists {
		m, _ := v.(map[string]any)
		ip, _ := m["ip"].(bool)
		out[tag] = mihomo.UserList{IP: ip}
	}
	return out
}

// chainNodes 把档案里启用的链式代理解析成候选节点:tag = 名字,detour = 上游,chain = true。
// (与 singbox 一侧同一口径;解析不了的跳过,core 还会再核对上游是否存在 / 成环。)
func chainNodes(profile map[string]any) []any {
	list, _ := profile["chainProxies"].([]any)
	out := []any{}
	for _, e := range list {
		m, ok := e.(map[string]any)
		if !ok {
			continue
		}
		if en, has := m["enabled"].(bool); has && !en {
			continue
		}
		name, _ := m["name"].(string)
		link, _ := m["link"].(string)
		link = strings.TrimSpace(link)
		up, _ := m["upstream"].(string)
		name = strings.TrimSpace(name)
		if name == "" || strings.TrimSpace(link) == "" || up == "" {
			continue
		}
		n0, err := sub.ParseChainNode(link)
		if err != nil || n0 == nil {
			continue
		}
		n, err := toMap(*n0)
		if err != nil {
			continue
		}
		n["tag"], n["detour"], n["chain"] = name, up, true
		delete(n, "originalTag")
		delete(n, "regionCode")
		out = append(out, n)
	}
	return out
}

func toMap(v any) (map[string]any, error) {
	b, err := json.Marshal(v)
	if err != nil {
		return nil, err
	}
	var m map[string]any
	return m, json.Unmarshal(b, &m)
}

// FillSingboxFirstLayer 给已经生成好的 sing-box 配置补上 firstLayer(部署流程在 DNS 接管之后写盘)。
// 部署用的是 singbox.ListedBuilder(带规则集链接问题的版本),不经过 SingboxBuild,所以单独导出。
func (g *Generator) FillSingboxFirstLayer(ctx context.Context, built *singbox.Built) error {
	return g.fillSingboxFirstLayer(ctx, built)
}

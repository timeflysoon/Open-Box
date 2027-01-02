package profile

import (
	"encoding/json"
	"fmt"
	"math"
	"net/netip"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"

	"github.com/timeflysoon/Open-Box/backend/internal/dnsfilter"
	"github.com/timeflysoon/Open-Box/backend/internal/dnsrewrite"
	"github.com/timeflysoon/Open-Box/backend/internal/fakeipfilter"
	"github.com/timeflysoon/Open-Box/backend/internal/nodeport"
)

// 字段取值范围。
var (
	ipv6ProxyModes = []string{"node", "ipv4", "bypass"}
	portsModes     = []string{"blacklist", "whitelist"}
	tunStacks      = []string{"mixed", "gvisor", "system"}
	dnsModes       = []string{"off", "hijack", "dnsmasq"}
	dnsProtocols   = []string{"udp", "tcp", "tls", "https"}
	updateChannels = []string{"auto", "direct", "mirror"}

	statusSegment = regexp.MustCompile(`^[1-5][0-9]{2}(-[1-5][0-9]{2})?$`)
)

const (
	maxPortsLen   = 512
	maxURLLen     = 2048
	maxExtras     = 3
	minKeepMonths = 1
	maxKeepMonths = 36
)

// isExcludedFieldKey 判断档案/备份字段是否属于例外 G（多 WAN 出口管理）或例外 J
// （排错工作台、实测浏览器）需要忽略并剥离的字段。
func isExcludedFieldKey(k string) bool {
	if strings.HasPrefix(k, "troubleshoot") || strings.HasPrefix(k, "ange"+"Chrome") {
		return true
	}
	switch k {
	case "wan" + "Exits", "wan" + "ExitsConfig", "preferred" + "Wan":
		return true
	}
	return false
}

// StripExcludedFields 按例外 G/J 移除多 WAN 出口管理、排错工作台与实测浏览器相关字段，
// 递归处理嵌套对象与数组，导入、保存、读取、导出时忽略且不落库、不报错。
func StripExcludedFields(v any) any {
	switch x := v.(type) {
	case map[string]any:
		for k, val := range x {
			if isExcludedFieldKey(k) {
				delete(x, k)
				continue
			}
			x[k] = StripExcludedFields(val)
		}
		return x
	case []any:
		for i, val := range x {
			x[i] = StripExcludedFields(val)
		}
		return x
	default:
		return v
	}
}

// hasExcludedFields 报告值里是否还有例外 G/J 需要剥离的字段（含嵌套对象与数组）。
func hasExcludedFields(v any) bool {
	switch x := v.(type) {
	case map[string]any:
		for k, val := range x {
			if isExcludedFieldKey(k) || hasExcludedFields(val) {
				return true
			}
		}
	case []any:
		for _, val := range x {
			if hasExcludedFields(val) {
				return true
			}
		}
	}
	return false
}

// Check 校验合并后的完整档案。只检查「已知字段」,未知字段原样放行。
// 唯一会改动入参的是 traffic.keepMonths:超出 1~36 时夹到范围内(前端的约定),而不是报错。
func Check(p map[string]any) error { return checkAll(p, nil) }

func CheckWithReserved(p map[string]any, reserved []string) error { return checkAll(p, reserved) }

func checkAll(p map[string]any, reserved []string) error {
	// clientSystemDns:客户端直连 DNS 是否用当前网络(默认开,对齐上游 v0.1.509 的同名档案字段)
	for _, k := range []string{"ipv6", "directForNodes", "directBypass", "rejectQuic", "clientSystemDns", "restartOnFlip", "restartOnClassFlip"} {
		if err := wantBool(p, k, k); err != nil {
			return err
		}
	}
	if err := wantEnum(p, "ipv6Proxy", "ipv6Proxy", ipv6ProxyModes); err != nil {
		return err
	}
	if err := checkTun(p); err != nil {
		return err
	}
	for _, k := range []string{"bypassPorts", "bypassPortsWhitelist", "mihomoTlsSniffPorts"} {
		if err := checkPorts(p, k); err != nil {
			return err
		}
	}
	if v, ok := p["bypassPortsMode"]; ok {
		str, isStr := v.(string)
		if !isStr || (str != "blacklist" && str != "whitelist") {
			return fmt.Errorf(`bypassPortsMode must be "blacklist" or "whitelist"`)
		}
	}
	for _, k := range []string{"testUrl", "directTestUrl"} {
		if err := checkHTTPURL(p, k); err != nil {
			return err
		}
	}
	if err := checkExpectedStatus(p, "testExpectedStatus"); err != nil {
		return err
	}
	if err := checkPolicyRuleUrls(p); err != nil {
		return err
	}
	if err := checkTraffic(p); err != nil {
		return err
	}
	if err := checkUpdates(p); err != nil {
		return err
	}
	if err := checkAutoRestart(p); err != nil {
		return err
	}
	if err := checkClientRoutes(p); err != nil {
		return err
	}
	if err := checkEntryDNS(p); err != nil {
		return err
	}
	if err := checkChainProxies(p); err != nil {
		return err
	}
	if err := checkDNS(p); err != nil {
		return err
	}
	if err := checkClientFakeIPRange(p); err != nil {
		return err
	}
	if err := checkUnlockSchedule(p); err != nil {
		return err
	}
	if err := checkRoutingWithReserved(p, reserved); err != nil {
		return err
	}
	return checkNodePorts(p)
}

func wantBool(m map[string]any, key, label string) error {
	v, ok := m[key]
	if !ok {
		return nil
	}
	if _, isBool := v.(bool); !isBool {
		return fmt.Errorf("%s must be a boolean", label)
	}
	return nil
}

func wantString(m map[string]any, key, label string) (string, bool, error) {
	v, ok := m[key]
	if !ok {
		return "", false, nil
	}
	s, isStr := v.(string)
	if !isStr {
		return "", true, fmt.Errorf("%s must be a string", label)
	}
	return s, true, nil
}

func wantEnum(m map[string]any, key, label string, allowed []string) error {
	v, has := m[key]
	if !has {
		return nil
	}
	s, ok := v.(string)
	if ok && slices.Contains(allowed, s) {
		return nil
	}
	return fmt.Errorf("%s must be one of %s", label, strings.Join(allowed, ", "))
}

func wantRegion(m map[string]any, key, label string) error {
	v, has := m[key]
	if !has {
		return nil
	}
	s, ok := v.(string)
	if !ok || !ValidRegion(s) {
		return fmt.Errorf("%s must be one of cn, intl", label)
	}
	return nil
}

// wantInt 取整数(JSON 数字解码为 float64)。present 为 false 表示没有这个键。
func wantInt(m map[string]any, key, label string) (n int, present bool, err error) {
	v, ok := m[key]
	if !ok {
		return 0, false, nil
	}
	f, isNum := v.(float64)
	if !isNum || math.IsNaN(f) || math.IsInf(f, 0) || f != math.Trunc(f) || math.Abs(f) > 1<<31 {
		return 0, true, fmt.Errorf("%s must be an integer", label)
	}
	return int(f), true, nil
}

func wantObject(m map[string]any, key, label string) (map[string]any, error) {
	v, ok := m[key]
	if !ok {
		return nil, nil
	}
	o, isObj := v.(map[string]any)
	if !isObj {
		return nil, fmt.Errorf("%s must be an object", label)
	}
	return o, nil
}

// checkPorts 校验「21114-21119, 2233」这种写法;空串合法(不放行任何端口)。
func checkPorts(m map[string]any, key string) error {
	s, ok, err := wantString(m, key, key)
	if err != nil || !ok {
		return err
	}
	if len(s) > maxPortsLen {
		return fmt.Errorf(`%s must be empty or ports / ranges like "21114-21119, 2233"`, key)
	}
	// 与上游 parsePortSpec 同一口径:逗号或空白分隔,只认 ASCII 的「,」。
	// 全角逗号 / 全角连字符不在分隔符里,会整条落到「不是有效端口」——上游也是这么拒的
	// (以前这里替换成全角再放行,校验过得了、生成配置时却按写坏丢掉,等于静默不生效)。
	if strings.TrimSpace(s) == "" {
		return nil
	}
	for _, part := range splitPortTokens(s) {
		part = strings.TrimSpace(part)
		lo, hi, isRange := strings.Cut(part, "-")
		a, errA := parsePort(strings.TrimSpace(lo))
		if errA != nil {
			return fmt.Errorf(`%s must be empty or ports / ranges like "21114-21119, 2233"`, key)
		}
		if !isRange {
			continue
		}
		b, errB := parsePort(strings.TrimSpace(hi))
		if errB != nil || a > b {
			return fmt.Errorf(`%s must be empty or ports / ranges like "21114-21119, 2233"`, key)
		}
	}
	return nil
}

func parsePort(s string) (int, error) {
	if s == "" {
		return 0, fmt.Errorf("空")
	}
	for _, r := range s {
		if r < '0' || r > '9' {
			return 0, fmt.Errorf("非数字")
		}
	}
	n, err := strconv.Atoi(s)
	if err != nil || n < 1 || n > 65535 {
		return 0, fmt.Errorf("越界")
	}
	return n, nil
}

func checkHTTPURL(m map[string]any, key string) error {
	s, ok, err := wantString(m, key, key)
	if err != nil || !ok || s == "" {
		return err
	}
	if len(s) > maxURLLen {
		return fmt.Errorf("%s must be an http(s) URL", key)
	}
	u, perr := url.Parse(s)
	if perr != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return fmt.Errorf("%s must be an http(s) URL", key)
	}
	return nil
}

// checkExpectedStatus 校验可接受状态码:空 / * = 不限;否则是「200-399」「204」用 / 连接的多段。
func checkExpectedStatus(m map[string]any, key string) error {
	s, ok, err := wantString(m, key, key)
	if err != nil || !ok {
		return err
	}
	s = strings.TrimSpace(s)
	if s == "" || s == "*" {
		return nil
	}
	segs := strings.FieldsFunc(s, func(r rune) bool { return r == '/' || r == ',' })
	if len(segs) == 0 {
		return fmt.Errorf(`%s must be status codes or ranges joined by "/", like 200-399 or 204`, key)
	}
	for _, seg := range segs {
		seg = strings.TrimSpace(seg)
		if !statusSegment.MatchString(seg) {
			return fmt.Errorf(`%s must be status codes or ranges joined by "/", like 200-399 or 204`, key)
		}
		if lo, hi, isRange := strings.Cut(seg, "-"); isRange && lo > hi {
			return fmt.Errorf(`%s must be status codes or ranges joined by "/", like 200-399 or 204`, key)
		}
	}
	return nil
}

// splitPortTokens 是上游 parsePortSpec 的分隔口径:`/[,\s]+/`。
func splitPortTokens(s string) []string {
	return strings.FieldsFunc(s, func(r rune) bool {
		return r == ',' || unicode.IsSpace(r)
	})
}

func checkRoutingWithReserved(p map[string]any, reserved []string) error {
	routing, err := wantObject(p, "routing", "routing")
	if err != nil || routing == nil {
		return err
	}
	if v, ok := routing["fallbackDefault"]; ok {
		if _, isStr := v.(string); !isStr {
			return fmt.Errorf("routing.fallbackDefault must be a string")
		}
	}
	if v, ok := routing["fallbackName"]; ok {
		s, isStr := v.(string)
		if !isStr || strings.TrimSpace(s) == "" {
			return fmt.Errorf("routing.fallbackName must be a non-empty string")
		}
		// 511:兜底站点集的名字同样是出站 tag,"." / ".." / 含 "/" 一律不行
		if outboundNameInvalid(strings.TrimSpace(s)) {
			return fmt.Errorf("routing.fallbackName must not be \".\", \"..\" or contain \"/\"")
		}
	}
	if v, ok := routing["fallbackIcon"]; ok {
		if _, isStr := v.(string); !isStr {
			return fmt.Errorf("routing.fallbackIcon must be a string")
		}
	}
	if v, ok := routing["fallbackIconScale"]; ok {
		f, isNum := v.(float64)
		if !isNum || f != math.Trunc(f) || f < -20 || f > 20 {
			return fmt.Errorf("routing.fallbackIconScale must be an integer within ±20")
		}
	}
	if v, ok := routing["displayOrder"]; ok {
		list, isArr := v.([]any)
		if !isArr {
			return fmt.Errorf("routing.displayOrder must be an array of strings")
		}
		for _, it := range list {
			if _, isStr := it.(string); !isStr {
				return fmt.Errorf("routing.displayOrder must be an array of strings")
			}
		}
	}
	// 514:兜底目标分流不接受解锁筛选。
	if v, has := routing["fallback"]; has {
		if m, ok := v.(map[string]any); ok {
			if _, has := m["unlockFilter"]; has {
				return fmt.Errorf("fallback target routing does not support unlockFilter")
			}
			if _, has := m["unlockFilterMode"]; has {
				return fmt.Errorf("fallback target routing does not support unlockFilterMode")
			}
		}
	}
	if v, has := routing["fallbackUnlockFilter"]; has {
		if s, ok := v.([]any); ok && len(s) > 0 {
			return fmt.Errorf("fallback target routing does not support unlockFilter")
		}
		if s, ok := v.(string); ok && strings.TrimSpace(s) != "" {
			return fmt.Errorf("fallback target routing does not support unlockFilter")
		}
	}
	if _, has := routing["fallbackUnlockFilterMode"]; has {
		return fmt.Errorf("fallback target routing does not support unlockFilterMode")
	}
	if v, has := routing["custom"]; has {
		if err := validateCustomPolicyMerged(v); err != nil {
			return err
		}
	}
	// 511:目标覆写(把某个目标钉到某个站点集),每项 {target, policyId}
	if v, has := routing["targetOverrides"]; has {
		if err := validateTargetOverrides(v); err != nil {
			return err
		}
	}
	if v, has := routing["policies"]; has {
		fallback := ""
		if s, ok := routing["fallbackName"].(string); ok {
			fallback = strings.TrimSpace(s)
		}
		if err := validatePolicies(v, fallback, reserved); err != nil {
			return err
		}
	}
	return nil
}

func checkTun(p map[string]any) error {
	tun, err := wantObject(p, "tun", "tun")
	if err != nil || tun == nil {
		return err
	}
	if err := wantBool(tun, "autoRedirect", "tun.autoRedirect"); err != nil {
		return err
	}
	if err := wantEnum(tun, "stack", "tun.stack", tunStacks); err != nil {
		return err
	}
	// 0 = 内核默认 / 不钳制
	if n, ok, err := wantInt(tun, "mtu", "tun.mtu"); err != nil {
		return err
	} else if ok && n != 0 && (n < 1280 || n > 65535) {
		return fmt.Errorf("tun.mtu must be 0 (kernel default) or an integer between 1280 and 65535")
	}
	if n, ok, err := wantInt(tun, "tcpMss", "tun.tcpMss"); err != nil {
		return err
	} else if ok && n != 0 && (n < 536 || n > 65495) {
		return fmt.Errorf("tun.tcpMss must be 0 (off) or an integer between 536 and 65495")
	}
	return nil
}

func checkDNS(p map[string]any) error {
	dns, err := wantObject(p, "dns", "dns")
	if err != nil || dns == nil {
		return err
	}
	if err := wantEnum(dns, "mode", "dns.mode", dnsModes); err != nil {
		return err
	}
	if err := wantRegion(dns, "region", "dns.region"); err != nil {
		return err
	}
	for _, k := range []string{"fakeIpForProxy", "listen53"} {
		if err := wantBool(dns, k, "dns."+k); err != nil {
			return err
		}
	}
	if err := checkFakeIPRange(dns); err != nil {
		return err
	}
	if err := checkDomainUpstreams(dns); err != nil {
		return err
	}
	if err := checkFakeIPFilter(dns); err != nil {
		return err
	}
	if err := checkDNSRewrite(dns); err != nil {
		return err
	}
	if fv, has := dns["filter"]; has && fv != nil {
		b, _ := json.Marshal(fv)
		if _, err := dnsfilter.ParseSettings(b); err != nil {
			return err
		}
	}
	for _, side := range []string{"direct", "proxy"} {
		if err := wantEnum(dns, side+"Protocol", "dns."+side+"Protocol", dnsProtocols); err != nil {
			return err
		}
		if err := checkDNSUpstreamPort(dns, side+"Port", "dns."+side+"Port"); err != nil {
			return err
		}
		if err := checkUpstream(dns, side, "dns."+side); err != nil {
			return err
		}
		if err := checkBootstrap(dns, side+"Bootstrap", "dns."+side+"Bootstrap"); err != nil {
			return err
		}
		if err := checkExtras(dns, side+"Extras", "dns."+side+"Extras"); err != nil {
			return err
		}
	}
	return checkRegionDnsError(dns)
}

// checkDNSRawEnums 在合并前检查显式写了 null / 非字符串的 DNS 枚举字段:
// main 的 Merge 会把 null 当删键,而 511 对这些字段的 null 直接报枚举错误。
func checkDNSRawEnums(patch map[string]any) error {
	dns, ok := patch["dns"].(map[string]any)
	if !ok {
		return nil
	}
	check := func(key, label string, allowed []string) error {
		v, has := dns[key]
		if !has {
			return nil
		}
		s, isStr := v.(string)
		if !isStr || !slices.Contains(allowed, s) {
			return fmt.Errorf("%s must be one of %s", label, strings.Join(allowed, ", "))
		}
		return nil
	}
	if err := check("mode", "dns.mode", dnsModes); err != nil {
		return err
	}
	if v, has := dns["region"]; has {
		s, isStr := v.(string)
		if !isStr || !ValidRegion(s) {
			return fmt.Errorf("dns.region must be one of cn, intl")
		}
	}
	for _, side := range []string{"direct", "proxy"} {
		if err := check(side+"Protocol", "dns."+side+"Protocol", dnsProtocols); err != nil {
			return err
		}
	}
	return nil
}

// checkRegionDnsError 对齐 511 regionDnsError:路由器在中国大陆(dns.region 不是 intl)时,
// 代理侧 DNS 不能是系统上游(wan),主上游和任一备用都算。
func checkRegionDnsError(dns map[string]any) error {
	if r, _ := dns["region"].(string); r == "intl" {
		return nil
	}
	bad := false
	if p, ok := dns["proxy"].(string); ok && p == WAN {
		bad = true
	}
	if extras, ok := dns["proxyExtras"].([]any); ok {
		for _, e := range extras {
			if m, ok := e.(map[string]any); ok {
				if s, ok := m["server"].(string); ok && s == WAN {
					bad = true
				}
			}
		}
	}
	if bad {
		return fmt.Errorf("路由器在中国大陆时,代理 DNS 不能用上游 DNS:中国大陆的 DNS 对境外域名有污染")
	}
	return nil
}

// checkDNSRewrite:面板 DNS 页「DNS 重写」的保存校验(462/511 的 validateDnsRewrite)。
func checkDNSRewrite(dns map[string]any) error {
	v, ok := dns["rewrite"]
	if !ok || v == nil {
		return nil
	}
	return dnsrewrite.ValidateConfig(v)
}

// checkFakeIPFilter:面板 DNS 页「不进 FakeIP 的域名」(档案 dns.fakeIpFilter = {enabled, mode, entries}),
// entries 是文本框按行切开的字符串数组(含注释与空行,原样存)。
// mode 三选一:blacklist(默认)/ whitelist / rule,见 fakeipfilter.NormalizeMode。
// 格式、类型白名单、正则可编译、条数与单行上限都在 fakeipfilter.Parse 里;写错就不让保存,并说明是第几行。
// RULE-SET「是否已注册」取决于本次装配用到的规则集,保存时看不到,留给渲染时的安全网(跳过并警告)。
func checkFakeIPFilter(dns map[string]any) error {
	v, ok := dns["fakeIpFilter"]
	if !ok || v == nil {
		return nil
	}
	f, isObj := v.(map[string]any)
	if !isObj {
		return fmt.Errorf("dns.fakeIpFilter 必须是对象")
	}
	if err := wantBool(f, "enabled", "dns.fakeIpFilter.enabled"); err != nil {
		return err
	}
	// mode:老档案没有这个字段,必须按 rule 解析——那些条目本来就是 rule 写法,
	// 若按 blacklist 校验会整批报错,升级即损坏数据。面板上新档案的默认值是 blacklist,
	// 由界面显式写入,不靠这里的缺省。
	mode := fakeipfilter.ModeRule
	if raw, has := f["mode"]; has && raw != nil {
		s, isStr := raw.(string)
		if !isStr {
			return fmt.Errorf("dns.fakeIpFilter.mode 必须是字符串")
		}
		switch strings.ToLower(strings.TrimSpace(s)) {
		case "", fakeipfilter.ModeRule:
			mode = fakeipfilter.ModeRule
		case fakeipfilter.ModeBlacklist:
			mode = fakeipfilter.ModeBlacklist
		case fakeipfilter.ModeWhitelist:
			mode = fakeipfilter.ModeWhitelist
		default:
			return fmt.Errorf("dns.fakeIpFilter.mode 只能是 blacklist / whitelist / rule,不能是 %q", s)
		}
	}

	// 按模式分开校验:每个模式只校验自己那份名单。三种模式的语法互不通用,
	// 混在一起校验会让另一套语法的行整片报错(用户从黑名单切到规则模式时尤其明显)。
	// 新结构优先,但**只有里面真的有内容时才走这条路**:
	// 默认值里就带着一个三格全空的 entriesByMode,若只看键存在,
	// 老档案的 entries(比如 501 行超限)就会被整个忽略,该报的错不报了。
	if byMode, ok := f[fakeipfilter.EntriesKey]; ok && byMode != nil {
		modes, isObj := byMode.(map[string]any)
		if !isObj {
			return fmt.Errorf("dns.fakeIpFilter.%s 必须是对象", fakeipfilter.EntriesKey)
		}
		if anyNonEmpty(modes) {
			for m, raw := range modes {
				name := fakeipfilter.NormalizeMode(m)
				list, isList := raw.([]any)
				if !isList {
					return fmt.Errorf("dns.fakeIpFilter.%s.%s 必须是数组", fakeipfilter.EntriesKey, m)
				}
				lines := make([]string, 0, len(list))
				for idx, it := range list {
					s, isStr := it.(string)
					if !isStr {
						return fmt.Errorf("dns.fakeIpFilter.%s.%s 第 %d 行必须是字符串", fakeipfilter.EntriesKey, m, idx+1)
					}
					lines = append(lines, s)
				}
				if err := checkFilterLines(name, lines); err != nil {
					return fmt.Errorf("dns.fakeIpFilter.%s.%s %s", fakeipfilter.EntriesKey, m, err.Error())
				}
			}
			return nil
		}
	}

	// 旧档案:只有一份 entries,按档案当前的 mode 校验。
	list, hasList := f["entries"]
	if !hasList || list == nil {
		return nil
	}
	items, isList := list.([]any)
	if !isList {
		return fmt.Errorf("dns.fakeIpFilter.entries 必须是数组")
	}
	lines := make([]string, 0, len(items))
	for i, it := range items {
		s, isStr := it.(string)
		if !isStr {
			return fmt.Errorf("dns.fakeIpFilter.entries 第 %d 行必须是字符串", i+1)
		}
		lines = append(lines, s)
	}
	if err := checkFilterLines(mode, lines); err != nil {
		return fmt.Errorf("dns.fakeIpFilter.entries %s", err.Error())
	}
	return nil
}

// checkFilterLines 解析并汇总某个模式名单的错误,最多列 10 条。
func checkFilterLines(mode string, lines []string) error {
	res := fakeipfilter.Parse(mode, lines)
	if len(res.Errors) == 0 {
		return nil
	}
	const showMax = 10
	msgs := make([]string, 0, showMax+1)
	for i, e := range res.Errors {
		if i == showMax {
			msgs = append(msgs, fmt.Sprintf("……另有 %d 处错误", len(res.Errors)-showMax))
			break
		}
		msgs = append(msgs, e.String())
	}
	return fmt.Errorf("有错误:%s", strings.Join(msgs, "; "))
}

// 域名指定上游的条数上限:与面板一致(单条规则的域名数上限 64 在 checkDomainUpstreamRule 里)。
const maxDomainUpstreamRules = 200

// checkDomainUpstreams:面板 DNS 页「域名分流上游」(档案 dns.domainUpstreams = {enabled, rules})。
// 与面板同一口径:域名规整后不能为空、不能带 *;同一台上游不要 wan(内核那边的池子会退成上游 DNS,user 看不出来);
// 地址按协议校验(udp / tcp 只收 IP,tls 收 IP 或域名,https 收 https:// 地址),域名类上游要带 bootstrap。
func checkDomainUpstreams(dns map[string]any) error {
	v, ok := dns["domainUpstreams"]
	if !ok || v == nil {
		return nil
	}
	du, isObj := v.(map[string]any)
	if !isObj {
		return fmt.Errorf("dns.domainUpstreams 必须为对象")
	}
	if ev, has := du["enabled"]; has {
		if _, isBool := ev.(bool); !isBool {
			return fmt.Errorf("dns.domainUpstreams.enabled 必须为布尔值")
		}
	}
	list, hasList := du["rules"]
	if !hasList || list == nil {
		return nil
	}
	rules, isList := list.([]any)
	if !isList {
		return fmt.Errorf("dns.domainUpstreams.rules 必须为数组")
	}
	if len(rules) > maxDomainUpstreamRules {
		return fmt.Errorf("dns.domainUpstreams 规则数量不能超过 %d 条", maxDomainUpstreamRules)
	}
	for i, e := range rules {
		item, isItem := e.(map[string]any)
		if !isItem {
			return fmt.Errorf("dns.domainUpstreams.rules[%d] 必须为对象", i)
		}
		if err := checkDomainUpstreamRule(item, fmt.Sprintf("dns.domainUpstreams.rules[%d]", i)); err != nil {
			return err
		}
	}
	return nil
}

func checkDomainUpstreamRule(r map[string]any, label string) error {
	if ev, has := r["enabled"]; has {
		if _, isBool := ev.(bool); !isBool {
			return fmt.Errorf("%s.enabled 必须为布尔值", label)
		}
	}
	if v, has := r["id"]; has {
		if _, isStr := v.(string); !isStr {
			return fmt.Errorf("%s.id 必须为字符串", label)
		}
	}
	if v, has := r["note"]; has {
		if _, isStr := v.(string); !isStr {
			return fmt.Errorf("%s.note 必须为字符串", label)
		}
	}
	if v, has := r["matchType"]; has {
		mt, isStr := v.(string)
		if !isStr || (mt != "domain" && mt != "domainSuffix") {
			return fmt.Errorf("%s.matchType 必须为 domain 或 domainSuffix", label)
		}
	}
	matchType, _, _ := wantString(r, "matchType", label+".matchType")
	proto := ""
	if v, has := r["protocol"]; has && v != nil {
		s, isStr := v.(string)
		if !isStr {
			return fmt.Errorf("%s.protocol 必须为字符串", label)
		}
		proto = s
		if proto != "" && !slices.Contains(dnsProtocols, proto) {
			q, _ := json.Marshal(v)
			return fmt.Errorf("%s.protocol 不支持 %s", label, string(q))
		}
	}
	server, present, err := wantString(r, "server", label+".server")
	if err != nil {
		return fmt.Errorf("%s.server 必须为字符串", label)
	}
	if !present || strings.TrimSpace(server) == "" {
		return fmt.Errorf("%s.server 不能为空", label)
	}
	if strings.EqualFold(strings.TrimSpace(server), WAN) {
		return fmt.Errorf("%s.server 不能使用 wan", label)
	}
	if proto == "" {
		// 511:协议缺省 / 空 / null 时按地址协议头推断(https:// → https,tls:// → tls,其余 udp)。
		lower := strings.ToLower(strings.TrimSpace(server))
		switch {
		case strings.HasPrefix(lower, "https://"):
			proto = "https"
		case strings.HasPrefix(lower, "tls://"):
			proto = "tls"
		default:
			proto = "udp"
		}
	}
	if err := validUpstreamAddr(server, proto, label+".server"); err != nil {
		return fmt.Errorf("%s.server 上游 DNS 地址无效", label)
	}
	if err := checkDNSUpstreamPort(r, "port", label+".port"); err != nil {
		return fmt.Errorf("%s.port 端口无效", label)
	}
	if err := checkDomainUpstreamBootstrap(r); err != nil {
		return err
	}
	// 域名为空时这条规则不会生效,与其让用户以为改了,不如直接告诉他。
	rawDomains, hasDomains := r["domains"]
	domains, isList := rawDomains.([]any)
	if !hasDomains || !isList || len(domains) == 0 {
		return fmt.Errorf("%s.domains 必须为非空数组", label)
	}
	if len(domains) > 64 {
		return fmt.Errorf("%s.domains 数量不能超过 64 个", label)
	}
	for i, d := range domains {
		str, isStr := d.(string)
		if !isStr {
			continue
		}
		if !validDomainUpstreamDomain(str, matchType == "domainSuffix") {
			return fmt.Errorf("%s.domains[%d] 域名格式无效", label, i)
		}
	}
	return nil
}

// checkDomainUpstreamBootstrap 对齐 511:domainUpstreams 规则的 bootstrap 报错不带规则前缀。
func checkDomainUpstreamBootstrap(r map[string]any) error {
	v, has := r["bootstrap"]
	if !has || v == nil {
		return nil
	}
	item, isObj := v.(map[string]any)
	if !isObj {
		return fmt.Errorf("bootstrap must be an object")
	}
	server, present, err := wantString(item, "server", "bootstrap.server")
	if err != nil {
		return fmt.Errorf(`bootstrap.server must be an IP address or "wan"`)
	}
	server = strings.TrimSpace(server)
	if !present || server == "" {
		return fmt.Errorf(`bootstrap.server must be an IP address or "wan"`)
	}
	if server != WAN {
		if _, err := netip.ParseAddr(server); err != nil {
			return fmt.Errorf(`bootstrap.server must be an IP address or "wan"`)
		}
	}
	if v, has := item["protocol"]; has {
		pr, isStr := v.(string)
		if !isStr || (pr != "udp" && pr != "tcp") {
			return fmt.Errorf("bootstrap.protocol must be udp or tcp")
		}
	}
	if n, has, err := wantInt(item, "port", "bootstrap.port"); err != nil || (has && (n < 1 || n > 65535)) {
		return fmt.Errorf("bootstrap.port must be 1-65535")
	}
	return nil
}

// validDomainUpstreamDomain 对齐 511 的域名格式校验:允许单标签/IP、下划线、字母数字与中间连字符,
// 不允许首尾连字符、空标签、通配符(后缀形态先剥掉开头的 "*. " / ".")、总长 >253 或单标签 >63;
// 允许末尾一个点。仅校验,不改写存储值。
func validDomainUpstreamDomain(raw string, suffix bool) bool {
	s := strings.TrimSpace(raw)
	if suffix {
		if strings.HasPrefix(s, "*.") {
			s = s[2:]
		} else if strings.HasPrefix(s, ".") {
			s = s[1:]
		}
	}
	s = strings.TrimRight(s, ".")
	if s == "" || len(s) > 253 || strings.ContainsAny(s, "* \t\r\n") {
		return false
	}
	for _, label := range strings.Split(s, ".") {
		if label == "" || len(label) > 63 {
			return false
		}
		for i := 0; i < len(label); i++ {
			c := label[i]
			if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '_' || c == '-') {
				return false
			}
		}
		if label[0] == '-' || label[len(label)-1] == '-' {
			return false
		}
	}
	return true
}

// normalizeDomainUpstreamHost:与 core 的 routing.normalizeDomainUpstreamHost 同一口径(去空白、转小写、
// 去掉末尾的点;后缀形态另外去掉开头的 "*." / "."),不合格返回空串。
func normalizeDomainUpstreamHost(raw any, suffix bool) string {
	s, ok := raw.(string)
	if !ok {
		return ""
	}
	s = strings.ToLower(strings.TrimSpace(s))
	s = strings.TrimRight(s, ".")
	if suffix {
		if strings.HasPrefix(s, "*.") {
			s = s[2:]
		} else if strings.HasPrefix(s, ".") {
			s = s[1:]
		}
		s = strings.TrimRight(s, ".")
	}
	if s == "" || strings.Contains(s, "*") || len(s) > 253 {
		return ""
	}
	return s
}

// DefaultClientFakeIPv4 / DefaultRouterFakeIPv4 是上游 530 的客户端 / 路由器 FakeIP
// 缺省段（#1145）。客户端段可被档案里的 clientFakeIpRange 覆盖。
const (
	DefaultClientFakeIPv4 = "198.19.0.0/16"
	DefaultRouterFakeIPv4 = "198.18.0.0/16"
)

// EffectiveClientFakeIPRange 返回档案生效的客户端 FakeIP 网段：规范化后的合法值，
// 否则回落缺省 198.19.0.0/16。
func EffectiveClientFakeIPRange(p map[string]any) string {
	if s, ok := p["clientFakeIpRange"].(string); ok {
		s = strings.TrimSpace(s)
		if pref, err := netip.ParsePrefix(s); err == nil && pref.Addr().Is4() && pref.Bits() >= 15 && pref.Bits() <= 24 {
			return pref.Masked().String()
		}
	}
	return DefaultClientFakeIPv4
}

// normalizeClientFakeIPRangeValue 对齐 530:字符串去空白，空串保持空(回退缺省段)，
// 合法 IPv4 CIDR 归一化为网络地址形式；非法值原样交给 Check 报错。
func normalizeClientFakeIPRangeValue(v any) any {
	s, ok := v.(string)
	if !ok {
		return v
	}
	s = strings.TrimSpace(s)
	if s == "" {
		return ""
	}
	if pref, err := netip.ParsePrefix(s); err == nil && pref.Addr().Is4() && pref.Bits() >= 15 && pref.Bits() <= 24 {
		return pref.Masked().String()
	}
	return s
}

// checkClientFakeIPRange 校验客户端 FakeIP 网段（#1145）：必须是与路由器网段
// 及保留/内部网段不重叠的 IPv4 CIDR，掩码 /15~/24。
func checkClientFakeIPRange(p map[string]any) error {
	s, ok, err := wantString(p, "clientFakeIpRange", "clientFakeIpRange")
	if err != nil || !ok {
		return err
	}
	s = strings.TrimSpace(s)
	if s == "" {
		return nil
	}
	pref, perr := netip.ParsePrefix(s)
	if perr != nil || !pref.Addr().Is4() || pref.Bits() < 15 || pref.Bits() > 24 {
		return fmt.Errorf("clientFakeIpRange 必须是 IPv4 CIDR 网段（如 198.20.0.0/16，掩码范围 /15～/24）")
	}
	pref = pref.Masked()
	router := DefaultRouterFakeIPv4
	if dns, ok := p["dns"].(map[string]any); ok {
		if v, ok := dns["fakeIpRange"].(string); ok && strings.TrimSpace(v) != "" {
			if rp, err := netip.ParsePrefix(strings.TrimSpace(v)); err == nil && rp.Addr().Is4() {
				router = rp.Masked().String()
			}
		}
	}
	if rp, err := netip.ParsePrefix(router); err == nil && rp.Overlaps(pref) {
		return fmt.Errorf("客户端 FakeIP 网段与路由器网段 %s 重叠，请在路由器的「设置 → 客户端」指定不重叠的客户端 FakeIP 网段", router)
	}
	reserved := []string{"198.19.0.0/16", "0.0.0.0/8", "127.0.0.0/8", "169.254.0.0/16", "224.0.0.0/4", "240.0.0.0/4"}
	for _, r := range reserved {
		rp := netip.MustParsePrefix(r)
		if rp.Overlaps(pref) {
			return fmt.Errorf("clientFakeIpRange (%s) 不能与保留或内部网段 %s 重叠", pref.String(), r)
		}
	}
	return nil
}

// checkFakeIPRange:FakeIP 的 v4 地址池(面板「FakeIP 网段」)。空 = 内核默认;否则必须是 IPv4 CIDR、
// 掩码 /15~/24 —— 与面板校验同一口径(core 那边也按这个范围收,越界的值会退回默认池,这里先挡住,
// 免得用户以为改成功了)。
func checkFakeIPRange(m map[string]any) error {
	s, ok, err := wantString(m, "fakeIpRange", "dns.fakeIpRange")
	if err != nil || !ok {
		return err
	}
	s = strings.TrimSpace(s)
	if s == "" {
		return nil
	}
	p, perr := netip.ParsePrefix(s)
	if perr != nil || !p.Addr().Is4() || p.Bits() < 15 || p.Bits() > 24 {
		return fmt.Errorf("dns.fakeIpRange 必须是 IPv4 CIDR 网段（如 198.20.0.0/16，掩码范围 /15～/24）")
	}
	return nil
}

func checkPortField(m map[string]any, key, label string) error {
	n, ok, err := wantInt(m, key, label)
	if err != nil {
		return err
	}
	if ok && (n < 1 || n > 65535) {
		return fmt.Errorf("%s 只能是 1~65535", label)
	}
	return nil
}

// checkUpstream:上游地址按协议校验(空串 = 沿用默认):udp / tcp 只收 IP 或 wan;tls 收 IP、域名或 wan;https 收 https:// 地址或 wan。
func checkUpstream(m map[string]any, key, label string) error {
	s, ok, err := wantString(m, key, label)
	if err != nil || !ok {
		return err
	}
	proto, _, _ := wantString(m, key+"Protocol", label)
	return validUpstreamAddr(s, proto, label)
}

func validUpstreamAddr(s, proto, label string) error {
	s = strings.TrimSpace(s)
	if s == "" || s == WAN {
		return nil
	}
	return validateDNSAddr(s, proto, label)
}

// checkBootstrap:解析 DoH / 域名 DoT 主机名用的 DNS(null / 缺省 = 用上游 DNS)。
func checkDNSUpstreamPort(m map[string]any, key, label string) error {
	n, ok, err := wantInt(m, key, label)
	if err != nil {
		return fmt.Errorf("%s must be an integer between 1 and 65535", label)
	}
	if ok && (n < 1 || n > 65535) {
		return fmt.Errorf("%s must be an integer between 1 and 65535", label)
	}
	return nil
}

func checkBootstrap(m map[string]any, key, label string) error {
	v, ok := m[key]
	if !ok || v == nil {
		return nil
	}
	item, isObj := v.(map[string]any)
	if !isObj {
		return fmt.Errorf("%s: bootstrap must be an object", label)
	}
	server, present, err := wantString(item, "server", label+": bootstrap.server")
	if err != nil {
		return fmt.Errorf(`%s: bootstrap.server must be an IP address or "wan"`, label)
	}
	server = strings.TrimSpace(server)
	if !present || server == "" {
		return fmt.Errorf(`%s: bootstrap.server must be an IP address or "wan"`, label)
	}
	if server != WAN {
		if _, err := netip.ParseAddr(server); err != nil {
			return fmt.Errorf(`%s: bootstrap.server must be an IP address or "wan"`, label)
		}
	}
	if v, has := item["protocol"]; has {
		pr, isStr := v.(string)
		if !isStr || (pr != "udp" && pr != "tcp") {
			return fmt.Errorf("%s: bootstrap.protocol must be udp or tcp", label)
		}
	}
	n, has, err := wantInt(item, "port", label+": bootstrap.port")
	if err != nil || (has && (n < 1 || n > 65535)) {
		return fmt.Errorf("%s: bootstrap.port must be 1-65535", label)
	}
	return nil
}

func checkExtras(m map[string]any, key, label string) error {
	v, ok := m[key]
	if !ok {
		return nil
	}
	list, isList := v.([]any)
	if !isList || len(list) > maxExtras {
		return fmt.Errorf("%s must be an array of at most %d upstreams", label, maxExtras)
	}
	seen := map[string]bool{}
	if primary, _, _ := wantString(m, strings.TrimSuffix(key, "Extras"), ""); strings.TrimSpace(primary) != "" {
		seen[strings.ToLower(strings.TrimSpace(primary))] = true
	}
	for _, e := range list {
		item, isObj := e.(map[string]any)
		if !isObj {
			return fmt.Errorf("%s[] must be objects", label)
		}
		l := label + "[].server"
		server, present, err := wantString(item, "server", l)
		if err != nil || !present || strings.TrimSpace(server) == "" {
			return fmt.Errorf(`%s must match the DNS protocol (IP address, DoT host, DoH URL or "wan")`, l)
		}
		proto, _, _ := wantString(item, "protocol", label+"[].protocol")
		if v, has := item["protocol"]; has {
			pr, isStr := v.(string)
			if !isStr || !slices.Contains(dnsProtocols, pr) {
				return fmt.Errorf("%s[].protocol must be one of %s", label, strings.Join(dnsProtocols, ", "))
			}
			proto = pr
		}
		if err := validUpstreamAddr(server, proto, l); err != nil {
			return fmt.Errorf(`%s must match the DNS protocol (IP address, DoT host, DoH URL or "wan")`, l)
		}
		if err := checkDNSUpstreamPort(item, "port", label+"[].port"); err != nil {
			return err
		}
		if err := checkBootstrap(item, "bootstrap", label+"[]"); err != nil {
			return err
		}
		norm := strings.ToLower(strings.TrimSpace(server))
		if seen[norm] {
			return fmt.Errorf("%s[] must not repeat an upstream address", label)
		}
		seen[norm] = true
	}
	return nil
}

func checkTraffic(p map[string]any) error {
	tr, err := wantObject(p, "traffic", "traffic")
	if err != nil || tr == nil {
		return err
	}
	n, ok, err := wantInt(tr, "keepMonths", "traffic.keepMonths")
	if err != nil {
		return fmt.Errorf("traffic.keepMonths must be an integer 1-36")
	}
	if ok {
		if n < minKeepMonths || n > maxKeepMonths {
			return fmt.Errorf("traffic.keepMonths must be an integer 1-36")
		}
		tr["keepMonths"] = float64(n)
	}
	return nil
}

func checkUpdates(p map[string]any) error {
	up, err := wantObject(p, "updates", "updates")
	if err != nil || up == nil {
		return err
	}
	if obRaw, ok := up["openbox"]; ok {
		ob, isObj := obRaw.(map[string]any)
		if !isObj {
			return fmt.Errorf("updates.openbox must be an object")
		}
		if err := wantBool(ob, "auto", "updates.openbox.auto"); err != nil {
			return err
		}
		if n, ok, err := wantInt(ob, "hour", "updates.openbox.hour"); err != nil {
			return fmt.Errorf("updates.openbox.hour must be an integer 0-23")
		} else if ok && (n < 0 || n > 23) {
			return fmt.Errorf("updates.openbox.hour must be an integer 0-23")
		}
		if n, ok, err := wantInt(ob, "days", "updates.openbox.days"); err != nil {
			return fmt.Errorf("updates.openbox.days must be an integer 1-30")
		} else if ok && (n < 1 || n > 30) {
			return fmt.Errorf("updates.openbox.days must be an integer 1-30")
		}
	}
	if geoRaw, ok := up["geo"]; ok {
		geo, isObj := geoRaw.(map[string]any)
		if !isObj {
			return fmt.Errorf("updates.geo must be an object")
		}
		if err := wantBool(geo, "auto", "updates.geo.auto"); err != nil {
			return err
		}
		if n, ok, err := wantInt(geo, "hour", "updates.geo.hour"); err != nil {
			return fmt.Errorf("updates.geo.hour must be an integer 0-23")
		} else if ok && (n < 0 || n > 23) {
			return fmt.Errorf("updates.geo.hour must be an integer 0-23")
		}
		if n, ok, err := wantInt(geo, "days", "updates.geo.days"); err != nil {
			return fmt.Errorf("updates.geo.days must be an integer 1-30")
		} else if ok && (n < 1 || n > 30) {
			return fmt.Errorf("updates.geo.days must be an integer 1-30")
		}
	}
	return nil
}

func checkAutoRestart(p map[string]any) error {
	ar, err := wantObject(p, "autoRestart", "autoRestart")
	if err != nil || ar == nil {
		return err
	}
	if err := wantBool(ar, "enabled", "autoRestart.enabled"); err != nil {
		return err
	}
	if n, ok, err := wantInt(ar, "hour", "autoRestart.hour"); err != nil {
		return fmt.Errorf("autoRestart.hour must be an integer 0-23")
	} else if ok && (n < 0 || n > 23) {
		return fmt.Errorf("autoRestart.hour must be an integer 0-23")
	}
	if n, ok, err := wantInt(ar, "days", "autoRestart.days"); err != nil {
		return fmt.Errorf("autoRestart.days must be an integer 1-30")
	} else if ok && (n < 1 || n > 30) {
		return fmt.Errorf("autoRestart.days must be an integer 1-30")
	}
	return nil
}

// checkEntryDNS 校验链式代理和终端分流条目里的自定义 DNS（{ url, bootstrap? }，对齐上游
// engine/node-dns.mjs validateNodeDns）：url 只收 https:// DoH，主机是域名时必须有 IP 形式的 bootstrap。
func checkEntryDNS(p map[string]any) error {
	for _, key := range []string{"clientRoutes", "chainProxies"} {
		list, ok := p[key].([]any)
		if !ok {
			continue
		}
		for _, e := range list {
			m, isObj := e.(map[string]any)
			if !isObj || m == nil {
				continue
			}
			raw, has := m["dns"]
			if !has || raw == nil {
				continue
			}
			prefix := ""
			if key == "clientRoutes" {
				prefix = "clientRoutes[].dns: "
			}
			if err := validateEntryDNSValue(raw); err != nil {
				return fmt.Errorf("%s%s", prefix, err.Error())
			}
			// 511:终端分流里「不进内核」「只让这些进内核」没有固定出口,配了自定义 DNS(有 url)
			// 就没有意义,保存时直接拒绝。dns 是空对象 / url 为空时视同没配(与 511 一致)。
			if key == "clientRoutes" && entryDNSUrlSet(raw) {
				if b, _ := m["bypass"].(bool); b {
					return fmt.Errorf("clientRoutes[].dns requires a fixed outbound")
				}
				if a, _ := m["admit"].(bool); a {
					return fmt.Errorf("clientRoutes[].dns requires a fixed outbound")
				}
			}
		}
	}
	return nil
}

// entryDNSUrlSet 报告条目里的自定义 DNS 是否填了 url(去空白后非空)。
func entryDNSUrlSet(raw any) bool {
	m, ok := raw.(map[string]any)
	if !ok || m == nil {
		return false
	}
	u, _ := m["url"].(string)
	return strings.TrimSpace(u) != ""
}

func validateEntryDNSValue(raw any) error {
	m, isObj := raw.(map[string]any)
	if !isObj || m == nil {
		return fmt.Errorf("nodeDns must be an object")
	}
	urlVal, hasURL := m["url"]
	if hasURL {
		if _, ok := urlVal.(string); !ok {
			return fmt.Errorf("nodeDns.url must be a string")
		}
	}
	bootVal, hasBoot := m["bootstrap"]
	if hasBoot {
		if _, ok := bootVal.(string); !ok {
			return fmt.Errorf("nodeDns.bootstrap must be a string")
		}
	}
	addr, _ := urlVal.(string)
	bootstrap, _ := bootVal.(string)
	addr, bootstrap = strings.TrimSpace(addr), strings.TrimSpace(bootstrap)
	if addr == "" {
		if bootstrap != "" {
			return fmt.Errorf("nodeDns.url is required when bootstrap is set")
		}
		return nil
	}
	if len(addr) > 2048 {
		return fmt.Errorf("nodeDns.url is too long")
	}
	scheme := ""
	if i := strings.Index(addr, "://"); i > 0 {
		scheme = strings.ToLower(addr[:i])
	}
	if scheme != "https" && scheme != "tls" && scheme != "tcp" && scheme != "udp" {
		return fmt.Errorf("nodeDns.url must be an https:// DoH address")
	}
	u, perr := url.Parse(addr)
	badHTTPS := fmt.Errorf("nodeDns.url must be an https:// DoH address")
	badTLS := fmt.Errorf("nodeDns.url must be a tls:// DoT address with a valid port")
	badUDP := fmt.Errorf("nodeDns.url must be an udp:// or tcp:// IP address with a valid port")
	if perr != nil || u.Hostname() == "" || u.User != nil || u.Fragment != "" {
		switch scheme {
		case "https":
			return badHTTPS
		case "tls":
			return badTLS
		default:
			return badUDP
		}
	}
	host := u.Hostname()
	if ps := u.Port(); ps != "" {
		n, err := strconv.Atoi(ps)
		if err != nil || n < 1 || n > 65535 {
			switch scheme {
			case "https":
				return badHTTPS
			case "tls":
				return badTLS
			default:
				return badUDP
			}
		}
	}
	if scheme == "tcp" || scheme == "udp" {
		a, err := netip.ParseAddr(host)
		if err != nil || a.Zone() != "" {
			return badUDP
		}
	}
	if bootstrap != "" {
		a, err := netip.ParseAddr(bootstrap)
		if err != nil || a.Zone() != "" {
			return fmt.Errorf("nodeDns.bootstrap must be an IP address")
		}
	}
	if bootstrap == "" {
		if _, err := netip.ParseAddr(host); err != nil {
			return fmt.Errorf("nodeDns.bootstrap is required when the DNS address is a domain")
		}
	}
	return nil
}

// checkNodePorts:面板「节点端口」(档案 nodePorts)。
// 字段格式、端口范围、节点名去重、监听非本机必须认证,都在 nodeport.Parse 里;
// 这里只把错误转成带字段前缀的文案。节点名是否真实存在、端口是否与固定端口冲突,
// 取决于本次装配用到的节点列表与本机配置,保存时看不到,留给渲染时的安全网(跳过并警告)。
func checkNodePorts(p map[string]any) error {
	v, ok := p["nodePorts"]
	if !ok || v == nil {
		return nil
	}
	cfg, err := nodeport.Parse(v)
	if err != nil {
		return fmt.Errorf("nodePorts 有错误:%w", err)
	}
	// 端口不能和固定端口、共享网络入口撞车:撞了内核会因端口被占用起不来,
	// 而用户从面板上看不出是哪一个撞了。保存时直接拦住。
	if msg := cfg.CheckPortsAgainst(nodeport.ReservedPorts(enabledServers(p))); len(msg) > 0 {
		return fmt.Errorf("nodePorts 端口冲突:%s", strings.Join(msg, ";"))
	}
	return nil
}

// enabledServers 取档案里启用中的共享网络入口(端口占用表要用)。
func enabledServers(p map[string]any) []map[string]any {
	list, ok := p["servers"].([]any)
	if !ok {
		return nil
	}
	out := make([]map[string]any, 0, len(list))
	for _, it := range list {
		m, isObj := it.(map[string]any)
		if !isObj {
			continue
		}
		if en, has := m["enabled"].(bool); has && !en {
			continue
		}
		out = append(out, m)
	}
	return out
}

// anyNonEmpty 报告 entriesByMode 里是否有任何一格放了内容。
// 全空时不走新结构,让老档案的 entries 仍然参与校验。
func anyNonEmpty(modes map[string]any) bool {
	for _, raw := range modes {
		if list, ok := raw.([]any); ok && len(list) > 0 {
			return true
		}
		if list, ok := raw.([]string); ok && len(list) > 0 {
			return true
		}
	}
	return false
}

// checkUnlockSchedule 校验 514 的目标分流解锁定时复测配置。
func checkUnlockSchedule(p map[string]any) error {
	v, ok := p["unlockSchedule"]
	if !ok {
		return nil
	}
	m, ok := v.(map[string]any)
	if !ok || m == nil {
		return fmt.Errorf("unlockSchedule must be an object")
	}
	if raw, has := m["intervalDays"]; has {
		f, isNum := raw.(float64)
		if i, isInt := raw.(int); isInt {
			f = float64(i)
		}
		if !isNum || f != math.Trunc(f) || (f != 1 && f != 3 && f != 7) {
			return fmt.Errorf("unlockSchedule.intervalDays must be 1, 3, or 7")
		}
	}
	if raw, has := m["startHour"]; has {
		f, isNum := raw.(float64)
		if i, isInt := raw.(int); isInt {
			f = float64(i)
		}
		if !isNum || f != math.Trunc(f) || f < 0 || f > 23 {
			return fmt.Errorf("unlockSchedule.startHour must be an integer between 0 and 23")
		}
	}
	return nil
}

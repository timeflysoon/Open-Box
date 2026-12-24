package subs

import (
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"
	"unicode"

	"github.com/timeflysoon/Open-Box/backend/internal/sub"
)

// 改名规则对应前端 OpenboxRenameOptions(panel/src/api/openbox.ts)和规则编辑器
// (components/subscription/RenameRulesEditor.vue)。前端是规格:
//   - 过滤关键词命中原名 → 整条不导入;逐条禁用(按原名)→ 不导入也不占序号。
//   - 地区:regionDict 按顺序找第一个有关键词命中原名的条目,顺序即优先级;命中后记下它的国家代码(regionCode),
//     重命名总开关关掉时也照常识别(国旗、按地区选成员的节点组要用)。
//   - 特征:featureKeywords 里第一个命中的词,转大写写进名字(只取第一个)。旧档案的 featureDict 会被扁平化。
//   - 命名:template 里的 {region} {feature} {seq};没有特征时 {feature} 连同相邻一个「-」一起去掉;
//     没识别出地区用 unknownLabel;序号在同一个(地区, 特征)内从 1 数,按 seqPad 补零;手工改过名的节点不参与编号。
//   - 订阅名前缀:usePrefix 时在最前面加「订阅名 | 」。
//   - 节点名必须全局唯一(内核出站重名会报错):重名的加序号而不是拒绝。
// 关键词一律不区分大小写;只有字母数字、不超过 3 个字符的 ASCII 词(hk、us、2x ...)要求前后不是字母,
// 免得 us 命中 Russia、de 命中 Sweden。

const (
	defaultTemplate     = "{region}-{feature}-{seq}"
	defaultUnknownLabel = "其他"
	defaultSeqPad       = 2
	maxSeqPad           = 100000
)

type regionEntry struct {
	code     string
	name     string
	keywords []string
}

// 与前端 rename-defaults.ts 的默认值一致:前端在没存过规则时用它们预填编辑器,后端对缺失的项用同一份。
var (
	defaultRegionDict = buildDefaultRegionDict()
	// 与面板 rename-defaults.ts 同一份,词表和顺序都照上游 v0.1.488
	defaultFeatureKeywords = []string{"iepl", "iplc", "ipv6", "专线", "家宽", "2x",
		"tud", "vm", "ALi", "AnGe", "zo", "org", "yy", "RN", "0.5"}
	defaultExcludeKeywords = []string{"官网", "工单", "客服", "下载", "失效", "复制", "客户端",
		"如果", "网站", "剩余", "套餐", "重置", "到期", "流量"}
)

type renameOpts struct {
	enabled         bool
	template        string
	unknownLabel    string
	seqPad          int
	regions         []regionEntry
	featureKeywords []string
	excludeKeywords []string
	disabled        map[string]bool
	overrides       map[string]string
	usePrefix       bool
}

// buildDefaultRegionDict:前 9 个与上游 v0.1.462 DEFAULT_REGION_DICT 同序(US,HK,JP,SG,TW,KR,GB,DE,CN),
// 其余国家按 fallbackRegionDict 顺序补在后面,保证识别覆盖和排序口径与 511 一致。
func buildDefaultRegionDict() []regionEntry {
	first := []regionEntry{
		{"US", "美国", []string{"us", "united states", "america", "美国", "美國", "洛杉矶", "洛杉磯", "硅谷", "圣何塞", "西雅图", "纽约"}},
		{"HK", "香港", []string{"hk", "hong kong", "hongkong", "香港", "深港"}},
		{"JP", "日本", []string{"jp", "japan", "日本", "东京", "東京", "大阪"}},
		{"SG", "新加坡", []string{"sg", "singapore", "新加坡", "狮城", "獅城"}},
		{"TW", "台湾", []string{"tw", "taiwan", "台湾", "台灣", "臺灣", "台北"}},
		{"KR", "韩国", []string{"kr", "korea", "韩国", "韓國", "首尔", "首爾"}},
		{"GB", "英国", []string{"uk", "gb", "united kingdom", "britain", "英国", "英國", "伦敦", "倫敦"}},
		{"DE", "德国", []string{"de", "germany", "德国", "德國", "法兰克福", "法蘭克福"}},
		{"CN", "中国", []string{"cn", "china", "中国", "中國", "回国", "回國", "back to china"}},
	}
	seen := map[string]bool{}
	for _, r := range first {
		seen[r.code] = true
	}
	out := append([]regionEntry{}, first...)
	for _, r := range fallbackRegionDict {
		if !seen[r.code] {
			out = append(out, r)
		}
	}
	return out
}

func strList(v any) []string {
	var out []string
	if a, ok := v.([]any); ok {
		for _, e := range a {
			if s, ok := e.(string); ok && strings.TrimSpace(s) != "" {
				out = append(out, strings.TrimSpace(s))
			}
		}
	}
	return out
}

func isTruthy(v any) bool {
	if v == nil {
		return false
	}
	switch x := v.(type) {
	case bool:
		return x
	case float64:
		return x != 0
	case string:
		return x != ""
	}
	return true
}

// featureList 读特征关键词:featureKeywords 按显式值优先(数组即使为空/全无效也不回落);
// 否则扁平化旧 featureDict([{label, keywords}]);都没有/均为假值才用默认值。
func featureList(m map[string]any) []string {
	if v, has := m["featureKeywords"]; has && isTruthy(v) {
		if a, ok := v.([]any); ok {
			return strList(a)
		}
		return nil
	}
	if v, has := m["featureDict"]; has && isTruthy(v) {
		a, ok := v.([]any)
		if !ok {
			return nil
		}
		out := []string{}
		for _, e := range a {
			switch t := e.(type) {
			case string:
				if s := strings.TrimSpace(t); s != "" {
					out = append(out, s)
				}
			case map[string]any:
				out = append(out, coerceStrList(t["keywords"])...)
			}
		}
		return out
	}
	return append([]string(nil), defaultFeatureKeywords...)
}

func coerceStrList(v any) []string {
	a, ok := v.([]any)
	if !ok {
		return nil
	}
	out := []string{}
	for _, e := range a {
		var s string
		switch x := e.(type) {
		case string:
			s = strings.TrimSpace(x)
		case bool:
			s = strconv.FormatBool(x)
		case float64:
			s = strconv.FormatFloat(x, 'f', -1, 64)
		}
		if s != "" {
			out = append(out, s)
		}
	}
	return out
}

func scalarText(v any) string {
	switch x := v.(type) {
	case string:
		return x
	case bool:
		return strconv.FormatBool(x)
	case float64:
		return strconv.FormatFloat(x, 'f', -1, 64)
	}
	return ""
}

func regionList(m map[string]any) []regionEntry {
	v, has := m["regionDict"]
	if !has || v == nil {
		return defaultRegionDict
	}
	switch x := v.(type) {
	case string:
		if x == "" {
			return defaultRegionDict
		}
	case bool:
		if !x {
			return defaultRegionDict
		}
	case float64:
		if x == 0 {
			return defaultRegionDict
		}
	}
	a, ok := v.([]any)
	if !ok {
		return []regionEntry{}
	}
	out := []regionEntry{}
	for _, e := range a {
		em, ok := e.(map[string]any)
		if !ok {
			continue
		}
		r := regionEntry{keywords: coerceStrList(em["keywords"])}
		r.code = strings.ToUpper(scalarText(em["code"]))
		r.name = scalarText(em["name"])
		if len(r.keywords) == 0 {
			continue
		}
		out = append(out, r)
	}
	return out
}

func parseSeqPad(v any) int {
	if v == nil {
		return defaultSeqPad
	}
	var n float64
	switch x := v.(type) {
	case float64:
		n = x
	case string:
		if f, err := strconv.ParseFloat(strings.TrimSpace(x), 64); err == nil {
			n = f
		}
	case bool:
		if x {
			n = 1
		}
	}
	if math.IsNaN(n) || math.IsInf(n, 0) || n <= 0 {
		return 0
	}
	f := math.Floor(n)
	if f > maxSeqPad {
		f = maxSeqPad
	}
	return int(f)
}

func parseRenameOpts(m map[string]any) renameOpts {
	o := renameOpts{
		enabled: true, disabled: map[string]bool{}, overrides: map[string]string{},
		template: defaultTemplate, unknownLabel: defaultUnknownLabel, seqPad: defaultSeqPad,
	}
	if b, ok := m["enabled"].(bool); ok {
		o.enabled = b
	}
	// 511:template 为 null/空串/false/数字 0 时用默认模板;其余非空值按 fmt.Sprint 原样使用(不裁剪空白)。
	if v, has := m["template"]; has && v != nil {
		keep := true
		switch x := v.(type) {
		case string:
			keep = x != ""
		case bool:
			keep = x
		case float64:
			keep = x != 0 && !math.IsNaN(x)
		}
		if keep {
			o.template = fmt.Sprint(v)
		}
	}
	if v, has := m["unknownLabel"]; has && isTruthy(v) {
		o.unknownLabel = fmt.Sprint(v)
	}
	if v, has := m["seqPad"]; has {
		o.seqPad = parseSeqPad(v)
	}
	o.regions = regionList(m)
	o.featureKeywords = featureList(m)
	// 过滤关键词:假值/null 回默认;真值数组(含空数组)按数组内容(非字符串转文本);真值非数组不过滤。
	if v, has := m["excludeKeywords"]; has && isTruthy(v) {
		if a, ok := v.([]any); ok {
			o.excludeKeywords = coerceStrList(a)
		} else {
			o.excludeKeywords = nil
		}
	} else {
		o.excludeKeywords = append([]string(nil), defaultExcludeKeywords...)
	}
	for _, d := range strList(m["disabled"]) {
		o.disabled[d] = true
	}
	if ov, ok := m["overrides"].(map[string]any); ok {
		for k, v := range ov {
			if s, ok := v.(string); ok && strings.TrimSpace(s) != "" {
				o.overrides[k] = strings.TrimSpace(s)
			}
		}
	}
	if v, has := m["usePrefix"]; has {
		o.usePrefix = isTruthy(v)
	}
	return o
}

// Applied 是改名 / 过滤之后的结果。
type Applied struct {
	Nodes    []sub.Node
	Excluded []string // 被过滤关键词剔除的原名
	Disabled []string // 被逐条禁用的原名
	Preview  []PreviewEntry
}

// PreviewEntry 对应前端 OpenboxRenamePreviewEntry。
type PreviewEntry struct {
	OriginalTag string `json:"originalTag"`
	NewTag      string `json:"newTag"`
	RegionCode  string `json:"regionCode"`
}

// apply 依次做:过滤关键词 → 逐条禁用 → 识别地区 / 特征 → 手工改名或按模板命名 → 订阅名前缀 → 去重。
func apply(nodes []sub.Node, opts renameOpts, subName string, taken map[string]bool) Applied {
	res := Applied{Nodes: []sub.Node{}, Preview: []PreviewEntry{}}
	// taken 只在保存/刷新路径传入(非 nil):那里需要避免与已有节点重名;
	// 预览/node-share 传 nil,511 预览不做重名去重。
	dedup := taken != nil
	used := map[string]bool{}
	seqs := map[string]int{}
	for _, n := range nodes {
		orig := n.OriginalTag
		if orig == "" {
			orig = n.Tag
		}
		if opts.disabled[orig] {
			res.Disabled = append(res.Disabled, orig)
			continue
		}
		if hitsKeyword(orig, opts.excludeKeywords) {
			res.Excluded = append(res.Excluded, orig)
			continue
		}
		lower := normalizeForMatch(orig)
		region := matchRegion(lower, opts.regions)
		if region == nil {
			// 462/511:自定义词典没识别到时回落内置国家目录,排序排在自定义地区之后。
			region = matchRegion(lower, fallbackRegionDict)
		}

		tag := orig
		autoBase := ""
		if ov, ok := opts.overrides[orig]; ok {
			tag = ov // 改过名的不参与序号编号
		} else if opts.enabled {
			label := opts.unknownLabel
			if region != nil {
				label = region.name
			}
			features := []string{}
			for _, kw := range opts.featureKeywords {
				// 462/511:特征关键词用归一化后的子串匹配(不走短码边界)。
				needle := strings.TrimSpace(normalizeForMatch(kw))
				if needle != "" && strings.Contains(lower, needle) {
					shown := strings.ToUpper(kw)
					seen := false
					for _, x := range features {
						if x == shown {
							seen = true
							break
						}
					}
					if !seen {
						features = append(features, shown)
					}
				}
			}
			feature := strings.Join(features, "-")
			keyFeature := ""
			if len(features) > 0 {
				keyFeature = features[0]
			}
			key := label + "\x00" + keyFeature
			seqs[key]++
			seq := padSeq(seqs[key], opts.seqPad)
			pattern := renderTemplatePattern(opts.template, label, feature)
			if t := strings.Replace(pattern, "{seq}", seq, 1); t != "" {
				tag = t
			}
			if strings.Contains(pattern, "{seq}") {
				autoBase = pattern
			}
		}
		if prefix := strings.TrimSpace(subName); opts.usePrefix && prefix != "" {
			mark := prefix + " | "
			if !strings.HasPrefix(tag, mark) {
				tag = mark + tag
			}
			if autoBase != "" && !strings.HasPrefix(autoBase, mark) {
				autoBase = mark + autoBase
			}
		}
		if dedup {
			tag = unique(tag, used, taken)
			used[tag] = true
		}
		n.OriginalTag = orig
		n.Tag = tag
		n.AutoRenameBase = autoBase
		n.RegionCode, n.RegionName = "", ""
		code := ""
		if region != nil {
			code = region.code
			n.RegionCode, n.RegionName = code, region.name
		}
		res.Nodes = append(res.Nodes, n)
		res.Preview = append(res.Preview, PreviewEntry{OriginalTag: orig, NewTag: tag, RegionCode: code})
	}
	if opts.enabled && len(res.Nodes) > 1 {
		// 462/511:按地区词典顺序稳定排序(未识别垫底),组内保持原始顺序;关闭改名时保持原顺序。
		rank := func(orig string) int {
			lower := normalizeForMatch(orig)
			if r := matchRegion(lower, opts.regions); r != nil {
				for i := range opts.regions {
					if &opts.regions[i] == r {
						return i
					}
				}
			}
			if r := matchRegion(lower, fallbackRegionDict); r != nil {
				for i := range fallbackRegionDict {
					if &fallbackRegionDict[i] == r {
						return len(opts.regions) + i
					}
				}
			}
			return 1 << 20
		}
		idx := make([]int, len(res.Nodes))
		for i := range idx {
			idx[i] = i
		}
		sort.SliceStable(idx, func(a, b int) bool {
			ra, rb := rank(res.Nodes[idx[a]].OriginalTag), rank(res.Nodes[idx[b]].OriginalTag)
			if ra != rb {
				return ra < rb
			}
			return idx[a] < idx[b]
		})
		nodes := make([]sub.Node, len(res.Nodes))
		prev := make([]PreviewEntry, len(res.Preview))
		for i, k := range idx {
			nodes[i] = res.Nodes[k]
			if k < len(res.Preview) {
				prev[i] = res.Preview[k]
			}
		}
		res.Nodes, res.Preview = nodes, prev
	}
	return res
}

func padSeq(n, pad int) string {
	s := strconv.Itoa(n)
	for len(s) < pad {
		s = "0" + s
	}
	return s
}

// renderTemplate 把 {region} {feature} {seq} 代入模板。值为空的记号连同相邻的一个「-」去掉,
// 免得出现「美国--01」。
func renderTemplate(tpl, region, feature, seq string) string {
	return strings.Replace(renderTemplatePattern(tpl, region, feature), "{seq}", seq, 1)
}

// renderTemplatePattern 渲染到 {seq} 之前的部分(保留 {seq} 占位),用作节点的
// autoRenameBase:序号漂移后仍是同一个模式,可按前缀/后缀+数字识别同一自动命名节点。
func renderTemplatePattern(tpl, region, feature string) string {
	// 511:每个占位符只替换首次出现;只有 {feature} 为空时连相邻分隔符一起去掉;
	// {region} 为空直接替换为空,不裁剪模板空白。
	if feature == "" {
		tpl = dropToken(tpl, "{feature}")
	} else {
		tpl = strings.Replace(tpl, "{feature}", feature, 1)
	}
	tpl = strings.Replace(tpl, "{region}", region, 1)
	return tpl
}

func dropToken(tpl, tok string) string {
	i := strings.Index(tpl, tok)
	if i < 0 {
		return tpl
	}
	end := i + len(tok)
	isSep := func(b byte) bool {
		switch b {
		case '-', '_', '/', ' ', '\t', '\n', '\r', '\v', '\f':
			return true
		}
		return false
	}
	left := i > 0 && isSep(tpl[i-1])
	right := end < len(tpl) && isSep(tpl[end])
	switch {
	case left && right:
		return tpl[:i] + tpl[end+1:]
	case left:
		return tpl[:i-1] + tpl[end:]
	case right:
		return tpl[:i] + tpl[end+1:]
	default:
		return tpl[:i] + tpl[end:]
	}
}

func normalizeForMatch(text string) string {
	rs := []rune(text)
	var b strings.Builder
	for i := 0; i < len(rs); {
		if i+1 < len(rs) && rs[i] >= 0x1F1E6 && rs[i] <= 0x1F1FF && rs[i+1] >= 0x1F1E6 && rs[i+1] <= 0x1F1FF {
			b.WriteByte(' ')
			b.WriteRune(rune('a' + rs[i] - 0x1F1E6))
			b.WriteRune(rune('a' + rs[i+1] - 0x1F1E6))
			b.WriteByte(' ')
			i += 2
			continue
		}
		b.WriteRune(unicode.ToLower(rs[i]))
		i++
	}
	return b.String()
}

func matchRegion(lowerName string, regions []regionEntry) *regionEntry {
	name := normalizeForMatch(lowerName)
	for i := range regions {
		for _, kw := range regions[i].keywords {
			if hasKeyword(name, normalizeForMatch(kw)) {
				return &regions[i]
			}
		}
	}
	return nil
}

func hitsKeyword(name string, kws []string) bool {
	ln := normalizeForMatch(name)
	for _, k := range kws {
		if hasKeyword(ln, normalizeForMatch(k)) {
			return true
		}
	}
	return false
}

func isLetter(c byte) bool { return c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' }
func isDigit(c byte) bool  { return c >= '0' && c <= '9' }

func shortASCII(kw string) bool {
	if len(kw) < 2 || len(kw) > 3 {
		return false
	}
	for i := 0; i < len(kw); i++ {
		if !isLetter(kw[i]) {
			return false
		}
	}
	return true
}

// hasKeyword:name 和 kw 都已归一化(小写、国旗转文字)。短 ASCII 词(2-3 个字母)要求两侧不是字母;
// cn 后紧跟 2 且 2 后不是数字时不匹配(CN2 线路不是中国节点)。
func hasKeyword(name, kw string) bool {
	if kw == "" {
		return false
	}
	if !shortASCII(kw) {
		return strings.Contains(name, kw)
	}
	for from := 0; from < len(name); {
		i := strings.Index(name[from:], kw)
		if i < 0 {
			return false
		}
		i += from
		end := i + len(kw)
		ok := true
		if i > 0 && isLetter(name[i-1]) {
			ok = false
		}
		if ok && end < len(name) && isLetter(name[end]) {
			ok = false
		}
		if ok && kw == "cn" && end < len(name) && name[end] == '2' {
			if end+1 >= len(name) || !isDigit(name[end+1]) {
				ok = false
			}
		}
		if ok {
			return true
		}
		from = i + 1
	}
	return false
}

func unique(tag string, used, taken map[string]bool) string {
	if !used[tag] && !taken[tag] {
		return tag
	}
	for i := 2; ; i++ {
		c := tag + "-" + strconv.Itoa(i)
		if !used[c] && !taken[c] {
			return c
		}
	}
}

// dedupeNodeTagsWithReserved 对齐上游 526 configapi.DedupeNodeTagsWithReserved:
// 节点池重建/恢复时,节点 tag 与已用 tag 或 reserved(非节点出站名)冲突就追加 -2/-3 后缀。
// 原节点顺序不变,只改冲突项的 tag。
func dedupeNodeTagsWithReserved(nodes []sub.Node, reserved map[string]bool) []sub.Node {
	if len(nodes) == 0 {
		return nodes
	}
	used := make(map[string]bool, len(nodes))
	out := make([]sub.Node, len(nodes))
	for i, n := range nodes {
		tag := n.Tag
		if used[tag] || reserved[tag] {
			tag = unique(tag, used, reserved)
		}
		used[tag] = true
		n.Tag = tag
		out[i] = n
	}
	return out
}

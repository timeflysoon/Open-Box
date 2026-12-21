// Package dnsfilter 是 DNS 域名过滤的设置与状态(对应前端 DnsFilterSettings / DnsFilterStatus)。
//
// 自己的设计,依据前端 api/openbox.ts 的类型和 DnsFilterCard.vue 的用法,没有参照上游。
// 本包目前只管「设置」:校验、规整、从档案里读出来、拼出状态。名单的下载 / 解析 / 应用、
// 查询记录和统计是 STATUS.md 里 dns-filter* 的后续几条,做的时候再往这里加。
package dnsfilter

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/url"
	"strconv"
	"strings"
	"unicode"
)

// 上限:设置存在档案里,整份档案的请求体上限是 1 MiB,这里把各项压在远低于它的范围内。
const (
	MaxLists        = 8
	MaxAllowDomains = 500
	maxIDLen        = 64
	maxNameLen      = 80 // 前端输入框 maxlength=80(按字符数)
	maxURLLen       = 2048
	maxDomainLen    = 253
	maxLabelLen     = 63
	MaxAutoDays     = 30
)

// List 是一条名单(订阅链接)。
type List struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	URL     string `json:"url"`
	Enabled bool   `json:"enabled"`
}

// AutoUpdate 是名单自动更新计划:每 Days 天、在本地时间 Hour 点更新一次。
type AutoUpdate struct {
	Enabled bool `json:"enabled"`
	Days    int  `json:"days"`
	Hour    int  `json:"hour"`
}

// Settings 是用户保存的过滤设置。
type Settings struct {
	Enabled      bool       `json:"enabled"`
	Lists        []List     `json:"lists"`
	AllowDomains []string   `json:"allowDomains"`
	AutoUpdate   AutoUpdate `json:"autoUpdate"`
}

// Default 返回关闭状态的默认设置(与 profile.DefaultDNS 里的 filter 一致)。
func Default() Settings {
	return Settings{
		Lists: []List{{
			ID: "anti-ad", Name: "anti-AD", URL: "https://anti-ad.net/easylist.txt", Enabled: true,
		}},
		AllowDomains: []string{},
		AutoUpdate:   AutoUpdate{Days: 1, Hour: 4},
	}
}

// ParseSettings 按 511 实测的 PUT /dns-filter 口径校验并规整设置。
// 提示语与 JSON 解析错误都对齐 511;allowDomains 保持原样(511 不转小写、允许 IP 和通配符)。
// autoInt 接受整数数字或数字字符串(511 实测 days:"1" 也接受)。
func autoInt(v any) (int, bool) {
	switch x := v.(type) {
	case float64:
		if x == math.Trunc(x) {
			return int(x), true
		}
	case string:
		n, err := strconv.Atoi(strings.TrimSpace(x))
		if err == nil {
			return n, true
		}
	}
	return 0, false
}

func ParseSettings(raw []byte) (Settings, error) {
	if len(strings.TrimSpace(string(raw))) == 0 {
		return Settings{}, errors.New("dns.filter must be an object")
	}
	var v any
	if err := json.Unmarshal(raw, &v); err != nil {
		return Settings{}, err
	}
	m, ok := v.(map[string]any)
	if !ok {
		return Settings{}, errors.New("dns.filter must be an object")
	}
	enabled, ok := m["enabled"].(bool)
	if !ok {
		return Settings{}, errors.New("dns.filter.enabled must be a boolean")
	}
	out := Default()
	out.Enabled = enabled
	out.Lists = []List{}
	out.AllowDomains = []string{}

	if auRaw, exists := m["autoUpdate"]; exists {
		au, ok := auRaw.(map[string]any)
		if !ok {
			return Settings{}, errors.New("dns.filter.autoUpdate must be an object")
		}
		if vv, has := au["enabled"]; has {
			b, ok := vv.(bool)
			if !ok {
				return Settings{}, errors.New("dns.filter.autoUpdate.enabled must be a boolean")
			}
			out.AutoUpdate.Enabled = b
		}
		if vv, has := au["days"]; has {
			f, ok := autoInt(vv)
			if !ok || f < 1 || f > 30 {
				return Settings{}, errors.New("dns.filter.autoUpdate.days must be an integer 1-30")
			}
			out.AutoUpdate.Days = int(f)
		}
		if vv, has := au["hour"]; has {
			f, ok := autoInt(vv)
			if !ok || f < 0 || f > 23 {
				return Settings{}, errors.New("dns.filter.autoUpdate.hour must be an integer 0-23")
			}
			out.AutoUpdate.Hour = int(f)
		}
	}

	lv, exists := m["lists"]
	if !exists {
		return Settings{}, errors.New("过滤名单格式无效")
	}
	arr, ok := lv.([]any)
	if !ok {
		return Settings{}, errors.New("过滤名单格式无效")
	}
	seenID := map[string]bool{}
	for _, item := range arr {
		lm, ok := item.(map[string]any)
		if !ok {
			return Settings{}, errors.New("过滤名单格式无效")
		}
		id, _ := lm["id"].(string)
		if !validListID(id) || seenID[id] {
			return Settings{}, errors.New("过滤名单 id 无效或重复")
		}
		seenID[id] = true
		name, _ := lm["name"].(string)
		if strings.TrimSpace(name) == "" || len([]rune(name)) > maxNameLen {
			return Settings{}, errors.New("请填写名单名称（最多 80 字）")
		}
		en, ok := lm["enabled"].(bool)
		if !ok {
			return Settings{}, errors.New("名单 enabled 必须是布尔值")
		}
		us, _ := lm["url"].(string)
		pu, perr := url.Parse(strings.TrimSpace(us))
		if perr != nil || (pu.Scheme != "http" && pu.Scheme != "https") || pu.Host == "" || pu.Hostname() == "" || pu.User != nil || len(us) > maxURLLen {
			return Settings{}, errors.New("名单地址必须是 HTTP / HTTPS 网址,且不能包含用户名或密码")
		}
		out.Lists = append(out.Lists, List{ID: id, Name: strings.TrimSpace(name), URL: strings.TrimSpace(us), Enabled: en})
	}

	av, exists := m["allowDomains"]
	if !exists {
		return Settings{}, errors.New("放行域名格式无效")
	}
	allow, ok := av.([]any)
	if !ok {
		return Settings{}, errors.New("放行域名格式无效")
	}
	for _, item := range allow {
		dom, ok := item.(string)
		if !ok || !validAllowDomain511(dom) {
			return Settings{}, errors.New("放行域名应为 example.com 或 *.example.com")
		}
		out.AllowDomains = append(out.AllowDomains, dom)
	}
	return out, nil
}

func validListID(s string) bool {
	if len(s) < 1 || len(s) > 40 {
		return false
	}
	for _, c := range s {
		switch {
		case c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z', c >= '0' && c <= '9', c == '_', c == '-':
		default:
			return false
		}
	}
	return true
}

// validAllowDomain511 对齐 511 实测:允许 *. 前缀、IP、下划线、Unicode 大小写字母;不接受空标签、
// 连字符开头/结尾、空格、端口、路径、不含点的裸词。
func validAllowDomain511(s string) bool {
	if s == "" || len(s) > 253 {
		return false
	}
	host := strings.TrimPrefix(s, "*.")
	if host == "" || !strings.Contains(host, ".") {
		return false
	}
	for _, label := range strings.Split(host, ".") {
		r := []rune(label)
		if len(r) == 0 || r[0] == '-' || r[len(r)-1] == '-' {
			return false
		}
		for _, c := range r {
			if unicode.IsLetter(c) || unicode.IsDigit(c) || c == '_' || c == '-' {
				continue
			}
			return false
		}
	}
	return true
}

// FromProfile 从档案的 dns.filter 取出设置。读不出来(缺失、类型不对)的部分取默认值,
// 不报错:这是读路径,档案里的内容在写入时已经校验过。
func FromProfile(p map[string]any) Settings {
	dns, _ := p["dns"].(map[string]any)
	f, _ := dns["filter"].(map[string]any)
	out := Default()
	if f == nil {
		return out
	}
	b, err := json.Marshal(f)
	if err != nil {
		return out
	}
	var s Settings
	if json.Unmarshal(b, &s) != nil {
		return out
	}
	if s.Lists == nil {
		s.Lists = []List{}
	}
	if s.AllowDomains == nil {
		s.AllowDomains = []string{}
	}
	if s.AutoUpdate.Days < 1 {
		s.AutoUpdate.Days = 1
	}
	return s
}

// ToMap 转成能直接放进档案补丁的形状(数字用 float64,与 JSON 解码一致)。
func (s Settings) ToMap() map[string]any {
	lists := make([]any, 0, len(s.Lists))
	for _, l := range s.Lists {
		lists = append(lists, map[string]any{"id": l.ID, "name": l.Name, "url": l.URL, "enabled": l.Enabled})
	}
	allow := make([]any, 0, len(s.AllowDomains))
	for _, d := range s.AllowDomains {
		allow = append(allow, d)
	}
	return map[string]any{
		"enabled":      s.Enabled,
		"lists":        lists,
		"allowDomains": allow,
		"autoUpdate": map[string]any{
			"enabled": s.AutoUpdate.Enabled,
			"days":    float64(s.AutoUpdate.Days),
			"hour":    float64(s.AutoUpdate.Hour),
		},
	}
}

// ListStat 对应前端 DnsFilterStatus.lists 里的一项(名单下载解析后的统计)。
type ListStat struct {
	URL                 string   `json:"url,omitempty"`
	Path                string   `json:"path,omitempty"`
	Hash                string   `json:"hash,omitempty"`
	Count               int      `json:"count"`
	Unsupported         int      `json:"unsupported"`
	UnsupportedExamples []string `json:"unsupportedExamples,omitempty"`
	UpdatedAt           int64    `json:"updatedAt"`
	Error               string   `json:"error,omitempty"`
	FailedAt            int64    `json:"failedAt,omitempty"`
	FailedUrl           string   `json:"failedUrl,omitempty"`
}

// Applied 对应前端 DnsFilterStatus.applied:上次应用时的开关和设置指纹。
type Applied struct {
	Enabled bool   `json:"enabled"`
	Key     string `json:"key"`
}

// Status 对应前端 DnsFilterStatus。
type Status struct {
	Settings  Settings            `json:"settings"`
	Lists     map[string]ListStat `json:"lists"`
	Pending   bool                `json:"pending"`
	Applied   *Applied            `json:"applied"`
	Busy      bool                `json:"busy"`
	Connected bool                `json:"connected"`
	// QueryLog 与部署元数据 dnsmasqQueryLog 同源:active 是否在记,reason 没在记的原因(空=没有原因)。
	QueryLog *QueryLog `json:"queryLog"`
}

// QueryLog 对应前端 DnsFilterQueryLog:Reason 为 user 表示日志去向被用户另行设置(后端不覆盖),
// failed 表示加日志后 dnsmasq 起不来、已自动去掉。Syslog 前端用来表示「用户的日志去了系统日志、后端读得到」,
// 后端目前不读系统日志,所以恒不带。
type QueryLog struct {
	Active bool   `json:"active"`
	Reason string `json:"reason"`
	Syslog bool   `json:"syslog,omitempty"`
}

// BuildStatus 拼出状态。名单还不会下载(lists 恒为空)、还没有应用过(applied 为 null)、
// 查询日志要由 Service 接上才有 connected(这里恒为假);所以「待应用」只看开关:开着就是还没生效。
func BuildStatus(s Settings) Status {
	return Status{
		Settings: s,
		Lists:    map[string]ListStat{},
		Pending:  s.Enabled,
		QueryLog: &QueryLog{},
	}
}

func validID(s string) bool {
	for _, c := range s {
		switch {
		case c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z', c >= '0' && c <= '9', c == '_', c == '.', c == '-':
		default:
			return false
		}
	}
	return true
}

func checkListURL(s string) error {
	if s == "" {
		return errors.New("不能为空")
	}
	if len(s) > maxURLLen {
		return fmt.Errorf("太长(最多 %d 个字符)", maxURLLen)
	}
	u, err := url.Parse(s)
	if err != nil || u.Host == "" || u.Hostname() == "" {
		return errors.New("不是有效的网址")
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return errors.New("只支持 http / https")
	}
	if u.User != nil {
		return errors.New("不要在网址里带账号密码")
	}
	return nil
}

// NormalizeDomain 规整一条白名单域名:去首尾空白、转小写、去末尾的点;
// 允许开头的 "*."(表示它和所有子域名),其余每一段只能是字母、数字、连字符和下划线。
// 纯 IP、带端口、带路径的都不接受。
func NormalizeDomain(s string) (string, error) {
	d := strings.ToLower(strings.TrimSpace(s))
	d = strings.TrimSuffix(d, ".")
	if d == "" {
		return "", errors.New("不能为空")
	}
	if len(d) > maxDomainLen {
		return "", fmt.Errorf("太长(最多 %d 个字符)", maxDomainLen)
	}
	host := strings.TrimPrefix(d, "*.")
	if host == "" {
		return "", errors.New("通配符后面要有域名")
	}
	labels := strings.Split(host, ".")
	allNum := true
	for _, l := range labels {
		if l == "" || len(l) > maxLabelLen {
			return "", errors.New("域名格式不对")
		}
		if l[0] == '-' || l[len(l)-1] == '-' {
			return "", errors.New("域名每一段不能以连字符开头或结尾")
		}
		for _, c := range l {
			switch {
			case c >= 'a' && c <= 'z', c >= '0' && c <= '9', c == '-', c == '_':
			default:
				return "", errors.New("域名里有不能用的字符")
			}
			if c < '0' || c > '9' {
				allNum = false
			}
		}
	}
	if allNum && len(labels) > 1 {
		return "", errors.New("这看起来是 IP 地址,白名单只收域名")
	}
	return d, nil
}

func clip(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n]) + "…"
}

func shortJSONError(err error) string {
	var te *json.UnmarshalTypeError
	if errors.As(err, &te) && te.Field != "" {
		return "字段 " + te.Field + " 的类型不对"
	}
	return "不是合法的 JSON"
}

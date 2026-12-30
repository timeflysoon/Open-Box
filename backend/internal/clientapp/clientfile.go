package clientapp

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/timeflysoon/Open-Box/backend/internal/contentfilter"
	"github.com/timeflysoon/Open-Box/backend/internal/geodata"
)

// POST /api/openbox/client-config/file:导出文件。把本地分流的配置用配对码封好,连同「导入码」一起给面板存成 .json。
// 对齐上游 v0.1.462:外壳 open-box-client-sealed + PBKDF2 20 万次 + AES-GCM,里面封的是 open-box-client v2 的 bundle
// (config / source / view … 与 App 按 token 取配置同一份);导入码按前端 helper/clientAppCode.ts 的字段顺序拼进二维码。
//
// 导出不看同步开关:开关管的是 App 用的公开接口,文件是用户手动拿走的。
// 导出文件等于凭据(配对码 4 位,文件被拿走后可离线爆破,20 万次 PBKDF2 只是拖慢),面板的响应是 no-store。

const (
	// BundleFormat 对齐上游 open-box-client-sealed。
	BundleFormat = "open-box-client-sealed"
	// BundleVersion 对齐上游 version:1。
	BundleVersion = 1
	// ClientBundleFormat / ClientBundleVersion 是封在里面的客户端配置外形,对齐上游 open-box-client / version:2。
	// version 2 起订阅和节点站点直连改成引用 rulesets/obnode-direct*.json(带 ruleFiles);旧 App 按版本号拦。
	ClientBundleFormat  = "open-box-client"
	ClientBundleVersion = 2

	maxLanLen        = 253
	maxPublicBaseLen = 2048
)

// BundleRouter 是导出文件外层里的路由器标识(上游只有 id 和 name 两项)。
type BundleRouter struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// Bundle 是导出文件的外壳,对齐上游 v0.1.462:format / version / router{id,name} / kdf / data;
// data = base64url(iv||ct||tag)。前端当 Record<string, unknown> 原样存成 JSON。
type Bundle struct {
	Data    string       `json:"data"`
	Format  string       `json:"format"`
	KDF     KDFParams    `json:"kdf"`
	Router  BundleRouter `json:"router"`
	Version int          `json:"version"`
}

// Seal 方便测试与 App 取配置共用同一份密文。
func (b Bundle) Seal() Envelope { return Envelope{KDF: b.KDF, Data: b.Data} }

// ClientRouter 是 bundle 里的路由器标识(上游 router: id / name / lan / panelPort / openboxVersion)。
type ClientRouter struct {
	ID             string `json:"id"`
	Name           string `json:"name"`
	LAN            string `json:"lan"`
	PanelPort      int    `json:"panelPort"`
	OpenboxVersion string `json:"openboxVersion"`
}

// RuleSet 是 bundle 里的一份规则集摘要(带 data 的是导出文件里附上的用户规则集内容)。
type RuleSet struct {
	Tag    string `json:"tag"`
	SHA256 string `json:"sha256"`
	Size   int    `json:"size"`
	Data   string `json:"data,omitempty"`
}

// ClientBundle 是封进文件 / App 按 token 取配置下发的明文,字段与上游 v0.1.462 的 bundle 一一对应。
//
// config / flags / ruleFiles / directTag / failover 是手机要跑的那份内核配置及附带文件;
// source 是算出它的全部输入(App 本机刷新订阅后按同一套算法重算,并用来核对 config);
// view 是 App「策略 / 节点 / 订阅」页签的展示信息(不进内核);
// ruleSets 是 config 引用的本地规则集摘要(导出文件里连用户规则集的内容一起带上)。
//
// importCode 只有导出文件里有(面板界面把它原样放进二维码 / 复制链接),App 取配置不带。
type ClientBundle struct {
	Format      string       `json:"format"`
	Version     int          `json:"version"`
	GeneratedAt string       `json:"generatedAt"`
	Fingerprint string       `json:"fingerprint"`
	Router      ClientRouter `json:"router"`
	Kernel      string       `json:"kernel"`

	Config    map[string]any `json:"config"`
	Flags     []any          `json:"flags"`
	RuleFiles map[string]any `json:"ruleFiles"`
	DirectTag string         `json:"directTag"`
	Failover  any            `json:"failover"`
	View      map[string]any `json:"view"`
	Source    map[string]any `json:"source"`
	RuleSets  []RuleSet      `json:"ruleSets"`

	// GlobalRadius 是面板全局圆角(v0.1.523 起随 bundle 下发给客户端);不参与 Fingerprint。
	GlobalRadius  int    `json:"globalRadius"`
	ContentFilter any    `json:"contentFilter,omitempty"`
	ImportCode    string `json:"importCode,omitempty"`
}

// InputError 是调用方传的参数不合格(接口回 400)。
type InputError struct{ Msg string }

func (e *InputError) Error() string { return e.Msg }

// ContentFilterTooLargeError:启用的内容过滤规则总量超过同步上限,导出和同步都不给(不截断、不挑几份)。
type ContentFilterTooLargeError struct{ Size, Max int }

func (e *ContentFilterTooLargeError) Error() string {
	return (&contentfilter.TooLargeError{Size: e.Size, Max: e.Max}).Error() + ",请先在「内容过滤」里停用或删除一些"
}

// ErrClientBuildUnavailable 是没有接内核配置生成器(纯前端联调、单元测试)时的错误。
var ErrClientBuildUnavailable = errors.New("内核配置生成器不可用")

// maxConcurrentSeals 是同一时刻最多几份封包在生成。明文最大约 4 MiB,生成时内存里同时有明文、密文、base64 和响应体,
// 路由器上不能让一堆同步请求各占一份;多出来的请求等着(可随连接断开取消),不拒绝。
const maxConcurrentSeals = 2

func (s *Service) acquireSeal(ctx context.Context) (release func(), err error) {
	s.sealOnce.Do(func() { s.sealSem = make(chan struct{}, maxConcurrentSeals) })
	select {
	case s.sealSem <- struct{}{}:
		return func() { <-s.sealSem }, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func (s *Service) kdfIter() int {
	if s.KDFIter > 0 {
		return s.KDFIter
	}
	return DefaultSealIter
}

// ExportFile 生成导出文件。lan / publicBase 是导入码里的 lan 和 pub 两项,为空就不带(lan 空时码里仍带 lan=,
// 与前端 buildClientImportCode 一致)。参数不合格返回 *InputError,什么都不写。
func (s *Service) ExportFile(ctx context.Context, lan, publicBase string) (Bundle, error) {
	// 511 实测:lan / publicBase 原样收下(不 trim、不校验),由调用方拼进导入码。
	is, err := s.Issued(ctx) // 第一次会补齐并保存配对码和 nonce
	if err != nil {
		return Bundle{}, err
	}
	dev, err := s.unifiedDevice(ctx)
	if err != nil {
		return Bundle{}, err
	}
	code := LegacyImportCode(is.RouterID, is.RouterName, lan, is.PanelPort, publicBase, dev.Token, dev.Key)
	env, err := s.sealConfig(ctx, is, code, true)
	if err != nil {
		return Bundle{}, err
	}
	return Bundle{
		Format: BundleFormat, Version: BundleVersion,
		Router: BundleRouter{ID: is.RouterID, Name: is.RouterName},
		KDF:    env.KDF, Data: env.Data,
	}, nil
}

// clientBundle 生成此刻的客户端配置(App 导入后要用的整份)。导出文件和 App 按 token 取配置共用,只差 importCode 与
// 用户规则集的内容(withData)。importCode 非空时写进明文(导出文件需要;公开同步为空)。
func (s *Service) clientBundle(ctx context.Context, importCode string, withData bool) (ClientBundle, error) {
	if s.BuildClient == nil {
		return ClientBundle{}, ErrClientBuildUnavailable
	}
	built, err := s.BuildClient(ctx)
	if err != nil {
		return ClientBundle{}, err
	}
	info, err := s.Info(ctx)
	if err != nil {
		return ClientBundle{}, err
	}
	var cf any
	if s.ContentFilter != nil {
		sn, err := s.ContentFilter(ctx)
		if err != nil {
			var tl *contentfilter.TooLargeError
			if errors.As(err, &tl) {
				return ClientBundle{}, &ContentFilterTooLargeError{Size: tl.Size, Max: tl.Max}
			}
			return ClientBundle{}, fmt.Errorf("读取内容过滤失败: %w", err)
		}
		ver := sn.Version
		if ver == 0 {
			ver = 1
		}
		hosts := sn.Hostnames
		if hosts == nil {
			hosts = []string{}
		}
		setsMeta := sn.Sets
		if setsMeta == nil {
			setsMeta = []contentfilter.SetMeta{}
		}
		if withData {
			docBody, derr := s.contentFilterDocumentBody(ctx, sn)
			if derr != nil {
				return ClientBundle{}, derr
			}
			cf = map[string]any{
				"version": ver, "sha256": sn.SHA256, "size": sn.Size,
				"hostnames": hosts, "sets": setsMeta, "document": string(docBody),
			}
		} else {
			// 511 token/公开 bundle 里 contentFilter 是 map(键按字典序),sets 里的 SetMeta 仍保持结构体字段顺序
			cf = map[string]any{
				"version": ver, "sha256": sn.SHA256, "size": sn.Size,
				"hostnames": hosts, "sets": setsMeta,
			}
		}
	}
	sets, err := s.ruleSets(built, withData)
	if err != nil {
		return ClientBundle{}, err
	}

	view := make(map[string]any, len(built.View)+4)
	for k, v := range built.View {
		view[k] = v
	}
	view["server"] = serverView(info)
	view["icons"] = viewIcons(view)
	// 面板背景的元数据进指纹(换了图 App 要拿到),图本身另走接口下
	view["background"] = s.backgroundMeta(ctx, withData)
	view["testSites"] = s.TestSites(ctx)
	view["testSettings"] = s.TestSettings(ctx)

	b := ClientBundle{
		Format: ClientBundleFormat, Version: ClientBundleVersion,
		GeneratedAt: s.now().UTC().Format("2006-01-02T15:04:05.000Z"),
		Router: ClientRouter{
			ID: info.RouterID, Name: info.RouterName, LAN: firstLAN(info.LanAddresses),
			PanelPort: info.PanelPort, OpenboxVersion: s.Version,
		},
		Kernel:        built.Kernel,
		Config:        built.Config,
		Flags:         built.Flags,
		RuleFiles:     built.RuleFiles,
		DirectTag:     built.DirectTag,
		Failover:      built.Failover,
		View:          view,
		Source:        built.Source,
		RuleSets:      sets,
		GlobalRadius:  s.GlobalRadius(),
		ContentFilter: cf,
		ImportCode:    importCode,
	}
	b.Fingerprint = fingerprintOf(b)
	return b, nil
}

// ruleSets 收集 config 引用到的本地规则集摘要:内核配置引用的,加上「域名穿透」要在手机上解的。
// 用户规则集(非 geosite / geoip)在导出文件里连内容一起带上;随包规则库只列摘要,App 用安装包里的。
func (s *Service) ruleSets(built *ClientBuilt, withData bool) ([]RuleSet, error) {
	tags := append([]string{}, built.RuleSets...)
	if policies, ok := built.View["policies"].([]any); ok {
		for _, it := range policies {
			p, ok := it.(map[string]any)
			if !ok {
				continue
			}
			drill, _ := p["drill"].(map[string]any)
			list, _ := drill["rulesets"].([]any)
			for _, r := range list {
				rm, ok := r.(map[string]any)
				if !ok {
					continue
				}
				parts, _ := rm["parts"].([]any)
				for _, part := range parts {
					if tag, ok := part.(string); ok {
						tags = append(tags, tag)
					}
				}
			}
		}
	}
	out := make([]RuleSet, 0, len(tags))
	seen := map[string]bool{}
	for _, tag := range tags {
		if tag == "" || seen[tag] {
			continue
		}
		seen[tag] = true
		var data []byte
		var err error
		if geodata.ValidTag(tag) {
			if s.Geo == nil || s.Geo.Manifest() == nil {
				return nil, fmt.Errorf("规则集 %s 还没准备好,先在路由器上启动一次内核再试", tag)
			}
			p, perr := s.Geo.Path(tag)
			if perr != nil {
				return nil, fmt.Errorf("规则集 %s 还没准备好,先在路由器上启动一次内核再试", tag)
			}
			data, err = os.ReadFile(p)
		} else {
			if s.RulesetDir == "" {
				return nil, fmt.Errorf("规则集 %s 还没准备好,先在路由器上启动一次内核再试", tag)
			}
			data, err = os.ReadFile(filepath.Join(s.RulesetDir, tag+".srs"))
		}
		if err != nil {
			return nil, fmt.Errorf("规则集 %s 还没准备好,先在路由器上启动一次内核再试", tag)
		}
		sum := sha256.Sum256(data)
		item := RuleSet{Tag: tag, SHA256: hex.EncodeToString(sum[:]), Size: len(data)}
		if withData && !geodata.ValidTag(tag) {
			item.Data = base64.StdEncoding.EncodeToString(data)
		}
		out = append(out, item)
	}
	return out, nil
}

// backgroundMeta 是面板背景的元数据(没有背景时是 null,与上游 panelBackgroundMeta 一致)。
// withData 为真(导出文件)时带上图片原文的 base64,App 离线导入用;公开配置只给元数据。
func (s *Service) backgroundMeta(ctx context.Context, withData bool) any {
	id, err := s.RouterID(ctx)
	if err != nil {
		return nil
	}
	img, err := s.PublicBackground(ctx, id)
	if err != nil {
		return nil
	}
	m := map[string]any{
		"version": img.Version, "transparent": settingInt(s, "config/dashboard-transparent"),
		"blur": settingInt(s, "config/blur-intensity"),
	}
	if withData {
		m["data"] = base64.StdEncoding.EncodeToString(img.Bytes)
	}
	return m
}

// fingerprintOf 是「内容一变就变」的指纹:App 比它决定要不要重载内核。
// 只算进内核的东西加 view / source;规则集只取 tag + 摘要。对齐上游 buildClientBundle。
func fingerprintOf(b ClientBundle) string {
	sets := make([]any, len(b.RuleSets))
	for i, r := range b.RuleSets {
		sets[i] = []any{r.Tag, r.SHA256}
	}
	// 511:背景图只算元数据(不算 data),其余字段按 JSON 字典序(等价于先 Marshal 再 Unmarshal 成通用值再 Marshal)
	view := b.View
	if bg, ok := b.View["background"].(map[string]any); ok {
		cp := make(map[string]any, len(b.View))
		for k, v := range b.View {
			cp[k] = v
		}
		bg2 := make(map[string]any, len(bg))
		for k, v := range bg {
			if k != "data" {
				bg2[k] = v
			}
		}
		cp["background"] = bg2
		view = cp
	}
	body := map[string]any{
		"config": b.Config, "flags": b.Flags, "ruleFiles": b.RuleFiles, "directTag": b.DirectTag,
		"failover": b.Failover, "view": view, "source": b.Source, "ruleSets": sets,
	}
	raw, err := marshalSortedJSON(body)
	if err != nil {
		return ""
	}
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])[:16]
}

// marshalSortedJSON 把任意值按 Go 通用 JSON 值编码(所有对象键按字典序,与 511 的 json.Marshal(map) 一致)。
func marshalSortedJSON(v any) ([]byte, error) {
	first, err := json.Marshal(v)
	if err != nil {
		return nil, err
	}
	var generic any
	if err := json.Unmarshal(first, &generic); err != nil {
		return first, nil
	}
	return json.Marshal(generic)
}

// genericJSONValue 把值经 JSON 往返成通用值:对象键按字典序、结构体转成 map。
// 用于 511 里本身就是 map 的段落(flags / ruleSets / view / failover)。
func genericJSONValue(v any) any {
	raw, err := json.Marshal(v)
	if err != nil {
		return v
	}
	var out any
	if err := json.Unmarshal(raw, &out); err != nil {
		return v
	}
	return out
}

// marshalClientBundle 按 511 的明文编码生成 bundle:顶层与 map 段落按字典序,
// 但 contentFilter.sets 的 SetMeta 是结构体,保持字段声明顺序(id,name,dialect,hostnames,ruleCount,scriptCount)。
// 与 Go 的 json.Marshal(map[string]any) 行为一致;不能用递归排序(会把 SetMeta 也按字典序打乱)。
func marshalClientBundle(b ClientBundle) ([]byte, error) {
	m := map[string]any{
		"format":      b.Format,
		"version":     b.Version,
		"generatedAt": b.GeneratedAt,
		"fingerprint": b.Fingerprint,
		"router": map[string]any{
			"id": b.Router.ID, "lan": b.Router.LAN, "name": b.Router.Name,
			"openboxVersion": b.Router.OpenboxVersion, "panelPort": b.Router.PanelPort,
		},
		"kernel":       b.Kernel,
		"config":       b.Config,
		"flags":        genericJSONValue(b.Flags),
		"ruleFiles":    b.RuleFiles,
		"directTag":    b.DirectTag,
		"failover":     genericJSONValue(b.Failover),
		"view":         genericJSONValue(b.View),
		"source":       b.Source,
		"ruleSets":     genericJSONValue(b.RuleSets),
		"globalRadius": b.GlobalRadius,
	}
	if b.ContentFilter != nil {
		m["contentFilter"] = b.ContentFilter
	}
	if b.ImportCode != "" {
		m["importCode"] = b.ImportCode
	}
	return json.Marshal(m)
}

// contentFilterDocumentBody 取内容过滤文档正文(用于导出 bundle 的 contentFilter.document 字符串)。
func (s *Service) contentFilterDocumentBody(ctx context.Context, sn contentfilter.Snapshot) ([]byte, error) {
	if s.ContentFilterBuilt != nil {
		built, err := s.ContentFilterBuilt(ctx)
		if err != nil {
			return nil, fmt.Errorf("读取内容过滤失败: %w", err)
		}
		return built.Body, nil
	}
	ver := sn.Version
	if ver == 0 {
		ver = 1
	}
	hosts := sn.Hostnames
	if hosts == nil {
		hosts = []string{}
	}
	rules := sn.Rules
	if rules == nil {
		rules = []contentfilter.Rule{}
	}
	scripts := sn.Scripts
	if scripts == nil {
		scripts = map[string]string{}
	}
	return json.Marshal(contentfilter.Document{Version: ver, Hostnames: hosts, Rules: rules, Scripts: scripts})
}

func firstLAN(addrs []string) string {
	for _, a := range addrs {
		if a != "" && !strings.Contains(a, ":") {
			return a
		}
	}
	if len(addrs) > 0 {
		return addrs[0]
	}
	return ""
}

func (s *Service) sealConfig(ctx context.Context, is Issue, importCode string, withData bool) (Envelope, error) {
	release, err := s.acquireSeal(ctx)
	if err != nil {
		return Envelope{}, err
	}
	defer release()
	b, err := s.clientBundle(ctx, importCode, withData)
	if err != nil {
		return Envelope{}, err
	}
	plain, err := marshalClientBundle(b)
	if err != nil {
		return Envelope{}, fmt.Errorf("编码配置失败: %w", err)
	}
	iter := s.kdfIter()
	env, err := seal(is.PairCode, iter, plain, s.Rand)
	if err != nil {
		return Envelope{}, fmt.Errorf("封包失败: %w", err)
	}
	if salt, err := b64.DecodeString(env.KDF.Salt); err == nil {
		_, _ = s.keys.get(is.PairCode, salt, iter)
	}
	return env, nil
}

// ImportCode 是面板拼出来的「本地分流」导入码,和前端 helper/clientAppCode.ts 的 buildClientImportCode 同一份。
// 对齐上游 v0.1.509(shareLink 里那个 w 函数):v=2 + p=<nonce>,码里不带 token / 密钥 ——
// 凭据改成配对成功时发给那台 App,v0.1.462 的 v=1&t=&k= 已经不用了。
func ImportCode(routerID, routerName, lan string, port int, publicBase, nonce string) string {
	q := [][2]string{{"v", "2"}, {"r", routerID}, {"n", routerName}, {"lan", lan}, {"port", strconv.Itoa(port)}}
	if publicBase != "" {
		q = append(q, [2]string{"pub", publicBase})
	}
	q = append(q, [2]string{"p", nonce})
	parts := make([]string, len(q))
	for i, kv := range q {
		parts[i] = kv[0] + "=" + escapeComponent(kv[1])
	}
	return "openbox://import?" + strings.Join(parts, "&")
}

// LegacyImportCode 是 511 导出文件里的旧版导入码(v=1,带设备 token/key);面板二维码仍用 v=2 的 ImportCode。
func LegacyImportCode(routerID, routerName, lan string, port int, publicBase, token, key string) string {
	q := [][2]string{{"v", "1"}, {"r", routerID}, {"n", routerName}, {"lan", lan}, {"port", strconv.Itoa(port)}}
	if publicBase != "" {
		q = append(q, [2]string{"pub", publicBase})
	}
	q = append(q, [2]string{"t", token}, [2]string{"k", key})
	parts := make([]string, len(q))
	for i, kv := range q {
		parts[i] = kv[0] + "=" + escapeComponent(kv[1])
	}
	return "openbox://import?" + strings.Join(parts, "&")
}

// escapeComponent 与 JavaScript 的 encodeURIComponent 相同:字母数字和 - _ . ! ~ * ' ( ) 不转义,其余按 UTF-8 字节写 %XX(大写)。
func escapeComponent(s string) string {
	const hexd = "0123456789ABCDEF"
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z', c >= '0' && c <= '9',
			c == '-', c == '_', c == '.', c == '!', c == '~', c == '*', c == '\'', c == '(', c == ')':
			b.WriteByte(c)
		default:
			b.WriteByte('%')
			b.WriteByte(hexd[c>>4])
			b.WriteByte(hexd[c&15])
		}
	}
	return b.String()
}

// checkLan:空,或 IP,或主机名(字母数字、点、连字符、下划线)。进导入码前先收紧,不收奇怪的东西。
func checkLan(lan string) error {
	if lan == "" {
		return nil
	}
	if len(lan) > maxLanLen {
		return &InputError{"lan 太长"}
	}
	if net.ParseIP(lan) != nil {
		return nil
	}
	for _, c := range lan {
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '.' || c == '-' || c == '_') {
			return &InputError{"lan 必须是 IP 地址或主机名"}
		}
	}
	return nil
}

// checkPublicBase:空,或 http(s) 地址,有主机名,不带账号密码。
func checkPublicBase(p string) error {
	if p == "" {
		return nil
	}
	if len(p) > maxPublicBaseLen || !utf8.ValidString(p) {
		return &InputError{"publicBase 太长或不是合法文本"}
	}
	u, err := url.Parse(p)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" || u.User != nil {
		return &InputError{"publicBase 必须是 http 或 https 地址,且不带账号密码"}
	}
	return nil
}

// viewIcons 收集策略 / 节点组 / 内置出口用到的图标代码,返回 App 可直接画的 SVG 表。
// 与 462 的 clientView 里 Li([...]) 的取用范围一致。
func viewIcons(view map[string]any) map[string]any {
	codes := []string{}
	var walk func(v any)
	walk = func(v any) {
		switch x := v.(type) {
		case map[string]any:
			if s, _ := x["icon"].(string); s != "" {
				codes = append(codes, s)
			}
			for _, e := range x {
				walk(e)
			}
		case []any:
			for _, e := range x {
				walk(e)
			}
		}
	}
	walk(view["policies"])
	walk(view["groups"])
	walk(view["builtins"])
	// builtins 是 {组名: 图标代码} 的字符串映射,不是带 icon 字段的对象
	if bm, ok := view["builtins"].(map[string]any); ok {
		for _, v := range bm {
			if code, ok := v.(string); ok && code != "" {
				codes = append(codes, code)
			}
		}
	}
	return iconsFor(codes)
}

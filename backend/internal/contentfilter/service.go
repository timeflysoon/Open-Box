package contentfilter

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/timeflysoon/Open-Box/backend/internal/store"
)

const (
	fileName = "content-filter"
	// MaxSets 最多几份规则集。
	MaxSets = 50
	// MaxTextBytes 一份规则文本最大字节数(与前端上传文件的上限一致)。
	MaxTextBytes = 512 << 10
	maxNameRunes = 80
	maxURLLen    = 2048
	maxArgs      = 50
	maxArgName   = 64
	maxArgValue  = 1024
)

// idRe 是规则集 id 的合法形状(也是文本文件名的一部分,防路径穿越)。
var idRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]{0,63}$`)

// InputError 是请求的内容有问题(400)。
type InputError struct{ Msg string }

func (e *InputError) Error() string { return e.Msg }

// ErrNotFound 是没有这份规则集(404)。
var ErrNotFound = errors.New("规则集不存在")

// Arguments 是规则集的参数值({{{名字}}} 的替换值)和声明列表。
type Arguments struct {
	Declared []Argument     `json:"declared"`
	Values   map[string]any `json:"values"`
}

// Set 是一份规则集的记录(规则文本和结构化结果在 file 里,不在这里)。
type Set struct {
	ID          string     `json:"id"`
	Name        string     `json:"name"`
	Dialect     Dialect    `json:"dialect"`
	SourceURL   string     `json:"sourceUrl"`
	Enabled     bool       `json:"enabled"`
	UpdatedAt   string     `json:"updatedAt"`
	RuleCount   int        `json:"ruleCount"`
	ScriptCount int        `json:"scriptCount"`
	Hostnames   []string   `json:"hostnames"`
	Arguments   *Arguments `json:"arguments"`
	Skipped     int        `json:"skipped"`
	// Incomplete:结构化里脚本抓不全,面板可提示「立即更新」。
	Incomplete bool `json:"incomplete,omitempty"`
}

// List 是整份列表。
//
// 对齐上游 v0.1.509 的形状:除了 sets / sha256 / size,还带文档的 version 与合并后的 hostnames
// (官方面板与 App 都从这几个字段读「要不要重新同步」)。
type List struct {
	Hostnames []string `json:"hostnames"`
	Sets      []Set    `json:"sets"`
	SHA256    string   `json:"sha256"`
	Size      int      `json:"size"`
	Version   int      `json:"version"`
}

// SaveInput 是新建 / 更新的请求。
type SaveInput struct {
	ID        string // 空 = 新建
	Name      string
	Dialect   string
	SourceURL string
	Text      *string        // 没给或全空白:有链接就抓链接,否则(更新时)沿用已存的文本
	Arguments map[string]any // nil = 没传:更新时沿用已存的值;非 nil(含空)= 整个替换
}

// PreviewInput 是预览请求。
type PreviewInput struct {
	Dialect   string
	SourceURL string
	Arguments map[string]any
}

// Service 读写内容过滤。
type Service struct {
	Store store.Backend
	Dir   string // 只用来一次性迁入旧版遗留的 <Dir>/<id>.txt / .json;现在文本和规则都存在 openbox.sqlite 里,不再写这个目录
	Fetch func(ctx context.Context, rawURL string) ([]byte, error)
	// Defaults 随包默认规则;nil 用内嵌的 defaults.json。
	Defaults func() ([]Default, error)
	Now      func() time.Time
	NewID    func() string

	mu    sync.Mutex // 串行化改动;同时保护 cache
	cache *digest
}

type digest struct {
	key       string
	sha       string
	size      int
	version   int
	hostnames []string
}

func (s *Service) now() time.Time {
	if s.Now != nil {
		return s.Now()
	}
	return time.Now()
}

func (s *Service) newID() string {
	if s.NewID != nil {
		return s.NewID()
	}
	b := make([]byte, 8)
	if _, err := rand.Read(b); err != nil {
		panic(fmt.Sprintf("读随机数失败: %v", err))
	}
	return hex.EncodeToString(b)
}

func (s *Service) fetch(ctx context.Context, u string) ([]byte, error) {
	if s.Fetch != nil {
		return s.Fetch(ctx, u)
	}
	text, err := FetchSource(ctx, u, nil)
	if err != nil {
		return nil, &InputError{Msg: sourceErrMsg(err)}
	}
	return []byte(text), nil
}

func (s *Service) load() (*file, error) {
	f := &file{}
	found, err := s.Store.Load(fileName, f)
	if err != nil {
		return nil, fmt.Errorf("读取内容过滤失败: %w", err)
	}
	if !found {
		// 库里还没有这一行 = 全新安装。官方(v0.1.509)的 ReadFilterSets 在这种情况下直接返回
		// 随包默认,面板一打开就是 YouTube / 今日头条 / 知乎 三份。这里照做,并顺手把这三份落库,
		// 免得「默认集还没落库」时启停 / 改参数找不到 id。
		if seeded, err := s.seedDefaults(f); err != nil {
			return nil, err
		} else if seeded {
			if err := s.Store.Save(fileName, f); err != nil {
				return nil, fmt.Errorf("写入默认内容过滤失败: %w", err)
			}
		}
	}
	s.importLegacy(f)
	return f, nil
}

// List 返回整份列表(不读全部文本;sha256 / size 算一次缓存,增删改时失效)。
func (s *Service) List(context.Context) (List, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.listLocked()
}

func (s *Service) listLocked() (List, error) {
	f, err := s.load()
	if err != nil {
		return List{}, err
	}
	sets := f.Sets
	if sets == nil {
		sets = []Set{}
	}
	on := make([]Set, 0, len(sets))
	for _, st := range sets {
		if st.Enabled {
			on = append(on, st)
		}
	}
	var kb strings.Builder
	for _, st := range on {
		fmt.Fprintf(&kb, "%s|%s|%s;", st.ID, st.Dialect, st.UpdatedAt)
	}
	key := kb.String()
	if s.cache == nil || s.cache.key != key {
		data := make([]SetData, 0, len(on))
		for _, st := range on {
			sd, err := s.setDataLocked(context.Background(), f, st)
			if err != nil {
				return List{}, err
			}
			data = append(data, sd)
		}
		built, err := BuildDocument(data)
		if err != nil && err != ErrDocTooLarge {
			return List{}, err
		}
		if built != nil {
			s.cache = &digest{
				key: key, sha: built.Metadata.SHA256, size: built.Metadata.Size,
				version: built.Document.Version, hostnames: built.Document.Hostnames,
			}
		} else {
			s.cache = &digest{key: key, sha: "", size: MaxDocBytes + 1, version: DocVersion}
		}
	}
	hostnames := s.cache.hostnames
	if hostnames == nil {
		hostnames = []string{}
	}
	// 官方面板的返回里 sourceUrl / skipped / hostnames / arguments 一律带出来(空也给空值),
	// 这里补成同样的形状,面板与 App 不必再判断字段缺不缺。
	for i := range sets {
		if sets[i].Hostnames == nil {
			sets[i].Hostnames = []string{}
		}
		if sets[i].Arguments == nil {
			sets[i].Arguments = &Arguments{Values: map[string]any{}, Declared: []Argument{}}
		} else if sets[i].Arguments.Values == nil && sets[i].Arguments.Declared == nil {
			sets[i].Arguments.Values = map[string]any{}
			sets[i].Arguments.Declared = []Argument{}
		}
	}
	return List{
		Sets: sets, SHA256: s.cache.sha, Size: s.cache.size,
		Version: s.cache.version, Hostnames: hostnames,
	}, nil
}

// Source 返回一份规则的文本。
func (s *Service) Source(_ context.Context, id string) (string, error) {
	if !idRe.MatchString(id) {
		return "", ErrNotFound
	}
	f, err := s.load()
	if err != nil {
		return "", err
	}
	if !slices.ContainsFunc(f.Sets, func(st Set) bool { return st.ID == id }) {
		return "", ErrNotFound
	}
	return f.text[id], nil
}

func checkDialect(raw string) (Dialect, error) {
	d, ok := ParseDialect(raw)
	if !ok {
		return "", &InputError{"规则格式不对,可选 surge / quantumultx / loon / shadowrocket / stash"}
	}
	if !Supported(d) {
		return "", ErrUnsupported
	}
	return d, nil
}

func checkURL(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", nil
	}
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" || len(raw) > maxURLLen {
		return "", &InputError{"规则链接必须是 http:// 或 https:// 开头的有效地址(最长 2048 个字符)"}
	}
	return raw, nil
}

func checkArgs(in map[string]any) (map[string]any, error) {
	if len(in) > maxArgs {
		return nil, &InputError{fmt.Sprintf("参数最多 %d 个", maxArgs)}
	}
	out := make(map[string]any, len(in))
	for k, v := range in {
		name := strings.TrimSpace(k)
		if name == "" || len(name) > maxArgName || strings.ContainsAny(name, "{}") {
			return nil, &InputError{"参数名不能为空、不能含花括号、最长 64 个字符"}
		}
		switch x := v.(type) {
		case string:
			if len(x) > maxArgValue {
				return nil, &InputError{fmt.Sprintf("参数「%s」的值太长(最长 %d 个字符)", name, maxArgValue)}
			}
		case bool, float64:
		default:
			return nil, &InputError{fmt.Sprintf("参数「%s」的值只能是字符串、数字或布尔", name)}
		}
		out[name] = v
	}
	return out, nil
}

// prepare 把一份文本规整、检查大小和编码、数出各类条目。至少要有一条规则或脚本。
func prepare(d Dialect, text string) (string, Counts, error) {
	if !utf8.ValidString(text) || strings.ContainsRune(text, 0) {
		return "", Counts{}, &InputError{"内容不是文本(必须是 UTF-8)"}
	}
	text = Normalize(text)
	if len(text) > MaxTextBytes {
		return "", Counts{}, &InputError{fmt.Sprintf("规则文本超过 %d KiB", MaxTextBytes>>10)}
	}
	c, err := Count(d, text)
	if err != nil {
		return "", Counts{}, err
	}
	if c.Rules+c.Scripts == 0 {
		return "", Counts{}, &InputError{"没有可运行的规则或 MITM 域名，请检查格式与规则内容"}
	}
	return text, c, nil
}

// Preview 抓取链接、代入参数、按格式校验,返回规则文本(不保存)。
// 511 的错误口径：先校验 URL/抓取(错误为 filter parse failed at line 0: source_*)，再校验格式。
func (s *Service) Preview(ctx context.Context, in PreviewInput) (string, error) {
	rawURL := strings.TrimSpace(in.SourceURL)
	if _, err := checkSourceURL(rawURL); err != nil {
		var se *SourceError
		reason := "source_url_invalid"
		if errors.As(err, &se) {
			reason = se.Reason
		}
		return "", &InputError{Msg: "filter parse failed at line 0: " + reason}
	}
	var body []byte
	var err error
	if s.Fetch != nil {
		body, err = s.Fetch(ctx, rawURL)
	} else {
		var text string
		text, err = FetchSource(ctx, rawURL, nil)
		body = []byte(text)
	}
	if err != nil {
		var se *SourceError
		if errors.As(err, &se) {
			return "", &InputError{Msg: "filter parse failed at line 0: " + se.Reason}
		}
		return "", &InputError{Msg: "filter parse failed at line 0: source_fetch_failed"}
	}
	d, err := checkDialect(in.Dialect)
	if err != nil {
		return "", &InputError{Msg: "请选择规则格式"}
	}
	args, err := checkArgs(in.Arguments)
	if err != nil {
		return "", err
	}
	raw := Normalize(string(body))
	vals := map[string]string{}
	for k, v := range args {
		vals[k] = fmt.Sprint(v)
	}
	a, err := Analyze(d, raw, vals, rawURL)
	if err != nil {
		var pe *ParseError
		if errors.As(err, &pe) {
			return "", &InputError{Msg: pe.Error()}
		}
		return "", err
	}
	if len(a.Rules) == 0 || len(a.Hostnames) == 0 {
		return "", &InputError{Msg: "没有可运行的规则或 MITM 域名，请检查格式与规则内容"}
	}
	return Substitute(raw, args), nil
}

// Save 新建(ID 为空)或更新一份规则集,返回整份最新列表。
func (s *Service) Save(ctx context.Context, in SaveInput) (List, error) {
	name := strings.TrimSpace(in.Name)
	d, derr := checkDialect(in.Dialect)
	if name == "" || utf8.RuneCountInString(name) > maxNameRunes || derr != nil {
		return List{}, &InputError{"请填写名称并选择规则格式"}
	}
	u := strings.TrimSpace(in.SourceURL)
	var err error
	var args map[string]any
	if in.Arguments != nil {
		if args, err = checkArgs(in.Arguments); err != nil {
			return List{}, err
		}
	}
	cur, err := s.load()
	if err != nil {
		return List{}, err
	}
	var old *Set
	if in.ID != "" {
		if !idRe.MatchString(in.ID) {
			// 511:POST 带非法 id 保存回 400 规则集不存在;合法形状但不存在仍是 404。
			return List{}, &InputError{Msg: "规则集不存在"}
		}
		i := slices.IndexFunc(cur.Sets, func(st Set) bool { return st.ID == in.ID })
		if i < 0 {
			return List{}, ErrNotFound
		}
		old = &cur.Sets[i]
		if in.Arguments == nil && old.Arguments != nil {
			args = old.Arguments.Values // 「立即更新」不带参数:沿用已存的
		}
	}

	// 文本来源:填了文本用原文;否则抓链接(存原文,参数在 Analyze 时再代入);否则更新时沿用旧文本
	var raw string
	switch {
	case in.Text != nil && strings.TrimSpace(*in.Text) != "":
		raw = *in.Text
	case u != "":
		if _, err := checkSourceURL(u); err != nil {
			var se *SourceError
			reason := "source_url_invalid"
			if errors.As(err, &se) {
				reason = se.Reason
			}
			return List{}, &InputError{Msg: "filter parse failed at line 0: " + reason}
		}
		var body []byte
		var ferr error
		if s.Fetch != nil {
			body, ferr = s.Fetch(ctx, u)
		} else {
			var text string
			text, ferr = FetchSource(ctx, u, nil)
			body = []byte(text)
		}
		if ferr != nil {
			var se *SourceError
			if errors.As(ferr, &se) {
				return List{}, &InputError{Msg: "filter parse failed at line 0: " + se.Reason}
			}
			return List{}, &InputError{Msg: "filter parse failed at line 0: source_fetch_failed"}
		}
		raw = string(body)
	case old != nil:
		raw = cur.text[old.ID]
	default:
		return List{}, &InputError{"规则文件为空或超过 512 KiB"}
	}
	if len(raw) > MaxTextBytes {
		return List{}, &InputError{"规则文件为空或超过 512 KiB"}
	}
	// 先定 id 再分析/抓脚本(脚本写入 structured)
	id := in.ID
	if id == "" {
		id = s.newID()
	}
	valStr := map[string]string{}
	for k, v := range args {
		valStr[k] = fmt.Sprint(v)
	}
	stored, analysis, err := s.buildStored(ctx, id, name, d, raw, u, valStr)
	if err != nil {
		var pe *ParseError
		if errors.As(err, &pe) {
			return List{}, &InputError{Msg: pe.Error()}
		}
		return List{}, err
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	var out List
	err = s.mutate(func(f *file) error {
		set := Set{Name: name, Dialect: d, SourceURL: u, Enabled: true}
		idx := -1
		if in.ID != "" {
			if idx = slices.IndexFunc(f.Sets, func(st Set) bool { return st.ID == in.ID }); idx < 0 {
				return ErrNotFound
			}
			set.ID, set.Enabled = in.ID, f.Sets[idx].Enabled
		} else {
			if len(f.Sets) >= MaxSets {
				return &InputError{fmt.Sprintf("最多 %d 份规则集", MaxSets)}
			}
			set.ID = id
			for slices.ContainsFunc(f.Sets, func(st Set) bool { return st.ID == set.ID }) {
				set.ID = s.newID()
			}
			stored.ID = set.ID
		}
		set.RuleCount = len(analysis.Rules)
		set.ScriptCount = 0
		for _, r := range analysis.Rules {
			if r.Action == "script" {
				set.ScriptCount++
			}
		}
		set.Skipped = analysis.Skipped()
		set.Hostnames = analysis.Hostnames
		set.Incomplete = stored.Incomplete
		set.UpdatedAt = s.now().UTC().Format(time.RFC3339)
		if len(analysis.Declared) > 0 || len(analysis.Values) > 0 {
			vals := make(map[string]any, len(analysis.Values))
			for k, v := range analysis.Values {
				vals[k] = v
			}
			set.Arguments = &Arguments{Values: vals, Declared: analysis.Declared}
		}
		stored.ID = set.ID
		f.put(set.ID, raw, stored)
		if idx < 0 {
			f.Sets = append(f.Sets, set)
		} else {
			f.Sets[idx] = set
		}
		return nil
	})
	if err != nil {
		return List{}, err
	}
	s.cache = nil
	out, err = s.listLocked()
	return out, err
}

// mutate 在 store 的锁里读改写 openbox/content-filter 这一行(文本、结构化结果都在行里,没有别的文件)。
// 旧版遗留的 <Dir>/<id>.txt / .json 在这里一次性迁进行里,落库成功后删掉。
func (s *Service) mutate(fn func(f *file) error) error {
	var f file
	err := s.Store.Update(fileName, &f, func() error {
		s.importLegacy(&f)
		return fn(&f)
	})
	if err == nil {
		s.removeLegacy(f.legacy)
	}
	return err
}

// SetEnabled 启用 / 停用一份规则集。
func (s *Service) SetEnabled(_ context.Context, id string, enabled bool) (List, error) {
	if !idRe.MatchString(id) {
		return List{}, ErrNotFound
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	err := s.mutate(func(f *file) error {
		i := slices.IndexFunc(f.Sets, func(st Set) bool { return st.ID == id })
		if i < 0 {
			return ErrNotFound
		}
		f.Sets[i].Enabled = enabled
		return nil
	})
	if err != nil {
		return List{}, err
	}
	s.cache = nil
	return s.listLocked()
}

// Delete 删除一份规则集和它的文本。511 对不存在/非法 id 的删除是幂等的：返回当前列表。
func (s *Service) Delete(_ context.Context, id string) (List, error) {
	if !idRe.MatchString(id) {
		s.mu.Lock()
		defer s.mu.Unlock()
		return s.listLocked()
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	found := false
	err := s.mutate(func(f *file) error {
		i := slices.IndexFunc(f.Sets, func(st Set) bool { return st.ID == id })
		if i < 0 {
			return nil
		}
		found = true
		f.Sets = slices.Delete(f.Sets, i, i+1)
		f.drop(id)
		return nil
	})
	if err != nil {
		return List{}, err
	}
	if found {
		s.removeLegacy([]string{id})
		s.cache = nil
	}
	return s.listLocked()
}

// defaultPrepared 是一份待写入的默认规则(列表记录 + 原文 + 结构化结果)。
type defaultPrepared struct {
	d     Default
	text  string
	st    storedSet
	rules []Rule
	skip  int
	hos   []string
}

// prepareDefaults 把随包默认整理成可以直接落盘的结构。
//
// v0.1.509 起的默认文件是**已结构化**的(rules / hostnames / scripts / arguments / 跳过计数都在),
// 直接照抄就好了:恢复默认不重新解析、不联网抓脚本,写出来的行与官方面板恢复默认写出来的一致
// (含 updatedAt)。老的「只有 text」的默认写法仍然认,退回去解析原文。
func (s *Service) prepareDefaults() ([]defaultPrepared, error) {
	defs := s.Defaults
	if defs == nil {
		defs = BuiltinDefaults
	}
	ds, err := defs()
	if err != nil {
		return nil, err
	}
	var ps []defaultPrepared
	ctx := context.Background()
	for _, d := range ds {
		dl, ok := ParseDialect(string(d.Dialect))
		if !ok || !idRe.MatchString(d.ID) {
			return nil, fmt.Errorf("内嵌的默认规则「%s」不合法", d.ID)
		}
		d.Dialect = dl
		if d.structured() {
			st := storedSet{
				ID: d.ID, Name: d.Name, Dialect: dl,
				Hostnames: append([]string{}, d.Hostnames...),
				Rules:     d.Rules,
				Scripts:   d.Scripts,
				Skipped:   d.skipped(),
			}
			if d.Arguments != nil {
				st.Declared = d.Arguments.Declared
			}
			ps = append(ps, defaultPrepared{d: d, text: d.Text, st: st, rules: d.Rules, skip: d.skipped(), hos: d.Hostnames})
			continue
		}
		st, a, err := s.buildStored(ctx, d.ID, d.Name, dl, d.Text, d.SourceURL, nil)
		if err != nil {
			return nil, fmt.Errorf("内嵌的默认规则「%s」不合法: %w", d.ID, err)
		}
		ps = append(ps, defaultPrepared{d: d, text: d.Text, st: st, rules: a.Rules, skip: a.Skipped(), hos: a.Hostnames})
	}
	return ps, nil
}

// putDefault 把一份默认写进 f:列表记录、原文、结构化结果一起。
func (s *Service) putDefault(f *file, p defaultPrepared) {
	p.st.ID = p.d.ID
	f.put(p.d.ID, p.text, p.st)
	sc := 0
	for _, r := range p.rules {
		if r.Action == "script" {
			sc++
		}
	}
	set := Set{
		ID: p.d.ID, Name: p.d.Name, Dialect: p.d.Dialect,
		SourceURL: p.d.SourceURL, Enabled: p.d.Enabled, Arguments: p.d.Arguments,
		RuleCount: len(p.rules), ScriptCount: sc, Skipped: p.skip, Hostnames: p.hos,
		UpdatedAt: restoredAt(p.d.UpdatedAt, s.now()), Incomplete: p.st.Incomplete,
	}
	if i := slices.IndexFunc(f.Sets, func(st Set) bool { return st.ID == p.d.ID }); i >= 0 {
		f.Sets[i] = set
		return
	}
	f.Sets = append(f.Sets, set)
}

// seedDefaults 在库里还没有这一行时,把随包默认铺进 f。返回是否铺了东西。
func (s *Service) seedDefaults(f *file) (bool, error) {
	ps, err := s.prepareDefaults()
	if err != nil {
		return false, err
	}
	if len(ps) == 0 {
		return false, nil
	}
	f.text, f.body, f.extra, f.legacy = nil, nil, nil, nil
	f.Sets = make([]Set, 0, len(ps))
	for _, p := range ps {
		s.putDefault(f, p)
	}
	return true, nil
}

// RestoreDefaults 恢复默认。随包默认为空时 = 清空列表(DESIGN 第 8 节);
// 不为空时:每份默认规则回到随包内容和启用状态(被删的补回),自己加的保留。
func (s *Service) RestoreDefaults(context.Context) (List, error) {
	ps, err := s.prepareDefaults()
	if err != nil {
		return List{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	var gone []string
	err = s.mutate(func(f *file) error {
		if len(ps) == 0 {
			for _, st := range f.Sets {
				gone = append(gone, st.ID)
				f.drop(st.ID)
			}
			f.Sets = []Set{}
			return nil
		}
		for _, p := range ps {
			s.putDefault(f, p)
		}
		return nil
	})
	if err != nil {
		return List{}, err
	}
	s.removeLegacy(gone)
	s.cache = nil
	return s.listLocked()
}

// restoredAt 用默认规则自带的 updatedAt(官方面板就是这样:恢复默认后列表里显示的仍是那份规则的
// 原始时间);没带或格式不认再用当前时间。
func restoredAt(raw string, now time.Time) string {
	if _, err := time.Parse(time.RFC3339, strings.TrimSpace(raw)); err == nil {
		return raw
	}
	return now.UTC().Format(time.RFC3339)
}

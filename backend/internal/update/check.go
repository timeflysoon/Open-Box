package update

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"runtime"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/timeflysoon/Open-Box/backend/internal/release"
)

// 默认值。
const (
	DefaultRepo    = "timeflysoon/Open-Box"
	DefaultAPIBase = "https://api.github.com"
	maxBody        = 4 << 20 // 发布列表响应的读取上限
	maxNoteRunes   = 20000   // 更新说明截断到这么多字
	httpTimeout    = 15 * time.Second
	updateTimeout  = 8 * time.Second
)

// 与 scripts/update.sh 的 BUILTIN_MIRRORS 同一组内置镜像。上游面板的检查更新也走内置镜像,
// 这样 IPv4 直连 GitHub 不通、但镜像可用时,「检查更新」仍能拿到版本号。
// 把 gh-proxy 排在最前:另外两个在本机网络下常被 TLS 重置,gh-proxy 实测可用率最高。
var builtinUpdateMirrors = []string{
	"https://gh-proxy.com/",
	"https://ghfast.top/",
	"https://gh.llkk.cc/",
}

// Checker 读仓库的公开发布信息(GitHub REST API:GET /repos/{repo}/releases、/releases/tags/{tag}),只读、不带任何凭据。
type Checker struct {
	Repo    string // owner/name,空 = DefaultRepo
	APIBase string // 空 = DefaultAPIBase;测试里指向假服务器
	// MirrorPrefix 非空时是镜像加速前缀:镜像通道请求 <前缀><原地址>(例如 https://mirror.example/https://api.github.com/...)。
	// 前缀由安装时给出,后端不内置任何镜像地址。
	MirrorPrefix string
	// Arch 是本机架构(amd64 / arm64),空则取 runtime.GOARCH。只认带这个架构安装包的发布。
	Arch   string
	Client *http.Client
}

func (c *Checker) repo() string {
	if c.Repo != "" {
		return c.Repo
	}
	return DefaultRepo
}

func (c *Checker) base() string {
	if c.APIBase != "" {
		return strings.TrimRight(c.APIBase, "/")
	}
	return DefaultAPIBase
}

func (c *Checker) client() *http.Client {
	if c.Client != nil {
		return c.Client
	}
	return &http.Client{Timeout: httpTimeout}
}

// ReleasesPage 是前端「看其它版本」用的发布列表页。
func (c *Checker) ReleasesPage() string { return "https://github.com/" + c.repo() + "/releases" }

type ghRelease struct {
	Tag       string  `json:"tag_name"`
	Name      string  `json:"name"`
	Body      string  `json:"body"`
	Draft     bool    `json:"draft"`
	Published string  `json:"published_at"`
	Assets    []Asset `json:"assets"`
}

// Asset 是发布里的一个附件。Sums 只有 SHA256SUMS 用得上,安装包用 URL / Size。
type Asset struct {
	Name string `json:"name"`
	URL  string `json:"browser_download_url"`
	Size int64  `json:"size"`
}

// find 按资产名找附件。
func (r ghRelease) find(name string) (Asset, bool) {
	for _, a := range r.Assets {
		if a.Name == name {
			return a, true
		}
	}
	return Asset{}, false
}

// Archive 返回这一版给本架构的安装包;没有就 ok = false(M6 第一节第 4 条:只认带本架构安装包的发布)。
func (r ghRelease) Archive(arch string) (Asset, bool) {
	return r.find(release.ArchiveName(r.Tag, arch))
}

// Sums 返回这一版的 SHA256SUMS 附件。
func (r ghRelease) Sums() (Asset, bool) { return r.find(release.SumsName) }

// Arch 是本次要装的架构(amd64 / arm64),空则取 runtime.GOARCH。
func (c *Checker) arch() string {
	if c.Arch != "" {
		return c.Arch
	}
	return runtime.GOARCH
}

// get 经指定通道取一个 API 地址的 JSON。via 取 "api"(直连 GitHub API)或镜像前缀。
func (c *Checker) get(ctx context.Context, path, via string, out any) error {
	target := c.base() + path
	if via != "api" {
		target = via + target
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("User-Agent", "openbox-backend")
	resp, err := c.client().Do(req)
	if err != nil {
		if errors.Is(ctx.Err(), context.Canceled) {
			return ctx.Err()
		}
		return errors.New("连不上发布服务器")
	}
	defer resp.Body.Close()
	switch {
	case resp.StatusCode == http.StatusNotFound:
		return errNotFound
	case resp.StatusCode == http.StatusForbidden || resp.StatusCode == http.StatusTooManyRequests:
		return errors.New("发布服务器限流了,请稍后再试")
	case resp.StatusCode != http.StatusOK:
		return fmt.Errorf("发布服务器回了状态码 %d", resp.StatusCode)
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, maxBody))
	if err != nil {
		return errors.New("读取发布服务器的响应失败")
	}
	if err := json.Unmarshal(b, out); err != nil {
		return errors.New("发布服务器的响应不是预期的格式")
	}
	return nil
}

var errNotFound = errors.New("没有找到这个版本")

// route 是一条可以走的通道:via 是返回给前端的来源标记("api" 或镜像前缀)。
func (c *Checker) routes() []string {
	r := []string{"api"}
	if p := strings.TrimSpace(c.MirrorPrefix); p != "" {
		r = append(r, p)
	}
	return r
}

// Latest 找仓库里最新的发布:跳过草稿,只认带本架构安装包的,取版本号能认出来的里面最大的。直连失败再试镜像(配了前缀的话)。
// 返回 tag(带 v)和来源标记。
func (c *Checker) Latest(ctx context.Context) (tag, via string, err error) {
	// 511/462: 真实环境看 releases/latest 的 302 跳转取 tag(不查 api.github.com,避免限流)。
	// 测试通过 APIBase 指向假 GitHub 时保留旧 API 路径。
	if c.APIBase == "" {
		return c.latestViaRedirect(ctx)
	}
	var last error
	for _, v := range c.routes() {
		r, err := c.latestOn(ctx, v)
		if err != nil {
			last = err
			continue
		}
		return r.Tag, v, nil
	}
	return "", "", last
}

var releaseTagPathRe = regexp.MustCompile(`/releases/tag/([^/?#]+)`)

func tagFromReleaseURL(raw string) string {
	m := releaseTagPathRe.FindStringSubmatch(raw)
	if len(m) != 2 {
		return ""
	}
	t, err := url.PathUnescape(m[1])
	if err != nil {
		return ""
	}
	return strings.TrimSpace(t)
}

type liveSource struct {
	base     string // "" = GitHub 直连,其它为镜像前缀(带尾斜杠)
	via      string // 返回给前端的来源标记
	proxyURL string // 非空时走本机内核的 mixed 入站,和上游 open-box/update.sh 一致
	attempts int
}

// 这两个变量是测试接缝:真实环境指向 GitHub 与本机内核 mixed 入站 127.0.0.1:7891。
var (
	updateGitHubBase = "https://github.com"
	updateAPIBase    = "https://api.github.com"
	localProxyProbe  = localProxyURL
)

// localProxyURL 探测本机内核的 mixed 入站 127.0.0.1:7891。上游面板同样优先走这个入口,
// 让更新检查复用用户当前的分流/代理;内核没在跑时才退回系统网络。
func localProxyURL() string {
	conn, err := net.DialTimeout("tcp", "127.0.0.1:7891", 200*time.Millisecond)
	if err != nil {
		return ""
	}
	_ = conn.Close()
	return "http://127.0.0.1:7891"
}

func updateHTTPClient(proxyURL string, timeout time.Duration) *http.Client {
	tr := &http.Transport{
		Proxy:                 http.ProxyFromEnvironment,
		DialContext:           (&net.Dialer{Timeout: 5 * time.Second}).DialContext,
		TLSHandshakeTimeout:   5 * time.Second,
		ResponseHeaderTimeout: timeout,
	}
	if proxyURL != "" {
		if u, err := url.Parse(proxyURL); err == nil {
			tr.Proxy = http.ProxyURL(u)
			tr.DialContext = (&net.Dialer{Timeout: 3 * time.Second}).DialContext
		}
	}
	return &http.Client{Transport: tr, Timeout: timeout}
}

func (c *Checker) liveSources(channel string) ([]liveSource, error) {
	proxy := localProxyProbe()
	var out []liveSource
	withProxy := func(base, via string, attempts int) liveSource {
		if proxy != "" {
			return liveSource{base: base, via: via, proxyURL: proxy, attempts: attempts}
		}
		return liveSource{base: base, via: via, attempts: attempts}
	}
	prefixes := append([]string(nil), builtinUpdateMirrors...)
	if p := strings.TrimSpace(c.MirrorPrefix); p != "" {
		prefixes = append([]string{strings.TrimRight(p, "/") + "/"}, prefixes...)
	}
	switch channel {
	case "direct":
		out = append(out, withProxy("", "direct", 3))
	case "mirror":
		if p := strings.TrimSpace(c.MirrorPrefix); p != "" {
			prefixes = []string{strings.TrimRight(p, "/") + "/"}
		}
		for _, p := range prefixes {
			out = append(out, withProxy(p, p, 2))
		}
	case "", "auto":
		out = append(out, withProxy("", "direct", 2))
		for _, p := range prefixes {
			out = append(out, withProxy(p, p, 2))
		}
	default:
		return nil, errors.New("通道只能是 auto、direct 或 mirror")
	}
	return out, nil
}

func (c *Checker) fetchLiveText(ctx context.Context, src liveSource, rawURL string, limit int64) (string, int, error) {
	target := rawURL
	if src.base != "" {
		target = src.base + rawURL
	}
	client := updateHTTPClient(src.proxyURL, updateTimeout)
	defer client.CloseIdleConnections()
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	var lastErr error
	for attempt := 1; attempt <= src.attempts; attempt++ {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
		if err != nil {
			return "", 0, err
		}
		req.Header.Set("User-Agent", "Open-Box")
		req.Header.Set("Accept", "application/vnd.github+json")
		resp, err := client.Do(req)
		if err != nil {
			if errors.Is(ctx.Err(), context.Canceled) {
				return "", 0, ctx.Err()
			}
			lastErr = err
			continue
		}
		body, readErr := io.ReadAll(io.LimitReader(resp.Body, limit))
		_ = resp.Body.Close()
		if readErr != nil {
			lastErr = readErr
			continue
		}
		if resp.StatusCode >= 500 || resp.StatusCode == http.StatusTooManyRequests {
			lastErr = fmt.Errorf("HTTP %d", resp.StatusCode)
			continue
		}
		return string(body), resp.StatusCode, nil
	}
	if lastErr == nil {
		lastErr = errors.New("所有来源都取不到")
	}
	return "", 0, lastErr
}

var atomTagRe = regexp.MustCompile(`/releases/tag/(v[0-9][0-9A-Za-z._-]*)`)

var (
	atomEntryRe   = regexp.MustCompile(`(?s)<entry>(.*?)</entry>`)
	atomContentRe = regexp.MustCompile(`(?s)<content[^>]*>(.*?)</content>`)
	atomUpdatedRe = regexp.MustCompile(`<updated>([^<]+)</updated>`)
	htmlHeadingRe = regexp.MustCompile(`(?i)<h[1-6][^>]*>`)
	htmlTagRe     = regexp.MustCompile(`(?s)<[^>]*>`)
)

// noteFromAtom 从 releases.atom 的条目里取某一版的说明。GitHub API 被限流(403)时
// atom 仍可用,且镜像也支持 /releases.atom;content 是 HTML 转义后的 HTML,转成前端
// 能解析的简单 Markdown(标题 / 列表 / 段落 / 行内代码)。
func noteFromAtom(feed, tag string) *Note {
	for _, em := range atomEntryRe.FindAllStringSubmatch(feed, -1) {
		entry := em[1]
		if !strings.Contains(entry, "/releases/tag/"+tag+`"`) && !strings.Contains(entry, "/"+tag+"</id>") {
			continue
		}
		cm := atomContentRe.FindStringSubmatch(entry)
		if len(cm) != 2 {
			continue
		}
		body := html.UnescapeString(cm[1])
		r := strings.NewReplacer(
			"<br>", "\n", "<br/>", "\n", "<br />", "\n",
			"<li>", "\n- ", "</li>", "\n",
			"<p>", "\n", "</p>", "\n",
			"<code>", "`", "</code>", "`",
		)
		body = r.Replace(body)
		body = htmlHeadingRe.ReplaceAllString(body, "\n## ")
		body = htmlTagRe.ReplaceAllString(body, "")
		body = html.UnescapeString(body)
		var lines []string
		blank := false
		for _, line := range strings.Split(strings.ReplaceAll(body, "\r", ""), "\n") {
			line = strings.TrimSpace(line)
			if line == "" {
				if len(lines) > 0 && !blank {
					lines = append(lines, "")
					blank = true
				}
				continue
			}
			lines = append(lines, line)
			blank = false
		}
		text := strings.TrimSpace(strings.Join(lines, "\n"))
		if text == "" {
			continue
		}
		date := ""
		if um := atomUpdatedRe.FindStringSubmatch(entry); len(um) == 2 {
			date = strings.TrimSpace(um[1])
		}
		if utf8.RuneCountInString(text) > maxNoteRunes {
			text = string([]rune(text)[:maxNoteRunes]) + "\n\n…(说明太长,已截断,完整内容见发布页)"
		}
		return &Note{Version: tag, Date: date, Body: text}
	}
	return nil
}

type liveTagResult struct {
	tag string
	via string
}

// latestFromSource 在单个来源上取最新版:先 releases/latest 的 302 Location(上游同款,
// 不碰 api.github.com 避免限流),再看 releases.atom(有的镜像不回跳转,或 /latest 返回首页)。
func (c *Checker) latestFromSource(ctx context.Context, src liveSource) (string, error) {
	srcCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	target := updateGitHubBase + "/" + c.repo() + "/releases/latest"
	if src.base != "" {
		target = src.base + target
	}
	client := updateHTTPClient(src.proxyURL, updateTimeout)
	defer client.CloseIdleConnections()
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	var lastErr error
	for attempt := 1; attempt <= src.attempts; attempt++ {
		req, err := http.NewRequestWithContext(srcCtx, http.MethodGet, target, nil)
		if err != nil {
			return "", err
		}
		req.Header.Set("User-Agent", "Open-Box")
		req.Header.Set("Accept", "application/vnd.github+json")
		resp, err := client.Do(req)
		if err != nil {
			if srcCtx.Err() != nil {
				return "", srcCtx.Err()
			}
			lastErr = err
			continue
		}
		loc := resp.Header.Get("Location")
		status := resp.StatusCode
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 32<<10))
		_ = resp.Body.Close()
		if tag := tagFromReleaseURL(loc); tag != "" && tagRe.MatchString(tag) {
			return tag, nil
		}
		lastErr = fmt.Errorf("HTTP %d", status)
	}
	// 镜像有时不支持 /releases/latest 的 302(gh-proxy 会回首页),GitHub API 经镜像
	// 仍可用:先问 API,再退回 releases.atom。
	apiURL := updateAPIBase + "/repos/" + c.repo() + "/releases/latest"
	if body, status, err := c.fetchLiveText(srcCtx, src, apiURL, 512<<10); err == nil && status == http.StatusOK {
		var r struct {
			Tag string `json:"tag_name"`
		}
		if json.Unmarshal([]byte(body), &r) == nil && tagRe.MatchString(r.Tag) {
			return r.Tag, nil
		}
	}
	body, status, err := c.fetchLiveText(srcCtx, src, updateGitHubBase+"/"+c.repo()+"/releases.atom", 512<<10)
	if err != nil {
		if lastErr != nil {
			return "", lastErr
		}
		return "", err
	}
	if status != http.StatusOK {
		if lastErr != nil {
			return "", lastErr
		}
		return "", fmt.Errorf("HTTP %d", status)
	}
	seen := map[string]bool{}
	var tags []string
	for _, m := range atomTagRe.FindAllStringSubmatch(body, -1) {
		t := strings.TrimSpace(m[1])
		if t != "" && !seen[t] && tagRe.MatchString(t) {
			seen[t] = true
			tags = append(tags, t)
		}
	}
	sort.Slice(tags, func(i, j int) bool {
		vi, ok1 := ParseVersion(tags[i])
		vj, ok2 := ParseVersion(tags[j])
		if ok1 && ok2 {
			return vi.Compare(vj) > 0
		}
		return tags[i] > tags[j]
	})
	if len(tags) > 0 {
		return tags[0], nil
	}
	if lastErr != nil {
		return "", lastErr
	}
	return "", errors.New("没有找到版本号")
}

// raceLatest 在多个镜像间并发取版本号,谁先给出合法版本号就用谁,其余请求取消。
func (c *Checker) raceLatest(ctx context.Context, sources []liveSource) (string, string, error) {
	runCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	resCh := make(chan liveTagResult, len(sources))
	errCh := make(chan error, len(sources))
	var wg sync.WaitGroup
	for _, src := range sources {
		wg.Add(1)
		go func(src liveSource) {
			defer wg.Done()
			tag, err := c.latestFromSource(runCtx, src)
			if err != nil {
				errCh <- err
				return
			}
			select {
			case resCh <- liveTagResult{tag: tag, via: src.via}:
				cancel()
			default:
			}
		}(src)
	}
	done := make(chan struct{})
	go func() {
		wg.Wait()
		close(done)
	}()
	select {
	case res := <-resCh:
		cancel()
		<-done
		if res.tag != "" {
			return res.tag, res.via, nil
		}
	case <-done:
	}
	select {
	case res := <-resCh:
		if res.tag != "" {
			return res.tag, res.via, nil
		}
	default:
	}
	var last error
	for {
		select {
		case e := <-errCh:
			last = e
			continue
		default:
		}
		break
	}
	if last == nil {
		if ctx.Err() != nil {
			return "", "", ctx.Err()
		}
		last = errors.New("所有来源均不可用")
	}
	return "", "", last
}

// latestLive 先按优先级问 GitHub 直连(上游同款:先 direct),直连不通再并发问内置镜像。
// 并发只用于镜像之间:若让镜像和直连抢结果,缓存较旧的镜像可能抢先返回旧版本。
func (c *Checker) latestLive(ctx context.Context, channel string) (string, string, error) {
	sources, err := c.liveSources(channel)
	if err != nil {
		return "", "", err
	}
	var mirrors []liveSource
	var last error
	for _, src := range sources {
		if src.base != "" {
			mirrors = append(mirrors, src)
			continue
		}
		tag, err := c.latestFromSource(ctx, src)
		if err == nil {
			return tag, src.via, nil
		}
		last = err
	}
	if len(mirrors) > 0 {
		tag, via, err := c.raceLatest(ctx, mirrors)
		if err == nil {
			return tag, via, nil
		}
		if last == nil {
			last = err
		}
	}
	if last == nil {
		if ctx.Err() != nil {
			return "", "", ctx.Err()
		}
		last = errors.New("所有来源均不可用")
	}
	return "", "", fmt.Errorf("没能取到路由器最新版本号:%v", last)
}

func (c *Checker) latestViaRedirect(ctx context.Context) (string, string, error) {
	return c.latestLive(ctx, "auto")
}

// latestOn 在指定通道上找最新一版(只看带本架构安装包的)。
func (c *Checker) latestOn(ctx context.Context, via string) (ghRelease, error) {
	arch := c.arch()
	if !release.ValidArch(arch) {
		return ghRelease{}, fmt.Errorf("本机架构 %q 没有安装包(只出 amd64 / arm64)", arch)
	}
	var list []ghRelease
	if err := c.get(ctx, "/repos/"+c.repo()+"/releases?per_page=30", via, &list); err != nil {
		return ghRelease{}, err
	}
	var best ghRelease
	var bestV Version
	for _, r := range list {
		if r.Draft {
			continue
		}
		// 没有本架构的安装包就不算:装了也装不上,不该催人升级(M6 第一节第 4 条)
		if _, ok := r.Archive(arch); !ok {
			continue
		}
		pv, ok := ParseVersion(r.Tag)
		if !ok {
			continue
		}
		if best.Tag == "" || pv.Compare(bestV) > 0 {
			best, bestV = r, pv
		}
	}
	if best.Tag == "" {
		return ghRelease{}, fmt.Errorf("仓库里没有找到带 %s 安装包的发布", arch)
	}
	return best, nil
}

// CheckResult 对应前端 checkUpdate 的响应。
type CheckResult struct {
	Current   string `json:"current"`
	HasUpdate bool   `json:"hasUpdate"`
	Latest    string `json:"latest"`
	Via       string `json:"via"`
}

// Check 比较当前版本和最新发布。当前版本认不出来(开发构建 "dev")时 hasUpdate 一律为假:没法比,不拿它去催人升级。
func (c *Checker) Check(ctx context.Context, current string) (*CheckResult, error) {
	tag, via, err := c.Latest(ctx)
	if err != nil {
		return nil, err
	}
	res := &CheckResult{Current: current, Latest: tag, Via: via}
	cv, ok1 := ParseVersion(current)
	lv, ok2 := ParseVersion(tag)
	res.HasUpdate = ok1 && ok2 && lv.Compare(cv) > 0
	return res, nil
}

// Plan 是一次升级要下载的东西:安装包与 SHA256SUMS 走同一个通道。
type Plan struct {
	Tag     string `json:"tag"`
	Arch    string `json:"arch"`
	Via     string `json:"via"`
	Archive Asset  `json:"archive"`
	Sums    Asset  `json:"sums"`
}

// routesFor 按通道给出可走的通道顺序。direct 只直连、mirror 只走镜像、auto 先直连再镜像。
func (c *Checker) routesFor(channel string) ([]string, error) {
	switch channel {
	case "direct":
		return []string{"api"}, nil
	case "mirror":
		p := strings.TrimSpace(c.MirrorPrefix)
		if p == "" {
			return nil, errors.New("没有配置镜像前缀,不能用镜像通道")
		}
		return []string{p}, nil
	case "auto":
		return c.routes(), nil
	}
	return nil, errors.New("通道只能是 auto、direct 或 mirror")
}

// byTag 在指定通道上取一版。tag 空 = 取最新版。
func (c *Checker) byTag(ctx context.Context, via, tag string) (ghRelease, error) {
	if tag == "" {
		return c.latestOn(ctx, via)
	}
	var r ghRelease
	if err := c.get(ctx, "/repos/"+c.repo()+"/releases/tags/"+url.PathEscape(tag), via, &r); err != nil {
		return ghRelease{}, err
	}
	if r.Draft {
		return ghRelease{}, errNotFound
	}
	return r, nil
}

// Plan 按通道定下这次要装哪一版、从哪下。tag 空 = 最新版;tag 非空 = 装指定那一版(仍要求它带本架构的安装包)。
// 校验和清单也必须有:没有它就没法核对下载下来的东西。
func (c *Checker) Plan(ctx context.Context, channel, tag string) (*Plan, error) {
	if c.APIBase == "" {
		return c.planLive(ctx, channel, tag)
	}
	routes, err := c.routesFor(channel)
	if err != nil {
		return nil, err
	}
	arch := c.arch()
	if !release.ValidArch(arch) {
		return nil, fmt.Errorf("本机架构 %q 没有安装包(只出 amd64 / arm64)", arch)
	}
	var last error
	for _, via := range routes {
		r, err := c.byTag(ctx, via, tag)
		if err != nil {
			last = err
			continue
		}
		archive, ok := r.Archive(arch)
		if !ok {
			last = fmt.Errorf("%s 没有 %s 的安装包", r.Tag, arch)
			continue
		}
		sums, ok := r.Sums()
		if !ok {
			last = fmt.Errorf("%s 没有 %s,无法校验下载内容", r.Tag, release.SumsName)
			continue
		}
		return &Plan{Tag: r.Tag, Arch: arch, Via: via, Archive: archive, Sums: sums}, nil
	}
	if last == nil {
		last = errors.New("没有可用的通道")
	}
	return nil, last
}

// planLive 是真实环境下的升级计划:直接从 releases/latest 或 releases.atom 取版本号,
// 再按本仓库固定的资产名拼出下载地址,不再依赖可能被限流/直连不通的 api.github.com。
// 镜像由 update.sh 同款的 BUILTIN_MIRRORS 提供,下载器会复用本机 mixed 入站。
func (c *Checker) planLive(ctx context.Context, channel, tag string) (*Plan, error) {
	arch := c.arch()
	if !release.ValidArch(arch) {
		return nil, fmt.Errorf("本机架构 %q 没有安装包(只出 amd64 / arm64)", arch)
	}
	via := "direct"
	if tag == "" {
		var err error
		tag, via, err = c.latestLive(ctx, channel)
		if err != nil {
			return nil, err
		}
	}
	if !tagRe.MatchString(tag) {
		return nil, fmt.Errorf("发布版本号写法不对:%q", tag)
	}
	assetBase := updateGitHubBase + "/" + c.repo() + "/releases/download/" + url.PathEscape(tag) + "/"
	archiveName := release.ArchiveName(tag, arch)
	// via 返回 "" 表示走直连(本机代理由下载 HTTP 客户端自己接管);镜像前缀原样拼在完整地址前。
	planVia := via
	if via == "direct" {
		planVia = ""
	}
	return &Plan{
		Tag:     tag,
		Arch:    arch,
		Via:     planVia,
		Archive: Asset{Name: archiveName, URL: assetBase + archiveName},
		Sums:    Asset{Name: release.SumsName, URL: assetBase + release.SumsName},
	}, nil
}

// Note / Notes 对应前端 OpenboxUpdateNote / OpenboxUpdateNotes。
type Note struct {
	Body    string `json:"body"`
	Date    string `json:"date"`
	Version string `json:"version"`
}

type Notes struct {
	Note  *Note  `json:"note"`
	URL   string `json:"url"`
	Via   string `json:"via"`
	Error string `json:"error,omitempty"`
}

var tagRe = regexp.MustCompile(`^v\d+\.\d+\.\d+(?:-main\.\d+)?$`)

// ValidTag 报告 s 是不是能直接拿来取说明的版本号写法(别的写法后端忽略、自己再探一次最新版)。
func ValidTag(s string) bool { return tagRe.MatchString(s) }

// Notes 取一版的更新说明。永远不返回错误:取不到时 Note 为 nil、Error 写原因(前端靠这个字段显示,接口始终 200)。
// latest 为空或写法不对时先探最新版。
func (c *Checker) Notes(ctx context.Context, latest string) Notes {
	if c.APIBase != "" {
		return c.notesAPI(ctx, latest)
	}
	out := Notes{URL: c.ReleasesPage()}
	tag := latest
	if !ValidTag(tag) {
		t, _, err := c.latestLive(ctx, "auto")
		if err != nil {
			out.Error = err.Error()
			return out
		}
		tag = t
	}
	sources, err := c.liveSources("auto")
	if err != nil {
		out.Error = err.Error()
		return out
	}
	var last error
	// 先走 API(GitHub 直连/内置镜像 + 本机 mixed 入站;与检查更新同一条路线)。
	for _, src := range sources {
		body, status, err := c.fetchLiveText(ctx, src, updateAPIBase+"/repos/"+c.repo()+"/releases/tags/"+url.PathEscape(tag), maxBody)
		if err != nil {
			last = err
			continue
		}
		if status != http.StatusOK {
			last = fmt.Errorf("HTTP %d", status)
			continue
		}
		var r ghRelease
		if err := json.Unmarshal([]byte(body), &r); err != nil {
			last = errors.New("发布服务器的响应不是预期的格式")
			continue
		}
		text := r.Body
		if utf8.RuneCountInString(text) > maxNoteRunes {
			text = string([]rune(text)[:maxNoteRunes]) + "\n\n…(说明太长,已截断,完整内容见发布页)"
		}
		out.Note = &Note{Version: r.Tag, Date: r.Published, Body: text}
		out.Via = src.via
		return out
	}
	// API 被限流(403)或不可达时,先查 releases.atom:GitHub 的 atom 仍可用,
	// 里面的 <content> 就是该版本的完整说明。
	for _, src := range sources {
		body, status, err := c.fetchLiveText(ctx, src, updateGitHubBase+"/"+c.repo()+"/releases.atom", maxBody)
		if err != nil {
			last = err
			continue
		}
		if status != http.StatusOK {
			last = fmt.Errorf("HTTP %d", status)
			continue
		}
		if n := noteFromAtom(body, tag); n != nil {
			out.Note = n
			out.Via = src.via
			return out
		}
	}
	// 再取该版本的 release-notes.md 附件(上游 Release 同款资产)。
	for _, src := range sources {
		body, status, err := c.fetchLiveText(ctx, src, updateGitHubBase+"/"+c.repo()+"/releases/download/"+url.PathEscape(tag)+"/release-notes.md", maxBody)
		if err != nil {
			last = err
			continue
		}
		if status != http.StatusOK {
			last = fmt.Errorf("HTTP %d", status)
			continue
		}
		text := strings.TrimSpace(body)
		if text == "" || strings.HasPrefix(text, "<") {
			continue
		}
		if utf8.RuneCountInString(text) > maxNoteRunes {
			text = string([]rune(text)[:maxNoteRunes])
		}
		out.Note = &Note{Version: tag, Date: "", Body: text}
		out.Via = src.via
		return out
	}
	if last != nil {
		out.Error = last.Error()
	}
	return out
}

// notesAPI 是测试/自定义 APIBase 下的旧路径;真实环境走 Notes 的直连/镜像/本机代理路线。
func (c *Checker) notesAPI(ctx context.Context, latest string) Notes {
	out := Notes{URL: c.ReleasesPage()}
	tag := latest
	if !ValidTag(tag) {
		t, _, err := c.Latest(ctx)
		if err != nil {
			out.Error = err.Error()
			return out
		}
		tag = t
	}
	var last error
	for _, v := range c.routes() {
		var r ghRelease
		if err := c.get(ctx, "/repos/"+c.repo()+"/releases/tags/"+url.PathEscape(tag), v, &r); err != nil {
			last = err
			continue
		}
		body := r.Body
		if utf8.RuneCountInString(body) > maxNoteRunes {
			body = string([]rune(body)[:maxNoteRunes]) + "\n\n…(说明太长,已截断,完整内容见发布页)"
		}
		out.Note = &Note{Version: r.Tag, Date: r.Published, Body: body}
		out.Via = v
		return out
	}
	// 511/462: API 取不到(常见于限流)时,从直连/镜像取该版本的 release-notes.md 附件。
	sources := []string{""}
	if p := strings.TrimSpace(c.MirrorPrefix); p != "" {
		sources = append(sources, p)
	}
	for _, src := range sources {
		prefix := ""
		if src != "" {
			prefix = strings.TrimRight(src, "/") + "/"
		}
		target := prefix + "https://github.com/" + c.repo() + "/releases/download/" + url.PathEscape(tag) + "/release-notes.md"
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
		if err != nil {
			continue
		}
		req.Header.Set("User-Agent", "openbox-backend")
		resp, err := c.client().Do(req)
		if err != nil {
			continue
		}
		bodyBytes, rerr := io.ReadAll(io.LimitReader(resp.Body, maxBody))
		status := resp.StatusCode
		_ = resp.Body.Close()
		if rerr != nil || status != http.StatusOK {
			continue
		}
		text := strings.TrimSpace(string(bodyBytes))
		if text == "" || strings.HasPrefix(text, "<") {
			continue
		}
		body := text
		if utf8.RuneCountInString(body) > maxNoteRunes {
			body = string([]rune(body)[:maxNoteRunes])
		}
		out.Note = &Note{Version: tag, Date: "", Body: body}
		out.Via = "direct"
		if src != "" {
			out.Via = prefix
		}
		out.Error = ""
		return out
	}
	if last != nil {
		out.Error = last.Error()
	}
	return out
}

// Package egresscountry 判断路由器自己的出口公网 IP,以及这个 IP 在哪个国家。
//
// 对齐上游 v0.1.509 的 system/router-region.mjs(fetchEgressIp / ipCountry / detectEgressCountry),
// 两件事都刻意不用第三方「查 IP」接口:
//
//   - 出口 IP 只问两家国内 DDNS 的回显(ip.3322.net、ddns.oray.com/checkip),而且经一个
//     只有 direct 出站、打了内核自身流量标记的临时 sing-box 去取。正在跑的内核开着 tun /
//     auto_redirect 时,路由器自己发起的连接一样会被抓进内核按分流规则走;api.ip.sb、
//     ipwho.is、ipify 这类「IP 检测」站正好落进代理规则,回的是节点的 IP——中国大陆的路由器
//     会被判成境外(实测:真实出口 39.190.55.110,经内核问 api.ip.sb 回 209.141.37.44 美国)。
//     打上标记(mark 0x2024,和 init 脚本、入口旁路用同一个)的连接在 nftables 里直接 return,
//     不走 tun,于是回显的是路由器自己的 WAN 地址;两家国内 DDNS 的回显本身也不会被上一级
//     路由器的分流送进代理。
//   - 国家不看任何外部接口,按随包规则库的 geoip-<cc>.srs 查(和内核匹配用同一份 IP 名单),
//     常见的先查、命中就停;都不中才遍历目录里的全部国家。
package egresscountry

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/netip"
	"os"
	"os/exec"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/timeflysoon/Open-Box/backend/internal/geodata"
	"github.com/timeflysoon/Open-Box/backend/internal/regiondetect"
	"github.com/timeflysoon/Open-Box/backend/internal/rulelist"
)

// URLs 是取出口 IP 的两家国内 DDNS 回显(两家一起问,谁先给出合法 IP 用谁)。
var URLs = []string{"https://ip.3322.net", "https://ddns.oray.com/checkip"}

const (
	// ProbeMark 是内核自身流量的标记(TUN_OUTPUT_MARK 0x2024,十进制 8228):
	// 打了它的连接不经过 tun / auto_redirect 的转发。mihomo 那边同一条 nft 规则也是 0x2024。
	ProbeMark = 0x2024
	// DefaultTimeout 是单家回显的等待上限(上游 FETCH_TIMEOUT_MS)。
	DefaultTimeout = 15 * time.Second
	// DefaultDNS 是直连侧 DNS 全都没有时的兜底(中国大陆的公共 DNS,和随包默认的直连上游一致)。
	DefaultDNS = "223.5.5.5"

	stderrMax = 2 << 10
)

// Fetcher 用临时 sing-box 实例的 `tools fetch` 从直连侧取出口 IP。
// 临时配置只有 direct 出站与一台直连 DNS,不监听端口、不碰 tun、不改任何系统设置,用完即删。
type Fetcher struct {
	Bin string // sing-box 可执行文件
	Dir string // 放临时配置的目录(0700)
	// DNS 取直连侧的 DNS 服务器(每次现取:网络换了、档案改了都不用重建);空或全空则用 Fallback。
	DNS func() []string
	// Fallback 是 DNS 为空时的兜底;空则 DefaultDNS。
	Fallback string
	// URLs 为空用 URLs。
	URLs []string
	// Timeout 为零用 DefaultTimeout。
	Timeout time.Duration
	// Run 执行一次 `sing-box tools fetch -c <配置> <地址>` 并回正文;nil 时真起进程(测试里换掉)。
	Run func(ctx context.Context, cfgPath, url string) (string, error)

	mu sync.Mutex // 同一时刻只跑一批:配置文件与进程都不多开
}

var ipv4Re = regexp.MustCompile(`\b(?:\d{1,3}\.){3}\d{1,3}\b`)

// ParseIP 从回显正文里取第一个公网 IPv4。
// ip.3322.net 只回地址;ddns.oray.com/checkip 回「Current IP Address: x.x.x.x」。
// 回显是私网 / 保留地址说明前面还有一层转发,判不了,按失败算(上游同口径)。
func ParseIP(body string) (string, error) {
	m := ipv4Re.FindString(body)
	if m == "" {
		return "", errors.New("回显里没有 IP 地址")
	}
	a, err := netip.ParseAddr(m)
	if err != nil {
		return "", fmt.Errorf("回显的地址不合法(%s)", m)
	}
	if !a.Unmap().Is4() {
		return "", fmt.Errorf("回显的不是 IPv4(%s)", m)
	}
	if !regiondetect.Public(a) {
		return "", fmt.Errorf("回显的不是公网地址(%s)", m)
	}
	return a.Unmap().String(), nil
}

func (f *Fetcher) urls() []string {
	if len(f.URLs) > 0 {
		return f.URLs
	}
	return URLs
}

func (f *Fetcher) dns() string {
	if f.DNS != nil {
		for _, s := range f.DNS() {
			if s = strings.TrimSpace(s); s != "" {
				return s
			}
		}
	}
	if f.Fallback != "" {
		return f.Fallback
	}
	return DefaultDNS
}

func (f *Fetcher) timeout() time.Duration {
	if f.Timeout > 0 {
		return f.Timeout
	}
	return DefaultTimeout
}

// config 生成临时实例的配置:一台直连 DNS、一个 direct 出站、默认路由打探测标记。
func (f *Fetcher) config() ([]byte, error) {
	route := map[string]any{"default_domain_resolver": "resolver"}
	// 只有 Linux 有 SO_MARK:socket 上没有这个选项的内核会把整份配置判成不合法,所以按平台来
	if hasSocketMark() {
		route["default_mark"] = ProbeMark
	}
	cfg := map[string]any{
		"log": map[string]any{"level": "error", "timestamp": false},
		"dns": map[string]any{
			"servers": []any{map[string]any{"type": "udp", "server": f.dns(), "tag": "resolver"}},
			"final":   "resolver",
		},
		"outbounds": []any{map[string]any{"type": "direct", "tag": "direct"}},
		"route":     route,
	}
	return json.Marshal(cfg)
}

// IP 判一次出口公网 IP。两家回显一起问,第一家给出合法 IP 的为准(不等慢的那家);
// 都取不到时返回按「主机: 原因」列出的错误。
func (f *Fetcher) IP(ctx context.Context) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()

	cfg, err := f.config()
	if err != nil {
		return "", err
	}
	path, err := f.writeConfig(cfg)
	if err != nil {
		return "", err
	}
	urls := f.urls()
	type result struct {
		ip  string
		err error
	}
	out := make(chan result, len(urls))
	var wg sync.WaitGroup
	for _, u := range urls {
		wg.Add(1)
		go func(u string) {
			defer wg.Done()
			ip, err := f.fetchOne(ctx, path, u)
			out <- result{ip: ip, err: err}
		}(u)
	}
	// 先拿到结果的立刻用;配置文件要等每个进程都起来读完才删
	go func() { wg.Wait(); close(out); _ = os.Remove(path) }()

	var fails []string
	for r := range out {
		if r.err == nil {
			return r.ip, nil
		}
		fails = append(fails, r.err.Error())
	}
	if len(fails) == 0 {
		return "", errors.New("取不到出口 IP")
	}
	return "", errors.New("取不到出口 IP:" + strings.Join(fails, ";"))
}

// fetchOne 问一家回显。
func (f *Fetcher) fetchOne(ctx context.Context, cfgPath, url string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, f.timeout())
	defer cancel()
	body, err := f.run(ctx, cfgPath, url)
	if err != nil {
		return "", fmt.Errorf("%s: %s", hostOf(url), shortErr(err))
	}
	ip, err := ParseIP(body)
	if err != nil {
		return "", fmt.Errorf("%s: %s", hostOf(url), err.Error())
	}
	return ip, nil
}

func (f *Fetcher) run(ctx context.Context, cfgPath, url string) (string, error) {
	if f.Run != nil {
		return f.Run(ctx, cfgPath, url)
	}
	bin := f.Bin
	if bin == "" {
		bin = "sing-box"
	}
	cmd := exec.CommandContext(ctx, bin, "tools", "fetch", "-c", cfgPath, url)
	var stdout, stderr limitedBuffer
	stdout.max, stderr.max = 0, stderrMax
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil {
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		msg := strings.TrimSpace(stderr.String())
		// 临时配置的路径每轮都变,报错里换成固定名字,不把目录结构带出去
		msg = strings.ReplaceAll(msg, cfgPath, "config.json")
		if msg == "" {
			msg = err.Error()
		}
		return "", errors.New(firstLine(msg))
	}
	return stdout.String(), nil
}

func (f *Fetcher) writeConfig(cfg []byte) (string, error) {
	dir := f.Dir
	if dir == "" {
		dir = os.TempDir()
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", fmt.Errorf("创建临时目录失败: %v", err)
	}
	file, err := os.CreateTemp(dir, "egress-*.json")
	if err != nil {
		return "", fmt.Errorf("创建临时配置失败: %v", err)
	}
	name := file.Name()
	if err := file.Chmod(0o600); err != nil {
		file.Close()
		_ = os.Remove(name)
		return "", err
	}
	if _, err := file.Write(cfg); err != nil {
		file.Close()
		_ = os.Remove(name)
		return "", err
	}
	if err := file.Close(); err != nil {
		_ = os.Remove(name)
		return "", err
	}
	return name, nil
}

// Entries 是 Countries 需要的规则库查询能力(*geodata.Library 实现它)。
type Entries interface {
	Entries(ctx context.Context, tag string) (*geodata.Result, error)
}

// Countries 按随包 geoip 规则库判断某个 IP 在哪个国家。
type Countries struct {
	Dir   string         // 规则库目录(只读,里面是 geoip-<cc>.srs;Store 非空时不用)
	Store *geodata.Store // 526 布局(geodata.tar.gz + manifest.json);非空时从清单列国家
	Lib   Entries
}

// Common 是常查的一批国家(上游 COMMON_COUNTRIES):常见的和地区分流里出现的先查、命中就停。
// 正式路由器只有 1 GB 内存,一份 geoip 解一次就够贵了,顺序会直接影响判定耗时。
var Common = []string{
	"cn", "hk", "tw", "mo", "jp", "sg", "us", "kr", "gb", "de", "fr", "nl", "ca", "au",
	"ru", "in", "my", "th", "vn", "ph", "id", "ae", "tr", "it", "es",
}

var (
	countryFileRe = regexp.MustCompile(`^geoip-([a-z]{2})\.srs$`)
	countryTagRe  = regexp.MustCompile(`^geoip-([a-z]{2})$`)
)

// available 列出规则库目录里有哪些国家(读目录或清单,不解码)。
func (c *Countries) available() []string {
	if c.Store != nil {
		var out []string
		for _, tag := range c.Store.Tags() {
			if m := countryTagRe.FindStringSubmatch(tag); m != nil {
				out = append(out, m[1])
			}
		}
		return out
	}
	items, err := os.ReadDir(c.Dir)
	if err != nil {
		return nil
	}
	out := make([]string, 0, len(items))
	for _, item := range items {
		if item.IsDir() {
			continue
		}
		if m := countryFileRe.FindStringSubmatch(item.Name()); m != nil {
			out = append(out, m[1])
		}
	}
	return out
}

// Of 返回这个 IP 的两位大写国家代码;规则库里都查不到返回空串(不是错误)。
// first 是先查的一批(地区分流里出现的国家),照上游的做法排在 Common 前面。
func (c *Countries) Of(ctx context.Context, ip string, first []string) (string, error) {
	addr, err := netip.ParseAddr(strings.TrimSpace(ip))
	if err != nil {
		return "", fmt.Errorf("出口 IP 不合法(%s)", ip)
	}
	addr = addr.Unmap()
	all := c.available()
	if len(all) == 0 {
		return "", geodata.ErrNoLibrary
	}
	has := make(map[string]bool, len(all))
	for _, cc := range all {
		has[cc] = true
	}
	order := make([]string, 0, len(all))
	seen := make(map[string]bool, len(all))
	add := func(cc string) {
		cc = strings.ToLower(strings.TrimSpace(cc))
		if cc == "" || seen[cc] || !has[cc] {
			return
		}
		seen[cc] = true
		order = append(order, cc)
	}
	for _, cc := range first {
		add(cc)
	}
	for _, cc := range Common {
		add(cc)
	}
	for _, cc := range all {
		add(cc)
	}

	for _, cc := range order {
		res, err := c.Lib.Entries(ctx, "geoip-"+cc)
		if err != nil || res == nil {
			if ctx.Err() != nil {
				return "", ctx.Err()
			}
			continue
		}
		if containsIP(res.Entries, addr) {
			return strings.ToUpper(cc), nil
		}
	}
	return "", nil
}

// containsIP 在解出来的条目里找这个地址(只看 ip_cidr 那几条)。
func containsIP(entries []rulelist.Entry, addr netip.Addr) bool {
	for _, e := range entries {
		if e.Type != "ip_cidr" {
			continue
		}
		prefix, err := netip.ParsePrefix(strings.TrimSpace(e.Value))
		if err != nil {
			continue
		}
		if prefix.Contains(addr) {
			return true
		}
	}
	return false
}

// Detector 让「DNS 上游」卡片的地区判断也用同一套出口 IP + 规则库口径
// (上游 dns-upstream-test 的 region-detect 与客户端页的 egress-country 共用 fetchEgressIp),
// 同时给客户端页的 egress-country 用。实现 internal/api/dns 的 Detector 接口。
type Detector struct {
	Fetcher   *Fetcher
	Countries *Countries
	// First 返回先查的国家(地区分流里出现的);nil 表示没有。
	First func(ctx context.Context) []string

	mu       sync.Mutex // 同一时刻只判一次,和上游的 d.mu 一致
	inflight atomic.Int32
}

// Pending 在有判断正在进行时为真(给前端轮询用)。
func (d *Detector) Pending() bool { return d.inflight.Load() > 0 }

// Detect 判一次。判不出时 Region 为 nil、Error 写原因。
func (d *Detector) Detect(ctx context.Context) regiondetect.Result {
	d.inflight.Add(1)
	defer d.inflight.Add(-1)
	d.mu.Lock()
	defer d.mu.Unlock()

	ip, err := d.Fetcher.IP(ctx)
	if err != nil {
		return regiondetect.Result{Error: "判断地区失败:" + err.Error()}
	}
	var first []string
	if d.First != nil {
		first = d.First(ctx)
	}
	cc, err := d.Countries.Of(ctx, ip, first)
	if err != nil {
		return regiondetect.Result{IP: ip, Error: err.Error()}
	}
	if cc == "" {
		return regiondetect.Result{IP: ip, Error: "出口 IP " + ip + " 不在随包地理库的任何国家里"}
	}
	region := regiondetect.RegionOf(cc)
	return regiondetect.Result{Region: &region, IP: ip, Country: cc}
}

// Egress 给客户端页的 egress-country 用:出口 IP + 两位国家代码。
func (d *Detector) Egress(ctx context.Context) (ip, country string, err error) {
	r := d.Detect(ctx)
	if r.Region == nil {
		return "", "", errors.New(r.Error)
	}
	return r.IP, r.Country, nil
}

func hostOf(s string) string {
	if i := strings.Index(s, "://"); i >= 0 {
		s = s[i+3:]
	}
	if i := strings.IndexAny(s, "/?"); i >= 0 {
		s = s[:i]
	}
	return s
}

// shortErr 只留原因,不带完整命令与地址。
func shortErr(err error) string {
	if errors.Is(err, context.DeadlineExceeded) {
		return "超时"
	}
	if errors.Is(err, context.Canceled) {
		return "已取消"
	}
	return firstLine(err.Error())
}

func firstLine(s string) string {
	for _, line := range strings.Split(s, "\n") {
		if line = strings.TrimSpace(line); line != "" {
			return line
		}
	}
	return ""
}

// limitedBuffer 只留前 max 字节(max 为 0 表示不限)。
type limitedBuffer struct {
	mu  sync.Mutex
	buf strings.Builder
	max int
}

func (b *limitedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.max > 0 {
		if room := b.max - b.buf.Len(); room <= 0 {
			return len(p), nil
		} else if len(p) > room {
			p = p[:room]
		}
	}
	b.buf.Write(p)
	return len(p), nil
}

func (b *limitedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

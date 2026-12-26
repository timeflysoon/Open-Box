package system

// dnsmasq 转发模式下对路由器 dnsmasq 的接管(对齐上游 v0.1.462 system/dns-takeover.mjs):
// 按第一层的 DNS 计划把 dnsmasq 改成三种形态之一:
//
//	none     一个域名都不转发:原 DNS 原样(接管过就还原)
//	domains  原 DNS 基线原样(用户的上游、定向域名上游、noresolv 都保留)+ 一份转发文件放进 dnsmasq 的
//	         conf-dir(server=/域名/127.0.0.1#7853,一行一条);uci 列表不放我们的条目
//	all      上游只剩内核、noresolv=1:所有查询都进内核再分
//
// 三个持久化文件(都在 DataDir 下):
//
//	dnsmasq-backup.txt    接管前用户的 DNS 设置(uci show 形态),还原 / stop 的依据——它是「用户基线」
//	dnsmasq-takeover.txt  这次写了什么:第一行 plan=,后面 server= / forward= / noresolv=1,init 脚本开机照抄
//	dnsmasq-forward.conf  domains 的转发条目 + DNS 重写的 rebind 例外(all 也可能有例外)+ 查询日志那两行,开机重放
//
// 和上游同一套判断:uci 里的用户基线怎么算(上次是 all 还是 domains 决定「此刻的 uci 是不是用户原样」)、
// 什么时候必须 commit、dnsmasq 重启后起不来怎么把查询日志那两行撤掉(并记下失败,之后不再试)、
// 路由器自己有没有可用上游(没有就只能全量转发,否则没进名单的域名全解析不了)。

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/timeflysoon/Open-Box/backend/internal/store"
)

const (
	// DNSForwardConfName 是放进 dnsmasq conf-dir 的受管文件名(上游 init 脚本的 DNSMASQ_FORWARD_CONF 与之一致)。
	DNSForwardConfName = "open-box.conf"

	dnsTakeoverBackupName = "dnsmasq-backup.txt"
	dnsTakeoverStateName  = "dnsmasq-takeover.txt"
	dnsForwardFileName    = "dnsmasq-forward.conf"
	queryLogFailedName    = "dnsmasq-query-log.failed"

	// DefaultKernelDNSAddr 是内核的 DNS 入站(core 的常量 DNSInboundPort = 7853,监听 0.0.0.0 或 ::)。
	DefaultKernelDNSAddr = "127.0.0.1:7853"

	// DefaultDNSQueryLogPath 是 dnsmasq 查询日志的默认位置(OpenWrt 的 dnsmasq 跑在 ujail 里,
	// 只有 /var/run/dnsmasq/ 是可写挂载)。
	DefaultDNSQueryLogPath = "/var/run/dnsmasq/open-box-query.log"

	// defaultResolvFile 是 netifd 按 WAN / 接口 DNS 写的解析文件。
	defaultResolvFile = "/tmp/resolv.conf.d/resolv.conf.auto"

	dnsmasqInitd = "/etc/init.d/dnsmasq"

	// 三种形态。
	PlanNone    = "none"
	PlanDomains = "domains"
	PlanAll     = "all"
)

// ErrTakeoverUnsupported:这台机器上做不了 dnsmasq 接管(不是 OpenWrt)。出现时系统没被改动。
var ErrTakeoverUnsupported = errors.New("这台机器上没法接管 DNS")

// ErrKernelDNSDown 保留给上层:接管本身不再探测内核的 DNS 入站(上游是在**重启内核之前**接管,
// 那时内核按定义还没起来),部署流程靠「重启 + 验证」兜底。上层仍可按这个错误归类「内核没应答」。
var ErrKernelDNSDown = errors.New("内核的 DNS 入站没有应答")

// TakeoverStore 是查询日志记账用的最小存储接口(*store.Store 满足)。
type TakeoverStore interface {
	Load(name string, v any) (bool, error)
	Save(name string, v any) error
	Delete(name string) error
}

// TakeoverInput 是一次接管请求(上游 applyDnsTakeover 的 opts)。
type TakeoverInput struct {
	// Mode 是档案的 dns.mode;不是 dnsmasq 就什么都不做(与上游一致)。
	Mode string
	// Forward 是第一层算出来的计划(优先)。
	Forward *TakeoverPlan
	// ForwardDomains 是老调用方只传名单的写法:有名单按 domains,没有按 all。
	ForwardDomains []string
	// RewriteSources 是 DNS 重写的源域名:它们的答案可能指回内网地址,要给 dnsmasq 加 rebind 例外。
	RewriteSources []string
	// QueryLog 为真时才考虑让 dnsmasq 记查询日志(上游 queryLogWanted(profile))。
	QueryLog bool
}

// TakeoverPlan 是第一层的 DNS 计划(上游 engine/routing-model.mjs 的 dnsmasqForwardPlan 产物,
// 展开后是 system/dns-forward.mjs 的 expandDnsForward 产物)。
//
// Expand / Expanded / Superset 三个字段不参与「怎么写 dnsmasq」——上游在调 applyDnsTakeover 之前
// 就把规则集展开完了(展开失败整份计划降成 all),这里只是把同一份对象原样带着,元数据
// (dnsForwardMeta)要记规模与超集说明。
type TakeoverPlan struct {
	Mode     string         `json:"mode"`
	Domains  []string       `json:"domains,omitempty"`
	Expand   []ExpandItem   `json:"expand,omitempty"`
	Reason   string         `json:"reason,omitempty"`
	Expanded []ExpandedItem `json:"expanded,omitempty"`
	Superset []SupersetItem `json:"superset,omitempty"`
}

// ExpandItem 是计划里「要展开的规则集」一项(上游 dnsmasqForwardPlan 的 expand):
// tag 是规则集名,owner 是它属于谁(站点集 / 前置自定义分流),展不开时的报错文案要用。
type ExpandItem struct {
	Tag   string `json:"tag"`
	Owner string `json:"owner"`
}

// ExpandedItem 记一份规则集展开出了多少条(上游 expanded)。
type ExpandedItem struct {
	Tag   string `json:"tag"`
	Count int    `json:"count"`
}

// SupersetItem 记「正则只能按字面后缀整段交给内核」的那些超集条目(上游 superset)。
type SupersetItem struct {
	Tag    string `json:"tag"`
	Regex  string `json:"regex"`
	Suffix string `json:"suffix"`
}

// TakeoverQueryLog 对应上游返回的 queryLog:{ active, reason, syslog }。
type TakeoverQueryLog struct {
	Active bool   `json:"active"`
	Reason string `json:"reason"` // user / failed / ""
	Syslog bool   `json:"syslog,omitempty"`
}

// TakeoverResult 是一次 apply 的结果(上游 applyDnsTakeover 的返回值)。
type TakeoverResult struct {
	Changed   bool             `json:"changed"`
	Actions   []string         `json:"actions"`
	Effective TakeoverPlan     `json:"effective"`
	QueryLog  TakeoverQueryLog `json:"queryLog"`
}

// TakeoverStatus 是只读的现状(给 terminal-test 的 dnsForward 用)。
type TakeoverStatus struct {
	Supported bool     // 这台机器能做接管(OpenWrt + 找得到 dnsmasq 的 conf-dir)
	Reason    string   // 不支持时的原因
	Dirs      []string // 受管文件会放的配置目录
	Applied   bool     // 状态文件记着接管、而且 uci / 受管文件还是那个样子
	Plan      string   // 生效的形态(none / domains / all)
	Domains   []string // 按域名转发时的名单(domains)
	Warnings  []string
	Competing []string // all 形态下 uci 里又冒出来的内核以外的上游
}

// DNSTakeover 做 dnsmasq 转发接管与还原。DataDir / Exec 必填。
type DNSTakeover struct {
	// DataDir 是三个持久化文件所在的目录。
	DataDir string
	// QueryLog 是让 dnsmasq 写查询日志的文件(绝对路径);空 = 不开查询日志。
	QueryLog string
	// QueryLogWanted 为 false 时不接管查询日志(上游 queryLogWanted(profile):profile.dns.filter.enabled)。
	// nil = 不额外限制,按 QueryLog 非空判断。
	QueryLogWanted func() bool
	// Exec 运行系统命令(uci、/etc/init.d/dnsmasq、pidof、sh);必填。
	Exec Runner
	// Kind 是服务管理器。Debian / Ubuntu 上没有 dnsmasq 接管这回事(上游 system/platform.mjs)。
	Kind InitKind
	// KernelAddr 是内核 DNS 入站,默认 DefaultKernelDNSAddr。
	KernelAddr string

	// Store / StateFile 只用来记「查询日志为什么没在记」,给 DNS 过滤页用。
	StateFile string
	Store     TakeoverStore

	// Sleep 是等 dnsmasq 起来时的等待(测试里换掉);Now 是时间。
	Sleep func(ctx context.Context, d time.Duration) error
	Now   func() time.Time

	mu sync.Mutex
}

// ---- 路径与小工具 ----

func (t *DNSTakeover) kernelAddr() string { return orDefault(t.KernelAddr, DefaultKernelDNSAddr) }

// upstream 是 dnsmasq 的 server= 里转发到内核的写法(host#port)。
func (t *DNSTakeover) upstream() string {
	h, p := splitHostPort(t.kernelAddr())
	if h == "" || p == "" {
		return "127.0.0.1#7853"
	}
	return h + "#" + p
}

func splitHostPort(addr string) (host, port string) {
	if i := strings.LastIndex(addr, ":"); i > 0 {
		return strings.Trim(addr[:i], "[]"), addr[i+1:]
	}
	return addr, ""
}

// KernelAddress 是接管文件里转发到的内核 DNS 入站地址(只读,给 terminal-test 的 dnsForward 用)。
func (t *DNSTakeover) KernelAddress() string { return t.kernelAddr() }

// ForwardConfPath 是开机重放用的转发文件副本(上游 dnsForwardFilePath):terminal-test 按它判断
// 某个域名此刻是交给内核还是直接问上游。
func (t *DNSTakeover) ForwardConfPath() string { return t.forwardPath() }

func (t *DNSTakeover) queryLogPath() string {
	if t.QueryLogWanted != nil && !t.QueryLogWanted() {
		return ""
	}
	return strings.TrimSpace(t.QueryLog)
}

func (t *DNSTakeover) backupPath() string  { return filepath.Join(t.DataDir, dnsTakeoverBackupName) }
func (t *DNSTakeover) statePath() string   { return filepath.Join(t.DataDir, dnsTakeoverStateName) }
func (t *DNSTakeover) forwardPath() string { return filepath.Join(t.DataDir, dnsForwardFileName) }

func (t *DNSTakeover) queryLogFailedPath() string {
	return filepath.Join(t.DataDir, queryLogFailedName)
}

func (t *DNSTakeover) now() time.Time {
	if t.Now != nil {
		return t.Now()
	}
	return time.Now()
}

func (t *DNSTakeover) sleep(ctx context.Context, d time.Duration) {
	if t.Sleep != nil {
		_ = t.Sleep(ctx, d)
		return
	}
	select {
	case <-ctx.Done():
	case <-time.After(d):
	}
}

func orDefault(v, d string) string {
	if strings.TrimSpace(v) == "" {
		return d
	}
	return v
}

// exec 跑一条系统命令(30 秒上限);启动不了才返回 error,退出码看 Code。
func (t *DNSTakeover) exec(ctx context.Context, name string, args ...string) (RunResult, error) {
	if t.Exec == nil {
		return RunResult{}, errors.New("没有可用的命令执行器")
	}
	cctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	return t.Exec(cctx, name, args...)
}

// must 是「必须成功」的命令:退出码非零就报错,stderr 带出去。uci 的 delete / del_list 不走这里——
// 目标本来就不存在时它们也返回非零,那是幂等的正常情况,不是故障。
func (t *DNSTakeover) must(ctx context.Context, name string, args []string, what string) error {
	r, err := t.exec(ctx, name, args...)
	if err != nil {
		return fmt.Errorf("%s 失败:%v", what, err)
	}
	if r.Code != 0 {
		msg := strings.TrimSpace(r.Stderr)
		if msg == "" {
			msg = strings.TrimSpace(r.Stdout)
		}
		if msg == "" {
			msg = "闪存可能已写满"
		}
		return fmt.Errorf("%s 失败(code %d):%s", what, r.Code, msg)
	}
	return nil
}

// quiet 是允许失败的调用(查询用):只看 stdout。
func (t *DNSTakeover) quiet(ctx context.Context, name string, args ...string) string {
	r, err := t.exec(ctx, name, args...)
	if err != nil {
		return ""
	}
	return r.Stdout
}

func readIfExists(p string) (string, bool) {
	b, err := os.ReadFile(p)
	if err != nil {
		return "", false
	}
	return string(b), true
}

func fileExists(p string) bool {
	_, err := os.Stat(p)
	return err == nil
}

// ---- dnsmasq 的 conf-dir ----
//
// dnsmasq 读的 conf-dir:uci 里设了 confdir 就用它(逗号后面是过滤规则,去掉),没设按 OpenWrt 的
// dnsmasq 初始化脚本的默认:/tmp/dnsmasq.<段名>.d(段名从 uci show 第一行取)。

var dnsmasqSectionRe = regexp.MustCompile(`(?m)^dhcp\.([^.=\s]+)=dnsmasq`)

func (t *DNSTakeover) confDir(ctx context.Context) string {
	set := firstField(strings.TrimSpace(t.quiet(ctx, "uci", "-q", "get", "dhcp.@dnsmasq[0].confdir")))
	if filepath.IsAbs(set) {
		return set
	}
	show := t.quiet(ctx, "uci", "-q", "show", "dhcp.@dnsmasq[0]")
	if m := dnsmasqSectionRe.FindStringSubmatch(show); m != nil {
		return "/tmp/dnsmasq." + m[1] + ".d"
	}
	return "/tmp/dnsmasq.d"
}

func firstField(s string) string {
	if i := strings.Index(s, ","); i >= 0 {
		return strings.TrimSpace(s[:i])
	}
	return strings.TrimSpace(s)
}

func (t *DNSTakeover) installedForwardPath(ctx context.Context) string {
	return filepath.Join(t.confDir(ctx), DNSForwardConfName)
}

// ---- 用户基线与备份 ----

type dnsmasqBaseline struct {
	Servers     []string
	Noresolv    *string
	Cachesize   *string
	MaxCacheTTL *string
}

type dnsmasqCurrent struct {
	Servers     []string
	Noresolv    *string
	Cachesize   *string
	MaxCacheTTL *string
}

// parseBackup:备份(uci show 形态)→ { servers, noresolv }。list 型选项在 `uci show` 里同一行以空格
// 分隔、逐个加引号:dhcp.cfg.server='1.1.1.1' '8.8.8.8' —— 必须把 '=' 之后的所有引号组都取出。
var quotedRe = regexp.MustCompile(`'([^']*)'`)
var noresolvRe = regexp.MustCompile(`\.noresolv='?([^'\n]+)'?`)
var cachesizeRe = regexp.MustCompile(`\.cachesize='?([^'\n]*)'?`)
var maxCacheTTLRe = regexp.MustCompile(`\.max_cache_ttl='?([^'\n]*)'?`)

func parseBackup(text string) dnsmasqBaseline {
	var out dnsmasqBaseline
	for _, line := range strings.Split(text, "\n") {
		if i := strings.Index(line, ".server="); i >= 0 {
			rhs := line[i+len(".server="):]
			quoted := quotedRe.FindAllStringSubmatch(rhs, -1)
			if len(quoted) > 0 {
				for _, q := range quoted {
					out.Servers = append(out.Servers, q[1])
				}
			} else if s := strings.TrimSpace(rhs); s != "" {
				out.Servers = append(out.Servers, s)
			}
		}
		if m := noresolvRe.FindStringSubmatch(line); m != nil {
			v := m[1]
			out.Noresolv = &v
		}
		if m := cachesizeRe.FindStringSubmatch(line); m != nil {
			v := m[1]
			out.Cachesize = &v
		}
		if m := maxCacheTTLRe.FindStringSubmatch(line); m != nil {
			v := m[1]
			out.MaxCacheTTL = &v
		}
	}
	return out
}

func (t *DNSTakeover) isOurs(v string) bool {
	return strings.HasSuffix(v, t.upstream())
}

// readCurrent 读 uci 里此刻的 dnsmasq 上游列表和 noresolv。
func (t *DNSTakeover) readCurrent(ctx context.Context) dnsmasqCurrent {
	raw := t.quiet(ctx, "uci", "-q", "get", "dhcp.@dnsmasq[0].server")
	var servers []string
	for _, f := range strings.Fields(raw) {
		servers = append(servers, f)
	}
	// noresolv 按原值读:用户显式写的 '0' 和没设过是两回事,还原时不能把 '0' 变成「删掉」。
	nr := strings.TrimSpace(t.quiet(ctx, "uci", "-q", "get", "dhcp.@dnsmasq[0].noresolv"))
	out := dnsmasqCurrent{Servers: servers}
	if nr != "" {
		out.Noresolv = &nr
	}
	if cs := strings.TrimSpace(t.quiet(ctx, "uci", "-q", "get", "dhcp.@dnsmasq[0].cachesize")); cs != "" {
		out.Cachesize = &cs
	}
	if ttl := strings.TrimSpace(t.quiet(ctx, "uci", "-q", "get", "dhcp.@dnsmasq[0].max_cache_ttl")); ttl != "" {
		out.MaxCacheTTL = &ttl
	}
	return out
}

// takeoverStateFile 是 dnsmasq-takeover.txt 读出来的样子。
type takeoverStateFile struct {
	Plan           string
	Servers        []string
	Forward        string
	Noresolv       bool
	Cachesize      string
	HasCachesize   bool
	MaxCacheTTL    string
	HasMaxCacheTTL bool
}

func (t *DNSTakeover) readState() (takeoverStateFile, bool) {
	text, ok := readIfExists(t.statePath())
	if !ok {
		return takeoverStateFile{}, false
	}
	var st takeoverStateFile
	for _, line := range strings.Split(text, "\n") {
		switch {
		case strings.HasPrefix(line, "plan="):
			st.Plan = line[len("plan="):]
		case strings.HasPrefix(line, "server="):
			st.Servers = append(st.Servers, line[len("server="):])
		case strings.HasPrefix(line, "forward="):
			st.Forward = line[len("forward="):]
		case line == "noresolv=1":
			st.Noresolv = true
		case strings.HasPrefix(line, "cachesize="):
			st.Cachesize = line[len("cachesize="):]
			st.HasCachesize = true
		case strings.HasPrefix(line, "max_cache_ttl="):
			st.MaxCacheTTL = line[len("max_cache_ttl="):]
			st.HasMaxCacheTTL = true
		}
	}
	return st, true
}

// readBaseline 算用户基线(接管前 / 用户后来改成的 DNS 设置)的归属规则(上游复审 S2):
//
//	上次是 all      uci 里看不到用户的上游(all 把它们删了),只能看到我们的条目 + 用户后来新加的;
//	                基线 = 备份 ∪ 新加的;noresolv 用备份的(此刻的 noresolv=1 是接管设的,不是用户的)
//	上次是 domains  用户的上游原样在 uci 里,此刻列表(去掉我们的)就是用户现在的设置——加了算加、
//	                删了算删;noresolv 也是用户此刻的(domains 写的就是基线值)
//	没接管过 / none  此刻的就是用户的
//	老版本现场      没有状态文件却有我们的条目:按 all 处理;备份里若残留我们的条目一律剔掉
func (t *DNSTakeover) readBaseline(ctx context.Context, current dnsmasqCurrent, prev takeoverStateFile) dnsmasqBaseline {
	var backup dnsmasqBaseline
	backupHadOurs := false
	hasBackup := false
	if text, ok := readIfExists(t.backupPath()); ok {
		hasBackup = true
		parsed := parseBackup(text)
		for _, v := range parsed.Servers {
			if t.isOurs(v) {
				backupHadOurs = true
				continue
			}
			backup.Servers = append(backup.Servers, v)
		}
		backup.Noresolv = parsed.Noresolv
		backup.Cachesize = parsed.Cachesize
		backup.MaxCacheTTL = parsed.MaxCacheTTL
	}
	// 旧版备份可能把接管态的值当成用户基线:若备份里已有我们的上游条目,清掉明显的
	// 接管默认值(cachesize=0 / max_cache_ttl=600 / noresolv=1),避免还原后留下缓存限制。
	if backupHadOurs {
		if len(backup.Servers) == 0 && backup.Noresolv != nil && *backup.Noresolv == "1" {
			backup.Noresolv = nil
		}
		if backup.Cachesize != nil && strings.TrimSpace(*backup.Cachesize) == "0" {
			backup.Cachesize = nil
		}
		if backup.MaxCacheTTL != nil && strings.TrimSpace(*backup.MaxCacheTTL) == "600" {
			backup.MaxCacheTTL = nil
		}
	}
	var userNow []string
	oursCount := 0
	for _, v := range current.Servers {
		if t.isOurs(v) {
			oursCount++
			continue
		}
		userNow = append(userNow, v)
	}
	currentHasOurs := oursCount > 0
	prevPlan := prev.Plan
	wasAll := prevPlan == PlanAll ||
		(prevPlan == "" && currentHasOurs && !hasBackup) ||
		(prevPlan == "" && currentHasOurs && len(current.Servers) == oursCount)
	if wasAll {
		servers := append([]string{}, backup.Servers...)
		for _, v := range userNow {
			if !containsString(backup.Servers, v) {
				servers = append(servers, v)
			}
		}
		// all 接管会把 cachesize 改成 0、删掉 max_cache_ttl;用户基线只能来自备份。
		// noresolv 同旧规则:有备份取备份,没备份(老现场)视为未显式设置。
		return dnsmasqBaseline{Servers: servers, Noresolv: backup.Noresolv,
			Cachesize: backup.Cachesize, MaxCacheTTL: backup.MaxCacheTTL}
	}
	// domains/none:用户的上游与缓存字段都在此刻 uci 里;domains 会写 max_cache_ttl(默认 600),
	// 若它正好等于上次接管写入的值,基线要取备份里的原值,不能把接管态固化成用户基线。
	cache, maxTTL := current.Cachesize, current.MaxCacheTTL
	if prevPlan == PlanDomains {
		// domains 模式不写 cachesize,它始终是用户原值;只有 max_cache_ttl 是接管写入的,
		// 当前值等于上次状态记录的值时,基线要回到备份(可能没有)而不是把 600 当成用户设置。
		if prev.HasMaxCacheTTL && samePtr(maxTTL, &prev.MaxCacheTTL) {
			maxTTL = backup.MaxCacheTTL
		}
	}
	return dnsmasqBaseline{Servers: userNow, Noresolv: current.Noresolv,
		Cachesize: cache, MaxCacheTTL: maxTTL}
}

func containsString(list []string, v string) bool {
	for _, s := range list {
		if s == v {
			return true
		}
	}
	return false
}

// serializeBackup:基线 → 备份文件正文(uci show 形态,段名沿用 uci 里的),init 脚本的
// openbox_cleanup 也按这个格式读。
func (t *DNSTakeover) serializeBackup(ctx context.Context, baseline dnsmasqBaseline) string {
	show := t.quiet(ctx, "uci", "-q", "show", "dhcp.@dnsmasq[0]")
	section := "dnsmasq"
	if m := dnsmasqSectionRe.FindStringSubmatch(show); m != nil {
		section = m[1]
	}
	lines := []string{
		"# openbox-backup-fields=server,noresolv,cachesize,max_cache_ttl",
		"dhcp." + section + "=dnsmasq",
	}
	if len(baseline.Servers) > 0 {
		q := make([]string, 0, len(baseline.Servers))
		for _, v := range baseline.Servers {
			q = append(q, "'"+v+"'")
		}
		lines = append(lines, "dhcp."+section+".server="+strings.Join(q, " "))
	}
	if baseline.Noresolv != nil {
		lines = append(lines, "dhcp."+section+".noresolv='"+*baseline.Noresolv+"'")
	}
	if baseline.Cachesize != nil {
		lines = append(lines, "dhcp."+section+".cachesize='"+*baseline.Cachesize+"'")
	}
	if baseline.MaxCacheTTL != nil {
		lines = append(lines, "dhcp."+section+".max_cache_ttl='"+*baseline.MaxCacheTTL+"'")
	}
	return strings.Join(lines, "\n") + "\n"
}

// EffectiveDomainsMaxCacheTTL 对齐上游 v0.1.521 EffectiveDomainsMaxCacheTTL:
// 空 / 非数字 / 不在 1..600 -> "600";合法的 1..600 原样保留。
func EffectiveDomainsMaxCacheTTL(raw string) string {
	v := strings.TrimSpace(raw)
	if v == "" {
		return "600"
	}
	for i := 0; i < len(v); i++ {
		if v[i] < '0' || v[i] > '9' {
			return "600"
		}
	}
	n := 0
	for i := 0; i < len(v); i++ {
		n = n*10 + int(v[i]-'0')
		if n > 600 {
			return "600"
		}
	}
	if n < 1 {
		return "600"
	}
	return v
}

// stateTextFor:状态文件第一行写这次实际执行的计划(none / domains / all),init 脚本开机照抄时靠它
// 分辨「面板明确要求什么都别动」和「老版本没有记录」;后面是我们写进 uci 的上游条目 / 转发文件位置、
// 目标 noresolv 以及 v0.1.521 的 cachesize / max_cache_ttl(即使值为空也写,init 脚本据此删旧值)。
func stateTextFor(plan string, servers []string, forward string, noresolv bool, cachesize, maxCacheTTL string) string {
	lines := []string{"plan=" + plan}
	if plan == PlanNone {
		return "plan=none\n"
	}
	for _, s := range servers {
		lines = append(lines, "server="+s)
	}
	if forward != "" {
		lines = append(lines, "forward="+forward)
	}
	if noresolv {
		lines = append(lines, "noresolv=1")
	}
	lines = append(lines, "cachesize="+cachesize, "max_cache_ttl="+maxCacheTTL)
	return strings.Join(lines, "\n") + "\n"
}

func ptrString(v *string) string {
	if v == nil {
		return ""
	}
	return *v
}

func sameList(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	x := append([]string{}, a...)
	y := append([]string{}, b...)
	sort.Strings(x)
	sort.Strings(y)
	return strings.Join(x, "\n") == strings.Join(y, "\n")
}

func samePtr(a, b *string) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	return *a == *b
}

// sameUci 按原值比、按原值写:用户显式写的 '0' 和没设过是两回事,还原时不能把 '0' 变成「删掉」。
func sameUci(current dnsmasqCurrent, target dnsmasqBaseline) bool {
	return sameList(current.Servers, target.Servers) && samePtr(current.Noresolv, target.Noresolv) &&
		samePtr(current.Cachesize, target.Cachesize) && samePtr(current.MaxCacheTTL, target.MaxCacheTTL)
}

func (t *DNSTakeover) writeUci(ctx context.Context, target dnsmasqBaseline) error {
	_, _ = t.exec(ctx, "uci", "-q", "delete", "dhcp.@dnsmasq[0].server")
	for _, s := range target.Servers {
		if err := t.must(ctx, "uci", []string{"add_list", "dhcp.@dnsmasq[0].server=" + s}, "uci add_list server="+s); err != nil {
			return err
		}
	}
	setOrDelete := func(key string, value *string, what string) error {
		if value == nil {
			_, _ = t.exec(ctx, "uci", "-q", "delete", "dhcp.@dnsmasq[0]."+key)
			return nil
		}
		return t.must(ctx, "uci", []string{"set", "dhcp.@dnsmasq[0]." + key + "=" + *value}, what)
	}
	if err := setOrDelete("noresolv", target.Noresolv, "uci set noresolv"); err != nil {
		return err
	}
	if err := setOrDelete("cachesize", target.Cachesize, "uci set cachesize"); err != nil {
		return err
	}
	return setOrDelete("max_cache_ttl", target.MaxCacheTTL, "uci set max_cache_ttl")
}

// removeInstalledForward 把 conf-dir 里的受管文件拿掉;返回原来有没有。
func (t *DNSTakeover) removeInstalledForward(ctx context.Context) (bool, error) {
	p := t.installedForwardPath(ctx)
	if !fileExists(p) {
		return false, nil
	}
	if err := os.Remove(p); err != nil && !errors.Is(err, os.ErrNotExist) {
		return true, err
	}
	return true, nil
}

// removeForwardFile 删掉 DataDir 里的开机重放用副本。
func (t *DNSTakeover) removeForwardFile() {
	if fileExists(t.forwardPath()) {
		_ = os.Remove(t.forwardPath())
	}
}

// writeManagedFiles 把正文同时写进 conf-dir 的受管文件和 DataDir 的副本(开机重放照抄这份)。
func (t *DNSTakeover) writeManagedFiles(ctx context.Context, text string) (string, error) {
	if err := os.MkdirAll(t.DataDir, 0o755); err != nil {
		return "", err
	}
	if err := os.WriteFile(t.forwardPath(), []byte(text), 0o644); err != nil {
		return "", fmt.Errorf("写 %s 失败:%w", t.forwardPath(), err)
	}
	installed := t.installedForwardPath(ctx)
	if err := os.MkdirAll(filepath.Dir(installed), 0o755); err != nil {
		return installed, fmt.Errorf("建目录 %s 失败:%w", filepath.Dir(installed), err)
	}
	if err := os.WriteFile(installed, []byte(text), 0o644); err != nil {
		return installed, fmt.Errorf("写 %s 失败:%w", installed, err)
	}
	return installed, nil
}

// ---- 查询日志 ----

func queryLogConfText(path string) string {
	return "log-queries=extra\nlog-facility=" + path + "\n"
}

// dnsmasqLogging 对应上游 userDnsmasqLogging:{ user, syslog }:
// user = 别处设了日志去向 / 查询日志;syslog = 查询日志开着、而且写进系统日志。
var logOptLineRe = regexp.MustCompile(`^[[:space:]]*log-(facility|queries)([[:space:]=]|$)`)
var logFacilityRe = regexp.MustCompile(`^log-facility\s*=\s*(\S+)`)

func (t *DNSTakeover) dnsmasqLogging(ctx context.Context) (user, syslog bool) {
	get := func(key string) string {
		return strings.TrimSpace(t.quiet(ctx, "uci", "-q", "get", "dhcp.@dnsmasq[0]."+key))
	}
	queries := get("logqueries") == "1"
	facility := get("logfacility")
	confDir := t.confDir(ctx)
	r, err := t.exec(ctx, "sh", "-c",
		`grep -sHE '^[[:space:]]*log-(facility|queries)([[:space:]=]|$)' /etc/dnsmasq.conf /var/etc/dnsmasq.conf* "$1"/* 2>/dev/null; true`, "sh", confDir)
	found := false
	if err == nil {
		for _, raw := range strings.Split(r.Stdout, "\n") {
			// grep -H 是「文件:那一行」,那一行一定是 log-... 开头,所以分隔冒号就在 "log-" 前面
			// (按第一个冒号切会在 Windows 盘符上切错,虽然真机是 Linux,但别留这种坑)
			i := strings.Index(raw, ":log-")
			if i < 0 {
				continue
			}
			file := strings.TrimSpace(raw[:i])
			// 受管文件里那两行是我们自己写的,不算「用户设了日志」
			if file == "" || filepath.Base(file) == DNSForwardConfName {
				continue
			}
			line := strings.TrimSpace(raw[i+1:])
			found = true
			if logOptLineRe.MatchString(line) && strings.HasPrefix(line, "log-queries") {
				queries = true
			}
			if m := logFacilityRe.FindStringSubmatch(line); m != nil && facility == "" {
				facility = m[1]
			}
		}
	}
	user = queries || facility != "" || found
	syslog = user && queries && !strings.HasPrefix(facility, "/") && !strings.HasPrefix(facility, "-")
	return user, syslog
}

// dnsmasqStaysUp:重启后 dnsmasq 是不是真的起来了。配置有错时它一启动就退出,procd 隔几秒再拉,
// 拉起来又退——轮询几次,有两次以上看不到 dnsmasq 进程就算没起来。
func (t *DNSTakeover) dnsmasqStaysUp(ctx context.Context) bool {
	misses := 0
	for i := 0; i < 6; i++ {
		t.sleep(ctx, 500*time.Millisecond)
		if !t.dnsmasqRunning(ctx) {
			misses++
		}
	}
	return misses < 2
}

func (t *DNSTakeover) dnsmasqRunning(ctx context.Context) bool {
	r, err := t.exec(ctx, "pidof", "dnsmasq")
	return err == nil && r.Code == 0
}

// ensureQueryLogFile:重启 dnsmasq 之前,日志文件还不在就建一个空的普通文件——部署是面板做的,
// 面板几秒内就读起来(dnsmasq 启动那几行也留得住)。
func (t *DNSTakeover) ensureQueryLogFile() {
	p := t.queryLogPath()
	if p == "" || fileExists(p) {
		return
	}
	_ = os.MkdirAll(filepath.Dir(p), 0o755)
	_ = os.WriteFile(p, nil, 0o644)
}

// removeQueryLog:dnsmasq 已经按不带日志那两行的配置重启过(或者本来就没带):日志文件没人写了,拿掉。
func (t *DNSTakeover) removeQueryLog() {
	if p := t.queryLogPath(); p != "" {
		_ = os.Remove(p)
	}
}

// ---- 路由器自己有没有可用的 DNS 上游 ----

// hasOwnUpstream:uci 里有不限域名的 server(/#/ 也算),或者没设 noresolv、dnsmasq 读的解析文件
// (netifd 按 WAN / 接口 DNS 写)里有 nameserver。
var nameserverRe = regexp.MustCompile(`(?m)^\s*nameserver\s+\S+`)

func (t *DNSTakeover) hasOwnUpstream(ctx context.Context, baseline dnsmasqBaseline) bool {
	for _, v := range baseline.Servers {
		if !strings.HasPrefix(v, "/") || strings.HasPrefix(v, "/#/") {
			return true
		}
	}
	if baseline.Noresolv != nil && *baseline.Noresolv == "1" {
		return false
	}
	file := strings.TrimSpace(t.quiet(ctx, "uci", "-q", "get", "dhcp.@dnsmasq[0].resolvfile"))
	if file == "" {
		file = defaultResolvFile
	}
	text, ok := readIfExists(file)
	return ok && nameserverRe.MatchString(text)
}

// ---- 域名与受管文件正文 ----

// validDNSLabel:1~63 个 [a-z0-9-],首尾不能是 '-'。
func validDNSLabel(label string) bool {
	if len(label) == 0 || len(label) > 63 {
		return false
	}
	if strings.HasPrefix(label, "-") || strings.HasSuffix(label, "-") {
		return false
	}
	for _, c := range label {
		if (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') || c == '-' {
			continue
		}
		return false
	}
	return true
}

// asciiOnly 判断一段是不是全 ASCII 可见字符。
func asciiOnly(s string) bool {
	for _, c := range s {
		if c < 0x21 || c > 0x7e {
			return false
		}
	}
	return true
}

// dnsmasqSafeDomain 是能安全写进 dnsmasq `server=/域名/` 的域名(对齐上游 engine/dns-names.mjs):
// 去掉前面的 `*.` / `.` 和末尾的点,非 ASCII 的标签按 IDNA 转成 punycode(查询报文里跑的本来就是
// 这个形态),再逐个校验标签;转不了、标签超长、带 `/` `#` 这类会改变语义或让 dnsmasq 拒绝启动的一律
// 判为不可写。
func dnsmasqSafeDomain(raw string) (string, bool) {
	d := strings.ToLower(strings.TrimSpace(raw))
	d = strings.TrimPrefix(d, "*.")
	d = strings.TrimLeft(d, ".")
	d = strings.TrimRight(d, ".")
	if d == "" || len(d) > 253 {
		return "", false
	}
	labels := strings.Split(d, ".")
	for i, label := range labels {
		if !asciiOnly(label) {
			enc, ok := punycodeEncode(label)
			if !ok || len(enc) > 59 {
				return "", false
			}
			label = "xn--" + enc
			labels[i] = label
		}
		if !validDNSLabel(label) {
			return "", false
		}
	}
	return strings.Join(labels, "."), true
}

// DnsmasqSafeDomain 是 dnsmasqSafeDomain 的导出形式:别的包(DNS 转发名单的展开)要按同一把尺子
// 判断一个域名能不能写进 `server=/域名/`。
func DnsmasqSafeDomain(raw string) (string, bool) { return dnsmasqSafeDomain(raw) }

// punycodeEncode 按 RFC 3492 把一个标签编码成 punycode(不含 `xn--` 前缀)。Node 的 domainToASCII
// 用的是同一套编码,`中文` → `fiq228c`。
func punycodeEncode(s string) (string, bool) {
	const (
		base        = 36
		tmin        = 1
		tmax        = 26
		skew        = 38
		damp        = 700
		initialBias = 72
		initialN    = 128
	)
	runes := []rune(s)
	var out []byte
	basic := 0
	for _, r := range runes {
		if r < 0x80 {
			out = append(out, byte(r))
			basic++
		}
	}
	h := basic
	if basic > 0 {
		out = append(out, '-')
	}
	adapt := func(delta, numPoints int, first bool) int {
		if first {
			delta /= damp
		} else {
			delta /= 2
		}
		delta += delta / numPoints
		k := 0
		for delta > ((base-tmin)*tmax)/2 {
			delta /= base - tmin
			k += base
		}
		return k + (base-tmin+1)*delta/(delta+skew)
	}
	digit := func(d int) byte {
		if d < 26 {
			return byte('a' + d)
		}
		return byte('0' + d - 26)
	}
	n, delta, bias := initialN, 0, initialBias
	for h < len(runes) {
		m := int(^uint(0) >> 1)
		for _, r := range runes {
			if int(r) >= n && int(r) < m {
				m = int(r)
			}
		}
		if m == int(^uint(0)>>1) {
			return "", false
		}
		delta += (m - n) * (h + 1)
		n = m
		for _, r := range runes {
			if int(r) < n {
				delta++
			}
			if int(r) != n {
				continue
			}
			q := delta
			for k := base; ; k += base {
				t := k - bias
				if t < tmin {
					t = tmin
				} else if t > tmax {
					t = tmax
				}
				if q < t {
					break
				}
				out = append(out, digit(t+(q-t)%(base-t)))
				q = (q - t) / (base - t)
			}
			out = append(out, digit(q))
			bias = adapt(delta, h+1, h == basic)
			delta = 0
			h++
		}
		delta++
		n++
	}
	return string(out), true
}

// forwardConfText 是 dnsmasq 转发文件的正文:一行一条,`*.x` 的写法照搬(dnsmasq 用同样的记法表示只匹配子域)。
func (t *DNSTakeover) forwardConfText(domains []string) string {
	seen := map[string]bool{}
	list := make([]string, 0, len(domains))
	for _, d := range domains {
		if !seen[d] {
			seen[d] = true
			list = append(list, d)
		}
	}
	sort.Strings(list)
	lines := []string{"# Open-Box:走代理的域名交给内核解析（" + t.upstream() + "）,其余由路由器原有上游解析。由 Open-Box 生成,勿手改"}
	for _, d := range list {
		// 非 ASCII 的域名 dnsmasq 读不了:写成 IDNA 形式(它匹配的本来就是报文里的 punycode)。
		// `*.x` 的记法照搬,不在这里动语义。
		if !asciiOnly(d) {
			if safe, ok := dnsmasqSafeDomain(d); ok {
				d = safe
			}
		}
		lines = append(lines, "server=/"+d+"/"+t.upstream())
	}
	return strings.Join(lines, "\n") + "\n"
}

// rebindText 是用户显式启用的重写答案的 rebind 例外:固定地址、以及 CNAME 目标最终都可能是内网地址,
// 只豁免这些源域名,不关闭全局 rebind 保护,也不改用户的 uci rebind_domain 列表。
// dnsmasq 2.90 的 rebind 例外不支持 *. 通配符,用完整标签后缀。
func (t *DNSTakeover) rebindText(sources []string) string {
	seen := map[string]bool{}
	var list []string
	for _, s := range sources {
		d := strings.ToLower(strings.TrimSpace(s))
		d = strings.TrimPrefix(d, "*.")
		d = strings.TrimLeft(d, ".")
		d = strings.TrimRight(d, ".")
		if d == "" || seen[d] {
			continue
		}
		seen[d] = true
		list = append(list, d)
	}
	sort.Strings(list)
	var b strings.Builder
	for _, d := range list {
		b.WriteString("rebind-domain-ok=/" + d + "/\n")
	}
	return b.String()
}

// ---- 对外接口 ----

// Status 只读,不改任何东西。
func (t *DNSTakeover) Status(ctx context.Context) TakeoverStatus {
	t.mu.Lock()
	defer t.mu.Unlock()
	st := TakeoverStatus{}
	if t.Kind != InitOpenWrt {
		st.Reason = "这台机器上没有 dnsmasq 接管这回事"
		return st
	}
	st.Supported = true
	st.Dirs = []string{t.confDir(ctx)}
	state, has := t.readState()
	if !has || state.Plan == "" {
		st.Plan = PlanNone
		return st
	}
	// 状态文件记着 none 也是「我们最近一次对齐的结论」:dnsmasq 用回用户自己的上游,一条都不转给内核。
	// 撤销接管(Revert / Restore)会把状态文件删掉,所以这里不会把「早就不接管了」说成 none 生效。
	st.Plan = state.Plan
	st.Applied = true
	if state.Plan == PlanAll {
		cur := t.readCurrent(ctx)
		for _, v := range cur.Servers {
			if !t.isOurs(v) {
				st.Competing = append(st.Competing, v)
			}
		}
		if len(st.Competing) > 0 {
			st.Warnings = append(st.Warnings, "dnsmasq 的上游里还有内核以外的服务器,一部分查询会绕过内核")
		}
	}
	return st
}

func (t *DNSTakeover) guard() error {
	if t == nil || t.Exec == nil {
		return fmt.Errorf("%w:没有可用的命令执行器", ErrTakeoverUnsupported)
	}
	if t.Kind != InitOpenWrt {
		return fmt.Errorf("%w:这台机器不是 OpenWrt(Debian / Ubuntu 上没有 dnsmasq 接管这回事)", ErrTakeoverUnsupported)
	}
	return nil
}

// Apply 让 dnsmasq 把全部查询交给内核的 DNS 入站(形态 all)。
func (t *DNSTakeover) Apply(ctx context.Context) (changed bool, err error) {
	res, err := t.ApplyWith(ctx, TakeoverInput{Mode: "dnsmasq", QueryLog: t.queryLogPath() != ""})
	return res.Changed, err
}

// ApplyBeforeRestart 与 Apply 完全相同:上游本来就是在**重启内核之前**接管(部署第 5 步),
// 那时内核的 DNS 入站按定义还没应答,接管不探测内核。保留这个名字给部署流程用,读起来更清楚。
func (t *DNSTakeover) ApplyBeforeRestart(ctx context.Context) (changed bool, err error) {
	return t.Apply(ctx)
}

// ---- 快照与回滚 ----

// takeoverFileSnap 是一份文件在快照时的样子。
type takeoverFileSnap struct {
	path    string
	data    []byte
	existed bool
}

// takeoverSnapshot 是 DNS 接管相关的完整现场:uci 里的 server/noresolv 与受管文件。
// 热切换失败、取消或应用中途出错时用它恢复,避免留下半接管的 dnsmasq 配置。
type takeoverSnapshot struct {
	uci    dnsmasqCurrent
	hasUCI bool
	files  []takeoverFileSnap
}

func captureFile(path string) takeoverFileSnap {
	if path == "" {
		return takeoverFileSnap{}
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return takeoverFileSnap{path: path}
	}
	return takeoverFileSnap{path: path, data: b, existed: true}
}

func (t *DNSTakeover) captureSnapshot(ctx context.Context) takeoverSnapshot {
	var snap takeoverSnapshot
	if t == nil {
		return snap
	}
	if t.Kind == InitOpenWrt && t.Exec != nil {
		snap.uci = t.readCurrent(ctx)
		snap.hasUCI = true
	}
	paths := []string{t.backupPath(), t.statePath(), t.forwardPath(), t.queryLogFailedPath()}
	if t.Kind == InitOpenWrt && t.Exec != nil {
		paths = append(paths, t.installedForwardPath(ctx))
	}
	for _, p := range paths {
		snap.files = append(snap.files, captureFile(p))
	}
	return snap
}

func (t *DNSTakeover) restoreSnapshot(ctx context.Context, snap takeoverSnapshot) error {
	var problems []string
	if snap.hasUCI && t.Kind == InitOpenWrt && t.Exec != nil {
		cur := t.readCurrent(ctx)
		target := dnsmasqBaseline{Servers: snap.uci.Servers, Noresolv: snap.uci.Noresolv, Cachesize: snap.uci.Cachesize, MaxCacheTTL: snap.uci.MaxCacheTTL}
		if !sameUci(cur, target) {
			if err := t.writeUci(ctx, target); err != nil {
				problems = append(problems, err.Error())
				_, _ = t.exec(ctx, "uci", "-q", "revert", "dhcp")
			} else if err := t.must(ctx, "uci", []string{"commit", "dhcp"}, "uci commit dhcp"); err != nil {
				problems = append(problems, err.Error())
				_, _ = t.exec(ctx, "uci", "-q", "revert", "dhcp")
			} else if err := t.must(ctx, dnsmasqInitd, []string{"restart"}, "dnsmasq 重启"); err != nil {
				problems = append(problems, err.Error())
			}
		}
	}
	for _, f := range snap.files {
		if f.path == "" {
			continue
		}
		if !f.existed {
			if err := os.Remove(f.path); err != nil && !errors.Is(err, os.ErrNotExist) {
				problems = append(problems, fmt.Sprintf("删除 %s 失败:%v", f.path, err))
			}
			continue
		}
		if err := os.MkdirAll(filepath.Dir(f.path), 0o755); err != nil {
			problems = append(problems, fmt.Sprintf("建目录失败:%v", err))
			continue
		}
		if err := store.WriteFileAtomic(f.path, f.data, 0o644); err != nil {
			problems = append(problems, fmt.Sprintf("恢复 %s 失败:%v", f.path, err))
		}
	}
	if len(problems) > 0 {
		return errors.New(strings.Join(problems, "; "))
	}
	return nil
}

// Snapshot 捕获此刻 DNS 接管的完整现场,返回一个把它原样恢复的闭包。
// 与 Revert 的区别:Revert 回到用户基线(直连),快照恢复回到调用前的接管形态(含受管文件与 uci)。
func (t *DNSTakeover) Snapshot(ctx context.Context) (func(context.Context) error, error) {
	if t == nil {
		return func(context.Context) error { return nil }, nil
	}
	t.mu.Lock()
	snap := t.captureSnapshot(ctx)
	t.mu.Unlock()
	return func(rctx context.Context) error {
		if rctx == nil {
			rctx = context.Background()
		}
		t.mu.Lock()
		defer t.mu.Unlock()
		return t.restoreSnapshot(rctx, snap)
	}, nil
}

// ApplyWith 执行一次接管(上游 applyDnsTakeover)。出错时系统保持(或已恢复到)这次改动之前的样子。
func (t *DNSTakeover) ApplyWith(ctx context.Context, in TakeoverInput) (TakeoverResult, error) {
	t.mu.Lock()
	res, err := t.applyLocked(ctx, in)
	t.mu.Unlock()
	if err == nil && in.Mode == "dnsmasq" {
		rec := queryLogRecord{Reason: res.QueryLog.Reason, Syslog: res.QueryLog.Syslog}
		if res.QueryLog.Active {
			rec.Path = t.queryLogPath()
		}
		if serr := t.saveQueryLogRecord(rec); serr != nil {
			return res, serr
		}
	}
	return res, err
}

func (t *DNSTakeover) applyLocked(ctx context.Context, in TakeoverInput) (res TakeoverResult, err error) {
	res = TakeoverResult{Actions: []string{}, Effective: TakeoverPlan{Mode: PlanNone}}
	if in.Mode != "dnsmasq" {
		return res, nil
	}
	if err := t.guard(); err != nil {
		return res, err
	}
	snap := t.captureSnapshot(ctx)
	res, err = t.applyLockedInner(ctx, in)
	if err != nil {
		if rerr := t.restoreSnapshot(ctx, snap); rerr != nil {
			err = fmt.Errorf("%w（回滚 DNS 接管失败：%v）", err, rerr)
		}
	}
	return res, err
}

func (t *DNSTakeover) applyLockedInner(ctx context.Context, in TakeoverInput) (TakeoverResult, error) {
	res := TakeoverResult{Actions: []string{}, Effective: TakeoverPlan{Mode: PlanNone}}
	if in.Mode != "dnsmasq" {
		return res, nil
	}
	plan := TakeoverPlan{Mode: PlanAll}
	switch {
	case in.Forward != nil:
		plan = *in.Forward
	case len(in.ForwardDomains) > 0:
		plan = TakeoverPlan{Mode: PlanDomains, Domains: in.ForwardDomains}
	}
	if plan.Mode == "" {
		if len(plan.Domains) > 0 {
			plan.Mode = PlanDomains
		} else {
			plan.Mode = PlanAll
		}
	}

	prev, _ := t.readState()
	current := t.readCurrent(ctx)
	// 用户基线先算、先落盘:不管这次要不要改 uci,用户后来加的上游都得进备份,
	// 否则「重复应用同一计划」提前返回时它进不了备份,下一次 none 就把它还原没了。
	baseline := t.readBaseline(ctx, current, prev)
	if err := os.MkdirAll(t.DataDir, 0o755); err != nil {
		return res, fmt.Errorf("建数据目录失败:%w", err)
	}
	backupText := t.serializeBackup(ctx, baseline)
	if old, ok := readIfExists(t.backupPath()); !ok || old != backupText {
		if err := os.WriteFile(t.backupPath(), []byte(backupText), 0o644); err != nil {
			return res, fmt.Errorf("写 %s 失败:%w", t.backupPath(), err)
		}
	}

	// 应用阶段发现名单写不进 dnsmasq(计划阶段本该拦住,这里是最后一道):实际执行 all,
	// state 和元数据记的都是实际执行的。
	if plan.Mode == PlanDomains {
		bad := ""
		for _, d := range plan.Domains {
			if _, ok := dnsmasqSafeDomain(d); !ok {
				bad = d
				break
			}
		}
		switch {
		case bad != "":
			plan = TakeoverPlan{Mode: PlanAll, Reason: "域名「" + bad + "」写不进 dnsmasq,只能全量转发"}
		case len(plan.Domains) == 0:
			plan = TakeoverPlan{Mode: PlanNone, Reason: "转发名单是空的,按全部直连处理"}
		case !t.hasOwnUpstream(ctx, baseline):
			// 路由器自己一个上游都没有:没进名单的域名全解析不了、全 LAN 没网;
			// 用户手动加的 127.0.0.1#7853 又会被当成我们的条目摘掉。这种只能全量转发给内核。
			plan = TakeoverPlan{Mode: PlanAll, Reason: "路由器自己没有可用的 DNS 上游,只能全量转发给内核"}
		}
	}
	res.Effective = TakeoverPlan{Mode: plan.Mode, Reason: plan.Reason}
	if plan.Mode == PlanDomains {
		res.Effective.Domains = plan.Domains
	}

	// 查询日志只在 dnsmasq 真往内核转的时候有用(none 一个都不转)
	logState := TakeoverQueryLog{}
	if in.QueryLog && plan.Mode != PlanNone && t.Kind != InitSystemd && t.queryLogPath() != "" {
		if fileExists(t.queryLogFailedPath()) {
			logState = TakeoverQueryLog{Reason: "failed"}
		} else if user, syslog := t.dnsmasqLogging(ctx); user {
			logState = TakeoverQueryLog{Reason: "user", Syslog: syslog}
		} else {
			logState = TakeoverQueryLog{Active: true}
		}
	}
	logText := ""
	if logState.Active {
		logText = queryLogConfText(t.queryLogPath())
	}
	res.QueryLog = logState

	rebind := t.rebindText(in.RewriteSources)

	// 带着查询日志那两行重启 dnsmasq:没起来就撤掉那两行、再重启一次,记下失败。plain 是不带那两行的正文。
	restart := func(plain string) error {
		if err := t.must(ctx, dnsmasqInitd, []string{"restart"}, "dnsmasq 重启"); err != nil {
			return err
		}
		if logText != "" && !t.dnsmasqStaysUp(ctx) {
			return t.rollbackQueryLog(ctx, plain, &logState, &res)
		}
		return nil
	}
	// 受管文件没变、不用重启:dnsmasq 此刻根本没在跑(上一版加上那两行就没起来过),照样撤掉
	checkRunning := func(plain string) error {
		if logText != "" && !t.dnsmasqRunning(ctx) && !t.dnsmasqStaysUp(ctx) {
			return t.rollbackQueryLog(ctx, plain, &logState, &res)
		}
		return nil
	}

	// ---------- none:原 DNS 原样。接管过就按(刚刷新过的)基线还原;转发文件拿掉 ----------
	if plan.Mode == PlanNone {
		hadBackup := fileExists(t.backupPath())
		target := dnsmasqBaseline{Servers: baseline.Servers, Noresolv: baseline.Noresolv, Cachesize: baseline.Cachesize, MaxCacheTTL: baseline.MaxCacheTTL}
		removed, err := t.removeInstalledForward(ctx)
		if err != nil {
			return res, fmt.Errorf("拿掉 %s 失败:%w", DNSForwardConfName, err)
		}
		t.removeForwardFile()
		uciSame := sameUci(current, target)
		if !uciSame {
			if err := t.writeUci(ctx, target); err != nil {
				return res, err
			}
			if err := t.must(ctx, "uci", []string{"commit", "dhcp"}, "uci commit dhcp"); err != nil {
				return res, err
			}
		}
		if !uciSame || removed {
			if err := t.must(ctx, dnsmasqInitd, []string{"restart"}, "dnsmasq 重启"); err != nil {
				return res, err
			}
			res.Actions = append(res.Actions, "restore:none")
			res.Changed = true
		} else {
			res.Actions = append(res.Actions, "none")
		}
		t.removeQueryLog()
		// 还原到位 = 不再接管:备份消费掉(init 的 stop 看到没有备份就不动 dnsmasq),状态记 none
		if hadBackup {
			_ = os.Remove(t.backupPath())
		}
		if err := t.writeStateText(stateTextFor(PlanNone, nil, "", false, "", "")); err != nil {
			return res, err
		}
		return res, nil
	}

	// ---------- domains:uci = 用户基线原样;转发文件进 conf-dir ----------
	if plan.Mode == PlanDomains {
		plain := t.forwardConfText(plan.Domains) + rebind
		text := plain + logText
		installed := t.installedForwardPath(ctx)
		confSame := false
		if old, ok := readIfExists(installed); ok && old == text {
			confSame = true
		}
		// domains 模式 uci 保持用户基线原样(server 与 noresolv 都保留):dnsmasq 只按转发文件把
		// 名单内域名交给内核,其余域名仍走路由器原有上游与 no-resolv 基线的组合。
		maxTTL := EffectiveDomainsMaxCacheTTL(ptrString(baseline.MaxCacheTTL))
		target := dnsmasqBaseline{Servers: baseline.Servers, Noresolv: baseline.Noresolv,
			Cachesize: baseline.Cachesize, MaxCacheTTL: &maxTTL}
		uciSame := sameUci(current, target)
		stateText := stateTextFor(PlanDomains, nil, installed, target.Noresolv != nil && *target.Noresolv == "1",
			ptrString(target.Cachesize), maxTTL)
		if _, err := t.writeManagedFiles(ctx, text); err != nil {
			return res, err
		}
		if logText != "" {
			t.ensureQueryLogFile()
		}
		if confSame && uciSame {
			if err := checkRunning(plain); err != nil {
				return res, err
			}
			if logText == "" {
				t.removeQueryLog()
			}
			if err := t.writeStateText(stateText); err != nil {
				return res, err
			}
			res.Actions = append(res.Actions, "unchanged")
			return res, nil
		}
		if !uciSame {
			if err := t.writeUci(ctx, target); err != nil {
				return res, err
			}
			// 闪存写满时 commit 静默失败,dnsmasq 重启后还是旧配置——不能报「部署成功」
			if err := t.must(ctx, "uci", []string{"commit", "dhcp"}, "uci commit dhcp"); err != nil {
				return res, err
			}
		}
		if err := restart(plain); err != nil {
			return res, err
		}
		if logText == "" {
			t.removeQueryLog()
		}
		if err := t.writeStateText(stateText); err != nil {
			return res, err
		}
		res.Actions = []string{"backup", "set-per-domain", "restart-dnsmasq"}
		res.Changed = true
		return res, nil
	}

	// ---------- all:上游只剩内核,noresolv=1;受管文件只放重写的 rebind 例外和查询日志那两行 ----------
	managed := rebind + logText
	confChanged := false
	if managed != "" {
		installed := t.installedForwardPath(ctx)
		old, ok := readIfExists(installed)
		confChanged = !ok || old != managed
		if _, err := t.writeManagedFiles(ctx, managed); err != nil {
			return res, err
		}
	} else {
		removed, err := t.removeInstalledForward(ctx)
		if err != nil {
			return res, fmt.Errorf("拿掉 %s 失败:%w", DNSForwardConfName, err)
		}
		confChanged = removed
		t.removeForwardFile()
	}
	if logText != "" {
		t.ensureQueryLogFile()
	}
	nr := "1"
	cachesize := "0"
	target := dnsmasqBaseline{Servers: []string{t.upstream()}, Noresolv: &nr, Cachesize: &cachesize}
	stateText := stateTextFor(PlanAll, target.Servers, "", true, cachesize, "")
	uciSame := sameUci(current, target)
	if uciSame && !confChanged {
		if err := checkRunning(rebind); err != nil {
			return res, err
		}
		if logText == "" {
			t.removeQueryLog()
		}
		if err := t.writeStateText(stateText); err != nil {
			return res, err
		}
		res.Actions = append(res.Actions, "unchanged")
		return res, nil
	}
	if !uciSame {
		if err := t.writeUci(ctx, target); err != nil {
			return res, err
		}
		if err := t.must(ctx, "uci", []string{"commit", "dhcp"}, "uci commit dhcp"); err != nil {
			return res, err
		}
	}
	if err := restart(rebind); err != nil {
		return res, err
	}
	if logText == "" {
		t.removeQueryLog()
	}
	if err := t.writeStateText(stateText); err != nil {
		return res, err
	}
	res.Actions = []string{"backup", "set-upstream", "restart-dnsmasq"}
	res.Changed = true
	return res, nil
}

// rollbackQueryLog:受管文件退回不带日志那两行的正文、重启 dnsmasq、删日志文件、记下失败。
func (t *DNSTakeover) rollbackQueryLog(ctx context.Context, plain string, logState *TakeoverQueryLog, res *TakeoverResult) error {
	if plain != "" {
		if _, err := t.writeManagedFiles(ctx, plain); err != nil {
			return err
		}
	} else {
		if _, err := t.removeInstalledForward(ctx); err != nil {
			return err
		}
		t.removeForwardFile()
	}
	if err := t.must(ctx, dnsmasqInitd, []string{"restart"}, "dnsmasq 重启"); err != nil {
		return err
	}
	t.removeQueryLog()
	_ = os.MkdirAll(t.DataDir, 0o755)
	_ = os.WriteFile(t.queryLogFailedPath(),
		[]byte("dnsmasq 加上查询日志(log-queries / log-facility)后起不来,已自动去掉 "+t.now().UTC().Format(time.RFC3339)+"\n"), 0o644)
	*logState = TakeoverQueryLog{Reason: "failed"}
	res.QueryLog = *logState
	return nil
}

func (t *DNSTakeover) writeStateText(text string) error {
	if err := os.MkdirAll(t.DataDir, 0o755); err != nil {
		return fmt.Errorf("建数据目录失败:%w", err)
	}
	if err := os.WriteFile(t.statePath(), []byte(text), 0o644); err != nil {
		return fmt.Errorf("写 %s 失败:%w", t.statePath(), err)
	}
	return nil
}

// Restore 还原到接管前(切到别的 DNS 模式、部署失败回滚):按备份重建 uci、拿掉转发文件、删状态文件。
func (t *DNSTakeover) Restore(ctx context.Context) (restored bool, err error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.restoreLocked(ctx)
}

func (t *DNSTakeover) restoreLocked(ctx context.Context) (bool, error) {
	hadState := fileExists(t.statePath())
	if hadState {
		_ = os.Remove(t.statePath())
	}
	t.removeForwardFile()
	// Debian / Ubuntu 上没有 dnsmasq 接管这回事:没有 uci 可还原,也不能去重启 dnsmasq
	if t.Kind != InitOpenWrt || t.Exec == nil {
		return hadState, nil
	}
	_, _ = t.removeInstalledForward(ctx)
	bp := t.backupPath()
	hasBackup := fileExists(bp)
	run := func() error {
		if hasBackup {
			// 有备份 = Open-Box 确实接管过 dnsmasq:整段清空后按备份重建,恢复到接管前状态。
			// 与上游 restoreDnsTakeover 同一语义:只重放备份,不掺此刻 uci 里的新增条目——
			// 「卸载/停用后等于安装前」才是这里的取舍,接管期间别人加的上游随整表重建一起消失。
			_, _ = t.exec(ctx, "uci", "-q", "delete", "dhcp.@dnsmasq[0].server")
			_, _ = t.exec(ctx, "uci", "-q", "delete", "dhcp.@dnsmasq[0].noresolv")
			_, _ = t.exec(ctx, "uci", "-q", "delete", "dhcp.@dnsmasq[0].cachesize")
			_, _ = t.exec(ctx, "uci", "-q", "delete", "dhcp.@dnsmasq[0].max_cache_ttl")
			text, _ := readIfExists(bp)
			b := parseBackup(text)
			for _, s := range b.Servers {
				if t.isOurs(s) {
					continue
				}
				if err := t.must(ctx, "uci", []string{"add_list", "dhcp.@dnsmasq[0].server=" + s}, "uci add_list server="+s); err != nil {
					return err
				}
			}
			if b.Noresolv != nil {
				if err := t.must(ctx, "uci", []string{"set", "dhcp.@dnsmasq[0].noresolv=" + *b.Noresolv}, "uci set noresolv"); err != nil {
					return err
				}
			}
			if b.Cachesize != nil {
				if err := t.must(ctx, "uci", []string{"set", "dhcp.@dnsmasq[0].cachesize=" + *b.Cachesize}, "uci set cachesize"); err != nil {
					return err
				}
			}
			if b.MaxCacheTTL != nil {
				if err := t.must(ctx, "uci", []string{"set", "dhcp.@dnsmasq[0].max_cache_ttl=" + *b.MaxCacheTTL}, "uci set max_cache_ttl"); err != nil {
					return err
				}
			}
		} else {
			// 无备份 = 从未接管过(默认 hijack 模式下的失败回滚也会走到这里)。
			// 绝不能 delete 整个 server 列表——那会连用户自己配置的上游一并清空并 commit 进闪存。
			// 只精确撤销 Open-Box 可能写入的那一条,幂等无害。
			_, _ = t.exec(ctx, "uci", "-q", "del_list", "dhcp.@dnsmasq[0].server="+t.upstream())
		}
		if err := t.must(ctx, "uci", []string{"commit", "dhcp"}, "uci commit dhcp"); err != nil {
			return err
		}
		if err := t.must(ctx, dnsmasqInitd, []string{"restart"}, "dnsmasq 重启"); err != nil {
			return err
		}
		t.removeQueryLog()
		return nil
	}
	if err := run(); err != nil {
		// 没提交成功的改动不能留在 uci 暂存区——下一个不相干的 commit dhcp 会把半截改动一起带进闪存
		_, _ = t.exec(ctx, "uci", "-q", "revert", "dhcp")
		return false, err
	}
	// 备份只在重建、commit、dnsmasq 重启都成功之后才删:任何一步失败,备份留着下次还能重来
	if hasBackup {
		_ = os.Remove(bp)
	}
	return true, nil
}

// Revert 还原接管:改回接管前的 dnsmasq 配置、清状态。没接管过也可以调用(只做幂等的撤销)。
func (t *DNSTakeover) Revert(ctx context.Context) error {
	t.mu.Lock()
	restored, err := t.restoreLocked(ctx)
	t.mu.Unlock()
	if err != nil {
		return err
	}
	if restored {
		if err := t.saveQueryLogRecord(queryLogRecord{}); err != nil {
			return err
		}
	}
	return nil
}

// Sync 按档案的 dns.mode 对齐系统:dnsmasq → 接管;其它任何值 → 还原。
// 上游就是这个语义:部署流程在 applyDnsTakeover 之前先看「不是 dnsmasq 模式、备份还在」就
// restoreDnsTakeover,而 applyDnsTakeover 对非 dnsmasq 直接返回、什么都不做。所以 off / hijack
// 和老档案里别的值走的是同一条路:把 dnsmasq 还原回用户自己的上游,不让它继续指着内核。
func (t *DNSTakeover) Sync(ctx context.Context, mode string) (changed bool, err error) {
	if mode == "dnsmasq" {
		return t.Apply(ctx)
	}
	t.mu.Lock()
	had := fileExists(t.statePath())
	t.mu.Unlock()
	if err := t.Revert(ctx); err != nil {
		return false, err
	}
	return had, nil
}

// SyncBeforeRestart 与 Sync 同义:接管本来就在重启内核之前做(上游部署第 5 步)。
func (t *DNSTakeover) SyncBeforeRestart(ctx context.Context, mode string) (changed bool, err error) {
	return t.Sync(ctx, mode)
}

// Recover 给进程启动时用:上次异常退出留下的接管要不要清。
// 上游的做法是 init 脚本照状态文件重放(开机必须重新接管,否则打环到全 LAN 无解析),
// 所以这里只在「状态记着接管、可 uci 里已经看不到我们的条目」时收尾,不主动拆掉正常接管。
func (t *DNSTakeover) Recover(ctx context.Context) error {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.Kind != InitOpenWrt || t.Exec == nil {
		return nil
	}
	state, has := t.readState()
	if !has || state.Plan == "" || state.Plan == PlanNone {
		return nil
	}
	if state.Plan == PlanAll && len(state.Servers) > 0 {
		cur := t.readCurrent(ctx)
		found := false
		for _, s := range state.Servers {
			if containsString(cur.Servers, s) {
				found = true
				break
			}
		}
		if !found {
			// 状态说接管过、uci 里却没有我们的条目:接管没落成,按还原收尾
			_, err := t.restoreLocked(ctx)
			return err
		}
	}
	return nil
}

// ---- 查询日志记账(给 DNS 过滤页) ----

type queryLogRecord struct {
	Version int    `json:"version"`
	Path    string `json:"path,omitempty"`
	Reason  string `json:"reason,omitempty"`
	Syslog  bool   `json:"syslog,omitempty"`
}

func (t *DNSTakeover) saveQueryLogRecord(st queryLogRecord) error {
	if t.Store == nil || t.StateFile == "" {
		return nil
	}
	st.Version = 1
	if err := t.Store.Save(t.StateFile, st); err != nil {
		return fmt.Errorf("保存 DNS 查询日志状态失败: %w", err)
	}
	return nil
}

// QueryLogState 读上次接管留下的记账:path 是让 dnsmasq 写查询日志的文件(空 = 没加),
// reason 是没加的原因(user / failed,空 = 没有原因)。
func (t *DNSTakeover) QueryLogState() (path, reason string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.Store == nil || t.StateFile == "" {
		return "", ""
	}
	var st queryLogRecord
	ok, err := t.Store.Load(t.StateFile, &st)
	if err != nil || !ok || st.Version != 1 {
		return "", ""
	}
	return st.Path, st.Reason
}

// LogOwned 报告 p 是不是我们让 dnsmasq 写的查询日志:只有这时后端才可以把它清空限大小,
// 用户自己指定的日志文件不碰。
func (t *DNSTakeover) LogOwned(p string) bool {
	if strings.TrimSpace(p) == "" {
		return false
	}
	path, reason := t.QueryLogState()
	return reason == "" && path != "" && path == strings.TrimSpace(p)
}

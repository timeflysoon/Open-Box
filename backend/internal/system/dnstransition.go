package system

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/timeflysoon/Open-Box/backend/internal/store"
)

// DNSTransitionTable 是内核切换/部署过渡期间临时安装的 DNS 防泄露 nft 表(对齐上游 v0.1.526)。
const DNSTransitionTable = "openbox_dns_transition"

var transitionIfaceRe = regexp.MustCompile(`^[A-Za-z0-9_.-]{1,32}$`)

// DNSTransitionGuard 在部署、内核切换期间临时安装一张 nft 表,拦住局域网终端绕过路由器
// 直接发往外部的 DNS 查询(53/tcp+udp),避免内核/ dnsmasq 切换的空档里 DNS 泄露。
// 只在档案 dns.mode 为 hijack(内核接管 DNS)时生效;dnsmasq 模式由 dnsmasq 接管负责,off 不拦。
type DNSTransitionGuard struct {
	Exec      Runner
	Profile   func(ctx context.Context) (map[string]any, error)
	LANIfaces func() ([]string, error)
	Dir       string // 放 dns-transition.nft / dns-transition.check.nft 的目录
	Logf      func(format string, args ...any)
	// HasNft 报告这台机器有没有 nft(测试注入);nil 用 exec.LookPath("nft")。
	HasNft func() bool
}

func (g *DNSTransitionGuard) hasNft() bool {
	if g != nil && g.HasNft != nil {
		return g.HasNft()
	}
	_, err := exec.LookPath("nft")
	return err == nil
}

func (g *DNSTransitionGuard) logf(format string, args ...any) {
	if g != nil && g.Logf != nil {
		g.Logf(format, args...)
	}
}

func (g *DNSTransitionGuard) dir() string {
	if g != nil && strings.TrimSpace(g.Dir) != "" {
		return g.Dir
	}
	return os.TempDir()
}

// DNSTransitionRules 生成临时表的 nft 规则;返回空串表示当前模式不需要过渡保护。
func DNSTransitionRules(profile map[string]any, lanIfaces []string) string {
	mode := "hijack"
	if dns, ok := profile["dns"].(map[string]any); ok {
		if m, _ := dns["mode"].(string); strings.TrimSpace(m) != "" {
			mode = strings.TrimSpace(m)
		}
	}
	if mode != "hijack" {
		return ""
	}
	ifaces := make([]string, 0, len(lanIfaces))
	seen := map[string]bool{}
	for _, it := range lanIfaces {
		it = strings.TrimSpace(it)
		if it == "" || seen[it] || !transitionIfaceRe.MatchString(it) {
			continue
		}
		seen[it] = true
		ifaces = append(ifaces, `"`+it+`"`)
	}
	if len(ifaces) == 0 {
		return ""
	}
	sort.Strings(ifaces)
	var b strings.Builder
	b.WriteString("table inet " + DNSTransitionTable + " {\n")
	b.WriteString("\tchain prerouting {\n")
	b.WriteString("\t\ttype filter hook prerouting priority filter; policy accept;\n")
	b.WriteString("\t\tmeta l4proto != { tcp, udp } return\n")
	b.WriteString("\t\tth dport != 53 return\n")
	b.WriteString("\t\tiifname != { " + strings.Join(ifaces, ", ") + " } return\n")
	// 流向路由器本机(LAN 地址 / 回环 / 内网)的 DNS 放行:客户端找 dnsmasq 不能被拦。
	b.WriteString("\t\tip daddr { 0.0.0.0/8, 10.0.0.0/8, 100.64.0.0/10, 127.0.0.0/8, 169.254.0.0/16, 172.16.0.0/12, 192.168.0.0/16, 224.0.0.0/4 } return\n")
	b.WriteString("\t\tip6 daddr { ::1/128, fc00::/7, fe80::/10, ff00::/8 } return\n")
	// 明确「不进内核」/直连的终端允许自行解析(与终端分流 bypass 行一致)。
	for _, rule := range allowedDNSSourceRules(profile) {
		b.WriteString("\t\t" + rule + " return\n")
	}
	b.WriteString("\t\tcounter drop\n")
	b.WriteString("\t}\n")
	b.WriteString("}\n")
	return b.String()
}

var (
	ipv4CIDRRe = regexp.MustCompile(`^[0-9.]{7,15}(/[0-9]{1,2})?$`)
	macAddrRe  = regexp.MustCompile(`^([0-9a-f]{2}:){5}[0-9a-f]{2}$`)
)

func allowedDNSSourceRules(profile map[string]any) []string {
	list, _ := profile["clientRoutes"].([]any)
	var ips, macs []string
	for _, it := range list {
		m, ok := it.(map[string]any)
		if !ok {
			continue
		}
		if en, has := m["enabled"].(bool); has && !en {
			continue
		}
		bypass, _ := m["bypass"].(bool)
		if !bypass {
			continue
		}
		for _, v := range rawStringList(m["sources"]) {
			v = strings.TrimSpace(v)
			if ipv4CIDRRe.MatchString(v) && !strings.Contains(v, " ") {
				ips = append(ips, v)
			}
		}
		for _, v := range rawStringList(m["macs"]) {
			v = strings.ToLower(strings.TrimSpace(v))
			if macAddrRe.MatchString(v) {
				macs = append(macs, v)
			}
		}
	}
	ips = uniqueSorted(ips)
	macs = uniqueSorted(macs)
	var out []string
	if len(ips) > 0 {
		var v4, v6 []string
		for _, c := range ips {
			if strings.Contains(c, ":") {
				v6 = append(v6, c)
			} else {
				v4 = append(v4, c)
			}
		}
		if len(v4) > 0 {
			out = append(out, "ip saddr { "+strings.Join(v4, ", ")+" } meta l4proto { tcp, udp } th dport 53")
		}
		if len(v6) > 0 {
			out = append(out, "ip6 saddr { "+strings.Join(v6, ", ")+" } meta l4proto { tcp, udp } th dport 53")
		}
	}
	if len(macs) > 0 {
		out = append(out, "ether saddr { "+strings.Join(macs, ", ")+" } meta l4proto { tcp, udp } th dport 53")
	}
	return out
}

func rawStringList(v any) []string {
	list, _ := v.([]any)
	out := make([]string, 0, len(list))
	for _, it := range list {
		if s, ok := it.(string); ok {
			out = append(out, s)
		}
	}
	return out
}

func uniqueSorted(list []string) []string {
	seen := map[string]bool{}
	var out []string
	for _, s := range list {
		if s == "" || seen[s] {
			continue
		}
		seen[s] = true
		out = append(out, s)
	}
	sort.Strings(out)
	return out
}

func (g *DNSTransitionGuard) rulesForCurrent(ctx context.Context) (string, error) {
	if g == nil || g.Profile == nil {
		return "", nil
	}
	prof, err := g.Profile(ctx)
	if err != nil {
		return "", err
	}
	var ifaces []string
	if g.LANIfaces != nil {
		ifaces, _ = g.LANIfaces()
	}
	return DNSTransitionRules(prof, ifaces), nil
}

func (g *DNSTransitionGuard) runNft(ctx context.Context, args ...string) (RunResult, error) {
	if g == nil || g.Exec == nil {
		return RunResult{}, errors.New("没有可用的命令执行器")
	}
	cctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	return g.Exec(cctx, "nft", args...)
}

func nftTransitionErrText(prefix string, res RunResult, err error) error {
	msg := strings.TrimSpace(res.Stderr)
	if msg == "" {
		msg = strings.TrimSpace(res.Stdout)
	}
	if msg == "" && err != nil {
		msg = err.Error()
	}
	if res.Code != 0 {
		return fmt.Errorf("%s（nft 退出码 %d）：%s", prefix, res.Code, msg)
	}
	return fmt.Errorf("%s：%s", prefix, msg)
}

// Check 只做语法/语义校验(nft -c -f),供内核切换预检的 dnsGuard 项使用。
func transitionCheckRules(rules string) string {
	return strings.Replace(rules, "table inet "+DNSTransitionTable+" {", "table inet "+DNSTransitionTable+"_check {", 1)
}

func (g *DNSTransitionGuard) Check(ctx context.Context) error {
	rules, err := g.rulesForCurrent(ctx)
	if err != nil {
		return err
	}
	if strings.TrimSpace(rules) == "" {
		return nil
	}
	if !g.hasNft() {
		return nil // 没有 nft 的环境(容器/桌面)不适用,与入口 nft 预检同口径
	}
	if err := os.MkdirAll(g.dir(), 0o755); err != nil {
		return fmt.Errorf("建过渡规则目录失败:%w", err)
	}
	path := filepath.Join(g.dir(), "dns-transition.check.nft")
	if err := store.WriteFileAtomic(path, []byte(transitionCheckRules(rules)), 0o600); err != nil {
		return fmt.Errorf("写 %s 失败:%w", path, err)
	}
	defer os.Remove(path)
	res, rerr := g.runNft(ctx, "-c", "-f", path)
	if rerr != nil || res.Code != 0 {
		return nftTransitionErrText("内核切换 DNS 防泄露规则未通过校验", res, rerr)
	}
	return nil
}

// Run 在 fn 执行期间安装 DNS 防泄露规则,结束后用脱离取消的 context 清理。
func (g *DNSTransitionGuard) Run(ctx context.Context, fn func(context.Context) error) error {
	rules, err := g.rulesForCurrent(ctx)
	if err != nil {
		return err
	}
	if strings.TrimSpace(rules) == "" {
		return fn(ctx)
	}
	if !g.hasNft() {
		return fn(ctx)
	}
	if err := os.MkdirAll(g.dir(), 0o755); err != nil {
		return fmt.Errorf("建过渡规则目录失败:%w", err)
	}
	checkPath := filepath.Join(g.dir(), "dns-transition.check.nft")
	if err := store.WriteFileAtomic(checkPath, []byte(transitionCheckRules(rules)), 0o600); err != nil {
		return fmt.Errorf("写 %s 失败:%w", checkPath, err)
	}
	defer os.Remove(checkPath)
	if res, rerr := g.runNft(ctx, "-c", "-f", checkPath); rerr != nil || res.Code != 0 {
		return nftTransitionErrText("内核切换 DNS 防泄露规则未通过校验", res, rerr)
	}
	// 清掉上次异常退出可能留下的同名表(不存在时 nft 会报错,忽略即可)。
	_, _ = g.runNft(ctx, "delete", "table", "inet", DNSTransitionTable)
	applyPath := filepath.Join(g.dir(), "dns-transition.nft")
	if err := store.WriteFileAtomic(applyPath, []byte(rules), 0o600); err != nil {
		return fmt.Errorf("写 %s 失败:%w", applyPath, err)
	}
	defer os.Remove(applyPath)
	if res, rerr := g.runNft(ctx, "-f", applyPath); rerr != nil || res.Code != 0 {
		return nftTransitionErrText("无法建立内核切换 DNS 防泄露规则", res, rerr)
	}
	fnErr := fn(ctx)
	// 清理不受请求取消影响:请求断了也不能把防泄露表留在内核里。
	cctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 15*time.Second)
	defer cancel()
	cleanupRes, cleanupErr := g.runNft(cctx, "delete", "table", "inet", DNSTransitionTable)
	cleanupFailed := cleanupErr != nil || cleanupRes.Code != 0
	if cleanupFailed {
		// delete 幂等:表已不在时 nft 会返回非 0,用 list 再确认一次。
		if listRes, lerr := g.runNft(cctx, "list", "table", "inet", DNSTransitionTable); lerr != nil || listRes.Code != 0 {
			cleanupFailed = false
		}
	}
	if cleanupFailed {
		cerr := nftTransitionErrText("无法清理内核切换 DNS 防泄露规则，请重新启动内核", cleanupRes, cleanupErr)
		if fnErr != nil {
			return fmt.Errorf("%w；%v", fnErr, cerr)
		}
		return cerr
	}
	return fnErr
}

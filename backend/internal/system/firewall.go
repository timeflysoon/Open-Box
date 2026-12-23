package system

// fw4 防火墙规则(对齐上游 v0.1.462 system/firewall.mjs)。
//
// 内核要正常工作,除了自己跑起来,还得让 fw4 放行几条路:面板端口、内核 DNS 入站 7853、
// 纯 tun 模式的 forward / input、关 IPv6 时的 v6 泄漏拦截、共享网络各服务器的 WAN 端口。
// 这些规则上游在**重启内核之前**一律对齐好(deploy.mjs 第 6 步),而且全部按「目标状态」写:
// 先读现在的样子,一样就一个字不动;真变了才写,六条都改完只 commit + reload 一次
// (规则多的路由器上一次 fw4 reload 要好几秒,以前每条各 reload 一遍要等十几秒)。
//
// reload 的退出码判断不了「规则到底生效没有」:fw4 会因为**别的软件包**留下的坏配置段而非 0 退出
// (PassWall 的 include 段就是),可我们的规则其实已经在内核里了。这时若抛错,启动被挡下来、
// 紧接着的「恢复直连」回滚也卡在同一步,用户既起不来也回不到直连。所以非 0 时改看结果:
// uci 里想要的那几条规则,是不是正好就是 nft 里此刻生效的那几条(名字和端口都对得上)。

import (
	"context"
	"errors"
	"fmt"
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/timeflysoon/Open-Box/backend/internal/store"
)

// 具名规则段。名字与上游一致(initd / 卸载脚本按它对)。
const (
	firewallPanelSection   = "firewall.openbox_panel"
	firewallDNSSection     = "firewall.openbox_dns"
	firewallTunFwdSection  = "firewall.openbox_tun_forward"
	firewallTunInSection   = "firewall.openbox_tun_input"
	firewallV6BlockSection = "firewall.openbox_v6block"
	firewallServerPrefix   = "openbox_srv_"
)

// FirewallDNSPort 是内核 DNS 入站端口(只放行 LAN:AdGuard Home / Pi-hole 之类把上游指向它)。
const FirewallDNSPort = 7853

// tunDeviceRe:TUN 接口名会拼进 uci 选项,只放行最保守的字符(上游同一正则)。
var tunDeviceRe = regexp.MustCompile(`^[A-Za-z0-9_.-]{1,15}$`)

// FirewallSpec 是一次部署要按目标状态对齐的规则。
type FirewallSpec struct {
	// PanelPort 是面板(本后端)监听的端口;0 表示不知道,跳过这一条。
	PanelPort int
	// TunDevice 是内核 tun 入站的接口名;空表示这份配置没有 tun,删掉对应的两条规则。
	TunDevice string
	// IPv6Block:IPv6 关着时要拦局域网 v6 直出。
	IPv6Block bool
	// Servers 是档案里的共享网络服务器(enabled 为 false 的会被忽略)。
	Servers []map[string]any
	// StartupFile 非空时把这次对齐的规则另存一份给 init 脚本(openbox_restore_firewall):
	// stop 时脚本会删掉这些具名段,直接 start 必须能把它们恢复回来(#636)。
	StartupFile string
}

// FirewallResult 是一次对齐的结果。
type FirewallResult struct {
	// Changed 是这次真的改过的段名(按上游的顺序)。
	Changed []string
	// Reloaded 为真表示这次 commit + reload 过。
	Reloaded bool
}

// FirewallReady 报告这台机器能不能写 fw4 规则(Debian / Docker 没有 uci 防火墙,一条都不写)。
func (s *Services) FirewallReady() bool {
	return s != nil && s.Run != nil && s.Kind == InitOpenWrt
}

// firewallStep 是一条具名规则的目标状态。
type firewallStep struct {
	section string
	desired [][2]string // nil = 不要这条
}

// firewallPlan 攒出这次要写的五条(共享网络另算),顺序与上游一致。
func firewallPlan(spec FirewallSpec, tun string) []firewallStep {
	return []firewallStep{
		{firewallPanelSection, panelLanRule(spec.PanelPort)},
		{firewallDNSSection, dnsLanRule()},
		{firewallTunFwdSection, tunForwardRule(tun)},
		{firewallTunInSection, tunInputRule(tun)},
		{firewallV6BlockSection, v6BlockRule(spec.IPv6Block)},
	}
}

// firewallStartupText 生成给 init 脚本的那份受管规则(openbox_restore_firewall 用
// `uci -q -m import firewall` 合并回去)。格式是 uci import 认的
// `config rule '<段名>'` + 制表符缩进的 `option k 'v'`。
func firewallStartupText(plan []firewallStep) string {
	var b strings.Builder
	for _, st := range plan {
		if st.desired == nil {
			continue
		}
		name := strings.TrimPrefix(st.section, "firewall.")
		fmt.Fprintf(&b, "config rule '%s'\n", name)
		for _, kv := range st.desired {
			fmt.Fprintf(&b, "\toption %s '%s'\n", kv[0], kv[1])
		}
	}
	return b.String()
}

// ApplyFirewall 把六类规则各自对齐到目标状态;只要有一条真变了才 commit + reload,且只一次。
// 任何一条写失败都返回 error,并撤掉未提交的 uci 暂存改动、恢复旧的 firewall-startup.conf;
// 调用方按上游的做法回滚到直连。
func (s *Services) ApplyFirewall(ctx context.Context, spec FirewallSpec) (FirewallResult, error) {
	var res FirewallResult
	if !s.FirewallReady() {
		return res, nil
	}
	tun, err := tunDeviceOption(spec.TunDevice)
	if err != nil {
		return res, err
	}
	plan := firewallPlan(spec, tun)
	var oldStartup []byte
	hadStartup := false
	if spec.StartupFile != "" {
		if b, rerr := os.ReadFile(spec.StartupFile); rerr == nil {
			oldStartup = b
			hadStartup = true
		} else if !errors.Is(rerr, os.ErrNotExist) {
			return res, fmt.Errorf("读 %s 失败: %w", spec.StartupFile, rerr)
		}
	}
	restoreStartup := func() {
		if spec.StartupFile == "" {
			return
		}
		if hadStartup {
			_ = store.WriteFileAtomic(spec.StartupFile, oldStartup, 0o600)
		} else {
			_ = os.Remove(spec.StartupFile)
		}
	}
	// 写失败时撤掉暂存的半截 uci（commit 过的改动 revert 不会回退，安全）。
	abort := func(err error) (FirewallResult, error) {
		_, _ = s.run(ctx, 10*time.Second, "uci", "-q", "revert", "firewall")
		restoreStartup()
		return res, err
	}
	// 先给 init 脚本留一份(它是 stop → start 时恢复规则的依据),再改 uci:
	// 这样哪怕后面 commit 失败,下次 start 也不会把规则丢掉。
	if spec.StartupFile != "" {
		if err := store.WriteFileAtomic(spec.StartupFile, []byte(firewallStartupText(plan)), 0o600); err != nil {
			restoreStartup()
			return res, fmt.Errorf("写 %s 失败: %w", spec.StartupFile, err)
		}
	}
	for _, st := range plan {
		changed, cerr := s.ensureFirewallRule(ctx, st.section, st.desired)
		if cerr != nil {
			return abort(cerr)
		}
		if changed {
			res.Changed = append(res.Changed, st.section)
		}
	}
	changed, cerr := s.applyServerRules(ctx, spec.Servers)
	if cerr != nil {
		return abort(cerr)
	}
	if changed {
		res.Changed = append(res.Changed, "firewall."+firewallServerPrefix+"*")
	}
	if len(res.Changed) == 0 {
		return res, nil
	}
	if err := s.CommitFirewall(ctx); err != nil {
		return abort(err)
	}
	res.Reloaded = true
	return res, nil
}

// RemoveProxyFirewallRules 只撤代理相关规则(v6 拦截、tun 的两条、DNS、共享网络),
// 不动面板 LAN 放行 —— 回滚到直连时用。必须保留用户访问恢复界面的通道,否则一旦 LAN→路由器
// 的 input 策略不是 ACCEPT,用户在最需要面板的时候反而被锁在门外(上游 removeProxyRules)。
func (s *Services) RemoveProxyFirewallRules(ctx context.Context) error {
	if !s.FirewallReady() {
		return nil
	}
	for _, section := range []string{firewallV6BlockSection, firewallTunFwdSection, firewallTunInSection, firewallDNSSection} {
		if _, err := s.ensureFirewallRule(ctx, section, nil); err != nil {
			return err
		}
	}
	if _, err := s.applyServerRules(ctx, nil); err != nil {
		return err
	}
	// 上游 removeProxyRules 无条件 commit + reload:哪怕这次没删到东西,也保证内核里不再留着
	// 上一条接管的规则(状态可能已经和 uci 不一致)。
	return s.CommitFirewall(ctx)
}

// RemoveAllFirewallRules 连面板放行一起删,只给卸载用(不能用于回滚)。
func (s *Services) RemoveAllFirewallRules(ctx context.Context) error {
	if !s.FirewallReady() {
		return nil
	}
	for _, section := range []string{firewallPanelSection, firewallDNSSection, firewallV6BlockSection, firewallTunFwdSection, firewallTunInSection} {
		if _, err := s.ensureFirewallRule(ctx, section, nil); err != nil {
			return err
		}
	}
	if _, err := s.applyServerRules(ctx, nil); err != nil {
		return err
	}
	return s.CommitFirewall(ctx)
}

func panelLanRule(port int) [][2]string {
	if port <= 0 {
		return nil
	}
	return [][2]string{
		{"name", "Open-Box Panel (LAN)"},
		{"src", "lan"},
		{"proto", "tcp"},
		{"dest_port", strconv.Itoa(port)},
		{"target", "ACCEPT"},
	}
}

func dnsLanRule() [][2]string {
	return [][2]string{
		{"name", "Open-Box DNS (LAN)"},
		{"src", "lan"},
		{"proto", "tcp udp"},
		{"dest_port", strconv.Itoa(FirewallDNSPort)},
		{"target", "ACCEPT"},
	}
}

// tunDeviceOption 校验接口名;空串表示这份配置没有 tun(返回 nil,规则删掉)。
func tunDeviceOption(device string) (string, error) {
	device = strings.TrimSpace(device)
	if device == "" {
		return "", nil
	}
	if !tunDeviceRe.MatchString(device) {
		return "", fmt.Errorf("TUN 接口名称无效:%s", device)
	}
	return device, nil
}

// tunForwardRule:纯 TUN 的策略路由仍经过 fw4 forward,只允许可信 LAN 到本服务的 TUN,
// 不把整个 TUN 纳入 LAN zone,也不放开来自 WAN 的新连接。
func tunForwardRule(device string) [][2]string {
	if device == "" {
		return nil
	}
	return [][2]string{
		{"name", "Open-Box TUN (LAN)"},
		{"src", "lan"},
		{"dest", "*"},
		{"device", device},
		{"direction", "out"},
		{"proto", "all"},
		{"target", "ACCEPT"},
	}
}

// tunInputRule:纯 tun 模式下 tun 的 system / mixed 协议栈把 TCP 交给本机监听,包从 tun 设备进来、
// 目的是路由器自己,走的是 fw4 的 input 链;tun 设备不属于任何 zone,默认 input 策略是 REJECT
// 的固件会直接回 RST(上游 #100)。和上面的 forward 放行是一对。
func tunInputRule(device string) [][2]string {
	if device == "" {
		return nil
	}
	return [][2]string{
		{"name", "Open-Box TUN (input)"},
		{"src", "*"},
		{"device", device},
		{"direction", "in"},
		{"proto", "all"},
		{"target", "ACCEPT"},
	}
}

func v6BlockRule(enabled bool) [][2]string {
	if !enabled {
		return nil
	}
	return [][2]string{
		{"name", "Open-Box Block IPv6 Leak"},
		{"src", "lan"},
		{"dest", "wan"},
		{"family", "ipv6"},
		{"target", "REJECT"},
	}
}

// uciSection 是一个 uci 具名段此刻的样子。
type uciSection struct {
	Type    string
	Options map[string]string
}

// readFirewallSection 读一个具名段;不存在(或读不到)返回 exists=false。
func (s *Services) readFirewallSection(ctx context.Context, section string) (uciSection, bool, error) {
	r, err := s.run(ctx, 10*time.Second, "uci", "-q", "show", section)
	if err != nil {
		return uciSection{}, false, err
	}
	if r.Code != 0 {
		return uciSection{}, false, nil
	}
	out := uciSection{Options: map[string]string{}}
	prefix := section + "."
	for _, line := range strings.Split(r.Stdout, "\n") {
		line = strings.TrimSpace(line)
		eq := strings.Index(line, "=")
		if eq < 0 {
			continue
		}
		key, val := line[:eq], line[eq+1:]
		if len(val) >= 2 && strings.HasPrefix(val, "'") && strings.HasSuffix(val, "'") {
			val = val[1 : len(val)-1]
		}
		switch {
		case key == section:
			out.Type = val
		case strings.HasPrefix(key, prefix):
			out.Options[key[len(prefix):]] = val
		}
	}
	if out.Type == "" {
		return uciSection{}, false, nil
	}
	return out, true, nil
}

// ensureFirewallRule 把一个具名 rule 段调到目标状态。desired 为 nil 表示不要这条。
// 返回这次有没有真的改动 uci。删除总是发一次 `uci -q delete`(幂等、便宜),但只有段确实
// 存在过才算「变了」。
// runFirewallWrite 执行会改 uci 的写命令;退出码非 0 也算失败(以前只看启动 error,
// uci 写失败返回 code 1 会被当成成功,留下半截规则)。
func (s *Services) runFirewallWrite(ctx context.Context, name string, args ...string) error {
	r, err := s.run(ctx, 10*time.Second, name, args...)
	if err != nil {
		return err
	}
	if r.Code != 0 {
		msg := strings.TrimSpace(r.Stderr)
		if msg == "" {
			msg = strings.TrimSpace(r.Stdout)
		}
		if msg == "" {
			msg = fmt.Sprintf("退出码 %d", r.Code)
		}
		return fmt.Errorf("%s %s 失败(code %d):%s", name, strings.Join(args, " "), r.Code, msg)
	}
	return nil
}

func (s *Services) ensureFirewallRule(ctx context.Context, section string, desired [][2]string) (bool, error) {
	cur, exists, err := s.readFirewallSection(ctx, section)
	if err != nil {
		return false, err
	}
	// 删除总是发一次(幂等、便宜),但只有段确实存在过才算「变了」——与上游 ensureRule 一致。
	if desired == nil {
		_, derr := s.run(ctx, 10*time.Second, "uci", "-q", "delete", section)
		return exists, derr
	}
	// 目标选项都在、且值一样就算「已经是目标状态」:上游只比 desired 里的选项(不看有没有多出来的),
	// 多出来的选项不触发重写,也就不会因此多一次 commit + reload。
	same := exists && cur.Type == "rule"
	if same {
		for _, kv := range desired {
			if cur.Options[kv[0]] != kv[1] {
				same = false
				break
			}
		}
	}
	if same {
		return false, nil
	}
	if _, derr := s.run(ctx, 10*time.Second, "uci", "-q", "delete", section); derr != nil {
		return false, derr
	}
	if err := s.runFirewallWrite(ctx, "uci", "set", section+"=rule"); err != nil {
		return false, err
	}
	for _, kv := range desired {
		if err := s.runFirewallWrite(ctx, "uci", "set", section+"."+kv[0]+"="+kv[1]); err != nil {
			return false, err
		}
	}
	return true, nil
}

// applyServerRules 按当前启用的服务器对齐 WAN 放行规则:多出来的删、缺的加、一样的不动。
// mixed(SOCKS5 + HTTP)只给局域网用,不放 WAN —— 一个没认证的明文代理开到公网就是给全世界开的出口。
func (s *Services) applyServerRules(ctx context.Context, servers []map[string]any) (bool, error) {
	desired := map[string][][2]string{}
	for _, srv := range servers {
		if srv == nil {
			continue
		}
		if en, ok := srv["enabled"].(bool); ok && !en {
			continue
		}
		proto, protoOK := srv["protocol"].(string)
		if !protoOK || proto == "mixed" {
			continue
		}
		id := stringOf(srv["id"])
		if id == "" {
			continue
		}
		port := intOf(srv["port"])
		if port <= 0 {
			continue
		}
		name := stringOf(srv["name"])
		if name == "" {
			name = id
		}
		section := "firewall." + firewallServerPrefix + strings.ReplaceAll(id, "-", "_")
		desired[section] = [][2]string{
			{"name", "Open-Box Share " + name},
			{"src", "wan"},
			{"proto", serverFirewallProto(proto)},
			{"dest_port", strconv.Itoa(port)},
			{"target", "ACCEPT"},
		}
	}
	existing, err := s.listServerFirewallRules(ctx)
	if err != nil {
		return false, err
	}
	changed := false
	for _, section := range existing {
		if _, keep := desired[section]; keep {
			continue
		}
		if err := s.runFirewallWrite(ctx, "uci", "-q", "delete", section); err != nil {
			return changed, err
		}
		changed = true
	}
	for section, rule := range desired {
		ok, cerr := s.ensureFirewallRule(ctx, section, rule)
		if cerr != nil {
			return changed, cerr
		}
		changed = changed || ok
	}
	return changed, nil
}

// listServerFirewallRules 列出 uci 里以 openbox_srv_ 开头的具名 rule 段。
func (s *Services) listServerFirewallRules(ctx context.Context) ([]string, error) {
	r, err := s.run(ctx, 10*time.Second, "uci", "show", "firewall")
	if err != nil {
		return nil, err
	}
	if r.Code != 0 {
		return nil, nil
	}
	var out []string
	for _, line := range strings.Split(r.Stdout, "\n") {
		line = strings.TrimSpace(line)
		name, typ, ok := strings.Cut(line, "=")
		if !ok || typ != "rule" || !strings.HasPrefix(name, "firewall."+firewallServerPrefix) {
			continue
		}
		out = append(out, name)
	}
	return out, nil
}

// serverFirewallProto:SS 同时有 TCP/UDP,VLESS / mixed 只有 TCP,TUIC / HY2 是 QUIC(UDP)。
func serverFirewallProto(protocol string) string {
	switch protocol {
	case "shadowsocks":
		return "tcp udp"
	case "vless", "mixed":
		return "tcp"
	}
	return "udp"
}

func stringOf(v any) string {
	s, _ := v.(string)
	return s
}

func intOf(v any) int {
	switch n := v.(type) {
	case float64:
		return int(n)
	case int:
		return n
	case int64:
		return int(n)
	}
	return 0
}

// wantedFirewallRules:uci 里此刻想要的规则,名字 → 端口(没有端口的规则是空串)。
func (s *Services) wantedFirewallRules(ctx context.Context) (map[string]string, error) {
	r, err := s.run(ctx, 10*time.Second, "uci", "show", "firewall")
	if err != nil {
		return nil, err
	}
	if r.Code != 0 {
		return nil, nil
	}
	re := regexp.MustCompile(`^firewall\.(openbox_[A-Za-z0-9_]+)\.(name|dest_port)='?([^']*)'?$`)
	bySection := map[string]map[string]string{}
	for _, raw := range strings.Split(r.Stdout, "\n") {
		m := re.FindStringSubmatch(strings.TrimSpace(raw))
		if m == nil {
			continue
		}
		entry := bySection[m[1]]
		if entry == nil {
			entry = map[string]string{}
			bySection[m[1]] = entry
		}
		entry[m[2]] = m[3]
	}
	out := map[string]string{}
	for _, entry := range bySection {
		if entry["name"] != "" {
			out[entry["name"]] = entry["dest_port"]
		}
	}
	return out, nil
}

// liveFirewallRules:nft 里此刻生效的我们的规则,名字 → 相关行拼起来的文本。
// fw4 把每条具名 rule 写成 comment "!fw4: <name>";proto 写 "tcp udp" 会出两行,所以按名字
// 把行拼起来再比端口。读不到(没有 nft、或输出是空的)返回 nil:宁可按失败处理。
func (s *Services) liveFirewallRules(ctx context.Context) map[string]string {
	r, err := s.run(ctx, 20*time.Second, "nft", "list", "ruleset")
	if err != nil || r.Code != 0 || strings.TrimSpace(r.Stdout) == "" {
		return nil
	}
	out := map[string]string{}
	re := regexp.MustCompile(`comment "!fw4: (Open-Box[^"]*)"`)
	for _, raw := range strings.Split(r.Stdout, "\n") {
		m := re.FindStringSubmatch(raw)
		if m == nil {
			continue
		}
		out[m[1]] = out[m[1]] + " " + strings.TrimSpace(raw)
	}
	return out
}

// rulesInEffect 名字要一一对上;有端口的还要在那条规则的文本里出现 —— 只比名字的话,
// 「改了端口但 reload 没成功」会被当成已生效(内核里还是旧端口,名字却没变)。
func rulesInEffect(wanted, live map[string]string) bool {
	if wanted == nil || live == nil || len(wanted) != len(live) {
		return false
	}
	for name, port := range wanted {
		line, ok := live[name]
		if !ok {
			return false
		}
		if port != "" && !regexp.MustCompile(`(^|[^0-9])`+regexp.QuoteMeta(port)+`([^0-9]|$)`).MatchString(line) {
			return false
		}
	}
	return true
}

// CommitFirewall 提交 uci 并 reload fw4。commit 失败直接报错(闪存写满时 uci commit 会静默失败);
// reload 非 0 时先看规则是不是已经在内核里,是就只返回 nil —— 见文件头。
func (s *Services) CommitFirewall(ctx context.Context) error {
	commit, err := s.run(ctx, 15*time.Second, "uci", "commit", "firewall")
	if err != nil {
		return err
	}
	if commit.Code != 0 {
		return fmt.Errorf("uci commit firewall 失败(code %d):%s", commit.Code, firstNonEmpty(commit.Stderr, commit.Stdout, "闪存可能已写满"))
	}
	reload, rerr := s.run(ctx, 60*time.Second, "/etc/init.d/firewall", "reload")
	if rerr != nil {
		return rerr
	}
	if reload.Code == 0 {
		return nil
	}
	detail := firstNonEmpty(reload.Stderr, reload.Stdout, "规则没有生效")
	wanted, werr := s.wantedFirewallRules(ctx)
	live := s.liveFirewallRules(ctx)
	if werr == nil && rulesInEffect(wanted, live) {
		// reload 报了非 0,但规则已在内核里生效(别的软件包留下的坏配置段让 fw4 非 0 退出)
		return nil
	}
	return fmt.Errorf("firewall reload 失败(code %d):%s", reload.Code, detail)
}

// EnsureIPv6Block 只对齐 v6 泄漏拦截这一条(共享网络、面板、DNS 那几条由部署流程管)。
// 保留给「只改了 IPv6 开关、不重新部署」的调用方。
func (s *Services) EnsureIPv6Block(ctx context.Context, enabled bool) (bool, error) {
	if !s.FirewallReady() {
		return false, nil
	}
	changed, err := s.ensureFirewallRule(ctx, firewallV6BlockSection, v6BlockRule(enabled))
	if err != nil || !changed {
		return changed, err
	}
	return changed, s.CommitFirewall(ctx)
}

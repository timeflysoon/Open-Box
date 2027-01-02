// openbox-backend 是 Open-Box 面板的自研后端。
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"os/signal"
	"path"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
	_ "time/tzdata"

	activationapi "github.com/timeflysoon/Open-Box/backend/internal/api/activation"
	authapi "github.com/timeflysoon/Open-Box/backend/internal/api/auth"
	backupapi "github.com/timeflysoon/Open-Box/backend/internal/api/backup"
	bandwidthapi "github.com/timeflysoon/Open-Box/backend/internal/api/bandwidth"
	clientappapi "github.com/timeflysoon/Open-Box/backend/internal/api/clientapp"
	clientsapi "github.com/timeflysoon/Open-Box/backend/internal/api/clients"
	configpreviewapi "github.com/timeflysoon/Open-Box/backend/internal/api/configpreview"
	contentfilterapi "github.com/timeflysoon/Open-Box/backend/internal/api/contentfilter"
	controllerapi "github.com/timeflysoon/Open-Box/backend/internal/api/controller"
	deployapi "github.com/timeflysoon/Open-Box/backend/internal/api/deploy"
	diagnosticsapi "github.com/timeflysoon/Open-Box/backend/internal/api/diagnostics"
	dnsapi "github.com/timeflysoon/Open-Box/backend/internal/api/dns"
	dnsfilterapi "github.com/timeflysoon/Open-Box/backend/internal/api/dnsfilter"
	factoryresetapi "github.com/timeflysoon/Open-Box/backend/internal/api/factoryreset"
	failoverapi "github.com/timeflysoon/Open-Box/backend/internal/api/failover"
	groupsapi "github.com/timeflysoon/Open-Box/backend/internal/api/groups"
	iconsapi "github.com/timeflysoon/Open-Box/backend/internal/api/icons"
	kernelapi "github.com/timeflysoon/Open-Box/backend/internal/api/kernel"
	latencyapi "github.com/timeflysoon/Open-Box/backend/internal/api/latency"
	latencyhistoryapi "github.com/timeflysoon/Open-Box/backend/internal/api/latencyhistory"
	nodeinfoapi "github.com/timeflysoon/Open-Box/backend/internal/api/nodeinfo"
	nodequalityapi "github.com/timeflysoon/Open-Box/backend/internal/api/nodequality"
	penetrationapi "github.com/timeflysoon/Open-Box/backend/internal/api/penetration"
	policiesapi "github.com/timeflysoon/Open-Box/backend/internal/api/policies"
	probeurlapi "github.com/timeflysoon/Open-Box/backend/internal/api/probeurl"
	profileapi "github.com/timeflysoon/Open-Box/backend/internal/api/profile"
	rollbackapi "github.com/timeflysoon/Open-Box/backend/internal/api/rollback"
	routetestapi "github.com/timeflysoon/Open-Box/backend/internal/api/routetest"
	rulesetsapi "github.com/timeflysoon/Open-Box/backend/internal/api/rulesets"
	serversapi "github.com/timeflysoon/Open-Box/backend/internal/api/servers"
	serviceapi "github.com/timeflysoon/Open-Box/backend/internal/api/service"
	sitelatencyapi "github.com/timeflysoon/Open-Box/backend/internal/api/sitelatency"
	storageapi "github.com/timeflysoon/Open-Box/backend/internal/api/storage"
	subpublicapi "github.com/timeflysoon/Open-Box/backend/internal/api/subpublic"
	subsapi "github.com/timeflysoon/Open-Box/backend/internal/api/subscriptions"
	subsharesapi "github.com/timeflysoon/Open-Box/backend/internal/api/subshares"
	sysresapi "github.com/timeflysoon/Open-Box/backend/internal/api/sysres"
	targetroutingapi "github.com/timeflysoon/Open-Box/backend/internal/api/targetrouting"
	terminaltestapi "github.com/timeflysoon/Open-Box/backend/internal/api/terminaltest"
	timezoneapi "github.com/timeflysoon/Open-Box/backend/internal/api/timezone"
	trafficapi "github.com/timeflysoon/Open-Box/backend/internal/api/traffic"
	unlockscheduleapi "github.com/timeflysoon/Open-Box/backend/internal/api/unlockschedule"
	updateapi "github.com/timeflysoon/Open-Box/backend/internal/api/update"
	"github.com/timeflysoon/Open-Box/backend/internal/apikeys"
	"github.com/timeflysoon/Open-Box/backend/internal/auth"
	"github.com/timeflysoon/Open-Box/backend/internal/autorestart"
	"github.com/timeflysoon/Open-Box/backend/internal/backup"
	"github.com/timeflysoon/Open-Box/backend/internal/bandwidth"
	"github.com/timeflysoon/Open-Box/backend/internal/clientapp"
	"github.com/timeflysoon/Open-Box/backend/internal/clientbuild"
	"github.com/timeflysoon/Open-Box/backend/internal/conntrack"
	"github.com/timeflysoon/Open-Box/backend/internal/contentfilter"
	"github.com/timeflysoon/Open-Box/backend/internal/controllerproxy"
	"github.com/timeflysoon/Open-Box/backend/internal/core"
	"github.com/timeflysoon/Open-Box/backend/internal/deployflow"
	"github.com/timeflysoon/Open-Box/backend/internal/deploykernel"
	"github.com/timeflysoon/Open-Box/backend/internal/deploystate"
	"github.com/timeflysoon/Open-Box/backend/internal/diagnostics"
	"github.com/timeflysoon/Open-Box/backend/internal/dnscache"
	"github.com/timeflysoon/Open-Box/backend/internal/dnsdecide"
	"github.com/timeflysoon/Open-Box/backend/internal/dnsfilter"
	"github.com/timeflysoon/Open-Box/backend/internal/dnsforward"
	"github.com/timeflysoon/Open-Box/backend/internal/dnsplan"
	"github.com/timeflysoon/Open-Box/backend/internal/dnsqlog"
	"github.com/timeflysoon/Open-Box/backend/internal/dnsrewrite"
	"github.com/timeflysoon/Open-Box/backend/internal/dnssync"
	"github.com/timeflysoon/Open-Box/backend/internal/dnstest"
	"github.com/timeflysoon/Open-Box/backend/internal/egresscoord"
	"github.com/timeflysoon/Open-Box/backend/internal/egresscountry"
	"github.com/timeflysoon/Open-Box/backend/internal/factoryreset"
	"github.com/timeflysoon/Open-Box/backend/internal/failover"
	"github.com/timeflysoon/Open-Box/backend/internal/geodata"
	"github.com/timeflysoon/Open-Box/backend/internal/hotapply"
	"github.com/timeflysoon/Open-Box/backend/internal/kernelctl"
	"github.com/timeflysoon/Open-Box/backend/internal/kerneldns"
	"github.com/timeflysoon/Open-Box/backend/internal/kernelgen"
	"github.com/timeflysoon/Open-Box/backend/internal/kernelswitch"
	"github.com/timeflysoon/Open-Box/backend/internal/kernelwatchdog"
	"github.com/timeflysoon/Open-Box/backend/internal/latencyhistory"
	"github.com/timeflysoon/Open-Box/backend/internal/latencyprobe"
	"github.com/timeflysoon/Open-Box/backend/internal/mihomo"
	"github.com/timeflysoon/Open-Box/backend/internal/nameguard"
	"github.com/timeflysoon/Open-Box/backend/internal/nodeexit"
	"github.com/timeflysoon/Open-Box/backend/internal/nodegroups"
	"github.com/timeflysoon/Open-Box/backend/internal/nodeinfo"
	"github.com/timeflysoon/Open-Box/backend/internal/nodequality"
	"github.com/timeflysoon/Open-Box/backend/internal/nodesharing"
	"github.com/timeflysoon/Open-Box/backend/internal/nodeunlock"
	"github.com/timeflysoon/Open-Box/backend/internal/nsprobe"
	"github.com/timeflysoon/Open-Box/backend/internal/outboundproxy"
	"github.com/timeflysoon/Open-Box/backend/internal/panelseed"
	"github.com/timeflysoon/Open-Box/backend/internal/penetration"
	"github.com/timeflysoon/Open-Box/backend/internal/policyentries"
	"github.com/timeflysoon/Open-Box/backend/internal/portcheck"
	"github.com/timeflysoon/Open-Box/backend/internal/probe"
	"github.com/timeflysoon/Open-Box/backend/internal/profile"
	"github.com/timeflysoon/Open-Box/backend/internal/regiondetect"
	"github.com/timeflysoon/Open-Box/backend/internal/release"
	"github.com/timeflysoon/Open-Box/backend/internal/routedecide"
	"github.com/timeflysoon/Open-Box/backend/internal/routeget"
	"github.com/timeflysoon/Open-Box/backend/internal/routetest"
	"github.com/timeflysoon/Open-Box/backend/internal/rulelist"
	"github.com/timeflysoon/Open-Box/backend/internal/scoreweights"
	"github.com/timeflysoon/Open-Box/backend/internal/selectors"
	"github.com/timeflysoon/Open-Box/backend/internal/server"
	"github.com/timeflysoon/Open-Box/backend/internal/singbox"
	"github.com/timeflysoon/Open-Box/backend/internal/sitelatency"
	"github.com/timeflysoon/Open-Box/backend/internal/store"
	subpkg "github.com/timeflysoon/Open-Box/backend/internal/sub"
	"github.com/timeflysoon/Open-Box/backend/internal/subs"
	"github.com/timeflysoon/Open-Box/backend/internal/subshare"
	"github.com/timeflysoon/Open-Box/backend/internal/sysctx"
	"github.com/timeflysoon/Open-Box/backend/internal/sysres"
	"github.com/timeflysoon/Open-Box/backend/internal/system"
	"github.com/timeflysoon/Open-Box/backend/internal/targetrouting"
	"github.com/timeflysoon/Open-Box/backend/internal/taskmetrics"
	"github.com/timeflysoon/Open-Box/backend/internal/timezone"
	"github.com/timeflysoon/Open-Box/backend/internal/traffic"
	"github.com/timeflysoon/Open-Box/backend/internal/update"
	"github.com/timeflysoon/Open-Box/backend/internal/urlprobe"
	coreengine "github.com/timeflysoon/Open-Box/core/engine"
)

// version 由编译时 -ldflags "-X main.version=..." 注入。
// appDeploySvc 是 newApp 装配出来的部署服务,供 `openbox-panel deploy` 子命令使用。
// 用包级变量而不是改 newApp 的返回值:那条签名已被多处调用,为一个只在
// CLI 子命令里用一次的句柄去动它,风险大于收益。
var appDeploySvc *deploystate.Service

// deployUnlockSnapshotMode 只在 runDeploy 装配本次部署进程时置 true:newApp 会把解锁 token
// 回调包成只读一次快照(对齐上游 524 的 DeploymentUnlockSnapshot + sync.OnceValues)。
var deployUnlockSnapshotMode bool

var version = "dev"

// builtAt 由编译时 -ldflags "-X main.builtAt=..." 注入(构建时间,给「组件更新」页显示);没注入就是空串。
var builtAt = ""

// installedVersion 回答「这台设备上装的是哪一版」。
// 上游 v0.1.509 的答案是安装根目录的 meta.json(LuCI 页面、面板顶栏、组件更新页都读它),
// 与此刻跑的二进制是怎么编出来的无关;只有 meta 不存在(源码直接跑、开发机)时才用编译时注入的版本。
// 不这么做的话,二进制一旦被换过——本地 go build、手工替换、升级时只换了 bin 没重打包——
// 版本号就掉成 "dev",面板顶栏、后端设置的标识行、组件更新页一起显示成 dev,
// 连「检查更新」也因为没有可比的版本号而失效。
func installedVersion(installRoot string) (string, string) {
	if m, ok := release.ReadMeta(installRoot); ok {
		return m.Version, m.BuiltAt
	}
	return version, builtAt
}

// cliInstallRoot 给不确定安装根的子命令(version)猜一个:环境变量优先,
// 否则按「自己在 <安装根>/bin/ 里」取上两级。猜错只会回落到注入版本,不会读到别人家的 meta。
func cliInstallRoot() string {
	if v := strings.TrimSpace(os.Getenv(system.EnvInstallRoot)); v != "" {
		return v
	}
	exe, err := os.Executable()
	if err != nil {
		return ""
	}
	return filepath.Dir(filepath.Dir(exe))
}

func main() { os.Exit(run(os.Args[1:])) }

func run(args []string) int {
	// 隐藏子命令:terminal-test 在虚拟终端的命名空间里用 `ip netns exec` 调起本程序跑一次探测(internal/nsprobe)。
	// 它不读配置、不碰数据目录,只发一次探测、打一份 JSON。
	if len(args) >= 1 && args[0] == "ns-probe" {
		return nsprobe.Main(args[1:], os.Stdout, os.Stderr)
	}
	// CLI 紧急控制:停用全部 API Key(上游 `open-box api-key disable-all` 同一契约)。
	if len(args) >= 2 && args[0] == "api-key" && args[1] == "disable-all" {
		return runAPIKeyDisableAll(args[2:])
	}
	// serve:与上游面板同一个启动契约(/etc/init.d/openbox-panel 里是 `openbox-panel serve`)。
	// 上游那份脚本用 PORT / HOST / OPENBOX_ROOT 三个环境变量传参,这里把它们翻成本程序自己的参数,
	// 这样可以直接用随包来的官方 init 脚本,不必维护第二份。其余情况(无子命令)走原来的参数解析。
	if len(args) >= 1 && args[0] == "serve" {
		args = serveArgs(os.Getenv)
	}
	// component-update plan / verify:与上游 526 面板同一个契约(scripts/update.sh 的组件升级
	// 路径用它决定每个组件沿用本机还是下载,并在替换前核对暂存目录)。只读、不联网。
	if len(args) >= 1 && args[0] == "component-update" {
		return runComponentUpdate(args[1:])
	}
	// deploy:与上游面板同一个契约。两个调用方:
	//   scripts/update.sh:2899   → `openbox-panel deploy`
	//   LuCI 页面 / open-box CLI  → `openbox-panel deploy [sing-box|mihomo]`
	//     (openwrt/bin/open-box 的 run_deploy 会把「内核名」原样带过来,用于切换内核)
	//
	// 输出契约(openwrt/bin/open-box 靠 sed 从最后一行抠 JSON 的 message / warning):
	//   stdout 最后一行必须是一个 JSON 对象,失败时带 message,成功时可带 warning。
	// 环境变量与 serve 一致(PORT / HOST / OPENBOX_ROOT),处理完就退出,不进服务循环。
	if len(args) >= 1 && args[0] == "deploy" {
		return runDeploy(os.Getenv, args[1:])
	}
	// version 子命令:与上游面板的命令行契约一致(scripts/install.sh、
	// scripts/update.sh 的 openbox_panel_smoke 都是 `bin/openbox-panel version`,
	// 并要求输出以 "openbox-panel " 开头)。改名成 openbox-panel 之后这条
	// 变成硬要求 —— 以前名字不同,官方脚本找不到文件会直接报错;同名后它会真的执行到这里。
	if len(args) == 1 && (args[0] == "-version" || args[0] == "--version" || args[0] == "version") {
		// 与面板显示同一个来源:安装根的 meta.json 优先,单独拷出来跑或装到非标准位置时才回落注入值。
		// 不然会出现「面板显示 v1.1.524、命令行却报 dev」这种自相矛盾。
		v, _ := installedVersion(cliInstallRoot())
		fmt.Println("openbox-panel", v)
		return 0
	}
	// password 子命令:与上游面板同一个契约。两个调用方:
	//   openwrt/bin/open-box 的 read_password → `bin/openbox-panel password <db>`
	//   LuCI 页面「查看密码」→ fs.exec 调上面的命令行
	// 退出码也是契约的一部分:0 = stdout 就是密码原文;3 = 还没设置过;其它 = 读不了。
	// 上游那套是 Node 的 access-password-cli.mjs,自研版没有 Node,必须自己实现,
	// 否则 LuCI 永远显示「读不到密码(面板数据库不在,或 Node 运行时不可用)」。
	if len(args) >= 1 && args[0] == "password" {
		return runPassword(args[1:])
	}
	// sweep-iprules:清掉上一次内核被强杀时留下的悬空策略路由(`fwmark … goto 9010 [unresolved]`)。
	// 调用方是 openwrt/initd/openbox 的 start_service / stop_service:核心用 procd 管,后端进程
	// 不参与内核的启停,所以清理点放在脚本里,两边各扫一次。逻辑在 Go 里(有测试),脚本只管调用。
	// 退出码:0 = 扫过了(删没删都算);其它 = 连规则表都读不到。脚本不看退出码,最多记一条日志。
	if len(args) >= 1 && args[0] == "sweep-iprules" {
		return runSweepIPRules()
	}
	// serve(以及不带子命令的服务循环)入口:与 526 的 runServe 一样,先按本机内存设好自适应
	// GOMEMLIMIT 与 GOGC(见 memlimit.go),再读配置、装配服务。
	applyAdaptiveMemoryLimit()
	cfg, err := system.LoadConfig(args, os.Getenv, os.Stderr)
	if err != nil {
		fmt.Fprintln(os.Stderr, "参数错误:", err)
		return 2
	}
	log := slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: cfg.LogLevel}))
	slog.SetDefault(log)
	if err := cfg.Paths.Ensure(); err != nil {
		log.Error("初始化目录失败", "err", err)
		return 1
	}
	srv, background, err := newApp(cfg, log)
	if err != nil {
		log.Error("初始化失败", "err", err)
		return 1
	}

	checkCore(log)

	ln, err := net.Listen("tcp", cfg.Listen)
	if err != nil {
		log.Error("监听失败", "addr", cfg.Listen, "err", err)
		return 1
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	log.Info("openbox-backend 启动", "version", version, "listen", ln.Addr().String(), "data", cfg.DataDir, "web", cfg.WebDir)
	waitBackground := func() {}
	if background != nil {
		waitBackground = background(ctx)
	}
	// 上次升级留下的日志:提交中崩溃就回滚,刚被重启就自检(M6 第七节)
	go recoverUpdate(ctx, cfg, ln, log)
	// procd 里可能还留着以前调试 / 隔离验证注册的旧服务(init 脚本删了,procd 还按旧参数无限 respawn):
	// 面板每次启动顺手注销一次,免得日志被刷满、白烧 CPU。只动 procd 注册,不删任何文件,见 internal/system/procd.go。
	go reapProcdLeftovers(ctx, cfg, log)
	// 内核被强杀时可能留下悬空的策略路由(goto 的目标优先级已经不存在)。OpenWrt 的 init 脚本在
	// 启动前 / 停止后各清一次;systemd、容器这些没有那段脚本的部署靠这里补上。
	// 注意:内核正在跑时不能扫。随包 sing-box 自己就会装一条 `fwmark 0x2000000 goto 9010`(9010 有时
	// 还没建出来,ip 会显示 [unresolved]),按 [unresolved] 判会把它当成残留删掉 —— 真机 2026-12-13
	// 复现:只重启面板,内核所有出站握手开始 5 秒超时。只在确认内核没在跑时才清理。
	go sweepStaleIPRules(ctx, log, func() bool {
		svc := &system.Services{Kind: system.DetectInitHere(), Run: system.ExecRunner, ProcUptime: system.ReadProcUptime}
		st, err := svc.Status(ctx, cfg.CoreService)
		return err == nil && st.Running
	})
	if err := srv.Serve(ctx, ln); err != nil {
		log.Error("服务异常退出", "err", err)
		stop()
		waitBackground()
		return 1
	}
	waitBackground() // ctx 已结束:等后台任务写完盘再退出
	log.Info("已退出")
	return 0
}

// reapProcdLeftovers 注销 procd 里「跑着 <安装根>/bin 下的程序、服务名却不是我们的」残留服务。
//
// 真机 2026-12-04:做隔离验证时留过一个 obxkd,配置目录删了它还在 procd 里 respawn,sing-box 起来秒退,
// 每 5 秒一行 FATAL 刷日志。正式安装不会产生这种东西(init 脚本先检查配置在不在,没配置不注册实例;
// respawn 也有 120 秒 5 次的熔断),所以只在真发现残留时才动,而且:
//   - 只注销 procd 里的注册,不删文件、不碰进程(procd 会自己收掉实例);
//   - init 脚本还在的服务一律不碰(用户可能有意再挂一个实例),只记一条日志。
func reapProcdLeftovers(ctx context.Context, cfg system.Config, log *slog.Logger) {
	if cfg.InstallRoot == "" || system.DetectInitHere() != system.InitOpenWrt || os.Geteuid() != 0 {
		return
	}
	rctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()
	hasScript := func(name string) bool {
		_, err := os.Stat(filepath.Join("/etc/init.d", name))
		return err == nil
	}
	deleted, kept, err := system.ReapProcdLeftovers(rctx, system.ExecRunnerCap(1<<20), hasScript,
		path.Join(cfg.InstallRoot, "bin"), cfg.CoreService, cfg.PanelService)
	if err != nil {
		log.Warn("清理 procd 残留服务失败", "err", err)
		return
	}
	if len(deleted) > 0 {
		log.Info("已注销 procd 里跑着我们程序、服务名却不是我们的残留服务", "services", deleted)
	}
	if len(kept) > 0 {
		log.Warn("procd 里还有跑着我们程序的其他服务(init 脚本还在,没有动)", "services", kept)
	}
}

// sweepStaleIPRules 启动时清一次悬空的策略路由(内核被强杀留下的 `goto N [unresolved]`)。
// 只在 Linux 上跑;读不到规则表(没有 ip 命令、权限不够)只记一条 debug 级日志 —— 这不是启动的前提。
func sweepStaleIPRules(ctx context.Context, log *slog.Logger, coreRunning func() bool) {
	if runtime.GOOS != "linux" {
		return
	}
	// 内核在跑:它自己装的规则不能按 [unresolved] 判成残留(见调用处的真机复现)。
	if coreRunning != nil && coreRunning() {
		log.Debug("内核在运行,跳过悬空策略路由清理")
		return
	}
	sctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 8*time.Second)
	defer cancel()
	deleted, err := system.SweepStaleIPRules(sctx, system.ExecRunnerCap(64<<10))
	if err != nil {
		log.Debug("清理悬空策略路由失败", "err", err)
		return
	}
	if len(deleted) > 0 {
		log.Info("已删除悬空的策略路由规则(上次内核被强杀留下的)", "pref", deleted)
	}
}

// restartCommand 是写进看门狗脚本的重启命令:看门狗回滚后用它把旧版本拉起来。
func restartCommand(cfg system.Config) string {
	switch system.DetectInitHere() {
	case system.InitOpenWrt:
		return "/etc/init.d/" + cfg.PanelService + " restart"
	case system.InitSystemd:
		return "systemctl restart " + cfg.PanelService
	}
	return ""
}

// recoverUpdate 处理上次升级留下的日志(M6 第七节):提交中崩溃就回滚,刚被重启就自检。
// 只在装了安装根(-install-root)时才有意义;自检要打自己的健康接口,所以等监听建好之后再跑。
func recoverUpdate(ctx context.Context, cfg system.Config, ln net.Listener, log *slog.Logger) {
	if cfg.InstallRoot == "" {
		return
	}
	addr, ok := ln.Addr().(*net.TCPAddr)
	if !ok {
		return
	}
	health := fmt.Sprintf("http://127.0.0.1:%d/api/health", addr.Port)
	client := &http.Client{Timeout: 5 * time.Second}
	err := update.Recover(ctx, update.RecoverDeps{
		Journal:  filepath.Join(cfg.DataDir, "update", update.JournalName),
		Root:     cfg.InstallRoot,
		StateDir: cfg.StateDir(),
		Health: func(ctx context.Context) error {
			req, err := http.NewRequestWithContext(ctx, http.MethodGet, health, nil)
			if err != nil {
				return err
			}
			resp, err := client.Do(req)
			if err != nil {
				return err
			}
			defer resp.Body.Close()
			if resp.StatusCode != http.StatusOK {
				return fmt.Errorf("健康接口回了 %d", resp.StatusCode)
			}
			return nil
		},
		CoreHello: func(ctx context.Context) error {
			_, err := core.New("", core.WithInProcess(coreengine.Invoke)).Hello(ctx)
			return err
		},
		Exit: os.Exit,
		Log:  log,
	})
	if err != nil {
		log.Error("升级恢复失败", "err", err)
	}
}

// runDeployOnce 执行一次完整部署然后返回:给 `openbox-panel deploy` 用。
//
// scripts/update.sh 升级完面板后,若升级前内核在跑,会调一次它,让内核按新版本
// 重新生成配置并起来(update.sh:2899)。上游面板有这个子命令,main 改名成
// openbox-panel 之后也必须提供,否则升级内核不会被自动拉起。
// runPassword 实现 `openbox-panel password <db>`,给 LuCI 的「查看密码」用。
//
// 与上游 access-password-cli.mjs 同一个契约:
//   - 退出码 0:stdout 是密码原文(一行)
//   - 退出码 3:还没设置过密码(LuCI 提示「首次打开面板时设置」)
//   - 其它:读不了(库不在、权限不对、表不存在等),stderr 给一句原因
//
// 参数允许是库文件本身,也允许是数据目录(会拼上 openbox.sqlite);没给就看
// ZASHBOARD_DB_PATH(init 脚本给面板设的就是它)。
func runPassword(args []string) int {
	db := ""
	if len(args) > 0 {
		db = args[0]
	}
	if db == "" {
		db = os.Getenv("ZASHBOARD_DB_PATH")
	}
	if db == "" {
		fmt.Fprintln(os.Stderr, "用法: openbox-panel password <openbox.sqlite>")
		return 1
	}
	if st, err := os.Stat(db); err == nil && st.IsDir() {
		db = filepath.Join(db, store.DBFileName)
	}
	if _, err := os.Stat(db); err != nil {
		// 库还没建:没设置过,而不是「读不了」
		if os.IsNotExist(err) {
			return 3
		}
		fmt.Fprintln(os.Stderr, "读取面板密码失败:", err)
		return 1
	}
	pw, ok, err := auth.PasswordFromDB(db)
	if err != nil {
		fmt.Fprintln(os.Stderr, "读取面板密码失败:", err)
		return 1
	}
	if !ok {
		return 3
	}
	fmt.Println(pw)
	return 0
}

// runSweepIPRules 实现 `openbox-panel sweep-iprules`。
func runSweepIPRules() int {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	deleted, err := system.SweepStaleIPRules(ctx, system.ExecRunnerCap(64<<10))
	if err != nil {
		fmt.Fprintln(os.Stderr, "清理悬空策略路由失败:", err)
		return 1
	}
	if len(deleted) > 0 {
		parts := make([]string, 0, len(deleted))
		for _, p := range deleted {
			parts = append(parts, strconv.Itoa(p))
		}
		fmt.Fprintln(os.Stderr, "已删除悬空的策略路由规则,优先级:", strings.Join(parts, ","))
	}
	return 0
}

// runDeploy 实现 `openbox-panel deploy [sing-box|mihomo]`。
//
// 调用方与输出契约见 run() 里那个分支的注释。要点:
//   - 给了内核名就先把 <ConfigDir>/router-kernel 写过去,实现「切换内核并部署」;
//   - stdout 最后一行打印一个 JSON 对象(openwrt/bin/open-box 从里面抠 message / warning);
//   - 其余日志照旧走 stderr,不污染最后一行。
func runDeploy(getenv func(string) string, rest []string) int {
	// 与 526 的 runDeploy 一样在入口设自适应 GOMEMLIMIT / GOGC(部署进程同样是 Go 程序,内存更紧)。
	applyAdaptiveMemoryLimit()
	// 允许内核名在前面(deploy mihomo),其余(理论上不会有)交给参数解析
	target := ""
	if len(rest) >= 1 {
		switch rest[0] {
		case system.KernelSingBox, system.KernelMihomo:
			target = rest[0]
			rest = rest[1:]
		}
	}
	args := append(serveArgs(getenv), rest...)
	cfg, err := system.LoadConfig(args, getenv, os.Stderr)
	if err != nil {
		fmt.Println(deployJSON(false, "参数错误: "+err.Error(), ""))
		return 2
	}

	if target != "" {
		// 与 kernelswitch 一致:内核选择就是 <ConfigDir>/router-kernel 的内容
		if err := os.MkdirAll(cfg.ConfigDir, 0o755); err != nil {
			fmt.Println(deployJSON(false, "写不了配置目录: "+err.Error(), ""))
			return 1
		}
		if err := os.WriteFile(cfg.RouterKernelFile(), []byte(target+"\n"), 0o644); err != nil {
			fmt.Println(deployJSON(false, "写不了内核选择: "+err.Error(), ""))
			return 1
		}
	}

	deployUnlockSnapshotMode = true
	warn, derr := deployOnce(cfg)
	deployUnlockSnapshotMode = false
	if derr != nil {
		fmt.Println(deployJSON(false, derr.Error(), warn))
		return 1
	}
	fmt.Println(deployJSON(true, "", warn))
	return 0
}

// deployJSON 拼出 openwrt/bin/open-box 要抠的那一行。
// 字段名与 panel/server/cli/deploy.mjs 一致:ok / message / warning。
func deployJSON(ok bool, message, warning string) string {
	b, err := json.Marshal(map[string]any{"ok": ok, "message": message, "warning": warning})
	if err != nil {
		return `{"ok":false,"message":"序列化结果失败"}`
	}
	return string(b)
}

// deployOnce 装配一次 app 并跑一遍部署,返回 (warning, error)。
func deployOnce(cfg system.Config) (string, error) {
	if err := cfg.Paths.Ensure(); err != nil {
		return "", err
	}
	log := slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: cfg.LogLevel}))
	// newApp 里会装配 deploySvc 并记到 appDeploySvc
	if _, _, err := newApp(cfg, log); err != nil {
		return "", err
	}
	if appDeploySvc == nil {
		return "", errors.New("部署服务没有装配起来(内部错误)")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	res := appDeploySvc.Run(ctx)
	if !res.OK {
		msg := res.Message
		if msg == "" {
			msg = "没有更多细节"
		}
		return "", fmt.Errorf("%s", msg)
	}
	// 部署成功但带降级说明(auto_redirect 起不来改纯 tun 之类):原样带给调用方
	if res.RolledBack {
		return res.Message, nil
	}
	return "", nil
}

// serveArgs 把上游面板脚本的启动契约翻成本程序的命令行参数。
//
// 上游 /etc/init.d/openbox-panel 里是 `procd_set_param command "$PANEL_BIN" serve`,并用环境变量传参:
//
//	PORT=2026         面板监听端口
//	HOST=::           监听地址(:: = 按系统能力自动选 IPv6/IPv4 双栈)
//	OPENBOX_ROOT     安装根(默认 /opt/open-box,各子目录由它派生)
//	ZASHBOARD_DB_PATH  上游的库文件,本程序不用(数据在 data/state/*.json),忽略
//
// 本程序自己的参数是 -listen / -config-dir / -data-dir …,这里做一次映射,好处是
// 可以原样使用随包同步来的官方 init 脚本,不用维护第二份、也不会因为两份脚本漂移而出现
// 「装了服务名却起不来」。显式给了 -xxx 参数时以参数为准(不能被环境变量盖掉)。
func serveArgs(getenv func(string) string) []string {
	root := strings.TrimSpace(getenv("OPENBOX_ROOT"))
	if root == "" {
		root = "/opt/open-box"
	}
	host := strings.TrimSpace(getenv("HOST"))
	port := strings.TrimSpace(getenv("PORT"))
	listen := ""
	switch {
	case port == "":
		// 没给端口:交给本程序自己的默认值(OPENBOX_LISTEN 或 0.0.0.0:2026)
	case strings.Contains(port, ":"):
		// PORT 本身就是完整地址(如 0.0.0.0:2026),原样用
		listen = port
	case strings.HasPrefix(host, "["):
		// 已经是方括号包起来的 IPv6 字面量,如 [::1]
		listen = host + ":" + port
	default:
		h := host
		switch h {
		case "::", "[::]", "*":
			// 上游用 :: 表示「双栈」。本程序里空 host(即 ":port")会让 Go 同时听 v4 与 v6,
			// 而写成 "[::]:port" 在部分环境下只开 v6。用空 host 更接近上游意图。
			h = ""
		case "0.0.0.0":
			h = "0.0.0.0"
		}
		listen = h + ":" + port
	}
	out := []string{}
	if listen != "" {
		out = append(out, "-listen", listen)
	}
	// 用 path.Join 而不是 filepath.Join:root 是目标机上的 Unix 绝对路径(/opt/open-box),
	// filepath.Join 在 Windows 上会拼成 \opt\open-box\etc,交叉编译时把错误路径写进服务配置。
	out = append(out,
		"-config-dir", path.Join(root, "etc"),
		"-data-dir", path.Join(root, "data"),
		"-web-dir", path.Join(root, "panel", "dist"),
		"-geo-dir", path.Join(root, "panel", "server", "resources", "geodata"),
		"-sing-box", path.Join(root, "bin", "sing-box"),
		"-mihomo", path.Join(root, "bin", "mihomo"),
		"-core", path.Join(root, "bin", "openbox-core"),
		"-core-service", system.DefaultCoreService,
		"-panel-service", system.DefaultPanelService,
		"-install-root", root,
	)
	return out
}

// runAPIKeyDisableAll 是 `openbox-panel api-key disable-all` 的实现:停用库里全部 API Key。
// 成功时 stdout 输出 disabled=N signaled=0(退出码 0),失败原因写 stderr(退出码 1)。
func runAPIKeyDisableAll(args []string) int {
	// 上游 CLI 由 `open-box api-key disable-all` 调起,环境里只有 OPENBOX_ROOT(与 serve 一致);
	// 没显式给 -data-dir / OPENBOX_DATA_DIR 时按 <OPENBOX_ROOT>/data 找库。
	hasDataFlag := false
	for _, a := range args {
		if a == "-data-dir" || a == "--data-dir" || strings.HasPrefix(a, "-data-dir=") || strings.HasPrefix(a, "--data-dir=") {
			hasDataFlag = true
			break
		}
	}
	if !hasDataFlag && strings.TrimSpace(os.Getenv(system.EnvDataDir)) == "" {
		if root := strings.TrimSpace(os.Getenv("OPENBOX_ROOT")); root != "" {
			args = append(append([]string{}, args...), "-data-dir", filepath.Join(root, "data"))
		}
	}
	cfg, err := system.LoadConfig(args, os.Getenv, io.Discard)
	if err != nil {
		fmt.Fprintf(os.Stderr, "openbox-panel api-key disable-all: %v\n", err)
		return 1
	}
	disabled, err := apikeys.DisableAllInDataDir(cfg.DataDir)
	if err != nil {
		fmt.Fprintf(os.Stderr, "openbox-panel api-key disable-all: %v\n", err)
		return 1
	}
	fmt.Printf("disabled=%d signaled=%d\n", disabled, apikeys.NotifyRunningPanel())
	return 0
}

// vtermSweepTimeout 是启动时清虚拟终端残留的时限(单条 ip 命令另有 10 秒超时)。
const vtermSweepTimeout = 30 * time.Second

// sweepVTerm 在面板启动时(服务开始接请求之前)按固定名字清掉上次留下的虚拟终端:
// 命名空间 openbox-probe、veth obprobe0、取址回调脚本 /tmp/openbox-probe-dhcp.sh。
// 虚拟终端没有落盘记账(与上游 526 一致),只看名字;清不掉只记日志,不挡启动。
func sweepVTerm(vterm *system.VTermNet, log *slog.Logger) {
	ctx, cancel := context.WithTimeout(context.Background(), vtermSweepTimeout)
	defer cancel()
	did, err := vterm.Sweep(ctx)
	switch {
	case err != nil:
		log.Warn("清理上次遗留的虚拟终端失败", "err", err)
	case did:
		log.Info("已清理上次遗留的虚拟终端")
	}
}

// deployHolder 让「服务接口的启动/重启走部署」这件事能跨过声明顺序:
// serviceapi 在 deploySvc 之前就注册了(它还要用 dnsSync 等更早的东西),这里先用占位,
// 等 deploySvc 建好后再 Set 进去。未 Set 时 Run 返回一个明确的错误,不会静默退回旧行为。
type deployHolder struct {
	mu sync.Mutex
	s  interface {
		Run(context.Context) singbox.DeployResult
	}
}

func (h *deployHolder) Set(s interface {
	Run(context.Context) singbox.DeployResult
}) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.s = s
}

func (h *deployHolder) Run(ctx context.Context) singbox.DeployResult {
	h.mu.Lock()
	s := h.s
	h.mu.Unlock()
	if s == nil {
		return singbox.DeployResult{Stage: singbox.StageError, BadTags: []string{},
			Message: "部署服务还没就绪(内部初始化未完成),这次没有改动内核"}
	}
	return s.Run(ctx)
}

// newApp 组装存储、各接口分组和中间件。返回的 background 在进程启动后调用(传入随退出信号结束的 ctx),
// 启动后台任务(每日流量的采样、启动时清 DNS 接管的遗留)并返回等它们收尾的函数。
func newApp(cfg system.Config, log *slog.Logger) (*server.Server, func(ctx context.Context) (wait func()), error) {
	// 这台设备上装的是哪一版:优先读安装根的 meta.json,读不到才用编译时注入的版本(见 installedVersion)。
	// 面板顶栏、后端设置的标识行、组件更新页、检查更新都用这一个来源,不能各读各的。
	appVersion, appBuiltAt := installedVersion(cfg.InstallRoot)
	// 随包规则库(526 布局:panel/server/resources/geodata/{geodata.tar.gz,manifest.json})加运行期缓存
	// <data>/geo-cache。缺了 / 坏了只记一条日志,面板照常起(和以前没有规则库目录时一样)。
	geoStore, geoErr := geodata.OpenStore(cfg.GeoDir, filepath.Join(cfg.DataDir, "geo-cache"))
	if geoErr != nil {
		log.Warn("随包规则库不可用", "dir", cfg.GeoDir, "err", geoErr)
		geoStore = nil
	}
	// 当前内核与按内核选控制接口的读取器:连接快照 / 代理列表 / 清 DNS 缓存 / 内核日志都经它,
	// 不再写死读 sing-box 的 config.json(mihomo 下那份是过期的)
	kernelOf := func() (string, error) { return system.ReadRouterKernel(cfg.RouterKernelFile()) }
	kctl := kernelctl.Ctl{ConfigDir: cfg.ConfigDir, Kernel: kernelOf}
	// 库放在 data/(openbox.sqlite),与上游同一位置:官方面板把这台机器的订阅、
	// 节点、档案都存在这里,main 从 data/state/*.json 读不到它们(真机:面板一片空白)。
	store.EnablePersistentDB()
	st, err := store.Open(cfg.DataDir)
	if err != nil {
		return nil, nil, err
	}
	defer st.Close()
	// 老版本把业务数据放在 data/state/*.json。现在全走这个库,启动时把还能读的
	// 老文件搬进去并删掉,免得「改了没生效」或备份时出现两份真相。
	// 库里已有对应的 key(官方版写过的)一律不覆盖。
	if res, err := st.MigrateLegacyState(); err != nil {
		log.Warn("清理旧版 state/*.json 时有问题", "adopted", res.Adopted, "removed", res.Removed, "err", err)
	} else if res.Removed > 0 {
		log.Info("旧版 state/*.json 已收尾", "adopted", res.Adopted, "removed", res.Removed)
	}
	// 全新安装(库里一条 config/* 都没有)时写入随包的面板设置快照与默认背景图,对齐上游
	// v0.1.509:新装机器打开面板就是那套主题 / 圆角 16 / 透明度 75 / 模糊 7 / 默认背景图。
	// 已经在用的安装一律不动(用户改过的值不会被默认值盖掉),判据与上游一致。
	if n, err := panelseed.Seed(st); err != nil {
		log.Warn("写入默认面板设置失败", "err", err)
	} else if n > 0 {
		log.Info("全新安装:已写入默认面板设置", "rows", n)
	}
	// 在这次补充播种逻辑之前装的机器:补一次随包默认背景(只补 background 相关,用户调过的
	// 透明度 / 模糊不动),让升级上来的面板也和上游 509 一样有那张背景。只做一次,标记在库里。
	if fixed, err := panelseed.Repair(st); err != nil {
		log.Warn("补默认面板背景失败", "err", err)
	} else if fixed {
		log.Info("已补上随包默认面板背景(此前没有播种逻辑的老安装)")
	}
	if err := panelseed.EnsureBackgroundFiles(cfg.DataDir); err != nil {
		log.Warn("写入默认背景图目录失败", "err", err)
	}
	authMgr, err := auth.NewManager(st)
	if err != nil {
		return nil, nil, err
	}
	if !authMgr.PasswordSet() {
		log.Warn("尚未设置访问密码:任何能访问本端口的人都可以设置,请尽快在面板里设置")
	}

	apiKeySvc := apikeys.New(st, cfg.DataDir)
	apiKeySvc.PasswordSet = authMgr.PasswordSet
	apiKeySvc.PasswordEnabled = authMgr.AccessPasswordEnabled
	apikeys.InstallRevokeSignal(apiKeySvc)

	srv := server.New(server.Options{
		Logger:     log,
		Version:    appVersion,
		Middleware: []server.Middleware{apikeys.Require(apiKeySvc), authapi.Require(authMgr)},
	})
	authapi.Register(srv.Mux(), authapi.Deps{Auth: authMgr, Log: log, DisableAPIKeys: func() (int, int, error) {
		disabled, revoked, err := apiKeySvc.DisableAll()
		if err == nil && disabled > 0 {
			apiKeySvc.RecordAudit(apikeys.AuditEntry{Event: "key_disable_all", Method: "POST", Path: "/api/auth/change-password",
				Status: 200, Detail: fmt.Sprintf("disabled=%d revokedStreams=%d", disabled, revoked)})
		}
		return disabled, revoked, err
	}})
	apikeys.Register(srv.Mux(), apiKeySvc)
	apikeys.RegisterOpen(srv.Mux(), apikeys.OpenDeps{
		Version: appVersion,
		RouterKernel: func() string {
			if k, err := kernelOf(); err == nil && k == system.KernelMihomo {
				return "mihomo"
			}
			return "sing-box"
		},
	})
	storageapi.Register(srv.Mux(), storageapi.Deps{Store: st})
	// 图标库(igoutu / iconify 搜索、下载到本地、本地图标增删查):对齐上游 v0.1.509
	iconsapi.Register(srv.Mux(), iconsapi.Deps{Store: st, Log: log})

	// core 随面板进程内链接(core/engine,对齐 526 的单进程形态):配置生成、指纹、DNS 计划都在本进程里算,
	// 不再起 openbox-core 子进程。全进程共用一个客户端,保留纯方法结果缓存(状态轮询的待重启判断、
	// 部署前后的 DNS 计划、翻面闸会反复问同样的 routingFingerprint / normalizeRouting / builtinTags / forwardPlan)。
	coreClient := core.New(cfg.Core, core.WithMemo(), core.WithInProcess(coreengine.Invoke))
	// 核心不可用时档案接口照常工作,只是旧版分流迁移和默认节点组不可用
	var coreAPI profile.Core
	var groupsCore nodegroups.Core
	if coreClient != nil {
		coreAPI = profile.CoreAdapter{C: coreClient}
		groupsCore = nodegroups.CoreAdapter{C: coreClient}
	}
	profileSvc := profile.New(st, coreAPI, log)
	subsSvc := subs.New(st, nil)
	groupsSvc := nodegroups.New(st, groupsCore, subsSvc, nodegroups.ChainsFromProfile(profileSvc))
	groupsSvc.SetNameInfo(nodegroups.NameInfoFromProfile(profileSvc))
	profileSvc.SetNameGuard(func(ctx context.Context, next map[string]any) error {
		nodes, err := subsSvc.PoolNodes(ctx)
		if err != nil {
			return nil
		}
		groups, _ := groupsSvc.Groups(ctx)
		tags := make([]string, 0, len(nodes))
		for _, n := range nodes {
			tags = append(tags, n.Tag)
		}
		return nameguard.Check(next, tags, groups)
	})
	profileSvc.SetReservedNames(func(ctx context.Context) ([]string, error) {
		groups, err := groupsSvc.GroupsForReserve(ctx)
		if err != nil {
			return nil, err
		}
		names := make([]string, 0, len(groups)+1)
		names = append(names, "dnsmasq")
		for _, it := range groups {
			if m, ok := it.(map[string]any); ok {
				if name, _ := m["name"].(string); strings.TrimSpace(name) != "" {
					names = append(names, strings.TrimSpace(name))
				}
			}
		}
		return names, nil
	})
	subShareSvc := &subshare.Service{
		Store: st,
		SubscriptionIDs: func(ctx context.Context) ([]string, error) {
			recs, err := subsSvc.List(ctx)
			if err != nil {
				return nil, err
			}
			ids := make([]string, 0, len(recs))
			for _, r := range recs {
				ids = append(ids, r.ID)
			}
			return ids, nil
		},
	}
	// 备份:导出(档案 + 节点组,可选订阅和节点,外加面板设置和背景图)和导入;两者共用一个服务(导入同一时刻只做一次)
	backupSvc := &backup.Service{
		Profiles: profileSvc, Groups: groupsSvc, Subs: subsSvc, Shares: subShareSvc, Panel: storageapi.Panel{Store: st}, Store: st, Version: appVersion,
	}
	backupapi.Register(srv.Mux(), backupapi.Deps{Exporter: backupSvc, Importer: backupSvc})
	var genCore singbox.Caller
	if coreClient != nil {
		genCore = coreClient
	}
	if coreClient != nil && cfg.SingBox != "" {
		subsSvc.SetVetter(func(ctx context.Context, nodes []subpkg.Node) ([]subs.NodeRejection, string, error) {
			// 511:只让内核校验它认识的协议类型;不认识的(如 snell)原样保留。
			known := make([]subpkg.Node, 0, len(nodes))
			for _, n := range nodes {
				if subpkg.SupportedBySingBox(n.Type) {
					known = append(known, n)
				}
			}
			nodes = known
			if len(nodes) == 0 {
				return nil, "", nil
			}
			var out struct {
				Outbounds []map[string]any `json:"outbounds"`
				Endpoints []map[string]any `json:"endpoints"`
				Rejected  []struct {
					Tag   string `json:"tag"`
					Error string `json:"error"`
				} `json:"rejected"`
			}
			if err := coreClient.CallInto(ctx, "emitOutbounds", []any{nodes}, &out); err != nil {
				return nil, "", err
			}
			nodeTypes := make(map[string]string, len(nodes))
			for _, n := range nodes {
				nodeTypes[n.Tag] = n.Type
			}
			rej := make([]subs.NodeRejection, 0, len(out.Rejected))
			addRej := func(tag, msg string) {
				// 511:anytls 节点即使 tls 未开启也通过订阅校验(内核校验的 TLS required 不剔除)。
				if nodeTypes[tag] == "anytls" && strings.Contains(msg, "TLS required") {
					return
				}
				rej = append(rej, subs.NodeRejection{Tag: tag, Error: msg})
			}
			for _, r := range out.Rejected {
				addRej(r.Tag, r.Error)
			}
			ob := make([]any, 0, len(out.Outbounds))
			for _, m := range out.Outbounds {
				ob = append(ob, m)
			}
			ep := make([]any, 0, len(out.Endpoints))
			for _, m := range out.Endpoints {
				ep = append(ep, m)
			}
			cfgMap := map[string]any{"outbounds": ob, "endpoints": ep}
			kr, unlocated := singbox.KernelRejectedNodes(ctx, cfg.SingBox, cfg.ConfigDir, cfgMap)
			for _, r := range kr {
				addRej(r.Tag, r.Error)
			}
			return rej, unlocated, nil
		})
	}
	var resolveDirectCIDRs func(context.Context, []any, []any) []string
	// 目标分流解锁账本(v0.1.514):启动时从 app_storage(openbox/unlock-schedule-state)恢复。
	unlockLedger := nodeunlock.NewLedger(st)
	unlockW := &unlockWiring{ledger: unlockLedger, subs: subsSvc, profiles: profileSvc}
	gen := singbox.NewGenerator(genCore, st, profileSvc, groupsSvc, subsSvc,
		singbox.System{
			Resolvers: func() []string { return system.ReadWANDNS(system.WANResolverFiles) },
			ResolveDirectCIDRs: func(ctx context.Context, nodes, subs []any) []string {
				if resolveDirectCIDRs == nil {
					return nil
				}
				return resolveDirectCIDRs(ctx, nodes, subs)
			},
			LocalSubnets: system.LocalSubnets,
			LANIfaces:    func() ([]string, error) { return system.LANDeviceNames(), nil },
			// 内核的直连应答开关(init 脚本 OPENBOX_DIRECT_ANSWER_FLAG):存在时内核会往 direct_answered4/6 写地址,
			// 入口 nft 才需要给这些地址写规则。
			DirectAnswerFlag: func() bool {
				_, err := os.Stat(filepath.Join(cfg.DataDir, "flip", "direct-answer.on"))
				return err == nil
			},
			EntryNft:      mihomo.BuildEntryNftFromProfile,
			ResolveBypass: (singbox.Files{SingBox: cfg.SingBox, Geo: geoStore}).ResolveBypass,
			RoutingFingerprint: func(ctx context.Context, routing any) (string, error) {
				if genCore == nil {
					return "", nil
				}
				var out string
				if err := genCore.CallInto(ctx, "routingFingerprint", []any{routing}, &out); err != nil {
					return "", err
				}
				return out, nil
			},
		},
		singbox.Options{
			RulesetDir: filepath.Join(cfg.DataDir, "rulesets"),
			CacheFile:  filepath.Join(cfg.DataDir, "cache.db"),
			CertPath:   filepath.Join(cfg.ConfigDir, "certs", "server.crt"),
			KeyPath:    filepath.Join(cfg.ConfigDir, "certs", "server.key"),
		})
	unlockTokensFn := unlockW.tokens
	if deployUnlockSnapshotMode {
		unlockTokensFn = cachedUnlockTokens(unlockW.tokens)
	}
	gen.WithUnlockTokens(unlockTokensFn)
	configpreviewapi.Register(srv.Mux(), configpreviewapi.Deps{Gen: gen})
	// 「上次成功部署用的输入指纹」:部署成功时记,服务状态的 pendingRestart 用它判断配置改了、内核还没用上
	applied := &singbox.Applied{Store: st, Source: gen, SingBoxActive: func() bool {
		k, err := kernelOf()
		return err != nil || k != system.KernelMihomo
	}}
	// 启动时对一次基线:官方面板(或手动)部署过而自研后端没记过指纹时,接管现状当基线,
	// 免得一启动就报一堆「有改动要重启内核」(真机现象见 pending.go 的 AdoptBaseline 注释)。
	// 按当前内核选已部署的配置文件;读不到就不猜,保持原行为。
	go func() {
		file := cfg.KernelConfigFile()
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		if adopted, err := applied.AdoptBaseline(ctx, file); err != nil {
			log.Warn("启动时对齐「已应用」基线失败,「待重启」可能多报", "error", err)
		} else if adopted {
			log.Info("已把当前已部署的配置记为「已应用」基线(之前是别的实现部署的)", "file", file)
		}
	}()

	// 服务控制:只通过系统自带的服务管理器(OpenWrt init.d / systemd)操作内核
	initKind := system.DetectInitHere()
	// OpenWrt 下没有 systemd 的 ActiveEnterTimestampMonotonic:按当前内核进程在 /proc 里的 starttime
	// 算运行时长,侧边栏「运行时长」才有值。CoreComm 读当前内核名(sing-box / mihomo)当进程名。
	svcCtl := &system.Services{Kind: initKind, Run: system.ExecRunner, RunLog: system.ExecRunnerCap(1 << 20), ProcUptime: system.ReadProcUptime,
		CoreComm: func() string { k, _ := kernelOf(); return k }}
	// service/status 整体响应缓存(对齐 526 的 5s 缓存):store 写入(档案/节点/订阅/部署记录等)后失效;
	// 服务动作与内核切换另在各自入口显式失效。
	serviceStatusCache := serviceapi.NewStatusCache()
	st.AddOnChange(func(string) { serviceStatusCache.Invalidate() })
	// 冲突名单与判定和上游 system/conflicts.mjs 同一份:六个代理插件的 init 脚本 + 运行目录。
	// 自己的内核服务不在名单里,不用排除。
	conflictDetector := &system.ConflictDetector{
		Svc:    svcCtl,
		Exists: func(p string) bool { _, err := os.Stat(p); return err == nil },
	}
	// DNS 接管(档案 dns.mode = dnsmasq):停 / 重启 / 替换内核之前先撤销,内核起来后按 dns.mode 对齐,进程启动时清遗留。
	// 状态文件放在状态目录;dnsmasq 的配置目录只从它自己的主配置里读,读不到就不动(见 system/dnstakeover.go)
	// 接管时顺带让 dnsmasq 把查询日志写进 cfg.DNSQueryLog(默认在内存盘;-dns-query-log off 不写),DNS 过滤页的「查询记录」读它;
	// 用户自己已经设了日志去向、或加了日志 dnsmasq 起不来时不加(见 system/dnstakeover.go),原因由 dns-filter 状态的 queryLog 告诉前端
	takeover := &system.DNSTakeover{StateFile: "dns-takeover", Store: st, Exec: svcCtl.Run, Kind: initKind,
		DataDir: cfg.DataDir, QueryLog: cfg.DNSQueryLog,
		// 上游 queryLogWanted(profile):只有 DNS 过滤开着才让 dnsmasq 记查询日志(462 明文 ko)。
		QueryLogWanted: func() bool {
			p, perr := profileSvc.Get(context.Background())
			if perr != nil {
				return false
			}
			return dnsfilter.FromProfile(p).Enabled
		}}
	dnsSync := &dnssync.Coordinator{
		Taker: takeover,
		Mode:  dnssync.ModeFromProfile(profileSvc.Get),
		Log:   log,
		// 接管里的 dnsmasq restart 只等 procd 受理;等 127.0.0.1:53 能应答再让切换响应返回,
		// 否则用户切完立刻点「刷新订阅」会报无法解析域名(511 上不会)。
		Ready: func(ctx context.Context) error {
			return system.WaitLocalDNSReady(ctx, "127.0.0.1:53", 5*time.Second)
		},
	}
	initdDNS := &system.InitdDNSState{ConfigDir: cfg.ConfigDir, DataDir: cfg.DataDir}
	if initKind == system.InitOpenWrt {
		// OpenWrt 的内核服务脚本按这几个文件接管 / 还原 dnsmasq 的 uci 上游,见 system/initdstate.go
		dnsSync.Prepare = initdDNS.Prepare
	}
	// 部署元数据里记下这次实际执行的 DNS 转发判定(上游 dnsForwardMeta → config.meta.json 的 firstLayer)。
	// 不分平台:服务脚本只有 OpenWrt 读它,但 terminal-test / penetration / 诊断包都要读,Debian 上也得有。
	dnsSync.Record = initdDNS.RecordForward
	// 翻面之后要不要重算转发名单,只能算到计划阶段(规则集要到部署时才展开),所以基准是元数据里
	// 计划阶段的那一份(firstLayer.dnsForwardPlanned),不是展开 / 应用后的实际形态。
	dnsSync.Recorded = func() (string, bool) {
		m, ok := system.ReadForwardMeta(cfg.ConfigDir)
		return m.Planned, ok
	}
	dnsmasqModeNow := func(ctx context.Context) bool {
		if initKind != system.InitOpenWrt {
			return false
		}
		p, err := profileSvc.Get(ctx)
		if err != nil {
			return false
		}
		dns, _ := p["dns"].(map[string]any)
		m, _ := dns["mode"].(string)
		return m == "dnsmasq"
	}
	// 热切换/翻面用的 DNS 快照:除了接管文件/uci,连 config.meta.json 一起恢复,
	// 避免 DNS 已回滚但元数据里的 dnsForward/firstLayer 还停在新形态。
	snapshotDNSWithMeta := func(ctx context.Context) (func(context.Context) error, error) {
		restoreDNS, err := dnsSync.Snapshot(ctx)
		if err != nil {
			return nil, err
		}
		metaSnap := store.CaptureFile(filepath.Join(cfg.ConfigDir, "config.meta.json"))
		return func(rctx context.Context) error {
			var problems []string
			if err := restoreDNS(rctx); err != nil {
				problems = append(problems, err.Error())
			}
			if err := metaSnap.Restore(); err != nil {
				problems = append(problems, err.Error())
			}
			if len(problems) > 0 {
				return fmt.Errorf("%s", strings.Join(problems, "; "))
			}
			return nil
		}, nil
	}
	// 热切换/翻面在线换入口旁路:写 nft 表(OpenWrt 上)并原子落盘,失败由调用方用旧正文回滚。
	applyEntryHook := func(path string) func(context.Context, string) error {
		return func(ctx context.Context, entry string) error {
			var runner system.Runner
			if initKind == system.InitOpenWrt {
				runner = svcCtl.Run
			}
			return system.ApplyEntryBypassWithText(ctx, runner, cfg.ConfigDir, path, entry, system.EntryBypassText(path), dnsmasqModeNow(ctx))
		}
	}
	// 启动 / 重启要走真正的部署(生成配置并应用),deploySvc 在下面才建好,先用 holder 占位
	coreDeploy := &deployHolder{}
	// 在线换出站(不重启内核):档案 / 节点 / 节点组 / 订阅一改就在后台重算一份配置,只有出站 / endpoint
	// 变了才换(见 backend/internal/hotapply;口径对齐上游 v0.1.462 的 api/hot-apply.mjs)。
	// 只有出站能这样换,DNS / 分流 / 入站 / 系统设置仍然由「待重启」提示,用户自己挑时间重启。
	hotDeploying := func() bool { return false }
	// 节点测速、DNS 上游测试与订阅代理出口共用的临时目录:临时配置放在数据目录下的 tmp(0700),用完即删
	probeDir := filepath.Join(cfg.DataDir, "tmp")
	if err := os.MkdirAll(probeDir, 0o700); err != nil {
		log.Warn("创建测速临时目录失败,节点测速、DNS 上游测试不可用", "dir", probeDir, "error", err)
	}
	hotSvc := &hotapply.Service{
		Kernel: kernelOf,
		Running: func(ctx context.Context) (bool, error) {
			st, err := svcCtl.Status(ctx, cfg.CoreService)
			if err != nil {
				return false, err
			}
			return st.Running, nil
		},
		Deploying: func() bool { return hotDeploying() },
		SignBox: &hotapply.SingBoxSwap{
			ConfigFile: filepath.Join(cfg.ConfigDir, "config.json"),
			Build: func(ctx context.Context) (*singbox.Built, error) {
				built, err := gen.Build(ctx)
				if err != nil || built == nil || built.Config == nil {
					return built, err
				}
				// 与正式部署同一份后处理:按目标分流修正 dns-proxy 的 detour,热更新比较的 fresh
				// 才和已部署 config.json 一致(否则永远误判 dns 基础段变化,规则无法热换代)。
				sets := (&dnsdecide.FileSets{SingBox: cfg.SingBox, TmpDir: probeDir}).Bind(dnsdecide.SetDefsFromConfig(built.Config))
				for _, w := range singbox.FixProxyDetour(ctx, built.Config, sets) {
					log.Warn(w)
				}
				return built, nil
			},
			Check: func(ctx context.Context, data []byte) error {
				return singbox.Check(ctx, cfg.SingBox, cfg.ConfigDir, data)
			},
			WriteConfig: func(data []byte) error {
				return store.WriteFileAtomic(filepath.Join(cfg.ConfigDir, "config.json"), data, 0o600)
			},
			WriteNodeDirect: func(ctx context.Context, c map[string]any, direct any) ([]string, error) {
				return (singbox.Files{SingBox: cfg.SingBox, Geo: geoStore}).WriteNodeDirectSets(ctx, c, direct)
			},
			Controller: func() (string, string, error) {
				return singbox.ControllerFromFile(filepath.Join(cfg.ConfigDir, "config.json"))
			},
			EntryFile:  cfg.EntryBypassFile(),
			ApplyEntry: applyEntryHook(cfg.EntryBypassFile()),
			DNSForward: func(ctx context.Context) error {
				_, err := dnsSync.Reflow(ctx)
				return err
			},
			SnapshotDNS: func(ctx context.Context) (func(context.Context) error, error) {
				return snapshotDNSWithMeta(ctx)
			},
		},
		Track: applied,
		Log:   log,
		Store: st,
	}
	// 服务状态与订阅保存的返回都用这一份:在线更新排着 / 正在跑的一两秒里先把 nodes 按住,
	// 别让右上角闪一下「要重启内核」(上游 createRestartPending 的 hotApplier.busy())。
	pendingWatch := hotapply.PendingWatch{Base: applied, Busy: hotSvc.Busy}
	// 511:基础设施类改动(dns.mode / DNS 基础设置 / TUN、监听或系统入口)不做在线热更新,
	// 回 ok:false + reason + message(如「DNS 接管方式变化需要重新部署」),等用户重新部署。
	infraGate := func(ctx context.Context) (string, string) {
		p, err := pendingWatch.Pending(ctx)
		if err != nil || !p.Pending {
			return "", ""
		}
		return singbox.InfraChange(p.Details)
	}
	hotSvc.Infra = infraGate
	// 511 只有 dns.mode 接管方式变化压过坏链 generate 失败;其余基础设施类排在 generate 之后。
	hotSvc.InfraEarly = func(ctx context.Context) (string, string) {
		p, err := pendingWatch.Pending(ctx)
		if err != nil || !p.Pending {
			return "", ""
		}
		return singbox.InfraChangeEarly(p.Details)
	}
	serviceapi.Register(srv.Mux(), serviceapi.Deps{
		Services:    svcCtl,
		Conflicts:   conflictDetector,
		Pending:     pendingWatch,
		DNS:         dnsSync,
		Deploy:      coreDeploy,
		StatusCache: serviceStatusCache,
		Kind:        initKind,
		CoreService: cfg.CoreService, PanelName: cfg.PanelService, SingBox: cfg.SingBox,
		Mihomo: cfg.Mihomo, KernelFile: cfg.RouterKernelFile(),
		// 容器自检:只在 Docker 里跑时返回,不在容器里返回 nil(状态里就不出现 container)
		Container: func(ctx context.Context) *system.ContainerCheck {
			return system.ProbeContainer(ctx, system.ExecRunnerCap(64), firstLANIP(), "")
		},
	})
	// 订阅保存 / 刷新后的 applied:与服务状态的 pendingRestart 同一个判断(内核在跑才算,判断不了当作没有)
	pendingRestart := func(ctx context.Context) (bool, []string) {
		if initKind == system.InitNone {
			return false, nil
		}
		if core, err := svcCtl.Status(ctx, cfg.CoreService); err != nil || !core.Running {
			return false, nil
		}
		if p, err := pendingWatch.Pending(ctx); err == nil && p.Pending {
			return true, p.Reasons
		}
		return false, nil
	}
	// 订阅接口要知道「内核在不在跑、有没有已部署的配置」:直连开关这类改动只落在档案里时,
	// applied 给 skipped(not-running / not-deployed),面板据此说「已保存」而不是「已生效」——
	// 上游 v0.1.509 的 applied.skipped。
	subsRuntime := func(ctx context.Context) (bool, bool) {
		if initKind == system.InitNone {
			return false, false
		}
		core, err := svcCtl.Status(ctx, cfg.CoreService)
		running := err == nil && core.Running
		_, statErr := os.Stat(cfg.KernelConfigFile())
		return running, statErr == nil
	}
	// 档案 PUT 的 applied 要带 pendingRestart.details(511):与 pendingRestart 同一判断,只是不丢明细。
	pendingRestartDetails := func(ctx context.Context) (bool, []string, []string) {
		if initKind == system.InitNone {
			return false, nil, nil
		}
		if core, err := svcCtl.Status(ctx, cfg.CoreService); err != nil || !core.Running {
			return false, nil, nil
		}
		if p, err := pendingWatch.Pending(ctx); err == nil && p.Pending {
			return true, p.Reasons, p.Details
		}
		return false, nil, nil
	}
	var autoRestartReset func()
	// 511:档案 PUT 非空且触及会影响配置的键时,保存后带 applied(基础设施类回 ok:false + reason + message)。
	profileapi.Register(srv.Mux(), profileapi.Deps{
		Profile: profileSvc,
		OnAutoRestartPlanChanged: func(context.Context) {
			if autoRestartReset != nil {
				autoRestartReset()
			}
		},
		Apply: func(ctx context.Context) profileapi.ApplyResult {
			r := hotSvc.RunNow(ctx)
			return profileapi.ApplyResult{OK: r.OK, Changed: r.Changed, Skipped: r.Skipped, Message: r.Message, Reason: r.Reason, ChainInvalid: r.ChainInvalid}
		},
		Pending: pendingRestartDetails,
		// 511:基础设施类待重启时坏链 generate 失败排在 dns.mode 之后、其余基础设施类之前。
		ChainInvalid: func(ctx context.Context) bool {
			if k, err := kernelOf(); err != nil || k != system.KernelMihomo {
				return false
			}
			return hotSvc.Mihomo.ChainInvalid(ctx)
		},
	})
	// 列表接口要算「本订阅有多少节点还没进内核」:直接从**已部署的配置文件**解析出站 tag。
	// 不用 KernelProxies(那个要问正在运行的内核的 Clash API,内核没在跑就读不到,而
	// 「节点没同步进内核」恰恰就是内核没跟上配置的场景)。
	var deployedNodesMu sync.Mutex
	var deployedNodesCache struct {
		kernel  string
		file    string
		modTime int64
		size    int64
		names   map[string]struct{}
	}
	deployedNodes := func(ctx context.Context) (map[string]struct{}, error) {
		k, err := system.ReadRouterKernel(cfg.RouterKernelFile())
		if err != nil {
			return nil, err
		}
		// mihomo 是 YAML,结构不同;这里只处理 sing-box 的 JSON 形态,mihomo 下返回空集
		// 让调用方按「算不出」处理(不误报),等 mihomo 的 tag 提取单独做。
		if k == system.KernelMihomo {
			return nil, errors.New("mihomo 配置暂不支持节点名提取")
		}
		file := cfg.KernelConfigFile()
		fi, err := os.Stat(file)
		if err != nil {
			return nil, err
		}
		deployedNodesMu.Lock()
		if deployedNodesCache.kernel == k && deployedNodesCache.file == file &&
			deployedNodesCache.modTime == fi.ModTime().UnixNano() && deployedNodesCache.size == fi.Size() {
			names := deployedNodesCache.names
			deployedNodesMu.Unlock()
			return names, nil
		}
		deployedNodesMu.Unlock()
		b, err := os.ReadFile(file)
		if err != nil {
			return nil, err
		}
		out := map[string]struct{}{}
		var doc struct {
			Outbounds []struct {
				Tag string `json:"tag"`
			} `json:"outbounds"`
		}
		if err := json.Unmarshal(b, &doc); err != nil {
			return nil, err
		}
		for _, o := range doc.Outbounds {
			if o.Tag != "" {
				out[o.Tag] = struct{}{}
			}
		}
		deployedNodesMu.Lock()
		deployedNodesCache = struct {
			kernel  string
			file    string
			modTime int64
			size    int64
			names   map[string]struct{}
		}{kernel: k, file: file, modTime: fi.ModTime().UnixNano(), size: fi.Size(), names: out}
		deployedNodesMu.Unlock()
		return out, nil
	}
	subsapi.Register(srv.Mux(), subsapi.Deps{
		Subs: subsSvc, Pending: pendingRestart, PendingDetails: pendingRestartDetails, Runtime: subsRuntime,
		// 462 applyIfChanged → applyNow:订阅动作改到节点池时,返回前同步做一轮在线换出站(不重启内核)。
		Apply: func(ctx context.Context) subsapi.ApplyResult {
			r := hotSvc.RunNow(ctx)
			return subsapi.ApplyResult{OK: r.OK, Changed: r.Changed, Skipped: r.Skipped, Message: r.Message, Reason: r.Reason}
		},
		DeployedNodes:  deployedNodes,
		Audit:          func(e apikeys.AuditEntry) { apiKeySvc.RecordAudit(e) },
		SecretsEnabled: authMgr.AccessPasswordEnabled,
	})

	groupsapi.Register(srv.Mux(), groupsapi.Deps{
		Groups: groupsSvc,
		Bandwidth: func(ctx context.Context) any {
			p, err := profileSvc.Get(ctx)
			if err != nil {
				return nil
			}
			return p["bandwidth"]
		},
		// 462 groups PUT:存完节点组同步做一轮在线换出站,响应带 applied(以及 dangling/renamed)。
		Apply: func(ctx context.Context) groupsapi.ApplyResult {
			r := hotSvc.RunNow(ctx)
			return groupsapi.ApplyResult{OK: r.OK, Changed: r.Changed, Skipped: r.Skipped, Message: r.Message, Reason: r.Reason, ChainInvalid: r.ChainInvalid}
		},
		Pending: pendingRestartDetails,
	})

	probeRunner := &probe.Runner{Bin: cfg.SingBox, Dir: probeDir}
	// sing-box 临时代理/探测用的当前配置:sing-box 在跑读已部署 config.json;mihomo 下优先按当前档案生成。
	singBoxConfigForProbe := func(ctx context.Context) (map[string]any, error) {
		if k, err := kernelOf(); err == nil && k == system.KernelMihomo {
			if built, berr := gen.Build(ctx); berr == nil && built != nil && len(built.Config) > 0 {
				return built.Config, nil
			}
		}
		if raw, err := os.ReadFile(filepath.Join(cfg.ConfigDir, "config.json")); err == nil {
			var m map[string]any
			if json.Unmarshal(raw, &m) == nil && len(m) > 0 {
				return m, nil
			}
		}
		built, err := gen.Build(ctx)
		if err != nil {
			return nil, err
		}
		return built.Config, nil
	}
	proxyURLResolver := controllerproxy.KernelResolver(cfg.ConfigDir, kernelOf)
	proxySvc := outboundproxy.New(outboundproxy.Deps{
		Controller: func() (string, string, error) {
			t, err := proxyURLResolver()
			return t.Addr, t.Secret, err
		},
		SingBox: cfg.SingBox, TmpDir: probeDir, SingBoxConfig: singBoxConfigForProbe,
	})
	subsSvc.SetProxySupport(subs.ProxySupport{
		Validate: func(ctx context.Context, name string) error {
			payload, err := groupsSvc.Get(ctx)
			if err != nil {
				return fmt.Errorf("读取代理出口列表失败: %w", err)
			}
			name = strings.TrimSpace(name)
			for _, g := range payload.AvailableGroups {
				if g == name {
					return nil
				}
			}
			for _, n := range payload.AvailableNodes {
				if n.Name == name {
					return nil
				}
			}
			return fmt.Errorf("代理出口「%s」不存在或已停用", name)
		},
		Resolve: func(ctx context.Context, name string) (*url.URL, func(), error) {
			return proxySvc.Resolve(ctx, name)
		},
	})
	// 解锁检测服务与调度器(v0.1.514):手动解锁(node-info)与定时复测共用同一份账本。
	// v0.1.522:与手动/后台带宽测速共用同一个出口协调器。
	egressTracker := egresscoord.NewTracker()
	var bandwidthSvc *bandwidth.Service
	unlockSvc := &nodeunlock.Service{
		ProbesJobs:  nodeunlock.ProbesJobsVia(gen, probeRunner, 8*time.Second),
		Ledger:      unlockLedger,
		Fingerprint: unlockW.fingerprintByTag,
		Tracker:     egressTracker,
	}
	unlockLedger.SetLegacyNodeResults(unlockSvc.ExportCache())
	var unlockSched *nodeunlock.Scheduler
	unlockSched = nodeunlock.NewScheduler(nodeunlock.SchedulerOptions{
		Ledger:  unlockLedger,
		Service: unlockSvc,
		Catalog: unlockW.catalog,
		Profile: profileSvc.Get,
		Groups:  groupsSvc.Groups,
		Tracker: egressTracker,
		ForegroundPending: func() bool {
			return bandwidthSvc != nil && bandwidthSvc.HasPendingManual()
		},
		OnHotApply: func(ctx context.Context, policies []nodeunlock.UnlockPolicy) error {
			r := hotSvc.RunNow(ctx)
			if r.OK || r.Skipped != "" {
				return nil
			}
			if r.Message != "" {
				return fmt.Errorf("%s", r.Message)
			}
			return fmt.Errorf("解锁策略热应用失败")
		},
	})
	unlockSvc.OnRecorded = func(tag string) { unlockSched.OnNodeRecovered(tag) }
	unlockscheduleapi.Register(srv.Mux(), unlockscheduleapi.Deps{Scheduler: unlockSched})
	// 随包规则库(只读):按分类名查条目时交给 sing-box 解码;临时文件放在上面建好的 tmp 里。
	// 出口 IP 的国家判定(egresscountry)也用这一份,所以先建好
	geoLib := geodata.NewStore(geoStore, cfg.SingBox, probeDir)

	// 档案里的 DNS 地区;读不到按 cn(与前端一致)
	dnsRegion := func(ctx context.Context) string {
		p, err := profileSvc.Get(ctx)
		if err != nil {
			return "cn"
		}
		if d, ok := p["dns"].(map[string]any); ok {
			if r, _ := d["region"].(string); r != "" {
				return r
			}
		}
		return "cn"
	}
	wanDNS := func() []string { return system.ReadWANDNS(system.WANResolverFiles) }

	// 出口 IP 与所在国家:和上游 v0.1.509 的 system/router-region.mjs 一个口径。
	//   - 出口 IP 只问两家国内 DDNS 的回显(ip.3322.net、ddns.oray.com/checkip),并且让临时 sing-box
	//     打上内核自身流量的标记从直连侧去取。内核开着 tun / auto_redirect 时路由器自己发的连接也会被抓去
	//     按分流规则走,api.ip.sb、ipwho.is、ipify 这类「IP 检测」站正好落进代理规则,回的是节点的 IP
	//     ——中国大陆的路由器因此被判成境外(实测:真实出口 39.190.55.110,问 api.ip.sb 回 209.141.37.44 美国)。
	//   - 国家不看任何外部接口,按随包 geoip 规则库查(见 internal/egresscountry)。
	// 直连侧问哪台 DNS:档案里直连那台(不是「上游 DNS」记号就照用),否则用系统上游 DNS,
	// 都没有时由 Fetcher 兜底(223.5.5.5,和随包默认的直连上游一致)
	directDNS := func() []string {
		if p, err := profileSvc.Get(context.Background()); err == nil {
			if d, ok := p["dns"].(map[string]any); ok {
				if s, _ := d["direct"].(string); s != "" && s != profile.WAN {
					return []string{s}
				}
			}
		}
		return wanDNS()
	}
	// 先查哪些国家:地区分流里出现的那些(上游 detectEgressCountry 的 first)
	shareCountries := func(ctx context.Context) []string {
		groups := clientapp.DefaultShareRegions()
		if p, err := profileSvc.Get(ctx); err == nil {
			if arr, ok := p["shareRegions"].([]any); ok && len(arr) > 0 {
				if raw, err := json.Marshal(arr); err == nil {
					var custom []clientapp.Group
					if json.Unmarshal(raw, &custom) == nil && len(custom) > 0 {
						groups = custom
					}
				}
			}
		}
		out := make([]string, 0, 8)
		for _, g := range groups {
			out = append(out, g.Regions...)
		}
		return out
	}
	egressDetector := &egresscountry.Detector{
		Fetcher:   &egresscountry.Fetcher{Bin: cfg.SingBox, Dir: probeDir, DNS: directDNS},
		Countries: &egresscountry.Countries{Store: geoStore, Lib: geoLib},
		First:     shareCountries,
	}

	// DNS 重写服务(127.0.0.1:7854):flush 时要能同步让它丢掉规则缓存(上游 v0.1.521)。
	kernelDNS := &net.Resolver{PreferGo: true, Dial: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "udp", system.DefaultKernelDNSAddr)
	}}
	dnsRewriteSrv := &dnsrewrite.Server{
		Log: log,
		Rules: func(ctx context.Context) ([]dnsrewrite.Rule, error) {
			p, err := profileSvc.Get(ctx)
			if err != nil {
				return nil, err
			}
			return dnsrewrite.RulesFromProfile(p), nil
		},
		Resolve: func(ctx context.Context, host string, ipv6 bool) ([]netip.Addr, error) {
			network := "ip4"
			if ipv6 {
				network = "ip6"
			}
			return kernelDNS.LookupNetIP(ctx, network, host)
		},
	}
	var refreshNodeDirectForFlush func(context.Context) bool
	// 清 DNS 缓存顺序对齐上游 v0.1.521:节点直连 IP → 内核 → 7854 重写 → dnsmasq → systemd-resolved。
	dnsFlushLayers := dnscache.Layers{
		NodeDirect: func(ctx context.Context) bool {
			if refreshNodeDirectForFlush != nil {
				return refreshNodeDirectForFlush(ctx)
			}
			return false
		},
		Kernel: func(ctx context.Context) error {
			return kctl.FlushDNS(ctx)
		},
		Rewrite: func(context.Context) bool {
			dnsRewriteSrv.Invalidate()
			return true
		},
		Dnsmasq:  func(context.Context) bool { return system.FlushDnsmasq("/proc", system.SignalHUP) },
		Resolved: func(ctx context.Context) bool { return system.FlushResolved(ctx, system.ExecRunner) },
		Log:      log,
	}
	// 526 的 FlushFullDNSCache:只清内核、7854 重写、dnsmasq/resolved,不刷新节点直连 IP。
	// 路由页的规则推算/真实访问/模拟终端只用这一层;dnsFlushLayers 里的 NodeDirect 会做整份
	// gen.Build(解析所有节点地址),每次点击都多算一遍配置,明显拖慢响应并抬高 CPU。
	probeDNSFlush := dnscache.Layers{
		Kernel:   dnsFlushLayers.Kernel,
		Rewrite:  dnsFlushLayers.Rewrite,
		Dnsmasq:  dnsFlushLayers.Dnsmasq,
		Resolved: dnsFlushLayers.Resolved,
		Log:      log,
	}
	// 现算「此刻分流设置」的指纹(core 的 routingFingerprint,与上游 system/deploy.mjs 第 329 行同一个调用):
	// 部署成功时记进 config.meta.json 的 routingHash,翻面之前拿两者比——不一致说明分流改过而内核还在跑
	// 旧配置,按新设置算开关会写错文件(上游 api/deploy-runner.mjs 的 applyHotFlip 第 262 行那道闸)。
	// 两次都用同一个调用、不带 geoTags(上游 deploy.mjs / deploy-runner.mjs 也都不带),口径一致才比得动。
	var routingHashNow func(ctx context.Context) (string, error)
	if genCore != nil {
		routingHashNow = func(ctx context.Context) (string, error) {
			prof, err := profileSvc.Get(ctx)
			if err != nil {
				return "", err
			}
			var out string
			if err := genCore.CallInto(ctx, "routingFingerprint", []any{prof["routing"]}, &out); err != nil {
				return "", err
			}
			return out, nil
		}
	}
	// 热切换开关跟随器:内核的节点选择变了(代理页、故障转移),DNS 方向的开关文件同步翻面。
	flipSync := &singbox.FlipSyncer{
		Selections: func(ctx context.Context) (map[string]any, error) {
			return singbox.KernelSelections(ctx, filepath.Join(cfg.ConfigDir, "config.json"))
		},
		Build: gen.Build,
		Config: func() (map[string]any, error) {
			return routetest.ReadConfig(filepath.Join(cfg.ConfigDir, "config.json"))
		},
		Files: singbox.Files{SingBox: cfg.SingBox, Geo: geoStore},
		Active: func() bool {
			k, err := kernelOf()
			return err == nil && (k == "" || k == "sing-box")
		},
		AfterChange: func(ctx context.Context) { dnsFlushLayers.Flush(ctx) },
		// 指纹闸:分流改过而内核还没重新部署时一个开关文件都不写。
		RoutingHash:  routingHashNow,
		DeployedHash: func() (string, bool) { return system.ReadRoutingHash(cfg.ConfigDir) },
		// 回退:上游由调用方决定(经面板切换的走老路径重新部署)。自研后端没有「分流改过就自动重新部署」
		// 的机制——改了只在服务状态里报「待重启」,由用户自己点部署——所以这里不自创新的部署流程,
		// 只跳过写入并打日志(见 E:\Projects\ob-bench\decisions.md)。
		OnStale: nil,
		// dnsmasq 模式:走代理的域名名单跟着翻面变(上游 applyHotFlip 里 applyDnsForwardNow 那一步)。
		DNSForward: func(ctx context.Context) error {
			_, err := dnsSync.Reflow(ctx)
			return err
		},
		EntryFile:  cfg.EntryBypassFile(),
		EntryApply: applyEntryHook(cfg.EntryBypassFile()),
		SnapshotDNS: func(ctx context.Context) (func(context.Context) error, error) {
			return snapshotDNSWithMeta(ctx)
		},
		Log: log,
	}
	// 在线热更新换完出站之后,选择可能随着新配置变了(或默认选择变了),让开关文件立刻跟一轮。
	hotSvc.OnApplied = func(context.Context, hotapply.Result) { flipSync.Trigger() }

	// 上游测试:写临时配置跑 `sing-box tools fetch`,按 462/511 的 fetch 失败文案与耗时返回;
	// 代理侧的目标分流与节点出站在下面 penetration / generator 建好后接到同一个 Tester 上。
	dnsTester := &dnstest.Tester{
		WAN:     wanDNS,
		Region:  dnsRegion,
		Profile: profileSvc.Get,
		Bin:     cfg.SingBox,
		Dir:     probeDir,
	}
	// 上游 DNS(只读):从 netifd / systemd-resolved 记录的文件里读,不碰任何系统设置
	dnsapi.Register(srv.Mux(), dnsapi.Deps{
		WAN:      wanDNS,
		Region:   dnsRegion,
		Detector: egressDetector,
		Test:     dnsTester.Test,
		// 清 DNS 缓存:内核(读正式配置里的控制接口)、dnsmasq(给进程发 SIGHUP)、systemd-resolved
		Flush: dnsFlushLayers.Flush,
	})

	// 节点 / 组的延迟历史:测速接口(已保存节点)和 latency-history* 共用这一份
	nodeHistory := &latencyhistory.Service{
		Store: st,
		Kernel: func(ctx context.Context) ([]singbox.KernelProxy, error) {
			return kctl.Proxies(ctx)
		},
	}
	// 511 的组样本带该自动组的测速 url / 期望状态;从当前内核配置读一次组定义,本次 Sync 内复用。
	nodeHistory.GroupTestDefaults = func() map[string][2]string {
		kernel, _ := kernelOf()
		groups, err := latencyprobe.ReadGroups(cfg.KernelConfigFile(), kernel)
		if err != nil {
			return nil
		}
		out := make(map[string][2]string, len(groups))
		for _, g := range groups {
			out[g.Tag] = [2]string{g.URL, g.Expected}
		}
		return out
	}
	// 511 的节点样本带当前全局测速地址 / 期望状态(自动组在组回调里按组覆盖);一次 Sync 只读一次档案。
	nodeHistory.NodeTestDefaults = func() (string, string) {
		p, err := profileSvc.Get(context.Background())
		if err != nil {
			return profile.DefaultTestURL, ""
		}
		u, _ := p["testUrl"].(string)
		if strings.TrimSpace(u) == "" {
			u = profile.DefaultTestURL
		}
		exp, _ := p["testExpectedStatus"].(string)
		return strings.TrimSpace(u), strings.TrimSpace(exp)
	}
	bandwidthSvc = &bandwidth.Service{
		Store:       st,
		Tracker:     egressTracker,
		Fingerprint: unlockW.fingerprintByTag,
		Profile:     func(ctx context.Context) (map[string]any, error) { return profileSvc.Get(ctx) },
		Nodes: func(ctx context.Context) ([]bandwidth.NodeRef, error) {
			_, cat, err := subsSvc.Catalog(ctx)
			if err != nil {
				return nil, err
			}
			out := make([]bandwidth.NodeRef, 0, len(cat))
			for _, c := range cat {
				out = append(out, bandwidth.NodeRef{Name: c.Node.Tag, SubscriptionID: c.SubscriptionID, Enabled: c.BandwidthCheck})
			}
			return out, nil
		},
		Subscriptions: func(ctx context.Context) ([]bandwidth.SubscriptionRef, error) {
			recs, _, err := subsSvc.Catalog(ctx)
			if err != nil {
				return nil, err
			}
			out := make([]bandwidth.SubscriptionRef, 0, len(recs))
			for _, rec := range recs {
				out = append(out, bandwidth.SubscriptionRef{ID: rec.ID, Enabled: rec.Enabled})
			}
			return out, nil
		},
		Measure: bandwidth.NewProbeMeasurer(
			bandwidth.MaterialFunc(func(ctx context.Context, tags []string) (*probe.Material, error) {
				built, err := gen.Build(ctx)
				if err != nil {
					return nil, err
				}
				return probe.Subset(built.Config, tags), nil
			}),
			probeRunner,
			func(ctx context.Context) string {
				// 上游 v0.1.493:带宽测速的下载地址由档案 bandwidth.endpoint 决定
				// (cloudflare / apple / cachefly / custom),不再借用延迟测速的 testUrl。
				if p, err := profileSvc.Get(ctx); err == nil {
					if raw, ok := p["bandwidth"]; ok {
						if st, nerr := bandwidth.NormalizeSettings(raw); nerr == nil {
							if u := st.TestEndpointURL(); u != "" {
								return u
							}
						}
					}
				}
				return ""
			},
		),
	}
	bandwidthapi.Register(srv.Mux(), bandwidthapi.Deps{Service: bandwidthSvc})

	// 节点质量(概览页「节点质量」卡):延迟 / 带宽样本由两个服务的观察钩子送进来,
	// 使用时长与业务流量由 nqSvc.Run 每 10 秒读一次内核连接攒
	nqSvc := &nodequality.Service{
		Store: st,
		// 所有订阅(含停用的,节点只有启用的订阅才有);停用的订阅在响应里 enabled=false、节点 inactive
		Catalog: func(ctx context.Context) ([]nodequality.Subscription, error) {
			recs, cat, err := subsSvc.Catalog(ctx)
			if err != nil {
				return nil, err
			}
			byID := map[string]*nodequality.Subscription{}
			out := make([]nodequality.Subscription, 0, len(recs))
			for _, r := range recs {
				mode := "subscription"
				switch {
				case len(r.Account) > 0:
					mode = "login"
				case r.URL == "" && len(r.URLs) == 0:
					mode = "node"
				}
				out = append(out, nodequality.Subscription{ID: r.ID, Name: r.Name, Mode: mode, Enabled: r.Enabled, BandwidthCheck: r.BandwidthCheck})
			}
			for i := range out {
				byID[out[i].ID] = &out[i]
			}
			for _, c := range cat {
				if sb := byID[c.SubscriptionID]; sb != nil {
					sb.Nodes = append(sb.Nodes, nodequality.NodeInfo{Tag: c.Node.Tag, Region: strings.ToUpper(c.Node.RegionCode), Protocol: c.Node.Type})
				}
			}
			return out, nil
		},
		Conns: func(ctx context.Context) (singbox.KernelSnapshot, error) {
			return kctl.Connections(ctx)
		},
		// 测速周期:下载样本超过两个周期就不参与当前评分
		Period: func(ctx context.Context) time.Duration {
			p, err := profileSvc.Get(ctx)
			if err != nil {
				return 0
			}
			set, err := bandwidth.NormalizeSettings(p["bandwidth"])
			if err != nil {
				return 0
			}
			return time.Duration(set.IntervalHours) * time.Hour
		},
		// 评分权重:取档案 nodeScoreWeights,没设置或不合法就用默认 40 / 30 / 30
		Weights: func(ctx context.Context) (scoreweights.Weights, bool) {
			p, err := profileSvc.Get(ctx)
			if err != nil {
				return scoreweights.Weights{}, false
			}
			w, err := scoreweights.Normalize(p["nodeScoreWeights"])
			return w, err == nil
		},
		// 下载测速历史查询时直接从带宽服务读,不另存
		Bandwidth: func(tag string) []nodequality.BWSample {
			list := bandwidthSvc.Samples(tag)
			out := make([]nodequality.BWSample, 0, len(list))
			for _, x := range list {
				out = append(out, nodequality.BWSample{At: x.At, Mbps: x.Mbps, Failed: x.Failed, LowerBound: x.LowerBound})
			}
			return out
		},
		// 节点图表里并入延迟历史(只要节点自己的样本,不含节点组选中某个节点的记录)
		History: func(ctx context.Context, tag string) []nodequality.HistSample {
			h, _, err := nodeHistory.Get(ctx)
			if err != nil {
				return nil
			}
			var out []nodequality.HistSample
			for _, x := range h[tag] {
				if x.Node != "" {
					continue
				}
				if t, err := time.Parse(time.RFC3339Nano, x.Time); err == nil {
					out = append(out, nodequality.HistSample{At: t.UnixMilli(), Delay: x.Delay})
				}
			}
			return out
		},
	}
	nodeHistory.Observe = nqSvc.ObserveLatency
	nodequalityapi.Register(srv.Mux(), nodequalityapi.Deps{Service: nqSvc})
	// v0.1.522:节点/订阅/档案(评分权重、测速周期等)变化后清空订阅评分复用缓存，
	// 对齐上游 526 Store.OnChange 对 nodes/subscriptions/profile 的 clearCurveCache。
	st.AddOnChange(func(name string) {
		switch name {
		case "nodes", "subscriptions", "profile":
			nqSvc.ClearCurveCache()
		}
	})

	// 自动组后台延迟探测:对齐 462/511 的 latency-scheduler + probeCoordinator。
	// 定时按 urltest / url-test 组的 interval 探测到期节点,结果写延迟历史并联动节点质量;
	// 同一「节点+地址+可接受状态码」在所有自动组间共享最短 interval 与最近结果。
	latencyTimeout := func() time.Duration {
		if raw, ok, err := st.SettingRaw("config/speedtest-timeout"); err == nil && ok {
			if n, err := strconv.Atoi(strings.TrimSpace(raw)); err == nil && n >= 1000 && n <= 60000 {
				return time.Duration(n) * time.Millisecond
			}
		}
		return 5 * time.Second
	}
	latencyScheduler := latencyprobe.New(latencyprobe.Options{
		ConfigFile: func() string { return cfg.KernelConfigFile() },
		Kernel:     kernelOf,
		Proxies:    kctl.Proxies,
		History:    nodeHistory,
		Timeout:    latencyTimeout,
		Log:        func(msg string) { log.Info(msg) },
		Probe: func(ctx context.Context, req latencyprobe.ProbeRequest) (latencyprobe.Outcome, error) {
			addr, secret, err := kctl.Target()
			if err != nil {
				return latencyprobe.Outcome{}, err
			}
			out, err := singbox.KernelDelayAt(ctx, addr, secret, req.Member, singbox.DelayOptions{
				URL: req.URL, Timeout: latencyTimeout(), Priority: "background",
				Interval: req.Interval, Expected: req.Expected,
			})
			if err != nil {
				return latencyprobe.Outcome{}, err
			}
			res := latencyprobe.Outcome{At: out.CompletedAt, Reason: out.ErrorText}
			switch {
			case out.Passed():
				res.OK = true
				res.Delay = int(out.Delay / time.Millisecond)
			case out.Failed():
				res.OK = false
			default:
				res.Unknown = true
			}
			return res, nil
		},
	})

	latencyapi.Register(srv.Mux(), latencyapi.Deps{Gen: gen, Subs: subsSvc, Profiles: profileSvc, Runner: probeRunner, History: nodeHistory,
		Kernel: controllerproxy.KernelResolver(cfg.ConfigDir,
			func() (string, error) { return system.ReadRouterKernel(cfg.RouterKernelFile()) })})
	// 节点信息:类型 / 协议层 / 服务器 / 链式上游 / 入口地址解析 / 入口国家 / 出口归属和风控值
	entryDetector := &regiondetect.Detector{} // 只用它的按 IP 查国家,不占用其它两处的「判断中」状态
	nodeinfoapi.Register(srv.Mux(), nodeinfoapi.Deps{Service: &nodeinfo.Service{
		Pool:     subsSvc.PoolNodes,
		Profile:  profileSvc.Get,
		Country:  entryDetector.LookupCountry,
		IsPublic: regiondetect.Public,
	}, Exit: &nodeexit.Service{Probe: nodeexit.ProbeVia(gen, probeRunner, 8*time.Second)},
		Unlock:  unlockSvc,
		Sharing: &nodesharing.Service{IsPublic: regiondetect.Public}})

	// 规则集链接服务共用一份(含 60 秒内存缓存):规则集预览和「域名穿透」都会拉同一批链接
	// mihomo 的 .mrs 推算也复用同一份解码器(规则路由 / DNS 判定共用)。
	ruleSetDecoder := rulelist.ExecDecoder(cfg.SingBox, cfg.Mihomo, probeDir)
	mrsDecoder := mihomo.RulesetDecoder(func(ctx context.Context, format string, body []byte) ([]byte, error) {
		if format != "mrs" {
			return nil, fmt.Errorf("不支持的规则集格式 %q", format)
		}
		return ruleSetDecoder(ctx, rulelist.BinaryMRS, body)
	})
	lists := rulelist.NewService(nil).WithDecoder(ruleSetDecoder)
	// 规则集链接「立即更新」:只对一个链接重拉重编 .srs(目录与配置生成用的规则集目录一致),不重启、不部署
	refresher := &singbox.Refresher{
		Lists: singbox.ListFiles{SingBox: cfg.SingBox, Dir: filepath.Join(cfg.DataDir, "rulesets")},
		Fetch: lists, URLs: gen,
	}
	rulesetsapi.Register(srv.Mux(), rulesetsapi.Deps{Lists: lists, Geo: geoLib, Refresh: refresher})

	// 双内核切换(第 4、5 步):预检 + 目标内核配置的生成与自检。生成层与切换共用同一套依赖。
	var mihomoCall mihomo.Call
	if coreClient != nil {
		mihomoCall = func(ctx context.Context, method string, args ...any) (json.RawMessage, error) {
			return coreClient.Call(ctx, method, args)
		}
	}
	var mihomoCompiler *mihomo.Compiler
	if mihomoCall != nil {
		mihomoCompiler = mihomo.NewCompiler(mihomoCall)
	}
	// 面板里各节点组的选中项:切换成功时存快照;用户在面板切 selector 先记待生效选择,
	// 下一次热更新 / 部署成功时在事务里合并提交。装配时先问正在运行的内核,读不到再用有效选择(快照 + 待生效)。
	selectionsStore := mihomo.SelectionsStore{Store: st}
	builtinTagsNow := func(ctx context.Context) mihomo.BuiltinNames {
		builtin := mihomo.BuiltinNames{}
		if mihomoCompiler != nil {
			if groups, err := groupsSvc.Groups(ctx); err == nil {
				if b, err := mihomoCompiler.BuiltinTags(ctx, groups); err == nil {
					builtin = b
				}
			}
		}
		return builtin
	}
	overlayPending := func(live map[string]string) map[string]string {
		out := make(map[string]string, len(live))
		for k, v := range live {
			out[k] = v
		}
		for k, v := range selectionsStore.GetPending() {
			if name, ok := v.(string); ok && k != "" && name != "" {
				out[k] = name
			}
		}
		return out
	}
	// 热更新 / 部署 / 切换成功后的统一提交入口:快照与待生效选择在一个事务里合并,
	// 并发写入不被旧结果覆盖;再把选择写回档案的「选择即默认」。
	snapshotSelections := func() (map[string]any, map[string]any, error) {
		return selectionsStore.SnapshotForHotApply()
	}
	commitSelections := func(ctx context.Context, base, applied map[string]any) error {
		base = withoutInternalSelections(base)
		applied = withoutInternalSelections(applied)
		res, err := selectionsStore.CommitHotApply(mihomo.HotApplyCommit{Base: base, Applied: applied})
		if err != nil {
			return err
		}
		// 写回默认出口要用事务提交后的最终有效选择(待生效覆盖快照),不能拿可能已被并发
		// 切选择淘汰的旧 applied 回写——否则旧热更新完成时会把档案默认出口改回旧值。
		final := withoutInternalSelections(mihomo.MergeSelections(res.Snapshot, res.Pending))
		toPersist := map[string]any{}
		for k := range applied {
			if v, ok := final[k].(string); ok && v != "" {
				toPersist[k] = v
			}
		}
		if len(toPersist) > 0 {
			builtin := builtinTagsNow(ctx)
			if _, err := profileSvc.PersistSelectionDefaults(ctx, toPersist, builtin.Direct, builtin.Block); err != nil {
				log.Warn("把选择写回档案默认出口失败", "error", err)
			}
		}
		// 部署 / 热更新提交完选择后,内核此刻的选择可能已经变了:让 DNS 翻面开关立刻对一次。
		flipSync.Trigger()
		return nil
	}
	// 装配 sing-box 配置时带上内核此刻的节点选择(DNS 解析方向和热切换开关要和连接方向一致)。
	// 内核没在跑(刚升级 / 部署一开始就停着)时退回保存的选择快照,并把 mihomo 时代的内置名
	// (DIRECT / REJECT)换成当前配置里的内置组名(直连 / 拒绝)。以前这里直接返回空,快照里的
	// Microsoft:"DIRECT" 会按档案默认(proxy)算成「走代理」——geosite-microsoft 含域名关键词,
	// 整台机器的 dnsmasq 转发就被降成全量转发(真机 2026-12-11 复现,.7 的 462 同口径:live 否则快照)。
	gen.WithSelections(func(ctx context.Context) map[string]any {
		builtin := builtinTagsNow(ctx)
		pending := selectionsStore.GetPending()
		if k, err := kernelOf(); err == nil && (k == "" || k == "sing-box") {
			if sel, err := singbox.KernelSelections(ctx, filepath.Join(cfg.ConfigDir, "config.json")); err == nil && len(sel) > 0 {
				return withoutInternalSelections(mihomo.SelectionsAnyToTags(mihomo.MergeSelections(sel, pending), builtin))
			}
		}
		return withoutInternalSelections(mihomo.SelectionsAnyToTags(mihomo.MergeSelections(selectionsStore.Get(), pending), builtin))
	})
	selectionResolver := controllerproxy.KernelResolver(cfg.ConfigDir, kernelOf)
	migrateSelectionsFor := func(kind string) func(ctx context.Context, config map[string]any, base, applied map[string]any) (map[string]any, error) {
		return func(ctx context.Context, config map[string]any, base, applied map[string]any) (map[string]any, error) {
			snap, pend, err := selectionsStore.SnapshotForHotApply()
			if err != nil {
				return nil, err
			}
			// 实时 / 本次生成的实际选择(applied)优先于旧快照,待生效选择(pend)优先级最高:
			// 这样故障转移或外部控制器刚切换的选择不会在部署迁移时被旧快照改回去。
			desired := withoutInternalSelections(mihomo.MergeSelections(snap, applied, pend))
			builtin := builtinTagsNow(ctx)
			var groups map[string][]string
			if kind == "mihomo" {
				// mihomo 配置里的内置成员名是 DIRECT / REJECT;把档案里的内置组名 / 占位符
				// 统一换成 mihomo 侧写法后再按成员表迁移。
				for k, v := range desired {
					name, _ := v.(string)
					switch name {
					case builtin.Direct, "直连", "direct", "DIRECT":
						desired[k] = "DIRECT"
					case builtin.Block, "拒绝", "block", "REJECT":
						desired[k] = "REJECT"
					}
				}
				groups = selectors.ParseMihomo(config)
			} else {
				desired = mihomo.SelectionsAnyToTags(desired, builtin)
				groups = selectors.ParseSingBox(config)
			}
			if len(groups) == 0 {
				return map[string]any{}, nil
			}
			target, err := selectionResolver()
			if err != nil {
				return nil, err
			}
			doer := hotapply.DoHTTP(target.Addr, target.Secret)
			migrated, merr := selectors.Migrate(ctx, groups, desired, func(ctx context.Context, method, path string, body []byte) (int, []byte, error) {
				return doer(ctx, method, path, body, target.Secret)
			})
			return withoutInternalSelections(migrated), merr
		}
	}
	if hotSvc.SignBox != nil {
		hotSvc.SignBox.SnapshotSelections = snapshotSelections
		hotSvc.SignBox.CommitSelections = commitSelections
		hotSvc.SignBox.MigrateSelections = migrateSelectionsFor("sing-box")
	}

	// DNS 转发计划(上游 system/deploy.mjs 的 applyDnsForwardNow):计划(core 的 forwardPlan)→ 展开
	// (把走代理的规则集解码成域名,展不开就降成 all)→ 交给 DNSTakeover 应用。
	//
	// 这一步以前完全没有:dns.mode=dnsmasq 时我们把**全部**查询都转给内核,上游只把走代理的那几个域名
	// 转过去、其余交回路由器原来的上游——于是局域网每条查询都进内核,直连域名也走内核的直连解析器。
	// 两条内核共用同一份:名单只取决于「站点集此刻走不走代理」,与内核怎么实现 DNS 无关。
	//
	// 成员表按上游的口径从**已部署 / 刚生成的那份配置**里取(兜底 selector 的成员就是那一份),不另算一遍;
	// 读不到就不猜——协调器会退回全量转发(今天的行为),不会让局域网失去 DNS。
	rulesDirForPlan := filepath.Join(cfg.DataDir, "rulesets")
	dnsForwardExpander := &dnsplan.Expander{
		SingBox:     cfg.SingBox,
		DataDir:     cfg.DataDir,
		RuleSetPath: mihomo.RuleSetPathFunc(geoStore, rulesDirForPlan),
		Decompile:   dnsplan.SingBoxDecompiler(cfg.SingBox),
	}
	// 展开结果按「计划 + 规则集文件状态」记一份:部署里 BeforeRestart 与 AfterKernelStart 各算一次
	// DNS 计划,输入没变就不再重复起 `sing-box rule-set decompile`。
	expandMemoised := &expandMemo{inner: dnsForwardExpander}
	// deployedPolicyMembers 取兜底 selector 的成员:sing-box 读 config.json 的 outbounds,mihomo 读
	// mihomo.yaml 的 proxy-groups(上游 system/deploy.mjs:fallbackSelector.outbounds)。
	deployedPolicyMembers := func(fallback string) ([]string, error) {
		if fallback == "" {
			return nil, errors.New("档案里没有兜底站点集")
		}
		var list []any
		if k, err := kernelOf(); err == nil && k == system.KernelMihomo {
			raw, rerr := os.ReadFile(cfg.MihomoConfigFile())
			if rerr != nil {
				return nil, fmt.Errorf("读不到已部署的 mihomo 配置: %w", rerr)
			}
			doc, perr := mihomo.ParseYAML(raw)
			if perr != nil {
				return nil, fmt.Errorf("解析已部署的 mihomo 配置失败: %w", perr)
			}
			groups, _ := doc["proxy-groups"].([]any)
			for _, e := range groups {
				m, _ := e.(map[string]any)
				if m == nil {
					continue
				}
				if name, _ := m["name"].(string); name == fallback {
					list, _ = m["proxies"].([]any)
				}
			}
		} else {
			raw, rerr := os.ReadFile(filepath.Join(cfg.ConfigDir, "config.json"))
			if rerr != nil {
				return nil, fmt.Errorf("读不到已部署的 sing-box 配置: %w", rerr)
			}
			var doc struct {
				Outbounds []map[string]any `json:"outbounds"`
			}
			if jerr := json.Unmarshal(raw, &doc); jerr != nil {
				return nil, fmt.Errorf("解析已部署的 sing-box 配置失败: %w", jerr)
			}
			for _, o := range doc.Outbounds {
				if tag, _ := o["tag"].(string); tag == fallback {
					list, _ = o["outbounds"].([]any)
				}
			}
		}
		if list == nil {
			return nil, fmt.Errorf("已部署的配置里没有兜底「%s」的成员表", fallback)
		}
		out := make([]string, 0, len(list))
		for _, v := range list {
			if s, ok := v.(string); ok {
				out = append(out, s)
			}
		}
		return out, nil
	}
	if mihomoCall != nil {
		planCall := dnsplan.Call(mihomoCall)
		dnsSync.Plan = func(ctx context.Context) (dnssync.PlanResult, error) {
			prof, err := profileSvc.Get(ctx)
			if err != nil {
				return dnssync.PlanResult{}, err
			}
			out := dnssync.PlanResult{Input: system.TakeoverInput{QueryLog: cfg.DNSQueryLog != "" && dnsfilter.FromProfile(prof).Enabled}}
			// 兜底站点集的名字(上游 normalizeRouting(profile.routing).fallback.name)
			rawModel, err := planCall(ctx, "normalizeRouting", prof["routing"])
			if err != nil {
				return out, err
			}
			var rm struct {
				Fallback struct {
					Name string `json:"name"`
				} `json:"fallback"`
			}
			if err := json.Unmarshal(rawModel, &rm); err != nil {
				return out, fmt.Errorf("解析 normalizeRouting 的返回值失败: %w", err)
			}
			members, err := deployedPolicyMembers(rm.Fallback.Name)
			if err != nil {
				return out, err
			}
			groups, err := groupsSvc.Groups(ctx)
			if err != nil {
				return out, err
			}
			rawBuiltin, err := planCall(ctx, "builtinTags", groups)
			if err != nil {
				return out, err
			}
			// 此刻的选择:sing-box 问正在跑的内核,mihomo 用面板里存的那份(与两边装配配置时同源)。
			// 内核没在跑(部署一开始就停着 / 刚升级)时,按上游 io(live, snapshot) 退回保存的快照,
			// 并把 mihomo 时代的内置名(DIRECT / REJECT)翻成内置组名(上游 Pr)。
			// 以前这里退回的是空选择:某个站点集若档案默认走代理(如 Microsoft),会被算成走代理,
			// 它的规则集含域名关键词 → 整台机器的 dnsmasq 转发降成 all(真机 2026-12-11 复现,
			// .7 的 462 在同样情况下用快照,得到 domains)。
			var selections map[string]any
			pending := selectionsStore.GetPending()
			if k, kerr := kernelOf(); kerr == nil && k == system.KernelMihomo {
				selections = selectionsStore.Effective()
			} else if sel, serr := singbox.KernelSelections(ctx, filepath.Join(cfg.ConfigDir, "config.json")); serr == nil && len(sel) > 0 {
				selections = mihomo.MergeSelections(sel, pending)
			}
			if len(selections) == 0 {
				selections = selectionsStore.Effective()
			}
			var builtinNames mihomo.BuiltinNames
			if err := json.Unmarshal(rawBuiltin, &builtinNames); err != nil {
				return out, fmt.Errorf("解析 builtinTags 的返回值失败: %w", err)
			}
			selections = mihomo.SelectionsAnyToTags(selections, builtinNames)
			// DNS 重写:源域名在 dnsmasq 转发模式下也要进转发名单(不然在原上游就被正常解析了),
			// 同时给 dnsmasq 加 rebind 例外(固定地址 / CNAME 目标可能是内网地址)。
			rwRules := dnsrewrite.RulesFromProfile(prof)
			var rwDomains []string
			var rwSources []string
			seen := map[string]bool{}
			for _, r := range rwRules {
				base := strings.TrimPrefix(r.Source, "*.")
				safe, ok := system.DnsmasqSafeDomain(base)
				if !ok {
					continue
				}
				if !seen[safe] {
					seen[safe] = true
					rwDomains = append(rwDomains, safe)
				}
				rwSources = append(rwSources, r.Source)
			}
			plan, err := dnsplan.Forward(ctx, planCall, prof["routing"], members, json.RawMessage(rawBuiltin), selections, rwDomains)
			if err != nil {
				return out, err
			}
			plan = dnsplan.Filter(prof, plan)
			// 元数据要分开记「计划阶段」与「展开之后」两种形态(上游 dnsForwardMeta 的 dnsPlanned / dnsForward)
			out.Planned = plan
			expanded := expandMemoised.Expand(ctx, plan)
			out.Input.Forward = &expanded
			out.Input.RewriteSources = rwSources
			return out, nil
		}
	}
	// v0.1.499 持久化:节点组改名后,把选中项快照里的旧组名迁到新组名。
	// 不接这个的话,改名后用户之前选的节点会白丢(新组名按默认第一项走),快照里还留一条
	// 永远匹配不上的旧记录。以已有值为准,不覆盖用户在新名字下选过的。
	groupsSvc.SetOnRenamed(func(renamed []nodegroups.Renamed) {
		if len(renamed) == 0 {
			return
		}
		pairs := make([][2]string, 0, len(renamed))
		for _, r := range renamed {
			pairs = append(pairs, [2]string{r.From, r.To})
		}
		// 快照与待生效选择在同一个事务里迁移,避免并发热更新提交把旧组名写回来。
		if _, err := selectionsStore.RenameGroups(pairs); err != nil {
			log.Warn("组改名后同步选中项选择失败", "error", err)
		}
		// 462 api/groups.mjs:组名一改,站点集默认出口、终端分流按组名引用的地方一起迁移。
		ren := map[string]string{}
		for _, r := range renamed {
			ren[r.From] = r.To
		}
		if _, err := profileSvc.RenameGroupReferences(context.Background(), ren); err != nil {
			log.Warn("组改名后同步档案引用失败", "error", err)
		}
		if _, err := subsSvc.RenameOutboundReferences(context.Background(), ren); err != nil {
			log.Warn("组改名后同步订阅代理出口引用失败", "error", err)
		}
	})
	kg := kernelgen.New(kernelgen.Deps{
		Profiles: profileSvc, Groups: groupsSvc, Catalog: subsSvc, Lists: lists,
		Secret:   gen.ClashSecret,
		Compiler: mihomoCompiler,
		Platform: platformName(initKind), DataDir: cfg.DataDir, Geo: geoStore,
		RulesetDir: filepath.Join(cfg.DataDir, "rulesets"), SingBox: cfg.SingBox, Mihomo: cfg.Mihomo, ConfigDir: cfg.ConfigDir,
		SystemDNS:    func() []string { return system.ReadWANDNS(system.WANResolverFiles) },
		LANIfaces:    func() ([]string, error) { return system.LANDeviceNames(), nil },
		LocalSubnets: system.LocalSubnets,
		Selections: func(context.Context) map[string]any {
			return selectionsStore.Effective()
		},
		UnlockTokens: unlockTokensFn,
		LiveSelections: func(ctx context.Context) (map[string]string, error) {
			secret, err := gen.ClashSecret()
			if err != nil {
				return nil, err
			}
			now, err := mihomo.ControllerSelections(ctx, mihomo.MihomoControllerAddr, secret)
			if err != nil {
				return nil, err
			}
			return overlayPending(now), nil
		},
	})
	resolveDirectCIDRs = kg.ResolveDirectHostCIDRs
	dnsTransitionGuard := &system.DNSTransitionGuard{
		Exec:      svcCtl.Run,
		Profile:   profileSvc.Get,
		LANIfaces: func() ([]string, error) { return system.LANDeviceNames(), nil },
		Dir:       cfg.ConfigDir,
		Logf: func(format string, args ...any) {
			log.Warn(fmt.Sprintf(format, args...))
		},
	}
	kernelSwitch := kernelswitch.New(kernelswitch.Deps{
		KernelFile: cfg.RouterKernelFile(), SingBox: cfg.SingBox, Mihomo: cfg.Mihomo,
		InitdCore: initdPath(initKind, cfg.CoreService), DataDir: cfg.DataDir,
		Platform: platformName(initKind), Gen: kg, Sbx: gen,
		Conflicts: func(ctx context.Context) ([]string, error) {
			found, err := conflictDetector.Find(ctx)
			if err != nil {
				return nil, err
			}
			names := make([]string, 0, len(found))
			for _, c := range found {
				names = append(names, c.Label)
			}
			return names, nil
		},
		Compat: func(ctx context.Context) ([]string, error) { return kg.MihomoCompat(ctx) },
		DNSGuard: func(ctx context.Context) (bool, []string, error) {
			prof, err := profileSvc.Get(ctx)
			if err != nil {
				return false, nil, err
			}
			dns, _ := prof["dns"].(map[string]any)
			mode, _ := dns["mode"].(string)
			if mode == "dnsmasq" {
				// 511 实测:dnsmasq 接管模式下 dnsGuard 预检返回 notApplicable。
				return false, nil, nil
			}
			if mode != "" && mode != "hijack" {
				return false, nil, nil
			}
			if err := dnsTransitionGuard.Check(ctx); err != nil {
				return true, nil, err
			}
			return true, []string{"切换时先撤销 dnsmasq 接管,新内核起来后按 dns.mode 重新对齐"}, nil
		},
	})
	var switchMetaHook func(context.Context, string, *singbox.Built, *mihomo.BuildResult)
	switcher := kernelswitch.SwitchDeps{
		Engine: kernelSwitch, Gen: kg, Sbx: gen, SbxBin: cfg.SingBox, Profile: profileSvc.Get,
		OnSwitched: func(ctx context.Context, kernel string, sb *singbox.Built, mh *mihomo.BuildResult) {
			if switchMetaHook != nil {
				switchMetaHook(ctx, kernel, sb, mh)
			}
			// 切内核后新配置里已经带上当前的 __uf: 派生组,清除热应用待重试状态。
			unlockSched.ConfirmAppliedUnlockSnapshot()
		},
		Services: svcCtl, ServiceName: cfg.CoreService, DNS: dnsSync,
		KernelFile: cfg.RouterKernelFile(), SingBoxConfig: filepath.Join(cfg.ConfigDir, "config.json"),
		EntryBypass: cfg.EntryBypassFile(),
		MihomoPaths: mihomo.ArtifactPaths{
			Config: cfg.MihomoConfigFile(), Inputs: cfg.MihomoInputsFile(),
			EntryBypass: cfg.MihomoEntryBypassFile(), RouterKernel: cfg.RouterKernelFile(),
			DNSMasq: cfg.MihomoDnsmasqFile(),
		},
		Platform: platformName(initKind), Geo: geoStore,
		SnapshotSelections: snapshotSelections,
		CommitSelections:   commitSelections,
	}
	kernelapi.Register(srv.Mux(), kernelapi.Deps{
		Engine: kernelSwitch,
		Switch: func(ctx context.Context, kernel string) kernelswitch.Result {
			defer serviceStatusCache.Invalidate()
			var res kernelswitch.Result
			gerr := dnsTransitionGuard.Run(ctx, func(gctx context.Context) error {
				res = switcher.Switch(gctx, kernel)
				return nil
			})
			if gerr != nil {
				if res.Code == 0 && res.Stderr == "" {
					return kernelswitch.Result{Code: 1, Stderr: gerr.Error()}
				}
				if res.Stderr == "" {
					res.Stderr = gerr.Error()
				} else {
					res.Stderr = res.Stderr + "；" + gerr.Error()
				}
			}
			return res
		},
		Compatible: func(ctx context.Context) []string {
			problems, err := kg.MihomoCompat(ctx)
			if err != nil {
				return []string{err.Error()}
			}
			return problems
		},
	})

	// 域名穿透:站点集命中哪些域名 / IP。核心不可用时接口返回 503,其它接口不受影响
	var peCore policyentries.Core
	if coreClient != nil {
		peCore = policyentries.CoreAdapter{C: coreClient}
	}
	peSvc := policyentries.New(profileSvc, peCore, lists).WithGeo(geoLib)
	policiesapi.Register(srv.Mux(), policiesapi.Deps{Entries: peSvc})
	// 连接页「改分流」:按目标查命中的目标分流、在站点集里增删手写规则。增删后同步跑一轮在线热更新(511:响应带 changed),
	// 不自动重启内核;applied 用同一个待重启判断。
	targetroutingapi.Register(srv.Mux(), targetroutingapi.Deps{
		Service: targetrouting.New(peSvc, profileSvc), Pending: pendingRestart,
		Apply: func(ctx context.Context) targetroutingapi.ApplyResult {
			r := hotSvc.RunNow(ctx)
			return targetroutingapi.ApplyResult{OK: r.OK, Changed: r.Changed, Skipped: r.Skipped, Message: r.Message}
		},
	})
	// 连接页「改分流」目标连通性探测(POST /api/open/probe/url,526):
	// fast 用当前内核 Clash API 延迟接口;full 直连走本进程直连,代理出口走只含解析出叶子的临时 sing-box 代理。
	probeURLResolver := controllerproxy.KernelResolver(cfg.ConfigDir, kernelOf)
	probeurlapi.Register(srv.Mux(), probeurlapi.Deps{Service: urlprobe.New(urlprobe.Deps{
		Controller: func() (string, string, error) {
			t, err := probeURLResolver()
			return t.Addr, t.Secret, err
		},
		SingBox: cfg.SingBox, TmpDir: probeDir,
		SingBoxConfig: singBoxConfigForProbe,
	})})

	// DNS 域名过滤:设置读写、名单预览、下载名单并应用(应用 = 编规则集 + 走一次完整部署:校验 → 原子替换 → 重启 → 健康检查 → 失败回滚)。
	// 内核没在运行时只更新名单、不部署,不会为了应用名单把代理启动起来。
	rulesDir := filepath.Join(cfg.DataDir, "rulesets")
	fetchList := func(ctx context.Context, u string) ([]byte, error) {
		return rulelist.FetchForSys(ctx, nil, u, sysctx.Env{})
	}
	failoverPlanPath := filepath.Join(cfg.ConfigDir, failover.PlanFileName)
	// 故障转移检测管理器:按已部署的计划定时测各页签、确认后切换主备。对内核的动作经控制接口(内核没在运行就读不到,
	// 管理器据此不测不切、稍后重试);启动时先载入已存的计划,每次部署成功后换上新计划
	failoverMgr := failover.NewManager(failover.Options{
		Kernel: failover.ClashKernel{Control: func() (string, string, error) {
			t, err := selectionResolver()
			return t.Addr, t.Secret, err
		}},
		Store: st,
		Logf:  func(format string, args ...any) { log.Info(fmt.Sprintf(format, args...)) },
		IsMihomo: func() bool {
			k, err := kernelOf()
			return err == nil && k == system.KernelMihomo
		},
		PersistMihomo: func(ctx context.Context, group, target string) error {
			updates, err := mihomo.PersistFailoverSelection(cfg.MihomoConfigFile(), group, target)
			if err != nil {
				return err
			}
			return selectionsStore.MergeSnapshot(updates)
		},
		PersistSelection: func(ctx context.Context, group, target string) error {
			return selectionsStore.MergeSnapshot(map[string]any{group: target})
		},
		CloseFailedConnections: func(ctx context.Context, req failover.FailedConnectionsRequest) error {
			t, err := selectionResolver()
			if err != nil {
				return err
			}
			return failover.CloseFailedConnectionsHTTP(ctx, t.Addr, t.Secret, req)
		},
		// 513:自动切换成功后失效旧延迟缓存，下一次自动组探测不再复用切换前的旧结果。
		OnSwitched: func(_ context.Context, tags []string) {
			latencyScheduler.InvalidateTags(tags)
			flipSync.Trigger()
		},
	})
	if p, err := failover.LoadPlan(failoverPlanPath); err != nil {
		log.Warn("读不到故障转移计划,检测管理器先不管任何组", "error", err)
	} else {
		failoverMgr.SetPlan(p)
	}
	// 在线换完出站之后同步故障转移计划:页签的成员是节点 tag,节点增删之后计划里会留着旧名字,
	// 故障转移去选一个内核里不存在的出站会失败。没变就不落盘(上游按 generatedAt 决定要不要让
	// 管理器重载,这里按内容比)。
	syncFailoverPlan := func(ctx context.Context, v any) {
		if v == nil {
			return
		}
		next, err := failover.ParsePlan(v)
		if err != nil {
			log.Warn("在线更新后的故障转移计划读不出来,先不落盘", "error", err)
			return
		}
		if cur, err := failover.LoadPlan(failoverPlanPath); err == nil {
			a, aerr := json.Marshal(cur)
			b, berr := json.Marshal(next)
			if aerr == nil && berr == nil && bytes.Equal(a, b) {
				return
			}
		}
		if err := failover.SavePlan(failoverPlanPath, next); err != nil {
			log.Warn("在线更新后写故障转移计划失败", "error", err)
			return
		}
		failoverMgr.SetPlan(next)
	}
	hotSvc.SignBox.SyncPlan = syncFailoverPlan

	// 部署流程共用的三段(上游 system/deploy.mjs 第 6~7 步与回滚):
	//   · 防火墙:六类 fw4 规则按目标状态对齐,全部改完只 commit + reload 一次;
	//   · 重启前预检:tun 设备在不在(二进制 / 配置由部署流程自己查);
	//   · 回滚到直连:停内核 → 还原 dnsmasq → 撤代理侧防火墙规则(不换回旧配置)。
	panelPort := clientapp.PortOf(cfg.Listen)
	applyFirewall := func(ctx context.Context, tunDevice string) error {
		prof, err := profileSvc.Get(ctx)
		if err != nil {
			return err
		}
		spec := system.FirewallSpec{
			PanelPort: panelPort, TunDevice: tunDevice, Servers: profileServers(prof),
			// init 脚本 stop 时会把这些具名段删掉,直接 start 要能恢复(openbox_restore_firewall)
			StartupFile: filepath.Join(cfg.DataDir, "firewall-startup.conf"),
		}
		if on, ok := prof["ipv6"].(bool); ok && !on {
			spec.IPv6Block = true
		}
		_, err = svcCtl.ApplyFirewall(ctx, spec)
		return err
	}
	rollbackToDirect := &deployflow.RollbackToDirect{
		Service: svcCtl, ServiceName: cfg.CoreService, Kind: initKind,
		DNS:      dnsSync.Revert,
		Firewall: svcCtl.RemoveProxyFirewallRules,
	}
	// 别的代理工具在跑就不启动(无条件检测,上游第 1 步):两边都要接管防火墙、DNS 和路由。
	runningConflicts := func(ctx context.Context) ([]string, error) {
		found, err := conflictDetector.Find(ctx)
		var names []string
		for _, c := range found {
			if c.Running {
				names = append(names, c.Label)
			}
		}
		return names, err
	}
	// 同一份生成器:正常部署用它 Build,auto_redirect 起不来降级成纯 tun 时用 BuildPatch 重新生成
	sbBuilder := singbox.ListedBuilder{Gen: gen, Lists: singbox.ListFiles{Rules: lists, SingBox: cfg.SingBox, Dir: rulesDir}}
	// 部署用的构建要顺带算好 config.meta.json 的 firstLayer(规则路由原样回传它)。
	sbBuild := firstLayerBuilder{inner: sbBuilder, gen: kg, onBuilt: setLastSingboxBuilt}
	deployer := &singbox.Deployer{
		Build: sbBuild,
		// 部署后处理:按目标分流给 dns-proxy 的上游写 detour(上游 511 的 applyProxyUpstreamRoutes)。
		// 只读这份配置的 route 段与规则集;判不出来时保留 core 的兜底并记日志。
		AfterBuild: func(ctx context.Context, c map[string]any) error {
			sets := (&dnsdecide.FileSets{SingBox: cfg.SingBox, TmpDir: probeDir}).Bind(dnsdecide.SetDefsFromConfig(c))
			for _, w := range singbox.FixProxyDetour(ctx, c, sets) {
				slog.Warn(w)
			}
			return nil
		},
		Rebuild: sbBuild.BuildPatch,
		Files:   singbox.Files{SingBox: cfg.SingBox, Geo: geoStore},
		SingBox: cfg.SingBox, ConfigDir: cfg.ConfigDir,
		EntryFile: cfg.EntryBypassFile(),
		Service:   svcCtl, ServiceName: cfg.CoreService,
		Track: applied,
		// 部署成功后把故障转移计划存到配置目录,状态接口按已部署的那份说话
		SavePlan: func(v any) error {
			p, err := failover.ParsePlan(v)
			if err != nil {
				return err
			}
			if err := failover.SavePlan(failoverPlanPath, p); err != nil {
				return err
			}
			failoverMgr.SetPlan(p) // 部署成功:管理器换上新计划(没变的组保留数据),并按它对齐内核当前的选择
			return nil
		},
		// 上游 system/deploy.mjs 的运行时顺序:落盘 → 接管 DNS(第 5 步)→ 防火墙(第 6 步)
		// → 重启前预检(第 7 步)→ 重启 → 健康检查;任何一步失败都回滚到直连(rollbackToDirect)。
		AfterWrite: func(ctx context.Context) error {
			_, err := dnsSync.BeforeRestart(ctx)
			return err
		},
		// DNS 接管之后把第一层判定写进 config.meta.json(规则路由原样回传它,见 penetration.MetaFirstLayer)。
		RecordFirstLayer: func(v map[string]any) error { return initdDNS.RecordFirstLayer(context.Background(), v) },
		Firewall:         applyFirewall,
		Precheck:         func(ctx context.Context) error { return svcCtl.EnsureTunDevice(ctx) },
		Rollback:         rollbackToDirect.RunSummary,
		Conflicts:        runningConflicts,
		// 起内核失败时读它的 FATAL、认得出「再起一次就好」的两类错误(见 Deployer.KernelLog)
		KernelLog: func(ctx context.Context) []string { return svcCtl.KernelLogLines(ctx, "sing-box") },
		// 选择快照在生成前取基线,部署成功后原子提交;失败 / 取消不提交。
		SnapshotSelections: snapshotSelections,
		CommitSelections:   commitSelections,
		MigrateSelections:  migrateSelectionsFor("sing-box"),
		// 当前选中的内核不是 sing-box 时拒绝部署这份 sing-box 配置(见 Deployer.RouterKernel 的说明)
		RouterKernel: func() (string, error) { return system.ReadRouterKernel(cfg.RouterKernelFile()) },
	}
	// 设备跑 mihomo 时的部署流程:与 sing-box 那条并列,由下面的 KernelDeployer 按 router-kernel 分派。
	// 两条流程各自做「校验 → 备份 → 原子替换 → 重启 → 健康检查 → 失败回滚」;mihomo 用 `mihomo -t` 校验、
	// 用 mihomo.yaml 里的 external-controller + secret 做健康检查(与 sing-box 的 clash_api 不是同一个 secret)。
	dnsModeForMihomo := func(ctx context.Context) string {
		p, err := profileSvc.Get(ctx)
		if err != nil {
			return ""
		}
		dns, _ := p["dns"].(map[string]any)
		m, _ := dns["mode"].(string)
		return m
	}
	// 同一份生成器:正常部署用它 BuildMihomo(与 sing-box 那条的 Build 同形)。
	mihomoBuilder := recordingMihomoBuilder{inner: kernelgen.MihomoBuilder{Gen: kg}}
	// v0.1.521:清 DNS 缓存前刷新节点直连 IP。sing-box 的 obnode-direct / obnode-direct-ip
	// 是 source 规则集,内核 fswatch 自动重载,只需按当前档案重新解析并写回(内容变了才算 updated)。
	// mihomo 的直连 IP 内联在 yaml 规则中,不能只改 meta 冒充已生效。
	refreshNodeDirectForFlush = func(ctx context.Context) bool {
		if k, err := kernelOf(); err == nil && k == system.KernelMihomo {
			return false
		}
		built, err := gen.Build(ctx)
		if err != nil || built == nil || built.Config == nil || built.DirectHosts == nil {
			return false
		}
		raw, err := os.ReadFile(filepath.Join(cfg.ConfigDir, "config.json"))
		if err != nil {
			return false
		}
		var deployed map[string]any
		if json.Unmarshal(raw, &deployed) != nil {
			return false
		}
		written, err := (singbox.Files{SingBox: cfg.SingBox, Geo: geoStore}).WriteNodeDirectSets(ctx, deployed, built.DirectHosts)
		return err == nil && len(written) > 0
	}
	// mihomo 的在线更新:只在差异限于 proxies / proxy-groups(只有节点变了)时重载,别的段落一变就
	// 交给重启(见 hotapply.MihomoSwap 的说明)。
	hotSvc.Mihomo = &hotapply.MihomoSwap{
		ConfigFile: cfg.MihomoConfigFile(),
		Profile:    profileSvc.Get,
		Infra:      infraGate,
		// mihomo 只允许加载 -d 工作目录(/data/mihomo)或 SAFE_PATHS 内的文件;放在 etc/ 会被它的
		// 路径校验直接拒绝(HTTP 400 path is not subpath ...),刷新订阅就永远留下「待重启」。
		HotFile: filepath.Join(cfg.MihomoHome(), "mihomo.hot.yaml"),
		Build:   mihomoBuilder.BuildMihomo,
		Parse:   mihomo.ParseYAML,
		Marshal: mihomo.MarshalYAML,
		WriteConfig: func(data []byte) error {
			return store.WriteFileAtomic(cfg.MihomoConfigFile(), data, 0o600)
		},
		WriteHot: func(data []byte) error {
			return store.WriteFileAtomic(filepath.Join(cfg.MihomoHome(), "mihomo.hot.yaml"), data, 0o600)
		},
		WriteInputs: func(data []byte) error {
			return store.WriteFileAtomic(cfg.MihomoInputsFile(), data, 0o600)
		},
		Controller: func() (string, string, error) {
			return mihomo.ControllerFromFile(cfg.MihomoConfigFile())
		},
		SnapshotSelections: snapshotSelections,
		CommitSelections:   commitSelections,
		MigrateSelections:  migrateSelectionsFor("mihomo"),
		EntryFile:          cfg.MihomoEntryBypassFile(),
		ApplyEntry:         applyEntryHook(cfg.MihomoEntryBypassFile()),
		DNSForward: func(ctx context.Context) error {
			_, err := dnsSync.Reflow(ctx)
			return err
		},
		SnapshotDNS: func(ctx context.Context) (func(context.Context) error, error) {
			return snapshotDNSWithMeta(ctx)
		},
	}
	hotSvc.Mihomo.SyncPlan = syncFailoverPlan
	mihomoDeployer := &mihomo.Deployer{
		Build: mihomoBuilder,
		// 起内核失败时读它的 FATAL、认得出「再起一次就好」的两类错误(见 Deployer.KernelLog)
		KernelLog: func(ctx context.Context) []string { return svcCtl.KernelLogLines(ctx, "mihomo") },
		Paths: mihomo.ArtifactPaths{
			Config: cfg.MihomoConfigFile(), Inputs: cfg.MihomoInputsFile(),
			EntryBypass: cfg.MihomoEntryBypassFile(), RouterKernel: cfg.RouterKernelFile(),
			DNSMasq: cfg.MihomoDnsmasqFile(),
		},
		DNSMode:  dnsModeForMihomo,
		Mihomo:   cfg.Mihomo,
		Home:     cfg.MihomoHome(),
		Platform: platformName(initKind),
		Service:  svcCtl, ServiceName: cfg.CoreService,
		// 与 sing-box 那条完全同一组钩子、同一个顺序(上游 deploy.mjs 第 5~7 步 + rollbackToDirect)
		AfterWrite: func(ctx context.Context) error {
			_, err := dnsSync.BeforeRestart(ctx)
			return err
		},
		SnapshotDNS: func(ctx context.Context) (func(context.Context) error, error) {
			return dnsSync.Snapshot(ctx)
		},
		ExtraFiles: []string{
			filepath.Join(cfg.ConfigDir, "config.meta.json"),
			filepath.Join(cfg.DataDir, "firewall-startup.conf"),
		},
		Firewall:           applyFirewall,
		Precheck:           func(ctx context.Context) error { return svcCtl.EnsureTunDevice(ctx) },
		Rollback:           rollbackToDirect.RunSummary,
		Conflicts:          runningConflicts,
		SnapshotSelections: snapshotSelections,
		CommitSelections:   commitSelections,
		// mihomo 的 auto_redirect 降级(上游 462 index.mjs:105 的 $):入口 nft 预检失败 / 启动期 TUN 报
		// auto-redirect 起不来时,关掉 tun.autoRedirect 重新装配再试;门槛是有绕过端口 / 启用的终端分流
		// 就不降级(只看 bypassPorts* 与 clientRoutes,不读 nodePorts)。
		Rebuild: func(ctx context.Context, patch map[string]any) (*mihomo.BuildResult, error) {
			return mihomoBuilder.BuildMihomoPatch(ctx, patch)
		},
		EntryPreflight: mihomo.PreflightEntryNft,
		BypassPortsConfigured: func(ctx context.Context) bool {
			p, err := profileSvc.Get(ctx)
			if err != nil {
				return false
			}
			return mihomo.BypassPortsConfiguredFromProfile(p)
		},
		ClientRoutesEnabled: func(ctx context.Context) bool {
			p, err := profileSvc.Get(ctx)
			if err != nil {
				return false
			}
			return mihomo.ClientRoutesEnabledFromProfile(p)
		},
		// 与 sing-box 那条同:部署成功后记下输入指纹,pendingRestart 才会清零。
		// 之前 mihomo 这条漏了这个字段,真机上「改配置 → 部署」后 pendingRestart 一直为真。
		Track: applied,
		// 与 sing-box 那条同:部署成功后把故障转移计划存进配置目录。
		// 之前 mihomo 这条也漏了,真机上配了 failover 组、部署成功,`failover.json` 一直是 `[]`
		// (2026-11-27 真机再次复现:官方面板日志能认出 1 个组,自研后端这条却写不进去)。
		// 与 sing-box 那条同:部署成功后把节点域名解析出的直连 IP 段记进 config.meta.json。
		// 规则路由内联 obnode-direct-ip 时读它(config.json 里那份还是切内核之前解析的)。
		RecordNodeDirect: func(v any) error { return initdDNS.RecordNodeDirectResolution(context.Background(), v) },
		// 第一层判定写进 config.meta.json 的 firstLayer(规则路由原样回传它,见 penetration.MetaFirstLayer)。
		RecordFirstLayer: func(v map[string]any) error { return initdDNS.RecordFirstLayer(context.Background(), v) },
		SavePlan: func(v any) error {
			p, err := failover.ParsePlan(v)
			if err != nil {
				return err
			}
			if err := failover.SavePlan(failoverPlanPath, p); err != nil {
				return err
			}
			failoverMgr.SetPlan(p)
			return nil
		},
	}
	// 按 <ConfigDir>/router-kernel 选一条:sing-box 写 config.json,mihomo 写 mihomo.yaml
	kernelDeployer := &deploykernel.Deployer{
		Kernel:  func() (string, error) { return system.ReadRouterKernel(cfg.RouterKernelFile()) },
		SingBox: deployer.Deploy,
		Mihomo:  mihomoDeployer,
		// 失败时关掉开机自启(上游 api/deploy-runner.mjs 的收尾),否则重启设备会按磁盘上那份
		// 没验证过的配置把内核拉起来。
		Service: svcCtl, ServiceName: cfg.CoreService,
	}
	var markDNSFilterApplied func(enabled bool, key string) error
	// 511 config.meta.json 的顶层字段：部署 / 内核切换成功后按当前档案/服务状态整体重写
	// (上游写的是新文件:切到 sing-box 后只剩 sing-box 那组键,mihomo 只剩 mihomo 那组键)。
	// sbBuilt / mhRes 是这次构建的产物(切换路径直接传;部署路径 sb 取最近一次 Build 的缓存,
	// mihomo 的 nodeDirectResolution 从现有元数据里取)。
	writeDeployMeta := func(ctx context.Context, routingHash string, sbBuilt *singbox.Built, mhRes *mihomo.BuildResult) {
		prof, err := profileSvc.Get(ctx)
		if err != nil {
			log.Warn("写部署元数据顶层字段:读档案失败", "error", err)
			return
		}
		kernel := "mihomo"
		if k, kerr := kernelOf(); kerr == nil && k != "" {
			kernel = k
		}
		autoRedirect := false
		if tun, ok := prof["tun"].(map[string]any); ok {
			if b, ok := tun["autoRedirect"].(bool); ok {
				autoRedirect = b
			}
		}
		filter := dnsfilter.FromProfile(prof)
		logPath, reason := takeover.QueryLogState()
		plan, perr := failover.LoadPlan(failoverPlanPath)
		if perr != nil || plan == nil {
			plan = failover.Plan{}
		}
		generatedAt := time.Now().UTC().Format(time.RFC3339Nano)
		filterMeta := map[string]any{"enabled": filter.Enabled, "key": dnsfilter.SettingsKey511(filter)}
		qlogMeta := map[string]any{"active": logPath != "" && reason == "", "reason": reason}
		snapshot := buildRestartSnapshot(prof, dnsfilter.SettingsKey511(filter), routingHash)
		cur := readMetaMap(cfg.ConfigDir)
		// 511 的 sing-box 元数据是 sing-box 专用 schema(与 mihomo 键集不同,且整体替换文件):
		// 不含 kernel/monitoring/nodeDirectResolution;补上 dnsMode/dnsRuleOwners/dnsRewrite/
		// dnsPolicyClasses/dnsPolicyMembers 等键,firstLayer 沿用部署流程写入的那份。
		if kernel == "sing-box" {
			dnsMode := "hijack"
			if d, ok := prof["dns"].(map[string]any); ok {
				if m, _ := d["mode"].(string); m != "" {
					dnsMode = m
				}
			}
			sbMeta := map[string]any{
				"autoRedirect":    autoRedirect,
				"dnsFilter":       filterMeta,
				"dnsMode":         dnsMode,
				"dnsmasqQueryLog": qlogMeta,
				"failover":        plan,
				"generatedAt":     generatedAt,
				"restartSnapshot": snapshot,
				"routingHash":     routingHash,
			}
			built := sbBuilt
			if built == nil {
				built = getLastSingboxBuilt()
			}
			var builtFL map[string]any
			if built != nil {
				builtFL = built.FirstLayer
			}
			mergedFL := mergedFirstLayer(cur, builtFL)
			if mergedFL != nil {
				sbMeta["firstLayer"] = mergedFL
			}
			if built != nil {
				if len(built.UnlockDerived) > 0 {
					sbMeta["unlockDerived"] = built.UnlockDerived
				}
				if len(built.PolicyUnlockBindings) > 0 {
					sbMeta["policyUnlockBindings"] = built.PolicyUnlockBindings
				}
				if built.UnlockEffectiveHash != "" {
					sbMeta["unlockEffectiveHash"] = built.UnlockEffectiveHash
				}
				owners := built.DNSRuleOwners
				if owners == nil {
					owners = []any{}
				}
				sbMeta["dnsRuleOwners"] = owners
				sbMeta["dnsRewrite"] = dnsRewriteSources(prof)
				if fl, ok := built.FirstLayer["policyClasses"]; ok {
					sbMeta["dnsPolicyClasses"] = fl
				}
				members := built.PolicyMembers
				if members == nil {
					members = []string{}
				}
				sbMeta["dnsPolicyMembers"] = members
				topRoutes, chainRoutes := buildDNSUpstreamRoutes(ctx, built, cfg.SingBox, probeDir)
				sbMeta["dnsUpstreamRoutes"] = topRoutes
				sbMeta["flip"] = buildFlipMeta(built)
				sbMeta["buildInputs"] = buildBuildInputs(prof, built, mergedFL, chainRoutes, filter.Enabled)
			}
			if err := initdDNS.ReplaceDeploymentMeta(sbMeta); err != nil {
				log.Warn("写 sing-box 部署元数据失败", "error", err)
			}
			if markDNSFilterApplied != nil {
				if err := markDNSFilterApplied(filter.Enabled, dnsfilter.SettingsKey511(filter)); err != nil {
					log.Warn("同步 DNS 过滤已应用状态失败", "error", err)
				}
			}
			return
		}
		// mihomo:11 键(与上游 .5 实测一致);不再带顶层 dnsMode。
		meta := map[string]any{
			"generatedAt":     generatedAt,
			"kernel":          kernel,
			"autoRedirect":    autoRedirect,
			"dnsFilter":       filterMeta,
			"dnsmasqQueryLog": qlogMeta,
			"failover":        plan,
			"restartSnapshot": snapshot,
			"routingHash":     routingHash,
		}
		if mhRes == nil {
			mhRes = getLastMihomoBuilt()
		}
		var mhFL map[string]any
		if mhRes != nil {
			if len(mhRes.UnlockDerived) > 0 {
				meta["unlockDerived"] = mhRes.UnlockDerived
			}
			if len(mhRes.PolicyUnlockBindings) > 0 {
				meta["policyUnlockBindings"] = mhRes.PolicyUnlockBindings
			}
			if mhRes.UnlockEffectiveHash != "" {
				meta["unlockEffectiveHash"] = mhRes.UnlockEffectiveHash
			}
			mhFL = mhRes.FirstLayer
			if mhRes.NodeDirectResolution != nil {
				meta["nodeDirectResolution"] = mhRes.NodeDirectResolution
			}
		}
		if _, has := meta["nodeDirectResolution"]; !has {
			if v, ok := cur["nodeDirectResolution"]; ok {
				meta["nodeDirectResolution"] = v
			}
		}
		if fl := mergedFirstLayer(cur, mhFL); fl != nil {
			meta["firstLayer"] = fl
		}
		// 511 的 monitoring 段：内核配置的裁剪快照(dns.servers / 节点组+节点 outbounds / route)。
		// 上游由 engine.compileMihomoGroups 产出；这里用同一份档案生成 sing-box 形态配置再投影，
		// 生成失败只记日志，不影响部署本身(dns.servers/outbounds 只用于监控)。
		if built, berr := gen.Build(ctx); berr != nil {
			log.Warn("生成 monitoring 快照失败", "error", berr)
		} else if built != nil {
			meta["monitoring"] = singbox.MonitoringSnapshot(built.Config, built.Groups, built.Nodes)
		}
		if err := initdDNS.ReplaceDeploymentMeta(meta); err != nil {
			log.Warn("写部署元数据顶层字段失败", "error", err)
		}
		if markDNSFilterApplied != nil {
			if err := markDNSFilterApplied(filter.Enabled, dnsfilter.SettingsKey511(filter)); err != nil {
				log.Warn("同步 DNS 过滤已应用状态失败", "error", err)
			}
		}
	}
	// 内核切换成功后同样重写 config.meta.json(上游切换内核会写一份新元数据,generatedAt 也刷新)。
	switchMetaHook = func(ctx context.Context, kernel string, sbBuilt *singbox.Built, mhRes *mihomo.BuildResult) {
		var hash string
		if routingHashNow != nil {
			if h, herr := routingHashNow(ctx); herr == nil {
				hash = h
			} else {
				log.Warn("切换后取不到分流设置的指纹", "error", herr)
			}
		}
		writeDeployMeta(ctx, hash, sbBuilt, mhRes)
	}
	// 每次部署(面板的「部署」按钮、DNS 过滤的应用)都经这里记下最近一次的结果,GET /deploy/state 读它
	deploySvc := &deploystate.Service{Store: st, Deploy: func(ctx context.Context) singbox.DeployResult {
		// 指纹在部署**之前**取:部署途中用户又改了分流的话,记下来的仍是这份配置真正用上的那一份,
		// 翻面的闸就会把后来的改动判成「分流改过、还没重新部署」(与 pending.go 同一个口径:宁可多拦一次,不漏放)。
		var hash string
		if routingHashNow != nil {
			if h, herr := routingHashNow(ctx); herr != nil {
				log.Warn("取不到分流设置的指纹,这次部署不记 routingHash(翻面的闸按「没有记录」处理)", "error", herr)
			} else {
				hash = h
			}
		}
		var res singbox.DeployResult
		if gerr := dnsTransitionGuard.Run(ctx, func(gctx context.Context) error {
			res = kernelDeployer.Deploy(gctx)
			return nil
		}); gerr != nil {
			switch {
			case res.Stage == "":
				res = singbox.DeployResult{Stage: singbox.StageError, Message: gerr.Error(), BadTags: []string{}}
			case res.OK:
				if res.Warning == "" {
					res.Warning = gerr.Error()
				} else {
					res.Warning += "\n" + gerr.Error()
				}
			default:
				res.Message += "," + gerr.Error()
			}
		}
		// 部署成功才记:回滚 / 校验失败时内核跑的还是旧配置,记录也必须是旧的。
		// 记不成只记日志,不影响部署结果(系统已经变了,调用方必须拿到真实结果)。
		if res.OK && hash != "" {
			if rerr := initdDNS.RecordRoutingHash(ctx, hash); rerr != nil {
				log.Warn("写分流指纹到部署元数据失败", "error", rerr)
			}
		}
		if res.OK {
			writeDeployMeta(ctx, hash, nil, nil)
			// 部署成功时配置已按最新账本生成(含 __uf: 派生组),解锁策略热应用待重试状态可以清掉。
			unlockSched.ConfirmAppliedUnlockSnapshot()
		}
		return res
	},
		// 后台盯防发现「确认在跑之后又崩了」并回滚时,把开机自启也关掉(上游 deploy-runner 的 disableService):
		// 否则下次重启 procd 还会按那份没跑起来的配置把内核拉起来。
		DisableAutostart: func(ctx context.Context) error {
			res, err := svcCtl.Do(ctx, cfg.CoreService, "disable")
			if err != nil {
				return err
			}
			if !res.OK {
				return fmt.Errorf("停用开机自启失败(退出码 %d)", res.Code)
			}
			return nil
		}}
	appDeploySvc = deploySvc
	// 内核看门狗(上游 v0.1.511 的 collector.KernelWatchdog):内核异常停机先自动拉起,
	// 10 分钟内再次异常就熔断 —— 停内核、恢复直连、关开机自启,并把最近一次部署状态写成失败。
	kernelWatchdog := kernelwatchdog.New(kernelWatchdogAdapter{
		svc:  svcCtl,
		name: cfg.CoreService,
		comm: func() string { k, _ := kernelOf(); return k },
		busy: deploySvc.Busy,
		deployStageRunning: func() bool {
			st, err := deploySvc.State()
			return err == nil && st.Stage == "running"
		},
		fuse: func(ctx context.Context) error {
			rollbackToDirect.Run(ctx)
			if _, err := svcCtl.Do(ctx, cfg.CoreService, "disable"); err != nil {
				return err
			}
			return nil
		},
		record:       func(message string) { deploySvc.Record(singbox.StageVerify, message) },
		afterRestart: flipSync.Trigger,
	}, kernelwatchdog.Options{Log: log})
	// 部署在进行时在线更新让路(那次部署会把所有改动一起应用)
	hotDeploying = deploySvc.Busy
	// 服务接口的「启动 / 重启」也走这条路:界面承诺「按当前设置重新生成配置」,这里兑现它
	if coreDeploy != nil {
		coreDeploy.Set(deploySvc)
	}
	deployapi.Register(srv.Mux(), deployapi.Deps{Service: deploySvc})
	filterFiles := singbox.FilterFiles{SingBox: cfg.SingBox}
	filterSvc := &dnsfilter.Service{
		Profiles: profileSvc, Store: st,
		CacheDir: filepath.Join(cfg.DataDir, "dns-filter"), RulesDir: filepath.Join(cfg.DataDir, "dns-filter"),
		MihomoDir: filepath.Join(cfg.DataDir, "mihomo"),
		Fetch:     fetchList,
		Write:     filterFiles.Sync,
		Prune:     func(dir string, groups []dnsfilter.Group) { filterFiles.Prune(dir, groups) },
		Running: func(ctx context.Context) (bool, error) {
			info, err := svcCtl.Status(ctx, cfg.CoreService)
			return info.Running, err
		},
		Deploy: func(ctx context.Context) error {
			if r := deploySvc.Run(ctx); !r.OK {
				return &dnsfilter.ApplyError{Msg: r.Message}
			}
			return nil
		},
		Core: func() string {
			if k, err := kernelOf(); err == nil && k == system.KernelMihomo {
				return "mihomo"
			}
			return "sing-box"
		},
	}
	gen.WithFilter(filterSvc)
	// 查询记录与统计:读 dnsmasq 的查询日志(路径由 -dns-query-log / OPENBOX_DNS_QUERY_LOG 给,默认在内存盘,写 off 就不读);
	// 应答是 NXDOMAIN 的域名拿已应用的名单对一遍,对上了才标「被拦截」
	qlog := dnsqlog.New()
	qlog.Classify = filterSvc.ClassifyQuery
	// 日志文件放内存盘,写得多:读完超过上限就清空,但只清我们让 dnsmasq 写的那个文件,用户自己指定的日志不碰
	qlog.TrimAbove = dnsqlog.DefaultTrimAbove
	qlog.Owned = func() bool { return takeover.LogOwned(cfg.DNSQueryLog) }
	filterSvc.Connected = qlog.Connected
	filterSvc.QueryLogReason = func() string { _, skip := takeover.QueryLogState(); return skip }
	filterSvc.QueryLogActive = func() bool {
		path, reason := takeover.QueryLogState()
		return path != "" && reason == ""
	}
	markDNSFilterApplied = filterSvc.MarkApplied
	// 启动时按现有部署元数据同步 applied(511 的 applied 即最近一次部署的 dnsFilter;避免重启后短暂为空)。
	if curMeta := readMetaMap(cfg.ConfigDir); curMeta != nil {
		if df, ok := curMeta["dnsFilter"].(map[string]any); ok {
			enabled, _ := df["enabled"].(bool)
			key, _ := df["key"].(string)
			if err := filterSvc.MarkApplied(enabled, key); err != nil {
				log.Warn("启动时同步 DNS 过滤已应用状态失败", "error", err)
			}
		}
	}
	dnsfilterapi.Register(srv.Mux(), dnsfilterapi.Deps{
		Profiles: profileSvc,
		Filter:   filterSvc,
		Preview: dnsfilter.NewPreviewer(func(ctx context.Context, u string) ([]byte, error) {
			return dnsfilter.PreviewFetchURL(ctx, nil, u)
		}).Preview,
		Preflight: filterSvc.PreflightSave,
		Log:       qlog,
	})

	// 延迟历史:每个节点 / 组最近 10 次测速,后端记、各浏览器共享;sync 读一次内核的 /proxies 把成功的结果记下来
	latencyhistoryapi.Register(srv.Mux(), latencyhistoryapi.Deps{Service: nodeHistory})
	failoverapi.Register(srv.Mux(), failoverapi.Deps{
		Manager: &failoverManagerWithProbes{Manager: failoverMgr, probes: latencyScheduler},
		Plan:    func() (failover.Plan, error) { return failover.LoadPlan(failoverPlanPath) },
		Kernel: func(ctx context.Context) ([]singbox.KernelProxy, error) {
			return kctl.Proxies(ctx)
		},
		Version: func() string { return configGeneratedAt(cfg.ConfigDir) },
	})

	// 组件更新:status / check / notes 读发布信息;run 走「探测 → 下载并解压到暂存 → 校验 → 冒烟」,
	// 提交(替换文件并重启)是 M6-6,还没接上,所以跑完会明确回一句「本次没有改动系统」
	updateSvc := &update.Service{
		Checker: &update.Checker{MirrorPrefix: cfg.UpdateMirror, APIBase: cfg.UpdateAPI},
		Version: appVersion, BuiltAt: appBuiltAt,
		KernelVersion:  func(ctx context.Context) string { return singbox.ReadKernelVersion(ctx, cfg.SingBox).Version },
		MihomoVersion:  func(ctx context.Context) string { return singbox.ReadMihomoVersion(ctx, cfg.Mihomo).Version },
		DataDir:        cfg.DataDir,
		GeoDir:         cfg.GeoDir,
		ConfigFile:     filepath.Join(cfg.ConfigDir, "config.json"),
		InstallRoot:    cfg.InstallRoot,
		StateDir:       cfg.StateDir(),
		RestartCommand: restartCommand(cfg),
		Restart: func(ctx context.Context) error {
			if _, err := svcCtl.Do(ctx, cfg.PanelService, "restart"); err != nil {
				return err
			}
			return nil
		},
	}
	updateapi.Register(srv.Mux(), updateapi.Deps{Service: updateSvc})

	// 系统资源(概览页「硬件负载」、侧边栏卡片、概览的「活跃终端」):CPU / 内存读 /proc,活跃终端取内核连接的来源 IP 并按 MAC 合并
	// 邻居表也给 route-test 用:请求带 sourceIp 时按那台终端的 MAC 判断 source_mac_address。
	// 除了 ARP / IPv6 邻居,再把 DHCP 租约里的「IP → MAC」并进来:上游的 ParseTerminalIdentities 就是这么三路合一的,
	// 刚从邻居表过期掉、但租约还在的设备也能把 IPv4 / IPv6 认成同一台。
	arpNeighbors := sysres.Neighbors("/proc", system.ExecRunner)
	neighbors := func(ctx context.Context) map[string]string {
		out := arpNeighbors(ctx)
		for _, c := range system.ReadDHCPLeases(system.DHCPLeaseFiles, time.Now()) {
			if c.IP == "" || c.MAC == "" {
				continue
			}
			if _, ok := out[c.IP]; !ok {
				out[c.IP] = strings.ToLower(c.MAC)
			}
		}
		return out
	}
	// 虚拟终端的实例(sysres 要按它的 MAC 把测试用的假终端排掉,terminal-test 也用它)
	vterm := &system.VTermNet{Run: system.ExecRunner}
	// 活跃终端缓存只包住 sysres 的 /connections 来源：1 秒 TTL、并发合并。
	// 路由测试、站点延迟等仍直接调 kctl.Connections，保持实时取。
	terminalSourcesCache := sysres.NewTerminalSourceCache(0, func(ctx context.Context) ([]sysres.TerminalSource, error) {
		snap, err := kctl.Connections(ctx)
		if err != nil {
			return nil, err
		}
		out := make([]sysres.TerminalSource, 0, len(snap.Conns))
		for _, c := range snap.Conns {
			out = append(out, sysres.TerminalSource{
				IP: c.Source, MAC: c.SourceMAC, Inbound: c.Inbound, InboundName: c.InboundName,
			})
		}
		return out, nil
	})

	// 口径照上游的采集器:后台每秒采一次,请求拿缓存(CPU 使用率的窗口就是这 1 秒;按请求现算时窗口会变成
	// 前端 2 秒的轮询间隔,尖峰被摊平一倍)。ConfigFile 让「Open-Box 常驻内存」只算真的在跑本配置的那个内核进程,
	// 部署时顺手跑的 sing-box check / format 不算。
	sysresSvc := &sysres.Service{
		// 内核进程名跟着当前内核走:mihomo 下统计 mihomo 进程,不再只算后端自己
		Kernel: func() string {
			if k, err := kernelOf(); err == nil && k == system.KernelMihomo {
				return "mihomo"
			}
			return "sing-box"
		},
		ConfigFile: func() string { return cfg.KernelConfigFile() },
		Sources: func(ctx context.Context) ([]string, error) {
			snap, err := kctl.Connections(ctx)
			if err != nil {
				return nil, err
			}
			out := make([]string, 0, len(snap.Conns))
			for _, c := range snap.Conns {
				out = append(out, c.Source)
			}
			return out, nil
		},
		// 完整版:带上入站名与连接自带的来源 MAC。上游按入站名排掉面板自己的连接(panel-in)
		// 和路由测试的探针连接(openbox-probe*),并按 MAC 把同一台设备的 IPv4 / IPv6 合成一台。
		// 只给 sysres 的活跃终端加 1 秒缓存并合并并发请求；路由测试/站点延迟仍实时取。
		TerminalSources: terminalSourcesCache.Get,
		Neighbors:       neighbors,
		LocalAddrs:      sysres.LocalAddrs,
		// 虚拟终端的 MAC 固定是 VTermMAC，等于 sysres 已无条件排除的 probeIfMAC；
		// 之前每次采样都调 vterm.CurrentMAC(exec 一次 ip)是重复工作且每秒白耗 CPU。
	}
	sysresapi.Register(srv.Mux(), sysresapi.Deps{Service: sysresSvc})

	// 内置直连 / 拒绝在配置里的名字(界面显示用):mihomo 的链路里这两个出站固定叫 DIRECT / REJECT,
	// 而配置里(和 sing-box 那边)用的是用户给的名字(默认「直连」「拒绝」)。读不到时返回空,界面原样显示。
	builtinNames := func(ctx context.Context) (string, string) {
		if mihomoCompiler == nil {
			return "", ""
		}
		groups, err := groupsSvc.Groups(ctx)
		if err != nil {
			return "", ""
		}
		b, err := mihomoCompiler.BuiltinTags(ctx, groups)
		if err != nil {
			return "", ""
		}
		return b.Direct, b.Block
	}

	// 站点延迟(概览页):请求经内核的面板入站走一遍路由,从内核连接列表认出线路;历史单独存 site-latency-history,不和节点历史混
	// GET 用面板设置里的「测试站点」;clientAppSvc 在下面才建,所以这里通过闭包取(建好之前为空,用上游默认四个)
	var clientTestSites func(ctx context.Context) []clientapp.TestSite
	siteHistory := &latencyhistory.Service{Store: st, File: "site-latency-history"}
	sitelatencyapi.Register(srv.Mux(), sitelatencyapi.Deps{
		Service: &sitelatency.Service{
			Hist: siteHistory,
			Snapshot: func(ctx context.Context) (singbox.KernelSnapshot, error) {
				return kctl.Connections(ctx)
			},
		},
		Sites: func(ctx context.Context) []sitelatency.Site {
			if clientTestSites == nil {
				return nil
			}
			out := make([]sitelatency.Site, 0, len(clientTestSites(ctx)))
			for _, s := range clientTestSites(ctx) {
				out = append(out, sitelatency.Site{ID: s.ID, URL: s.URL})
			}
			return out
		},
	})

	// 真实路由测试(做了 DNS 判定、经内核 DNS 入站的解析、真实访问和线路;还没做的见 STATUS.md):经内核的面板入站访问一次,从连接列表认出命中的规则和线路;
	// 探测前让内核丢掉 DNS 缓存(只是让缓存失效)
	dnsPredictor := &routetest.DNSPredictor{
		// 命中 DNS 重写时,从档案里找出是哪条规则
		Rewrites: func(ctx context.Context) ([]dnsrewrite.Rule, error) {
			p, err := profileSvc.Get(ctx)
			if err != nil {
				return nil, err
			}
			return dnsrewrite.RulesFromProfile(p), nil
		},
		ConfigFile: filepath.Join(cfg.ConfigDir, "config.json"), SingBox: cfg.SingBox, TmpDir: probeDir,
		// mihomo 下 config.json 是过期的 sing-box 配置:读当前 mihomo.yaml 的 DNS 段并翻成推算形状,
		// 不再拿旧文件、也不再把两种内核的 DNS 判定都写成「不支持」。
		Config: func() (map[string]any, error) {
			return routetest.ReadDNSConfigFor(context.Background(), cfg.ConfigDir, cfg.MihomoHome(), kernelOf, mrsDecoder)
		},
		Proxies: func(ctx context.Context) ([]singbox.KernelProxy, error) {
			return kctl.Proxies(ctx)
		},
	}
	routeSvc := &routetest.Service{
		Snapshot: func(ctx context.Context) (singbox.KernelSnapshot, error) {
			return kctl.Connections(ctx)
		},
		FlushDNS: func(ctx context.Context) error {
			if r := probeDNSFlush.Flush(ctx); !r.Any() {
				return errors.New("内核和本机的 DNS 缓存都没清掉")
			}
			return nil
		},
		// 域名目标先经内核的 DNS 入站真问一次(档案开了 IPv6 才再问 AAAA)
		IPv6: func(ctx context.Context) bool {
			p, err := profileSvc.Get(ctx)
			on, _ := p["ipv6"].(bool)
			return err == nil && on
		},
		// 认「内核自己的 fake-ip 池」:两个内核的默认段不同(sing-box 198.19.0.0/16、Mihomo 198.18.0.0/16),
		// 档案 dns.fakeIpRange 还能改掉 v4 段。设备跑 mihomo 时固定按 sing-box 判会把 198.18.x.x 当成别处的池
		// (2026-11-26 真机:fakeIpLocal 缺失、fakeIpFrom 补不上)。
		Kernel: func() (string, error) { return system.ReadRouterKernel(cfg.RouterKernelFile()) },
		// 链路里的 DIRECT / REJECT 换成配置里的「直连」「拒绝」(界面只该出现后者)
		Builtin: builtinNames,
		UnlockMeta: func(context.Context) map[string]any {
			return system.ReadUnlockMeta(cfg.ConfigDir)
		},
		// 连接表里没认到时用内核记的最近拨号记录补规则与线路(只有 Open-Box 的 mihomo 补丁有这接口;
		// 上游 v0.1.511 的「真实路由」就是这么拿到被拒绝 / 解析失败那两类连接的结果的)
		RecentRoutes: func(ctx context.Context) ([]singbox.RecentRoute, error) {
			return kctl.RecentRoutes(ctx)
		},
		FakeIPRange: func(ctx context.Context) string {
			p, err := profileSvc.Get(ctx)
			if err != nil {
				return ""
			}
			dns, _ := p["dns"].(map[string]any)
			v, _ := dns["fakeIpRange"].(string)
			return v
		},
		// 请求带 sourceIp 时,按那台终端预测 DNS 判定(邻居表里有 MAC 就一起用来判断 source_mac_address)
		NeighborMAC: func(ctx context.Context, ip string) string { return neighbors(ctx)[ip] },
		// DNS 判定:读当前内核已部署的配置(sing-box 的 config.json / mihomo 的 mihomo.yaml DNS 段),
		// 按它的 DNS 规则预测域名问哪台服务器;规则集读不到、二进制规则集解不开的如实记成前提
		DNS: dnsPredictor,
	}
	routetestapi.Register(srv.Mux(), routetestapi.Deps{Service: routeSvc})

	// 模拟 LAN 终端的真实路由测试:POST 现在做到「建虚拟终端 + DHCP 取址」(命名空间 + veth,探测还没做);
	// 状态只在内存里(没有落盘记账):启动时由 sweepVTerm 按固定名字清残留,空闲 10 分钟自动拆
	// (terminaltest.Deps.IdleAfter),退出时不拆——与上游 526 真机行为一致。
	// 当前内核:推算类接口(terminal-test 的 firstLayer、penetration)按它选已部署的配置文件
	terminalProbe := system.RealTerminalProbe()
	// 部署元数据里记的 DNS 转发判定(上游 terminal-test / penetration 读 config.meta.json 的 firstLayer):
	// 它是「这次部署时怎么定的」的记录,不是此刻推算。老部署没有这份记录时,下面几处退回读接管现状。
	deployedForward := func(ctx context.Context) (system.ForwardMeta, bool) {
		return system.ReadForwardMeta(cfg.ConfigDir)
	}
	dnsFwd := &dnsforward.Service{
		Mode: dnssync.ModeFromProfile(profileSvc.Get),
		Deployed: func(ctx context.Context) (string, string, bool) {
			m, ok := deployedForward(ctx)
			return m.DNSMode, m.Forward, ok
		},
		Status: func(ctx context.Context) dnsforward.Status {
			st := takeover.Status(ctx)
			return dnsforward.Status{Applied: st.Applied, Plan: st.Plan, Competing: len(st.Competing)}
		},
		ForwardConf: func() (string, error) { return dnsforward.ReadConf(takeover.ForwardConfPath()) },
		KernelAddr:  takeover.KernelAddress(),
	}
	deployedMode := func(ctx context.Context) (string, error) {
		if m, ok := deployedForward(ctx); ok {
			return m.DNSMode, nil
		}
		return dnsFwd.Mode(ctx)
	}
	terminaltestapi.Register(srv.Mux(), terminaltestapi.Deps{Capability: terminalProbe.Capability, Terminal: vterm, Prober: &nsprobe.Exec{}, Conntrack: &conntrack.Reader{}, DNSForward: dnsFwd.Describe,
		// 探测前清 DNS 缓存:内核的答案按线路缓存,不清会拿上一条线路问出来的;dnsmasq 命中缓存时内核连这次
		// 查询都收不到(占位地址可能已经不在内核的映射表里,连上去就是超时)。上游 terminal-test 同样先清这两层。
		FlushDNS: func(ctx context.Context) error {
			if r := probeDNSFlush.Flush(ctx); !r.Any() {
				return errors.New("内核和本机的 DNS 缓存都没清掉")
			}
			return nil
		},
		// 内核是 mihomo 时日志里没有 sing-box 那种 DNS 追踪记录,fillKernelDNS 会改走 unsupported-log
		KernelKind: func(ctx context.Context) string {
			if k, err := kernelOf(); err == nil {
				return k
			}
			return ""
		},
		Builtin: builtinNames,
		FirstLayer: terminaltestapi.NewFirstLayer(func() (map[string]any, error) {
			// 入口层同样读 sing-box 的 config.json:上游 v0.1.462 的 api/terminal-test.mjs 就是读 paths.configPath
			return routetest.ReadSingBoxConfig(cfg.ConfigDir)
		}, deployedMode, dnsFwd.Plan),
		Kernel: func(ctx context.Context) (singbox.KernelSnapshot, error) {
			return kctl.Connections(ctx)
		},
		Route: &routeget.Getter{},
		KernelLog: func(ctx context.Context) (terminaltestapi.LogTap, error) {
			tap, err := kctl.OpenLogs(ctx)
			if err != nil {
				return nil, err
			}
			return tap, nil
		},
		KernelDNSConfig: func(ctx context.Context) (*kerneldns.Config, error) {
			b, err := os.ReadFile(filepath.Join(cfg.ConfigDir, "config.json"))
			if err != nil {
				return nil, err
			}
			var m map[string]any
			if err := json.Unmarshal(b, &m); err != nil {
				return nil, err
			}
			c := kerneldns.ConfigFrom(m)
			// 内核此刻的代理列表:把 kernelDns.chain 补成「站点集 → 节点组 → 节点」;读不到就只给 detour
			if proxies, err := kctl.Proxies(ctx); err == nil {
				c.Proxies = proxies
			}
			return c, nil
		},
		// mihomo 下日志截不出 DNS 追踪记录,改按档案里的「指定域名 DNS」推算走向;
		// 同时判断本次探测是否拿到 FakeIP 占位地址(上游用这个决定是显示「实测返回 FakeIP」还是「按配置对应」)
		MihomoKernelDNS: func(ctx context.Context, domain string, probeIP string) (*kerneldns.Config, error) {
			p, err := profileSvc.Get(ctx)
			if err != nil {
				return nil, err
			}
			c := &kerneldns.Config{MihomoConfigured: kerneldns.MihomoConfigured(p, domain)}
			if probeIP != "" {
				fake := kerneldns.IsFakeIP(probeIP)
				c.ProbeFakeIP = &fake
			}
			return c, nil
		},
		Log: log})

	// 域名穿透:按已部署配置里的路由规则推算一个域名 / IP 会命中哪条规则、走哪条线路(DNS 判定和真实路由测试共用一个预测器)
	//
	// 读的是 sing-box 的 config.json,不看当前内核——上游 v0.1.462 / v0.1.511 的推算都只读这一份
	// (2026-12-11 真机核过,见 routetest.ReadSingBoxConfig 的说明)。以前这里按内核切到 mihomo.yaml 的翻译形状,
	// 同一台机上「规则路由」的下标、规则形状、规则集命中都和上游对不上。
	penetrationSets := &dnsdecide.FileSets{SingBox: cfg.SingBox, TmpDir: probeDir}
	penetrationConfig := func() (map[string]any, error) {
		c, err := routetest.ReadSingBoxConfig(cfg.ConfigDir)
		if err != nil {
			return nil, err
		}
		// 节点直连的地址直接写进推算用的规则(上游 v0.1.462 / v0.1.511 的规则路由就是 inlineDirectHosts:
		// 'aligned' 重新生成规则表;真机上 matched.rule 是 domain / ip_cidr,不是规则集引用)。
		// mihomo 下优先用这次部署时现查的 IP 段(config.json 里那份还是切内核之前解析的)。
		var direct map[string]any
		if m, ok := system.ReadNodeDirectResolution(cfg.ConfigDir); ok {
			direct = m
		}
		penetrationSets.InlineNodeDirect(context.Background(), c, direct)
		return c, nil
	}
	// 第一层:原样回传部署时写进 config.meta.json 的 firstLayer(上游 v0.1.511 的口径),不再自己推算。
	penetrationFirstLayer := penetration.MetaFirstLayer(cfg.ConfigDir)
	penetrationUnlockMeta := func(context.Context) map[string]any { return system.ReadUnlockMeta(cfg.ConfigDir) }
	penetrationSvc := &penetration.Service{
		Config:     penetrationConfig,
		Sets:       func(c map[string]any) routedecide.Sets { return penetrationSets.Bind(dnsdecide.SetDefsFromConfig(c)) },
		DNS:        dnsPredictor,
		UnlockMeta: penetrationUnlockMeta,
		// 命中前置自定义分流时要它的名字:取档案的路由交给核心规范化(和 policies/entries 同一条路径);核心不可用就不给 owner
		CustomName: func(ctx context.Context) string {
			if peCore == nil {
				return ""
			}
			prof, err := profileSvc.Get(ctx)
			if err != nil {
				return ""
			}
			routing, _ := prof["routing"].(map[string]any)
			rt, err := peCore.NormalizeRouting(ctx, routing)
			if err != nil {
				return ""
			}
			return rt.Custom.Name
		},
		// 域名目标先经内核的 DNS 入站解析:给 resolved 字段用,真实地址当作终端会连的目的 IP 去比 IP 规则
		Resolver: routeSvc,
		Proxies: func(ctx context.Context) ([]singbox.KernelProxy, error) {
			return kctl.Proxies(ctx)
		},
		// mihomo 把内置出站叫 DIRECT / REJECT,推算出来的链路要换成配置里的名字(上游就是这么显示的)
		Mihomo: func(context.Context) bool {
			k, err := kernelOf()
			return err == nil && k == system.KernelMihomo
		},
		Builtin: builtinNames,
		// 内核跑的还是不是当前这份分流设置(上游 api/penetration.mjs 的 routingStale):只比**分流**指纹——
		// 部署元数据里的 routingHash 和 core 现算的 routingFingerprint(profile.routing)。只改节点 / 分组 /
		// DNS 重写、分流没动时内核的路由规则仍是当前设置,这时不该说「规则路由和真实路由会对不上」。
		// 以前这里用的是通用的「待重启」判定(节点、DNS、分流任何一项变了都为真),于是只改了节点也会
		// 弹出「分流规则改过了,内核还在跑旧配置」。老部署没有这个键时按「没有记录」处理,不判。
		Stale: func(ctx context.Context) bool {
			deployed, ok := system.ReadRoutingHash(cfg.ConfigDir)
			if !ok || routingHashNow == nil {
				return false
			}
			now, err := routingHashNow(ctx)
			if err != nil || now == "" {
				return false
			}
			return now != deployed
		},
		// 入口这一层:部署时写下的判定(没有部署记录就不带)。
		FirstLayer: penetrationFirstLayer,
		// 入口预判:按已部署配置里「首包预判放行」规则的取反条件判这次连接在入口放不放行
		// (上游 preMatchVerdict)。有没有这类规则由 Service.Query 先看一遍,没有就不调。
		PreMatch: penetration.PreMatchVerdict,
	}
	penetrationapi.Register(srv.Mux(), penetrationapi.Deps{Service: penetrationSvc})
	// DNS 上游测试的代理侧(462 api/dns-upstream-route.mjs routeForUpstream / node-latency.mjs upstreamOutbounds):
	// 候选上游按目标分流(带协议与端口)判线路;命中节点/代理时把该线路的节点出站与节点 DNS 解析器放进临时配置。
	dnsTester.RouteFor = func(ctx context.Context, server string, port int, network string) dnstest.RouteResult {
		res, err := penetrationSvc.QueryWithOptions(ctx, server, port, network)
		if err != nil {
			return dnstest.RouteResult{Error: err.Error(), RuleIndex: -1}
		}
		if res.MatchError != "" {
			return dnstest.RouteResult{Error: res.MatchError, RuleIndex: -1}
		}
		directTag, blockTag := builtinNames(ctx)
		rr := dnstest.RouteResult{DirectTag: directTag, BlockTag: blockTag, RuleIndex: -1, Chain: append([]string(nil), res.Chain...)}
		if res.Matched != nil {
			rr.RuleIndex = res.Matched.Index
			rr.Outbound = res.Matched.Outbound
			rr.Action = res.Matched.Action
		}
		if res.FinalOutbound != nil {
			rr.Outbound = *res.FinalOutbound
		}
		if res.Owner != nil {
			rr.OwnerKind, rr.OwnerName = res.Owner.Kind, res.Owner.Name
		}
		// 462 routeForUpstream:命中动作 reject,或出口正好是内置拒绝出站,都算拒绝。
		if res.Matched != nil && res.Matched.Action == "reject" {
			rr.Reject = true
		}
		if blockTag != "" && rr.Outbound == blockTag {
			rr.Reject = true
		}
		return rr
	}
	dnsTester.OutboundsFor = func(ctx context.Context, upstream string) (dnstest.ProxySet, error) {
		built, err := gen.Build(ctx)
		if err != nil {
			return dnstest.ProxySet{}, err
		}
		selections := map[string]string{}
		if proxies, perr := kctl.Proxies(ctx); perr == nil {
			for _, p := range proxies {
				if p.Now != "" {
					selections[p.Name] = p.Now
				}
			}
		}
		return upstreamOutbounds(built.Config, upstream, selections)
	}

	// 每日流量:后台每 10 秒读一次内核的连接快照(/connections),按天、按小时、按终端 / 节点 / 访问目标
	// 记进 data/openbox.sqlite 的 traffic_daily(官方同一张表,两边互相能读);
	// 这里只读。终端名取 DHCP 租约;保留月数取档案的 traffic.keepMonths
	var background func(ctx context.Context) func()
	tzSvc := &timezone.Service{Init: initKind}

	// 自动升级调度(档案里的 profile.updates.openbox):每分钟看一眼,到点才动手。
	// 自动重启挂在它同一轮 Tick 之后:先跑自动更新,再跑自动重启,同小时可避让。
	updateSched := &update.Scheduler{
		Service: updateSvc,
		Schedule: func(ctx context.Context) update.Schedule {
			p, err := profileSvc.Get(ctx)
			if err != nil {
				return update.Schedule{}
			}
			return update.ParseSchedule(p)
		},
		StatePath: filepath.Join(cfg.DataDir, "update", "auto.json"),
		Log:       log,
	}
	autoRestartSched := &autorestart.Scheduler{
		StatePath: filepath.Join(cfg.DataDir, "schedule-state.json"),
		Profile:   profileSvc.Get,
		Now:       time.Now,
		Location: func(ctx context.Context) *time.Location {
			if st, err := tzSvc.Get(ctx); err == nil && st.Zone != "" {
				if loc, err := time.LoadLocation(st.Zone); err == nil {
					return loc
				}
			}
			return time.Local
		},
		UpdateRunning:     func(ctx context.Context) bool { return updateSvc.Status(ctx).Status.Running },
		UpdateJustStarted: updateSched.JustStarted,
		RunAutoRestartCore: func(ctx context.Context) (string, bool, error) {
			if updateSvc.Status(ctx).Status.Running {
				return "busy:update-running", false, nil
			}
			core, err := svcCtl.Status(ctx, cfg.CoreService)
			if err != nil || !core.Running {
				return "core stopped, skipped core deploy", true, nil
			}
			res := deploySvc.Run(ctx)
			if res.OK {
				if w := strings.TrimSpace(res.Warning); w != "" {
					return "core restarted (warning: " + w + ")", true, nil
				}
				return "core restarted", true, nil
			}
			msg := strings.TrimSpace(res.Message)
			if msg == "" {
				msg = fmt.Sprintf("deploy failed at stage: %s", res.Stage)
			}
			// 526 的部署在运行 sing-box 校验时才发现二进制不存在，返回的是 exec 的
			// "fork/exec <bin>: no such file or directory"；main 自己的校验会先返回
			// ErrNoSingBox 文案，这里在自动重启的状态文案上对齐 526。
			if msg == "找不到 sing-box 可执行文件" && filepath.IsAbs(cfg.SingBox) {
				if _, statErr := os.Stat(cfg.SingBox); errors.Is(statErr, os.ErrNotExist) {
					msg = fmt.Sprintf("fork/exec %s: no such file or directory", cfg.SingBox)
				}
			}
			return "", true, errors.New(msg)
		},
		RestartPanel: func(ctx context.Context) error {
			platform := "openwrt"
			if system.InContainer() {
				platform = "container"
			} else if initKind == system.InitSystemd {
				platform = "systemd"
			}
			service := "/etc/init.d/" + cfg.PanelService
			if platform == "container" {
				root := cfg.InstallRoot
				if root == "" {
					root = "/opt/open-box"
				}
				service = filepath.Join(root, "docker", "bin", "openbox-panel-ctl")
			}
			return autorestart.RestartPanelDetached(ctx, platform, service)
		},
		Log: log,
	}
	autoRestartReset = autoRestartSched.Reset
	updateSched.AfterTick = func(ctx context.Context) { autoRestartSched.Tick(ctx) }
	// 放在这里是因为 background 是在这之后一路被包起来的,先挂上就能一起被调用。
	background = func(ctx context.Context) func() {
		go updateSched.Run(ctx)
		return func() {}
	}
	var trafficSource trafficapi.Source
	var trafficStore *traffic.Store // 恢复出厂设置要清它;创建失败时为空
	// 流量统计落在 data/openbox.sqlite 的 traffic_daily(官方同一张表)
	withUpdate := background
	if ts, err := traffic.Open(cfg.DataDir, nil); err != nil {
		log.Warn("流量统计不可用", "error", err)
	} else {
		trafficSource, trafficStore = ts, ts
		// 按当前内核取配置文件:设备跑 mihomo 时没有 config.json,写死会让这里每天报一次
		// 「每日流量采样失败」(读不到文件)。内核可以随时切换,所以每次采样都重新取一遍。
		lastErr := ""
		collector := &traffic.Collector{
			Store: ts,
			Source: func(ctx context.Context) (singbox.KernelSnapshot, error) {
				snap, err := kctl.Connections(ctx)
				if err == nil {
					lastErr = ""
				}
				return snap, err
			},
			KeepMonths: func() int {
				p, err := profileSvc.Get(context.Background())
				if err != nil {
					return 0
				}
				t, _ := p["traffic"].(map[string]any)
				switch v := t["keepMonths"].(type) {
				case float64:
					return int(v)
				case int:
					return v
				}
				return 0
			},
			OnError: func(err error) { // 内核没在跑是常态:同一条错误只记一次,恢复后再出错才再记
				if msg := err.Error(); msg != lastErr {
					lastErr = msg
					log.Warn("每日流量采样失败", "error", msg)
				}
			},
		}
		background = func(ctx context.Context) func() {
			wait := func() {}
			if withUpdate != nil {
				wait = withUpdate(ctx)
			}
			done := make(chan struct{})
			go func() { defer close(done); collector.Run(ctx, traffic.DefaultInterval) }()
			return func() { wait(); <-done }
		}
	}
	trafficapi.Register(srv.Mux(), trafficapi.Deps{
		Source: trafficSource,
		Names: func() map[string]string {
			names := map[string]string{}
			for _, c := range system.ReadDHCPLeases(system.DHCPLeaseFiles, time.Now()) {
				if c.Name != "" {
					names[c.IP] = c.Name
				}
			}
			return names
		},
		// 路由器自己发起的连接(来源是本机 LAN / WAN 地址)要标出来,不当成局域网里的终端
		Self: system.SelfKind,
	})

	// 内核控制接口(Clash API)的转发:/api/controller/ 是 REST,/api/controller-ws/ 是 WebSocket;
	// 前端的代理、规则、连接、配置页和实时流量 / 日志都走这里。登录保护由全站的 Require 中间件统一管。
	// 按当前内核选配置文件:设备跑 mihomo 时读 mihomo.yaml(否则代理页 / 连接页 / 实时流量整片 502)
	controllerHandler := controllerproxy.New(controllerproxy.KernelResolver(cfg.ConfigDir,
		func() (string, error) { return system.ReadRouterKernel(cfg.RouterKernelFile()) }))
	// 520:手动页签判定以管理器当前计划为准;管理器计划还没载入(升级/恢复后 failover.json
	// 暂缺)时退回 config.meta 的 failover 计划与节点组存储里的 manual 页签,避免误拦手动页签。
	isManualLane := func(tag string) bool {
		if failoverMgr.IsManualLane(tag) {
			return true
		}
		if manualLaneInConfigMeta(cfg.ConfigDir, tag) {
			return true
		}
		if groups, err := groupsSvc.GroupsForReserve(context.Background()); err == nil {
			return manualLaneInGroups(groups, tag)
		}
		return false
	}
	controllerHandler.OnForbiddenSelectorSwitch(func(method, tag string) bool {
		return failover.InternalSwitchForbidden(method, tag, isManualLane)
	}).OnSelectorSwitchBefore(func(_ context.Context, group, choice string) {
		// 用户手动切换出站之前先取消命中的故障转移轮次(并等待进行中的 Select 收尾),
		// 这样旧轮次的自动切换不会在用户 PUT 之后把选择改回去。
		tags := []string{group}
		if choice != "" {
			tags = append(tags, choice)
		}
		failoverMgr.CancelForTags(tags)
	}).OnSelectorSwitch(func(ctx context.Context, group, choice string) {
		defer func() {
			// 手动切换成功:命中的故障转移组取消旧轮次并按新选择立刻安排一轮强制复查。
			tags := []string{group}
			if choice != "" {
				tags = append(tags, choice)
			}
			// 513:手动切换同样失效相关旧延迟缓存，后续自动组探测不复用切换前结果。
			latencyScheduler.InvalidateTags(failoverMgr.ExpandTags(tags))
			failoverMgr.RefreshForTags(tags)
			// 手动切换成功:让 DNS 方向开关立刻按新的选择翻面(原来靠 3 秒轮询,最长要等 3 秒)。
			flipSync.Trigger()
		}()
		// 内核已经切换成功:立即把选择写入快照并保留同值待生效保护(进行中的热更新旧结果不能覆盖),
		// 同时写回档案默认出口;2026-526 实测 .5 在 PUT 成功后快照 / 默认出口立刻生效。
		if err := selectionsStore.SetChoice(group, choice); err != nil {
			log.Warn("记录选择失败", "group", group, "choice", choice, "error", err)
			return
		}
		if choice != "" {
			builtin := builtinTagsNow(ctx)
			if _, err := profileSvc.PersistSelectionDefaults(ctx, map[string]any{group: choice}, builtin.Direct, builtin.Block); err != nil {
				log.Warn("把选择写回档案默认出口失败", "group", group, "error", err)
			}
		}
		// 触发一轮在线热更新:迁移选择并消费待生效项,同时刷新依赖选择方向的配置 / DNS。
		hotSvc.Request()
	})
	controllerapi.Register(srv.Mux(), controllerHandler)

	// 诊断包:版本 / 固件 / 服务状态 / 脱敏的运行配置和档案 / 最近日志,只读
	diagnosticsapi.Register(srv.Mux(), diagnosticsapi.Deps{Service: &diagnostics.Service{
		Version: appVersion, CoreService: cfg.CoreService, PanelService: cfg.PanelService,
		ConfigFile: filepath.Join(cfg.ConfigDir, "config.json"), Init: system.DetectInitHere(),
		KernelVersion: func(ctx context.Context) string { return singbox.ReadKernelVersion(ctx, cfg.SingBox).Version },
		ServiceStatus: svcCtl.Status,
		Profile:       profileSvc.Get,
		ConfigMeta: func() (map[string]any, error) {
			raw, err := os.ReadFile(filepath.Join(cfg.ConfigDir, "config.meta.json"))
			if err != nil {
				return nil, err
			}
			var m map[string]any
			if err := json.Unmarshal(raw, &m); err != nil {
				return nil, err
			}
			return m, nil
		},
		DNSHolders:  svcCtl.DetectDNSHolders,
		APIKeys:     apiKeySvc.Stats,
		TaskMetrics: taskmetrics.Snapshot,
		KernelFlip: func(ctx context.Context) map[string]any {
			raw, err := os.ReadFile(filepath.Join(cfg.ConfigDir, "config.meta.json"))
			if err != nil {
				return map[string]any{}
			}
			var meta map[string]any
			if json.Unmarshal(raw, &meta) != nil {
				return map[string]any{}
			}
			return diagnostics.BuildKernelFlip(meta, filepath.Join(cfg.DataDir, "flip"))
		},
		Versions: func(ctx context.Context) map[string]any {
			st := updateSvc.Status(ctx)
			mihomo := st.MihomoVersion
			for _, f := range strings.Fields(mihomo) {
				if len(f) > 1 && f[0] == 'v' && f[1] >= '0' && f[1] <= '9' {
					mihomo = f
					break
				}
			}
			commit := ""
			if bi, ok := debug.ReadBuildInfo(); ok {
				for _, s := range bi.Settings {
					if s.Key == "vcs.revision" {
						commit = s.Value
					}
				}
			}
			return map[string]any{
				"openBox": st.Version, "singBox": st.SingboxVersion, "mihomo": mihomo,
				"node": nil, "builtAt": st.BuiltAt, "sourceCommit": func() any {
					if commit == "" {
						return nil
					}
					return commit
				}(),
			}
		},
		Settings: func(ctx context.Context) map[string]any {
			p, err := profileSvc.Get(ctx)
			if err != nil {
				return nil
			}
			groups := []any{}
			if gp, err := groupsSvc.Get(ctx); err == nil && gp != nil {
				groups = gp.Groups
			}
			chains := []any{}
			if list, ok := p["chainProxies"].([]any); ok {
				for _, v := range list {
					m, _ := v.(map[string]any)
					node, _ := m["node"].(map[string]any)
					chains = append(chains, map[string]any{
						"name": m["name"], "upstream": m["upstream"], "enabled": m["enabled"] != false,
						"protocol": node["type"],
					})
				}
			}
			routes := []any{}
			if list, ok := p["clientRoutes"].([]any); ok {
				for _, v := range list {
					m, _ := v.(map[string]any)
					dns, _ := m["dns"].(map[string]any)
					u, _ := dns["url"].(string)
					c := map[string]any{}
					for k, x := range m {
						if k != "dns" {
							c[k] = x
						}
					}
					if u != "" {
						c["dnsConfigured"] = true
					}
					routes = append(routes, c)
				}
			}
			return map[string]any{
				"dns": p["dns"], "ipv6": p["ipv6"], "tun": p["tun"],
				"directForNodes": p["directForNodes"], "rejectQuic": p["rejectQuic"], "directBypass": p["directBypass"],
				"bypassPorts": p["bypassPorts"], "bypassPortsWhitelist": p["bypassPortsWhitelist"], "bypassPortsMode": p["bypassPortsMode"],
				"routing": p["routing"], "clientRoutes": routes, "testUrl": p["testUrl"],
				"testExpectedStatus": p["testExpectedStatus"], "nodeScoreWeights": p["nodeScoreWeights"],
				"bandwidth": p["bandwidth"], "autoRestart": p["autoRestart"], "unlockSchedule": p["unlockSchedule"],
				"groups": groups, "chainProxies": chains,
			}
		},
		Subscriptions: func() []any {
			recs, err := subsSvc.List(context.Background())
			if err != nil {
				return []any{}
			}
			out := make([]any, 0, len(recs))
			for _, r := range recs {
				links := []any{}
				if len(r.URLEntries) > 0 {
					for _, u := range r.URLEntries {
						links = append(links, map[string]any{"enabled": u.Enabled})
					}
				} else {
					n := len(r.URLs)
					if n == 0 && r.URL != "" {
						n = 1
					}
					for i := 0; i < n; i++ {
						links = append(links, map[string]any{"enabled": true})
					}
				}
				mode := "node"
				if r.Account != nil {
					mode = "login"
				} else if len(links) > 0 {
					mode = "subscription"
				}
				u, _ := r.NodeDNS["url"].(string)
				out = append(out, map[string]any{
					"id": r.ID, "name": r.Name, "enabled": r.Enabled, "mode": mode,
					"links": links, "autoUpdate": r.AutoUpdate, "bandwidthCheck": r.BandwidthCheck,
					"nodeDnsConfigured": u != "",
				})
			}
			return out
		},
		Measurements: func() map[string]any {
			out := map[string]any{}
			if bs, err := bandwidthSvc.Status(context.Background()); err == nil {
				pending := bs.PendingBySubscription
				if pending == nil {
					pending = map[string]int{}
				}
				out["bandwidth"] = map[string]any{
					"settings": bs.Settings, "nodes": bs.Nodes, "dailyBytes": bs.DailyBytes,
					"maxDailyBytesWithRetries": bs.MaxDailyBytesWithRetries,
					"todayDownloadedBytes":     bs.TodayDownloadedBytes,
					"todayAttemptCount":        bs.TodayAttemptCount,
					"degraded":                 bs.Nodes == 0,
					"running":                  bs.Running, "lastError": bs.LastError, "updatedAt": bs.UpdatedAt,
					"pendingBySubscription": pending,
				}
			} else {
				out["bandwidth"] = map[string]any{"pendingBySubscription": map[string]int{}}
			}
			plan, _ := failover.LoadPlan(failoverPlanPath)
			fst := failover.BuildStatusWith(context.Background(), plan, func(ctx context.Context) ([]singbox.KernelProxy, error) {
				return kctl.Proxies(ctx)
			}, failoverMgr)
			if v := configGeneratedAt(cfg.ConfigDir); v != "" {
				fst.Version = &v
			}
			out["failover"] = fst
			recs, _ := subsSvc.List(context.Background())
			details := ""
			if len(recs) > 0 {
				details = recs[0].ID
			}
			if nq, err := nqSvc.Query(context.Background(), nodequality.Query{
				Page: 1, PageSize: 1, Details: details, AllNodes: true,
			}); err == nil {
				out["nodeQuality"] = nq
			} else {
				out["nodeQuality"] = map[string]any{}
			}
			// 526:解锁检测调度快照(不含 main 额外给前端告警用的 hotApply* 字段)。
			if unlockSched != nil {
				ust := unlockSched.Status(context.Background())
				out["unlock"] = map[string]any{
					"active": ust.Active, "running": ust.Running, "progress": ust.Progress, "schedule": ust.Schedule,
					"lastRunAt": ust.LastRunAt, "nextRunAt": ust.NextRunAt, "dedupedNodes": ust.DedupedNodes,
					"dedupedChecks": ust.DedupedChecks, "correlatedHoldPlatforms": ust.CorrelatedHoldPlatforms,
					"lastError": ust.LastError, "policies": ust.Policies,
				}
			}
			return out
		},
		LastDeploy: func() any {
			st, err := deploySvc.State()
			if err != nil {
				return map[string]any{"error": err.Error()}
			}
			return st
		},
	}})

	// 系统时区:OpenWrt 走 uci + system reload,systemd 走 timedatectl;时区名单和 POSIX 时区串是内置的 IANA 数据
	timezoneapi.Register(srv.Mux(), timezoneapi.Deps{Service: tzSvc})

	// 恢复出厂设置:先停内核(先撤销 DNS 接管,停不下来就一份数据都不删),再逐项清数据,访问密码放最后(前面有失败就不清)。
	// 和部署互斥(部署在进行就回 409)。档案、节点组没存过就按随包默认算,删掉存的文件就是重新播种
	factoryWipes := []factoryreset.Step{
		{Name: "DNS 查询记录", Run: func(context.Context) error { qlog.Reset(); return nil }},
	}
	if trafficStore != nil {
		factoryWipes = append(factoryWipes, factoryreset.Step{Name: "流量统计", Run: func(context.Context) error { return trafficStore.Reset() }})
	}
	factoryWipes = append(factoryWipes,
		factoryreset.Step{Name: "故障转移检测", Run: func(context.Context) error { failoverMgr.SetPlan(nil); return nil }},
		factoryreset.RemoveFiles("故障转移计划", failoverPlanPath),
		factoryreset.RemoveFiles("生成的内核配置", filepath.Join(cfg.ConfigDir, "config.json"), deployer.PrevPath(), deployer.RejectedPath()),
		// 与上游 v0.1.511 实测一致：rulesets 与 geo-cache 保留，只清过滤名单和内容过滤文本。
		factoryreset.ClearDirs("过滤名单和内容过滤文本", filepath.Join(cfg.DataDir, "dns-filter"), filepath.Join(cfg.DataDir, "content-filter")),
		factoryreset.RemoveFiles("内核缓存", filepath.Join(cfg.DataDir, "cache.db")),
		// 订阅、节点、节点组、档案、面板设置、背景图、各种状态……全部 .json;访问密码留到最后,DNS 接管的记录是撤销用的、不删
		// 延迟历史现在有内存缓存,清库后同步丢弃缓存与未落盘脏数据,避免旧历史复活或被定时器写回。
		factoryreset.Step{Name: "已保存的数据", Run: func(context.Context) error {
			if _, err := st.Clear("auth", "dns-takeover"); err != nil {
				return err
			}
			nodeHistory.Reset()
			siteHistory.Reset()
			return nil
		}},
		// 面板设置刚被清空,按随包默认重新播种(上游 wipeAll 之后也再播一次):恢复出厂后面板还是
		// 上游那套默认外观,而不是前端代码里的出厂值(透明度 90 / 模糊 10 / 没有背景图)
		factoryreset.Step{Name: "面板默认设置", Run: func(context.Context) error { _, err := panelseed.Seed(st); return err }},
	)
	factoryresetapi.Register(srv.Mux(), factoryresetapi.Deps{Service: &factoryreset.Service{
		Services: svcCtl, CoreService: cfg.CoreService, DNS: dnsSync,
		Exclusive: func(fn func() error) error {
			err := deployer.Exclusive(fn)
			if errors.Is(err, singbox.ErrDeployBusy) {
				return factoryreset.ErrBusy
			}
			return err
		},
		Wipes: factoryWipes,
		Final: factoryreset.Step{Name: "访问密码和登录会话", Run: func(context.Context) error { return authMgr.Reset() }},
		Log:   log,
	}})

	// 紧急回滚到直连:撤销 DNS 接管 → 停内核 → 关开机自启,和部署互斥(前端没有调用,命令行 / 外部脚本用)
	rollbackapi.Register(srv.Mux(), rollbackapi.Deps{
		Services: svcCtl, DNS: dnsSync, Kind: initKind, CoreService: cfg.CoreService,
		Exclusive: func(fn func() error) error {
			err := deployer.Exclusive(fn)
			if errors.Is(err, singbox.ErrDeployBusy) {
				return rollbackapi.ErrBusy
			}
			return err
		},
		// 手动回滚之后,上一次部署的后台盯防就此作废(它会看到「没在跑」并当成晚崩)
		Invalidate: deploySvc.Invalidate,
	})

	// 激活和教程视频:没有对应概念,只回固定内容(DESIGN D9 和第 8 节),不保存任何东西
	activationapi.Register(srv.Mux(), activationapi.Deps{
		Version:      appVersion,
		RouterKernel: func() (string, error) { return system.ReadRouterKernel(cfg.RouterKernelFile()) },
		SingBoxVersion: func(ctx context.Context) string {
			return singbox.ReadKernelVersion(ctx, cfg.SingBox).Version
		},
		MihomoVersion: func(ctx context.Context) string {
			return singbox.ReadMihomoVersion(ctx, cfg.Mihomo).Version
		},
	})

	// 已知终端(只读):DHCP 租约里的设备,给「终端分流」选来源;流量里出现过的来源 IP 等 traffic* 做了再并进来
	// 共享网络:保存服务器前的端口检测(只读;自用端口 = 面板监听端口 + 内核固定端口 + 已部署配置里的非共享入站)
	serversapi.Register(srv.Mux(), serversapi.Deps{Ports: &portcheck.Checker{
		Servers: func(ctx context.Context) ([]portcheck.Server, error) {
			p, err := profileSvc.Get(ctx)
			if err != nil {
				return nil, err
			}
			return portcheck.ServersFromProfile(p), nil
		},
		Reserved:   []int{clientapp.PortOf(cfg.Listen), 7854, 53, 22, 80, 443}, // 与 462/511 的 RESERVED_PORTS 对齐；7854 是面板自己的 DNS 重写服务
		ConfigPath: filepath.Join(cfg.ConfigDir, "config.json"),
	},
		Reveal: func(ctx context.Context, id string) (profile.ServerSecret, error) {
			return profileSvc.RevealServer(ctx, id)
		},
		Audit:          func(e apikeys.AuditEntry) { apiKeySvc.RecordAudit(e) },
		SecretsEnabled: authMgr.AccessPasswordEnabled,
	})

	clientsapi.Register(srv.Mux(), clientsapi.Deps{
		List: func() []system.Client { return system.ReadDHCPLeases(system.DHCPLeaseFiles, time.Now()) },
		// 租约里没有的(静态 IP / 旁路由转发来的)也算已知终端:取最近 7 天流量里出现过的来源
		Sources: func() []string {
			if trafficStore == nil {
				return nil
			}
			return trafficStore.RecentSources(7)
		},
		Self: system.SelfKind,
	})

	// 客户端 App 页的信息:路由器标识、局域网地址与网段、地区分流、路由器名称。只读网卡和档案,
	// 路由器 ID 第一次读时生成并存进状态目录。本地分流的同步状态(client-config:开关、配对码、换码)也在这里;封包等私有约定另列条目
	// 内容过滤:规则集和脚本的快照(记录在 content-filter.json,每份文本另存 content-filter/<id>.txt),路由器只存不执行。
	// 同一个实例既给 content-filter* 接口用,也给本地分流的同步明文取启用集合的快照(同一把锁,拿到的是同一时刻的内容)
	contentFilterSvc := &contentfilter.Service{Store: st, Dir: filepath.Join(cfg.DataDir, "content-filter")}
	backupSvc.ContentFilter = contentFilterSvc
	clientAppSvc := &clientapp.Service{
		Store: st, Geo: geoStore, RulesetDir: filepath.Join(cfg.DataDir, "rulesets"), Profile: profileSvc.Get, LAN: system.LAN, PanelPort: clientapp.PortOf(cfg.Listen),
		ContentFilter:      func(ctx context.Context) (contentfilter.Snapshot, error) { return contentFilterSvc.Snapshot(ctx, 0) },
		ContentFilterBuilt: func(ctx context.Context) (*contentfilter.Built, error) { return contentFilterSvc.BuiltSnapshot(ctx, 0) },
		// 客户端那一份内核配置(config / flags / ruleFiles / directTag / failover / source / view):
		// 用部署同一个生成器 + 客户端补丁生成,再改写成客户端模板(见 internal/clientbuild)。
		BuildClient: func(ctx context.Context) (*clientapp.ClientBuilt, error) {
			b, err := (&clientbuild.Builder{
				Gen:      gen,
				Profiles: profileSvc.Get,
				Groups:   groupsSvc.Groups,
				Catalog:  subsSvc.Catalog,
				// 511:source.selections 取保存的选择快照(openbox/selections),与内核种类无关;
				// 待生效选择覆盖在快照上,避免客户端拿到刚被更新前的旧默认值。
				Selections: func(ctx context.Context) map[string]any {
					return selectionsStore.Effective()
				},
				Normalize: func(ctx context.Context, routing map[string]any) (clientbuild.Routing, error) {
					var out clientbuild.Routing
					if coreClient == nil {
						return out, nil
					}
					if err := coreClient.CallInto(ctx, "normalizeRouting", []any{routing}, &out); err != nil {
						return clientbuild.Routing{}, err
					}
					return out, nil
				},
				// 规则集链接的形状:按磁盘上已经编好的 list-<hash>*.srs 判断,不现拉网络
				RuleLists: func(ctx context.Context) (map[string]singbox.ListShape, error) {
					prof, err := profileSvc.Get(ctx)
					if err != nil {
						return nil, err
					}
					dir := filepath.Join(cfg.DataDir, "rulesets")
					out := map[string]singbox.ListShape{}
					for _, u := range singbox.CollectRuleURLs(prof["routing"]) {
						tag := policyentries.ListTagForURL(strings.TrimSpace(u))
						if tag == "" {
							continue
						}
						_, dErr := os.Stat(filepath.Join(dir, tag+".srs"))
						_, iErr := os.Stat(filepath.Join(dir, tag+"-ip.srs"))
						out[tag] = singbox.ListShape{Domain: dErr == nil, IP: iErr == nil}
					}
					return out, nil
				},
				Kernel:     func(ctx context.Context) string { return singbox.ReadKernelVersion(ctx, cfg.SingBox).Version },
				Geo:        geoStore,
				RulesetDir: filepath.Join(cfg.DataDir, "rulesets"),
				SingBox:    cfg.SingBox,
				TmpDir:     os.TempDir(),
			}).Build(ctx)
			if err != nil {
				return nil, err
			}
			flags := make([]any, len(b.Flags))
			for i, f := range b.Flags {
				flags[i] = f
			}
			return &clientapp.ClientBuilt{
				Config: b.Config, Flags: flags, RuleSets: b.RuleSets, RuleFiles: b.RuleFiles,
				DirectTag: b.DirectTag, Failover: b.Failover, Source: b.Source, View: b.View, Kernel: b.Kernel,
			}, nil
		},
		Version: appVersion,
		// 共享服务器换配对码:密码在档案里原子地换(读改写在档案的存储锁里),再走部署让新密码生效;部署和面板的「部署」共用同一份「最近一次部署」记录
		UpdateServer: func(ctx context.Context, id string, change func(map[string]any) error) (map[string]any, error) {
			out, err := profileSvc.UpdateServer(ctx, id, change)
			var ve *profile.ValidationError
			switch {
			case errors.Is(err, profile.ErrServerNotFound):
				return nil, clientapp.ErrServerNotFound
			case errors.As(err, &ve):
				return nil, &clientapp.InputError{Msg: ve.Msg}
			}
			return out, err
		},
		Deploy: func(ctx context.Context) clientapp.DeployResult {
			r := deploySvc.Run(ctx)
			return clientapp.DeployResult{OK: r.OK, Busy: r.Busy, Message: r.Message}
		},
		// 出口国家:只查询、不改任何设置,结果缓存在状态目录里(与 dns/region-detect 共用同一个判定器,
		// 和上游「两处用同一个 fetchEgressIp」一致)
		DetectEgress: egressDetector.Egress,
		Running: func(ctx context.Context) (bool, error) {
			info, err := svcCtl.Status(ctx, cfg.CoreService)
			if errors.Is(err, system.ErrNoInit) { // 面板不在路由器上(没有 procd / systemd):判断不可用,不是出错
				return false, clientapp.ErrUnavailable
			}
			return info.Running, err
		},
	}
	// 站点延迟 GET 用面板设置里的「测试站点」,与客户端页 / App 的 regions 用同一份
	clientTestSites = clientAppSvc.TestSites
	clientappapi.Register(srv.Mux(), clientappapi.Deps{Service: clientAppSvc, Config: clientAppSvc, File: clientAppSvc, Pair: clientAppSvc, Share: clientAppSvc, Devices: clientAppSvc, ShareDevices: clientAppSvc, Egress: clientAppSvc})
	// 启动 60 秒后补跑一次出口国家探测(上游 509 的行为):只更新缓存,失败不影响面板。
	go func() {
		time.Sleep(60 * time.Second)
		ectx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
		defer cancel()
		_, _ = clientAppSvc.DetectEgressCountry(ectx)
	}()

	contentfilterapi.Register(srv.Mux(), contentfilterapi.Deps{Service: contentFilterSvc})

	// 订阅分享记录 + 公开 /sub/<token> 下发
	subsharesapi.Register(srv.Mux(), subsharesapi.Deps{Service: subShareSvc})
	subpublicapi.Register(srv.Mux(), subpublicapi.Deps{Public: &subshare.Public{
		Shares: subShareSvc,
		Nodes:  subsSvc.NodesForShare,
		Sources: func(ctx context.Context, ids []string) ([]subshare.Source, error) {
			recs, err := subsSvc.List(ctx)
			if err != nil {
				return nil, err
			}
			byID := make(map[string]subs.Record, len(recs))
			for _, rec := range recs {
				byID[rec.ID] = rec
			}
			out := make([]subshare.Source, 0, len(ids))
			for _, id := range ids {
				if rec, ok := byID[id]; ok {
					out = append(out, subshare.Source{ID: id, Name: rec.Name, Content: rec.Content, Error: rec.FetchError})
				}
			}
			return out, nil
		},
	}})

	// 前端静态文件与前端路由回落;最后挂,/api 下的路径由各接口分组优先处理
	//
	// /api 精确路径单独挂前端入口页:上游 v0.1.509 实测 GET/POST /api 都是 200 + index.html
	// (静态回落挂在路由之前),而 /api/ 子树仍是纯文本 404(见 server.New)。不挂这个的话
	// ServeMux 会因为存在 "/api/" 而把 /api 301 到 /api/,与上游不一致。
	srv.Mux().Handle("/api", server.SPAHandler(cfg.WebDir))
	srv.Mux().Handle("/", server.StaticHandler(cfg.WebDir))

	// 再加一项:在线换出站(不重启内核)。起来先对一轮账 —— 面板停着时改过的、上次没换进去的,
	// 第一轮就补上(上游 createHotApplier 的 start → request);之后跟着档案 / 节点 / 节点组 / 订阅的
	// 改动攒批跑(1.5 秒)。退出时停掉攒批,正在跑的那一轮自己收尾。
	withHotApply := background
	background = func(ctx context.Context) func() {
		wait := func() {}
		if withHotApply != nil {
			wait = withHotApply(ctx)
		}
		stop := hotSvc.Start(ctx)
		return func() { wait(); stop() }
	}

	// 启动后台任务之外再加一项:先清上次异常退出遗留的 DNS 接管(内核正常就保留,内核不在了就撤销)。
	// 放在后台做:它要探测内核、必要时重启 dnsmasq,不拖慢面板的启动;退出时等它做完,别把 dnsmasq 留在半截
	traffic := background
	background = func(ctx context.Context) func() {
		wait := func() {}
		if traffic != nil {
			wait = traffic(ctx)
		}
		done := make(chan struct{})
		go func() {
			defer close(done)
			rctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Minute)
			defer cancel()
			dnsSync.Recover(rctx)
		}()
		return func() { wait(); <-done }
	}

	// 再加一项:虚拟终端。启动时(服务开始接请求之前)按固定名字清掉上次进程留下的命名空间、veth 与取址脚本。
	// 没有落盘记账,退出时也不拆(与上游 526 真机行为一致:面板 stop 之后残留还在,下次启动的这一步清掉)。
	withVTerm := background
	background = func(ctx context.Context) func() {
		wait := func() {}
		if withVTerm != nil {
			wait = withVTerm(ctx)
		}
		sweepVTerm(vterm, log)
		return wait
	}

	// 再加一项:故障转移检测循环,每秒让管理器看一遍各组(到时间的就开一轮检测);退出时等进行中的检测收尾
	withFailover := background
	background = func(ctx context.Context) func() {
		wait := func() {}
		if withFailover != nil {
			wait = withFailover(ctx)
		}
		done := make(chan struct{})
		go func() {
			defer close(done)
			tick := time.NewTicker(time.Second)
			defer tick.Stop()
			for {
				select {
				case <-ctx.Done():
					failoverMgr.Wait()
					return
				case <-tick.C:
					failoverMgr.Step(ctx)
				}
			}
		}()
		return func() { wait(); <-done }
	}

	// 再加一项:DNS 重写服务(配置里 dns-rewrite 服务器 127.0.0.1:7854 指向的就是它)。规则现取自档案;
	// 域名型规则的目标域名经内核的 DNS 入站(127.0.0.1:7853)解析,这样目标域名也走完整的 DNS 规则。端口被占用只记警告,不影响面板
	withRewrite := background
	background = func(ctx context.Context) func() {
		wait := func() {}
		if withRewrite != nil {
			wait = withRewrite(ctx)
		}
		done := make(chan struct{})
		go func() {
			defer close(done)
			if err := dnsRewriteSrv.Run(ctx); err != nil {
				log.Warn("DNS 重写服务没能监听,配置里有重写规则时这些域名会解析失败", "addr", dnsrewrite.DefaultAddr, "error", err)
			}
		}()
		return func() { wait(); <-done }
	}

	// 再加一项:跟读 dnsmasq 查询日志,并定期把记录和统计落盘(退出时等它写完)
	withLog := background
	background = func(ctx context.Context) func() {
		wait := func() {}
		if withLog != nil {
			wait = withLog(ctx)
		}
		done := make(chan struct{})
		go func() { defer close(done); dnsqlog.Run(ctx, qlog, cfg.DNSQueryLog, st, 0, nil) }()
		return func() { wait(); <-done }
	}

	// 再加一项:订阅定时更新(只更新节点,不自动部署、不重启内核;退出时等它停下)
	withLogged := background
	background = func(ctx context.Context) func() {
		wait := func() {}
		if withLogged != nil {
			wait = withLogged(ctx)
		}
		done := make(chan struct{})
		go func() { defer close(done); subs.NewScheduler(subsSvc).Run(ctx) }()
		go bandwidthSvc.Loop(ctx)
		flipDone := make(chan struct{})
		go func() { defer close(flipDone); flipSync.Run(ctx) }()
		// 内核看门狗(511):独立观察内核是否异常停机;ctx 取消即退出
		watchDone := make(chan struct{})
		go func() { defer close(watchDone); kernelWatchdog.Run(ctx) }()
		nqDone := make(chan struct{})
		go func() { defer close(nqDone); nqSvc.Run(ctx) }() // 退出前会再写一次盘,要等它
		probeDone := make(chan struct{})
		go func() { defer close(probeDone); latencyScheduler.Run(ctx) }()
		unlockDone := make(chan struct{})
		go func() {
			defer close(unlockDone)
			unlockSched.Start()
			<-ctx.Done()
			unlockSched.Stop()
		}()
		return func() {
			wait()
			<-done
			<-nqDone
			<-probeDone
			<-watchDone
			<-flipDone
			<-unlockDone
		}
	}

	// 再加一项:定时读内核把自动择优组测出的新结果记进延迟历史(只读内核、只在有新结果时写盘)
	withSubs := background
	background = func(ctx context.Context) func() {
		wait := func() {}
		if withSubs != nil {
			wait = withSubs(ctx)
		}
		done := make(chan struct{})
		go func() { defer close(done); nodeHistory.Collect(ctx, 0) }()
		return func() { wait(); <-done }
	}
	// 再加一项:系统资源后台采样。上游是每秒采一次的常驻循环(CPU 使用率的窗口就是这 1 秒),
	// 请求只读缓存;ctx 取消即退出,不用等它
	withHistory := background
	background = func(ctx context.Context) func() {
		wait := func() {}
		if withHistory != nil {
			wait = withHistory(ctx)
		}
		sysresSvc.Start(ctx)
		return wait
	}
	// 最后:等后台采集(含 Collect / 延迟调度器)都停下来后,把延迟历史尚未到防抖时间的脏数据补写盘。
	// 同时挂上 SQLite 后台维护循环：30s 检查 WAL 截断、180s 做空洞回收，ctx 取消即退出。
	withResources := background
	background = func(ctx context.Context) func() {
		wait := func() {}
		if withResources != nil {
			wait = withResources(ctx)
		}
		maintenanceDone := make(chan struct{})
		go func() {
			defer close(maintenanceDone)
			store.RunMaintenanceLoop(ctx, cfg.DataDir, log)
		}()
		return func() {
			wait()
			<-maintenanceDone
			if err := nodeHistory.Close(); err != nil {
				log.Warn("延迟历史落盘失败", "error", err)
			}
			if err := siteHistory.Close(); err != nil {
				log.Warn("站点延迟历史落盘失败", "error", err)
			}
		}
	}
	return srv, background, nil
}

// checkCore 启动时握手一次,只记日志:核心已随面板进程内链接(core/engine,与 526 同款,不再有
// openbox-core 子进程),握手失败只说明构建有问题,面板其它功能(登录、设置)照常可用。
func checkCore(log *slog.Logger) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	info, err := core.New("", core.WithInProcess(coreengine.Invoke)).Hello(ctx)
	if err != nil {
		log.Warn("进程内核心握手失败", "err", err)
		return
	}
	log.Info("进程内核心可用", "implementation", info.Implementation, "protocol", info.Protocol, "build", info.BuildID)
}

// platformName 把服务管理器类型换成内核装配用的平台名(上游 platform 的取值只有 openwrt / systemd / container)。
func platformName(kind system.InitKind) string {
	if kind == system.InitOpenWrt {
		return "openwrt"
	}
	if kind == system.InitSystemd {
		return "systemd"
	}
	return "linux"
}

// profileServers 把档案里的共享网络服务器取成 []map[string]any —— 防火墙按它放行 WAN 端口
// (下游 system.ApplyFirewall 自己跳过 mixed 和 enabled=false 的)。
func profileServers(prof map[string]any) []map[string]any {
	list, _ := prof["servers"].([]any)
	out := make([]map[string]any, 0, len(list))
	for _, it := range list {
		if m, ok := it.(map[string]any); ok {
			out = append(out, m)
		}
	}
	return out
}

// initdPath 给出内核服务脚本的路径,只用来确认它存在(第 4 步的 system 一项)。
func initdPath(kind system.InitKind, service string) string {
	switch kind {
	case system.InitOpenWrt:
		return filepath.Join("/etc/init.d", service)
	case system.InitSystemd:
		return filepath.Join("/etc/systemd/system", service+".service")
	}
	return ""
}

// firstLayerBuilder 包一层 sing-box 的构建器:配置生成之后补算 config.meta.json 的 firstLayer。
// 部署走的是 singbox.ListedBuilder(带规则集链接问题的版本),不经过 kernelgen.SingboxBuild,
// 所以在这里补;空壳 / 老调用方不接这一步也不影响部署。
type firstLayerBuilder struct {
	inner   singbox.ListedBuilder
	gen     *kernelgen.Generator
	onBuilt func(*singbox.Built)
}

func (b firstLayerBuilder) Build(ctx context.Context) (*singbox.Built, error) {
	built, err := b.inner.Build(ctx)
	if err != nil {
		return nil, err
	}
	if b.gen != nil {
		if err := b.gen.FillSingboxFirstLayer(ctx, built); err != nil {
			return nil, err
		}
	}
	if b.onBuilt != nil {
		b.onBuilt(built)
	}
	return built, nil
}

func (b firstLayerBuilder) BuildPatch(ctx context.Context, patch map[string]any) (*singbox.Built, error) {
	built, err := b.inner.BuildPatch(ctx, patch)
	if err != nil {
		return nil, err
	}
	if b.gen != nil {
		if err := b.gen.FillSingboxFirstLayer(ctx, built); err != nil {
			return nil, err
		}
	}
	if b.onBuilt != nil {
		b.onBuilt(built)
	}
	return built, nil
}

type configMetaCacheEntry struct {
	modTime int64
	size    int64
	value   string
}

var configMetaCache sync.Map // dir -> configMetaCacheEntry

// configGeneratedAt 读 config.meta.json 的 generatedAt,供故障转移状态和诊断包使用。
// 元数据文件不变时复用结果:概览页每次刷新都会查 failover/status,
// 直接整文件反序列化 map 实测每次约 14ms CPU。
func configGeneratedAt(dir string) string {
	if dir == "" {
		return ""
	}
	path := filepath.Join(dir, "config.meta.json")
	fi, err := os.Stat(path)
	if err != nil {
		configMetaCache.Delete(dir)
		return ""
	}
	if v, ok := configMetaCache.Load(dir); ok {
		if e := v.(configMetaCacheEntry); e.modTime == fi.ModTime().UnixNano() && e.size == fi.Size() {
			return e.value
		}
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	var m struct {
		GeneratedAt string `json:"generatedAt"`
	}
	if json.Unmarshal(b, &m) != nil {
		return ""
	}
	val := m.GeneratedAt
	if val == "" {
		// 旧部署没有 generatedAt 时用元数据文件的修改时间兜底,保证 511 的 version 不为 null。
		val = fi.ModTime().UTC().Format(time.RFC3339Nano)
	}
	configMetaCache.Store(dir, configMetaCacheEntry{modTime: fi.ModTime().UnixNano(), size: fi.Size(), value: val})
	return val
}

// failoverManagerWithProbes 把故障转移管理器的状态与自动组后台探测调度器的状态合并,
// 对应 511/462 里自动优选与故障转移共用一套 probeCoordinator 的口径。
type failoverManagerWithProbes struct {
	*failover.Manager
	probes *latencyprobe.Scheduler
}

func rounded2(v float64) float64 { return math.Round(v*100) / 100 }

func (w *failoverManagerWithProbes) ProbeStats() (int, int) {
	a, b := w.Manager.ProbeStats()
	c, d := w.probes.ProbeStats()
	return a + c, b + d
}

func (w *failoverManagerWithProbes) ProbeLanes() (int, int) {
	a, b := w.Manager.ProbeLanes()
	c, d := w.probes.ProbeLanes()
	return a + c, b + d
}

func (w *failoverManagerWithProbes) DemandPerSec() float64 {
	return rounded2(w.Manager.DemandPerSec() + w.probes.DemandPerSec())
}

func (w *failoverManagerWithProbes) ProbeThroughput() *float64 {
	m := w.Manager.ProbeThroughput()
	s := w.probes.ProbeThroughput()
	if m == nil && s == nil {
		return nil
	}
	var total float64
	if m != nil {
		total += *m
	}
	if s != nil {
		total += *s
	}
	v := rounded2(total)
	return &v
}

func (w *failoverManagerWithProbes) ProbeBacklog() *float64 {
	m := w.Manager.ProbeBacklog()
	s := w.probes.ProbeBacklog()
	if m == nil {
		return s
	}
	if s != nil && *s > *m {
		return s
	}
	return m
}

// lastSingboxBuilt 记住最近一次 sing-box 部署构建的产物(Built),给写 sing-box config.meta.json
// 补 dnsRuleOwners / dnsPolicyClasses / dnsPolicyMembers 用(部署流程内部 Build,结果不外露)。
var (
	lastSingboxBuiltMu sync.Mutex
	lastSingboxBuilt   *singbox.Built
)

func setLastSingboxBuilt(b *singbox.Built) {
	lastSingboxBuiltMu.Lock()
	lastSingboxBuilt = b
	lastSingboxBuiltMu.Unlock()
}

func getLastSingboxBuilt() *singbox.Built {
	lastSingboxBuiltMu.Lock()
	defer lastSingboxBuiltMu.Unlock()
	return lastSingboxBuilt
}

// recordingMihomoBuilder 记住最近一次 mihomo 构建的产物,给部署路径写 config.meta.json 用。
type recordingMihomoBuilder struct{ inner kernelgen.MihomoBuilder }

func (b recordingMihomoBuilder) BuildMihomo(ctx context.Context) (*mihomo.BuildResult, error) {
	res, err := b.inner.BuildMihomo(ctx)
	if err == nil && res != nil {
		setLastMihomoBuilt(res)
	}
	return res, err
}

func (b recordingMihomoBuilder) BuildMihomoPatch(ctx context.Context, patch map[string]any) (*mihomo.BuildResult, error) {
	res, err := b.inner.BuildMihomoPatch(ctx, patch)
	if err == nil && res != nil {
		setLastMihomoBuilt(res)
	}
	return res, err
}

var (
	lastMihomoBuiltMu sync.Mutex
	lastMihomoBuilt   *mihomo.BuildResult
)

func setLastMihomoBuilt(r *mihomo.BuildResult) {
	lastMihomoBuiltMu.Lock()
	lastMihomoBuilt = r
	lastMihomoBuiltMu.Unlock()
}

func getLastMihomoBuilt() *mihomo.BuildResult {
	lastMihomoBuiltMu.Lock()
	defer lastMihomoBuiltMu.Unlock()
	return lastMihomoBuilt
}

// readMetaMap 读当前 config.meta.json。
func readMetaMap(dir string) map[string]any {
	if dir == "" {
		return nil
	}
	b, err := os.ReadFile(filepath.Join(dir, "config.meta.json"))
	if err != nil {
		return nil
	}
	var m map[string]any
	if json.Unmarshal(b, &m) != nil {
		return nil
	}
	return m
}

// manualLaneInConfigMeta 从 config.meta.json 的 failover 计划识别手动选择页签(520 fallback)。
func manualLaneInConfigMeta(dir, tag string) bool {
	meta := readMetaMap(dir)
	if meta == nil {
		return false
	}
	raw, ok := meta["failover"]
	if !ok || raw == nil {
		return false
	}
	plan, err := failover.ParsePlan(raw)
	if err != nil {
		return false
	}
	return failover.ManualLaneInPlan(plan, tag)
}

// manualLaneInGroups 从节点组存储(规范化后的 groups)里识别 manual:true 的故障转移页签:
// core 给手动页签生成的内部 selector tag 是 __fo:<groupID>:<laneID>。
func manualLaneInGroups(groups []any, tag string) bool {
	for _, item := range groups {
		g, _ := item.(map[string]any)
		if g == nil {
			continue
		}
		if derived, _ := g["derived"].(bool); derived {
			continue
		}
		id, _ := g["id"].(string)
		if id == "" {
			continue
		}
		lanes, _ := g["lanes"].([]any)
		for _, li := range lanes {
			l, _ := li.(map[string]any)
			if l == nil {
				continue
			}
			if manual, _ := l["manual"].(bool); !manual {
				continue
			}
			laneID, _ := l["id"].(string)
			if laneID != "" && "__fo:"+id+":"+laneID == tag {
				return true
			}
		}
	}
	return false
}

// mergedFirstLayer 组装写进新元数据的 firstLayer:
// 现有元数据里由 DNS 接管写的 dnsForward* / dnsMode 保留,其余用这次构建的 firstLayer
// (部署时现有那份已是合并好的,结果不变;切换内核时旧 firstLayer 是另一个内核的键集,
// 只取 DNS 转发那几个键再盖上新内核的键,与上游一致)。
func mergedFirstLayer(cur map[string]any, built map[string]any) map[string]any {
	curFL, _ := cur["firstLayer"].(map[string]any)
	// 没有这次构建的 firstLayer(部署路径 mihomo 的那份已由部署流程写进现有元数据):原样保留。
	if len(built) == 0 {
		return curFL
	}
	out := map[string]any{}
	for k, v := range curFL {
		if strings.HasPrefix(k, "dnsForward") || k == "dnsMode" {
			out[k] = v
		}
	}
	for k, v := range built {
		out[k] = v
	}
	return out
}

// Package service 实现 /api/openbox/service/* 和 /api/openbox/kernel/version:
// 查询、启动、停止、重启、开机自启 sing-box,以及读内核版本。
// 这里只做「服务控制」;启动 / 重启时「生成配置 → 校验 → 重启 → 确认在跑」的完整部署流程另做(STATUS.md M1)。
package service

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"time"

	"github.com/timeflysoon/Open-Box/backend/internal/dnssync"
	"github.com/timeflysoon/Open-Box/backend/internal/httpx"
	"github.com/timeflysoon/Open-Box/backend/internal/singbox"
	"github.com/timeflysoon/Open-Box/backend/internal/system"
)

// stopWaitForDeploy 是「停止」等正在跑的那次部署收手的最长时间:部署在检查点上退出,通常几百
// 毫秒;等这么久还没退,说明它卡在某个不做检查点的长操作里(拉规则集),照常往下停。
const stopWaitForDeploy = 10 * time.Second

// stopWaitForKernel 对齐 462/526 的停止等待:procd stop 异步收尾,不等内核真正退出就回成功,
// 紧接着的状态查询仍会看到 running(而 5s 整体缓存会把它再放大)。超时按上游文案回 ok:false。
const stopWaitForKernel = 20 * time.Second

type stopWaiter interface {
	WaitStopped(ctx context.Context, name string, timeout time.Duration) bool
}

// Controller 是服务控制的最小接口(*system.Services 实现它),测试里换假的。
type Controller interface {
	Status(ctx context.Context, name string) (system.ServiceInfo, error)
	Do(ctx context.Context, name, action string) (system.ActionResult, error)
}

// ConflictFinder 找出正在运行的其它代理服务(*system.ConflictDetector 实现它),测试里换假的。
type ConflictFinder interface {
	Find(ctx context.Context) ([]system.Conflict, error)
}

// PendingFinder 判断「配置改了、内核还没用上」(*singbox.Applied 实现它),测试里换假的。
type PendingFinder interface {
	Pending(ctx context.Context) (singbox.PendingRestart, error)
}

// DNSSync 把 DNS 接管接进内核的启停(*dnssync.Coordinator 满足),测试里换假的。
type DNSSync interface {
	BeforeKernelStop(ctx context.Context) error
	AfterKernelStart(ctx context.Context) (dnssync.Result, error)
}

// Deployer 跑一次完整部署(生成配置 → 校验 → 原子替换 → 重启 → 健康检查 → 失败回滚)。
// *deploykernel.Deployer 满足(经 deploystate.Service 包一层)。
//
// 为什么服务接口需要它:面板上只有「启动 / 停止 / 重启」三个按钮,界面文案写的是
// 「启动 / 重启按当前设置重新生成配置」。如果这里只做 init.d restart,重启就是让内核重读
// 磁盘上的旧配置——改了节点或分流,点多少次重启都不会生效(真机实测:mihomo.yaml 停在几天前,
// 面板里 12 个节点,内核里只有 2 个)。所以 start / restart 一律先部署。
type Deployer interface {
	Run(ctx context.Context) singbox.DeployResult
}

// watchCanceller 是「有人手动动了内核,后台盯防的结论就别再写了」能做的事
// (*deploystate.Service 满足)。停止内核时用它作废正在跑的那次盯防:
// 不然盯防会把「用户自己停的」当成晚崩,回滚一次还把最近一次部署状态改成失败。
type watchCanceller interface {
	Invalidate()
}

// deployStopper 在停止内核时「先把正在跑的那次部署叫停,再等它收手」(上游 api/service.mjs:
// cancelPendingDeploys() 之后 runExclusive(...),停止和部署走同一个队列)。
//
// 只做 Invalidate 不够:部署是同步函数,不收手的话它会在停止之后接着把内核拉起来、还要
// 打开开机自启 —— 用户看到「已停止」,刷新一下又变成运行中。把 stopGen 加一之后,部署在下一个
// 检查点就退出(见 internal/deploycancel),WaitIdle 等它退到锁外面再动内核。
// *deploystate.Service 满足。
type deployStopper interface {
	Invalidate()
	WaitIdle(ctx context.Context, timeout time.Duration) bool
}

// Deps 是本分组的依赖。
type Deps struct {
	Services    Controller
	Conflicts   ConflictFinder // 为空 = 不检测,conflicts 恒为空数组
	Pending     PendingFinder  // 为空 = 不判断,pendingRestart 恒为「没有」
	DNS         DNSSync        // 为空 = 不管 DNS 接管;非空 = 停 / 重启内核前先撤销接管,起 / 重启后按 dns.mode 对齐
	Deploy      Deployer       // 为空 = start / restart 退回纯服务控制(老行为,不生成配置)
	Kind        system.InitKind
	CoreService string // sing-box 的服务名
	PanelName   string // 后端自己的服务名(只查开机自启)
	SingBox     string // sing-box 可执行文件
	Mihomo      string // Mihomo 可执行文件;空 = 不提供 Mihomo(mihomoAvailable 恒为 false)
	KernelFile  string // 路由器内核选择文件(<ConfigDir>/router-kernel);空 = 一直是 sing-box
	Arch        string // 空 = runtime.GOARCH
	// Container 返回容器自检结果;为空 = 不探测(服务状态里不出现 container)。
	// 只在 Docker 里跑时由 main.go 接上 system.ProbeContainer。
	Container func(ctx context.Context) *system.ContainerCheck
	// StatusCache 可选:非空时 GET service/status 走 5s 整体响应缓存(对齐 526)。
	// 为空(单测/未注入)= 每次现算,行为与旧版一致。
	StatusCache *StatusCache
}

// Register 把接口挂到 mux 上。
func Register(mux *http.ServeMux, d Deps) {
	if d.Arch == "" {
		d.Arch = clientArch(runtime.GOARCH)
	}
	mux.HandleFunc("/api/openbox/service/status", httpx.Methods(map[string]http.HandlerFunc{
		http.MethodGet: d.status,
	}))
	mux.HandleFunc("/api/openbox/service/core/{action}", httpx.Methods(map[string]http.HandlerFunc{
		http.MethodPost: d.action,
	}))
	mux.HandleFunc("/api/openbox/kernel/version", httpx.Methods(map[string]http.HandlerFunc{
		http.MethodGet: d.kernelVersion,
	}))
}

// kernelVersionResponse 是 GET /api/openbox/kernel/version:当前内核的版本加「安装包里有没有 Mihomo」。
// 前端只在带了 kernel 字段时才显示内核切换框(KernelPage.vue),见 STATUS.md 双内核。
type kernelVersionResponse struct {
	Kernel string `json:"kernel"`
	singbox.KernelVersion
	MihomoAvailable bool `json:"mihomoAvailable"`
	MihomoInstalled bool `json:"mihomoInstalled"`
}

func (d Deps) kernelVersion(w http.ResponseWriter, r *http.Request) {
	kernel, err := system.ReadRouterKernel(d.KernelFile)
	if err != nil {
		httpx.Error(w, http.StatusInternalServerError, err.Error())
		return
	}
	resp := kernelVersionResponse{Kernel: kernel}
	if kernel == system.KernelMihomo {
		resp.KernelVersion = singbox.ReadMihomoVersion(r.Context(), d.Mihomo)
	} else {
		resp.KernelVersion = singbox.ReadKernelVersion(r.Context(), d.SingBox)
		// 511 的 /kernel/version 对 sing-box 返回首行(sing-box version X.Y.Z)，与 mihomo 返回首行对称；
		// 解析后的短版本号只给 update/status 等内部使用，这里不要覆盖成短版本。
		if line, _, _ := strings.Cut(resp.KernelVersion.Raw, "\n"); strings.TrimSpace(line) != "" {
			resp.KernelVersion.Version = strings.TrimSpace(line)
		}
	}
	if d.Mihomo != "" {
		_, lookErr := exec.LookPath(d.Mihomo)
		resp.MihomoAvailable = lookErr == nil
		resp.MihomoInstalled = resp.MihomoAvailable
	}
	httpx.JSONSorted(w, http.StatusOK, resp)
}

// coreInfo 是服务状态里的内核项:服务信息加当前选中的内核(sing-box / mihomo;选择文件无效时不带)。
type coreInfo struct {
	system.ServiceInfo
	Kernel string `json:"kernel,omitempty"`
}

type panelInfo struct {
	Running bool   `json:"running"`
	Raw     string `json:"raw"`
}

type statusResponse struct {
	Core                coreInfo          `json:"core"`
	Panel               panelInfo         `json:"panel"`
	Conflicts           []system.Conflict `json:"conflicts"`
	ConflictAutoStopped bool              `json:"conflictAutoStopped"`
	OSRelease           string            `json:"osRelease"`
	Platform            string            `json:"platform"`
	Arch                string            `json:"arch"`
	// 配置改了、内核还没用上的部分:内核在运行、且和上次成功部署时的输入不一样才有。
	// 要部署一次(POST /api/openbox/deploy)才会清掉;单纯的重启只是让内核重读磁盘上的旧配置,不会。
	PendingRestart pending `json:"pendingRestart"`
	// 在 Docker 容器里跑时才有:容器自检结果(Docker 卡片与「系统提示」的容器告警都用它)。
	// 不在容器里就是不出现这个键,前端按没有处理。
	Container *system.ContainerCheck `json:"container,omitempty"`
}

type pending struct {
	Pending bool     `json:"pending"`
	Reasons []string `json:"reasons"`
	// 具体改了什么的明细码(对齐上游 v0.1.486);空数组 = 只知道原因,前端按 reasons 显示
	Details []string `json:"details"`
}

type snapshotReader interface {
	ReadProcSnapshot() *system.ProcSnapshot
}

type snapshotController interface {
	StatusWithSnapshot(ctx context.Context, name string, snap *system.ProcSnapshot) (system.ServiceInfo, error)
}

type snapshotConflictFinder interface {
	FindWithSnapshot(ctx context.Context, snap *system.ProcSnapshot) ([]system.Conflict, error)
}

func (d Deps) invalidateStatusCache() {
	if d.StatusCache != nil {
		d.StatusCache.Invalidate()
	}
}

func (d Deps) status(w http.ResponseWriter, r *http.Request) {
	cacheable := d.StatusCache != nil && d.Kind != system.InitNone && d.Services != nil
	var cacheGen uint64
	if cacheable {
		if cached, gen, ok := d.StatusCache.lookup(); ok {
			httpx.JSONSorted(w, http.StatusOK, cached)
			return
		} else {
			cacheGen = gen
		}
	}
	resp := statusResponse{
		Conflicts:      []system.Conflict{},
		Platform:       string(d.Kind),
		Arch:           d.Arch,
		PendingRestart: pending{Reasons: []string{}, Details: []string{}},
		// 后端自己:能回答这个请求就是在运行
		Panel:     panelInfo{Running: true, Raw: "running\n"},
		OSRelease: osRelease(),
	}
	if d.Kind == system.InitNone || d.Services == nil {
		// 没有服务管理器:不是错误,界面按「没在跑」显示,并在 raw 里说明
		resp.Core = coreInfo{ServiceInfo: system.ServiceInfo{Raw: "unsupported"}, Kernel: d.selectedKernel()}
		httpx.JSONSorted(w, http.StatusOK, resp)
		return
	}
	// 526 的一次 service/status 只读一次进程快照:内核运行时长与插件/独立代理冲突共用它。
	// 只在 OpenWrt 下读(与 ConflictDetector 的生效平台一致);fake Services 不实现 snapshotReader 时为 nil。
	var snap *system.ProcSnapshot
	if d.Kind == system.InitOpenWrt {
		if sr, ok := d.Services.(snapshotReader); ok {
			snap = sr.ReadProcSnapshot()
		}
	}
	var core system.ServiceInfo
	var err error
	if snap != nil {
		if sc, ok := d.Services.(snapshotController); ok {
			core, err = sc.StatusWithSnapshot(r.Context(), d.CoreService, snap)
		} else {
			core, err = d.Services.Status(r.Context(), d.CoreService)
		}
	} else {
		core, err = d.Services.Status(r.Context(), d.CoreService)
	}
	if err != nil {
		// 脚本缺失是最常见的一种(卸载脚本 rm -f 删掉了 /etc/init.d/openbox),单独说清楚。
		// 另外原来的文案写死「sing-box」,可这里查的是配置里的服务名,内核换成 mihomo 时是误导。
		var miss *system.MissingScriptError
		if errors.As(err, &miss) {
			// 措辞与上游一致:「缺少 Open-Box 内核服务脚本 <路径>」。
			// 后面那句「重新运行安装脚本即可补回」留给能照做的人看,不塞进错误原文。
			httpx.Error(w, http.StatusInternalServerError,
				"缺少 Open-Box 内核服务脚本 "+miss.Path+";重新运行安装脚本即可补回")
			return
		}
		httpx.Error(w, http.StatusInternalServerError, "查询 "+d.CoreService+" 服务状态失败: "+err.Error())
		return
	}
	resp.Core = coreInfo{ServiceInfo: core, Kernel: d.selectedKernel()}
	// 与其它代理服务冲突的检测:尽力而为,查不到就当没有,不让它拖垮状态接口
	if d.Conflicts != nil {
		var found []system.Conflict
		if cf, ok := d.Conflicts.(snapshotConflictFinder); ok {
			found, _ = cf.FindWithSnapshot(r.Context(), snap)
		} else {
			found, _ = d.Conflicts.Find(r.Context())
		}
		if len(found) > 0 {
			resp.Conflicts = found
		}
	}
	// 待重启:内核没在运行就没有「还没生效」一说,不算;判断失败当作没有(与 conflicts 一样,不让它拖垮状态接口)
	if d.Pending != nil && core.Running {
		if p, err := d.Pending.Pending(r.Context()); err != nil {
			slog.Debug("判断待重启失败", "error", err)
		} else if p.Pending {
			resp.PendingRestart = pending{Pending: true, Reasons: append([]string{}, p.Reasons...), Details: append([]string{}, p.Details...)}
		}
	}
	// 容器自检:只在容器里跑时才有(不在容器里 ProbeContainer 返回 nil,这个键就不出现)
	if d.Container != nil {
		resp.Container = d.Container(r.Context())
	}
	if cacheable {
		d.StatusCache.store(resp, cacheGen)
	}
	httpx.JSONSorted(w, http.StatusOK, resp)
}

// selectedKernel 读选中的内核;选择文件读不了 / 无效就不带这个字段(不让它拖垮状态接口)。
func (d Deps) selectedKernel() string {
	k, err := system.ReadRouterKernel(d.KernelFile)
	if err != nil {
		slog.Warn("读取内核选择失败", "error", err)
		return ""
	}
	return k
}

// actionResponse 是 ActionResult 加一句可选的 DNS 说明(前端按 ok / stderr 显示,多出的字段会被忽略)。
type actionResponse struct {
	system.ActionResult
	DNSNote string `json:"dnsNote,omitempty"`
}

// dnsBudget 是 DNS 接管那一步的总时限(撤销 / 对齐各自还有更细的超时)。
const dnsBudget = 2 * time.Minute

func (d Deps) action(w http.ResponseWriter, r *http.Request) {
	if d.Kind == system.InitNone || d.Services == nil {
		httpx.Error(w, http.StatusServiceUnavailable, system.ErrNoInit.Error())
		return
	}
	action := r.PathValue("action")
	// DNS 接管的撤销和对齐一旦开始就要做完:请求断开不能把 dnsmasq 留在指着一个停了的内核的状态
	dctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), dnsBudget)
	defer cancel()

	// 启动 / 重启 = 用当前设置重新生成配置并应用。这是界面上「启动 / 重启按当前设置重新生成配置」
	// 那句承诺的实现点:自己走一遍部署(生成 → 校验 → 替换 → 重启 → 健康检查 → 回滚),
	// 而不是只 init.d restart 让内核重读旧文件。停止仍然是纯服务控制。
	//
	// DNS 接管不用在这里额外处理:部署流程自己会在重启内核之前按 dns.mode 接管、失败回滚到直连
	// (singbox/mihomo.Deployer 的 AfterWrite / Rollback),这里再撤一次是重复动作。
	if d.Deploy != nil && (action == "start" || action == "restart") {
		d.deployForAction(w, r, action)
		return
	}

	// 停 / 重启之前先撤销接管:内核停了而 dnsmasq 还指着它,整个局域网就没有 DNS。撤销不成功就不动内核。
	// 走部署那条路时不需要(部署自己会撤、起来后再对齐),所以这里只覆盖「纯服务控制」的分支。
	if d.DNS != nil && (action == "stop" || action == "restart") {
		if err := d.DNS.BeforeKernelStop(dctx); err != nil {
			httpx.Error(w, http.StatusInternalServerError, "为安全起见没有"+actionVerb(action)+"内核: "+err.Error())
			return
		}
	}
	// 手动停内核:先叫停正在跑的那次部署与它的后台盯防,再等部署收手。
	// 不做这一步,「停止」会被排在它前面的旧部署顶掉 —— 停止报成功,旧部署随后照样把内核拉起来、
	// 打开自启(上游注释里点名的那个场景)。
	if action == "stop" {
		if c, ok := d.Deploy.(deployStopper); ok {
			c.Invalidate()
			// 等它在检查点上退出:通常几百毫秒。等不到也照常停 —— 用户点的是停止,
			// 不能被一次卡住的部署挡住。
			c.WaitIdle(dctx, stopWaitForDeploy)
		} else if c, ok := d.Deploy.(watchCanceller); ok {
			c.Invalidate()
		}
	}
	res, err := d.Services.Do(r.Context(), d.CoreService, action)
	if err == nil && res.OK && action == "stop" {
		if w, ok := d.Services.(stopWaiter); ok && !w.WaitStopped(dctx, d.CoreService, stopWaitForKernel) {
			raw := "running"
			if info, ierr := d.Services.Status(dctx, d.CoreService); ierr == nil {
				if t := strings.TrimSpace(info.Raw); t != "" {
					raw = t
				}
			}
			res.OK = false
			res.Code = 1
			res.Stderr = fmt.Sprintf("内核在 %d 秒内没有退出（%s）", int(stopWaitForKernel/time.Second), raw)
		}
		// 对齐 462/526 的 stopKernel:停成功后关闭开机自启(失败不改变 ok,只把原因拼进 stderr)。
		if res.OK {
			dis, derr := d.Services.Do(dctx, d.CoreService, "disable")
			detail := ""
			if derr != nil {
				detail = derr.Error()
			} else if !dis.OK {
				detail = strings.TrimSpace(dis.Stderr)
				if detail == "" {
					detail = fmt.Sprintf("%d", dis.Code)
				}
			}
			if detail != "" {
				msg := "disable autostart failed: " + detail
				if res.Stderr == "" {
					res.Stderr = msg
				} else {
					res.Stderr += "\n" + msg
				}
			}
		}
	}
	// 526/462 的纯服务操作(stop/enable/disable)响应不含 durationMs(仅启动/重启带耗时);
	// Services.Do 内部计时照旧保留给其它调用方,这里只在输出前清掉。
	if action == "stop" || action == "enable" || action == "disable" {
		res.DurationMs = 0
	}
	d.invalidateStatusCache()
	if err != nil {
		switch {
		case errors.Is(err, system.ErrBadAction):
			// 511:非法 action 回 {"message":"Invalid action: <action>"}
			httpx.Message(w, http.StatusBadRequest, "Invalid action: "+action)
		case errors.Is(err, system.ErrNoInit):
			httpx.Error(w, http.StatusServiceUnavailable, err.Error())
		default:
			httpx.Error(w, http.StatusInternalServerError, "服务操作失败: "+err.Error())
		}
		return
	}
	resp := actionResponse{ActionResult: res}
	// 起 / 重启成功之后按 dns.mode 对齐(等内核的 DNS 入站应答)。对齐失败不改变服务操作本身的结果:
	// 内核已经起来了,接管那边出错时已自动恢复原状,只在 dnsNote 里说明
	if d.DNS != nil && res.OK && (action == "start" || action == "restart") {
		got, derr := d.DNS.AfterKernelStart(dctx)
		resp.DNSNote = dnssync.Note(got, derr)
		if derr != nil {
			slog.Warn("内核启动后对齐 DNS 接管失败", "action", action, "error", derr)
		}
	}
	// 命令本身失败(退出码非 0)仍是 200:前端按 ok / stderr 显示
	httpx.JSON(w, http.StatusOK, resp)
}

func actionVerb(action string) string {
	if action == "restart" {
		return "重启"
	}
	return "停止"
}

// deployForAction 把「启动 / 重启」做成一次真正的部署。
//
// 响应仍然是 actionResponse(前端按 ok / stderr / durationMs 显示),只是 ok 的含义变成
// 「配置生成、校验、下发、内核起来且健康检查通过」。失败时:
//   - 配置不合法 / 内核起不来:stage 与 message 原样回给前端,让用户看到是「哪个节点标签坏了」;
//   - 已有部署在跑:回 409,前端按「正忙」提示,不会误以为配置生效了。
func (d Deps) deployForAction(w http.ResponseWriter, r *http.Request, action string) {
	t0 := time.Now()
	// 部署会重启内核、必要时回滚(再重启一次),用请求自己的 ctx 会被浏览器超时打断在半路;
	// 与 DNS 那一步同理,脱离取消。
	ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), deployBudget)
	defer cancel()

	res := d.Deploy.Run(ctx)
	d.invalidateStatusCache()
	out := actionResponse{ActionResult: system.ActionResult{
		OK:         res.OK,
		Code:       0,
		Stderr:     "",
		DurationMs: time.Since(t0).Milliseconds(),
	}}
	if !res.OK {
		out.OK = false
		out.Code = 1
		out.Stderr = deployFailText(res)
	}
	if res.OK {
		slog.Info("内核已按当前设置重新生成并应用", "action", action, "ms", out.DurationMs)
	} else {
		slog.Warn("启动/重启时的部署没有成功", "action", action, "stage", res.Stage, "err", res.Message)
	}
	httpx.JSON(w, http.StatusOK, out)
}

// deployBudget 是一次部署的总时限:生成 + 校验 + 停内核 + 起来 + 健康检查(最长等十几秒)+ 必要时回滚。
const deployBudget = 5 * time.Minute

// deployFailText 把部署结果拼成一句前端能直接显示的话。
func deployFailText(res singbox.DeployResult) string {
	stage := map[string]string{
		singbox.StageError:    "准备阶段",
		singbox.StageValidate: "配置校验",
		singbox.StageStart:    "重启内核",
		singbox.StageVerify:   "健康检查",
		singbox.StageConflict: "冲突检测",
	}[res.Stage]
	if stage == "" {
		stage = res.Stage
	}
	msg := res.Message
	if msg == "" {
		msg = "没有更多细节"
	}
	out := stage + "失败:" + msg
	if len(res.BadTags) > 0 {
		out += ";有问题的节点:" + strings.Join(res.BadTags, "、")
	}
	if res.RolledBack {
		out += ";已回滚到上一份配置"
	}
	return out
}

// osRelease 返回发行版描述(与 511 的 service/status.osRelease 一致);读不到就是空串。
func clientArch(goarch string) string {
	switch goarch {
	case "amd64":
		return "x64"
	case "386":
		return "ia32"
	}
	return goarch
}

func osRelease() string {
	// 511 取 os-release 的 PRETTY_NAME（不含 revision 后缀）；openwrt_release 仅作兜底。
	for _, f := range []string{"/etc/os-release", "/etc/openwrt_release"} {
		b, err := os.ReadFile(f)
		if err != nil {
			continue
		}
		for _, line := range strings.Split(string(b), "\n") {
			k, v, ok := strings.Cut(line, "=")
			if !ok {
				continue
			}
			if k == "DISTRIB_DESCRIPTION" || k == "PRETTY_NAME" {
				return strings.Trim(strings.TrimSpace(v), `"'`)
			}
		}
	}
	return ""
}

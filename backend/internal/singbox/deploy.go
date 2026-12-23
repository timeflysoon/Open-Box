package singbox

// 部署:生成配置 → 落盘本地规则集 → sing-box check → 原子替换 → 重启 → 健康检查 → 失败回滚。
// 对应 DESIGN 第四节「变更安全」:先校验再应用;替换前留一份旧配置;重启后确认进程、控制接口和入站端口都正常,
// 否则换回旧配置再重启,并如实告诉调用方「回滚了」还是「回滚也失败了」。无法确认系统状态时不动手。
//
// 自己的设计。阶段名沿用前端 OpenboxDeployResult.stage:
//   validate = 生成 / 规则集 / 校验没过(还没碰正式配置); start = 重启命令失败; verify = 重启了但健康检查没过;
//   running = 成功; error = 其它(已有部署在进行、读不到服务状态等); conflict = 内核没在运行、而别的代理服务正在运行(见 Conflicts)。

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/timeflysoon/Open-Box/backend/internal/deploycancel"
	"github.com/timeflysoon/Open-Box/backend/internal/kernelhttp"
	"github.com/timeflysoon/Open-Box/backend/internal/kernelrestart"
	"github.com/timeflysoon/Open-Box/backend/internal/kernelwatch"
	"github.com/timeflysoon/Open-Box/backend/internal/store"
	"github.com/timeflysoon/Open-Box/backend/internal/system"
)

// 阶段。
const (
	StageRunning  = "running"
	StageConflict = "conflict"
	StageValidate = "validate"
	// StageCancelled 是「这次部署被停止取消了」(上游 deploy-runner 的 stage 'cancelled')。
	// 它不是失败:用户在部署途中点了停止,部署在下一个检查点收手,系统的状态由那个停止动作决定。
	StageCancelled = "cancelled"
	StageStart     = "start"
	StageVerify    = "verify"
	StageError     = "error"
)

// DeployResult 对应前端的 OpenboxDeployResult。
type DeployResult struct {
	OK      bool     `json:"ok"`
	Stage   string   `json:"stage"`
	Message string   `json:"message"`
	BadTags []string `json:"badTags"`
	// Warning:部署成功但有附带说明(目前只有 auto_redirect 起不来降级成纯 tun 时的那段话)。
	// 上游 v0.1.511 实测:成功响应里 message 为空、这段话放在单独的 warning 字段里。
	Warning string `json:"warning,omitempty"`
	// Kernel:只有 mihomo 成功响应带 "kernel":"mihomo"(511 实测);sing-box 响应没有这个字段。
	Kernel string `json:"kernel,omitempty"`
	// RolledBack:新配置没能跑起来,已经换回旧配置。Message 里写着回滚后的状态。
	// 只在 Go 内部分派用,不进 HTTP 响应(511 的响应体里没有 rolledBack)。
	RolledBack bool `json:"-"`
	// Busy:已有一次部署在进行,这次什么都没做(不进响应;HTTP 层据此回 409,也不记成「最近一次部署」)。
	Busy bool `json:"-"`
	// Watch 是「确认在跑之后继续盯一阵」的那段(上游 deploy.mjs 的 lateCrashWatch):
	// 崩了就在后台降级 / 回滚,返回那次的结果;一直正常返回 nil。nil = 不盯。
	// 只在内存里传给部署状态那层,不进 HTTP 响应。
	Watch func(ctx context.Context) *DeployResult `json:"-"`
}

// Builder 生成配置(*Generator 满足)。
type Builder interface {
	Build(ctx context.Context) (*Built, error)
}

// ServiceControl 是用到的服务管理(*system.Services 满足)。
type ServiceControl interface {
	Status(ctx context.Context, name string) (system.ServiceInfo, error)
	Do(ctx context.Context, name, action string) (system.ActionResult, error)
}

// Health 判断刚启动的内核是否正常;cfg 是刚应用的配置。返回 nil 表示正常。
type Health func(ctx context.Context, cfg map[string]any) error

// Deployer 做一次完整的部署。零值字段用默认值:HealthTimeout 20 秒,StableFor 3 秒,Poll 500 毫秒,Health = DefaultHealth。
type Deployer struct {
	Build      Builder
	Files      Files
	SingBox    string // sing-box 可执行文件
	ConfigDir  string // 放正式配置和临时校验文件的目录
	ConfigFile string // 正式配置路径,空 = ConfigDir/config.json
	// EntryFile 是入口旁路的 nft 路径(空 = 不写)。服务脚本在启动内核前读它,
	// 所以必须在重启之前落盘;部署失败回滚时恢复旧内容。
	EntryFile   string
	Service     ServiceControl
	ServiceName string
	Health      Health
	// Conflicts 返回此刻正在运行的其它代理服务的名字(OpenClash、PassWall 等)。只在内核当前没在运行、
	// 这次部署要把它从停止状态启动时才问:有冲突就不动手(同时跑会抢端口、DNS 和防火墙,可能弄断联网),
	// 返回 conflict 阶段。内核已经在运行时的重启不拦(本来就并存着,重启不会更糟)。nil 或返回 error = 当作没有
	// (与服务状态里的 conflicts 一样,检测失败不拦路)。
	Conflicts func(ctx context.Context) ([]string, error)
	// Track 非 nil:生成配置之前取一份输入指纹,部署成功后存下来,服务状态的 pendingRestart 靠它判断
	// 「配置改了、内核还没用上」(见 pending.go)。回滚和校验失败不更新记录。
	Track Tracker
	// AfterWrite 在配置与入口规则落盘之后、防火墙与重启之前调用 —— 上游 v0.1.462 system/deploy.mjs
	// 就固定在这个位置接管 dnsmasq(第 5 步)。返回 error = 接管失败,这次部署回滚到直连。
	// nil = 不处理 DNS。
	// RecordFirstLayer 在 DNS 接管之后把这次部署的第一层判定写进 config.meta.json 的 firstLayer;
	// nil = 不写(老调用方)。
	RecordFirstLayer func(firstLayer map[string]any) error
	AfterWrite       func(ctx context.Context) error
	// AfterBuild 在配置生成之后、落盘之前调用一次(部署后处理:按目标分流给 dns-proxy 写 detour)。
	// 返回 error = 这次部署失败(main 里接的是 FixProxyDetour)。
	AfterBuild func(ctx context.Context, cfg map[string]any) error
	// Firewall 在重启之前把 fw4 规则(面板 / DNS / tun forward / tun input / v6 拦截 / 共享网络)
	// 对齐到这份配置(上游第 6 步),参数是这份配置的 tun 设备名(空 = 没有 tun)。
	// 返回 error = 防火墙没对齐,回滚到直连。nil = 不碰防火墙。
	Firewall func(ctx context.Context, tunDevice string) error
	// Precheck 在重启之前核对 tun 设备(上游第 7 步);二进制与配置文件的存在性由 Deploy 自己查。
	// 返回 error = 缺东西,内核起不来,回滚到直连。nil = 跳过这一项。
	Precheck func(ctx context.Context) error
	// Rollback 把机器恢复成直连(上游 rollbackToDirect:停内核 → 还原 DNS → 撤代理侧防火墙规则)。
	// 返回附在失败提示后面的一句话和是否每一步都成功;nil = 只停内核。
	Rollback func(ctx context.Context) (summary string, ok bool)
	// SavePlan 非 nil:部署成功(内核健康)后调用,把这份配置对应的故障转移计划(Built.Failover)存下来,
	// 状态接口按已部署的那份计划说话。回滚和校验失败不调(旧配置对应的旧计划还在)。它的失败不改变 OK
	// (内核是好的),错误作为一句话附在 Message 后面。
	SavePlan func(failover any) error
	// SnapshotSelections / CommitSelections 是选择快照的事务提交(可选):
	// 生成之前读基线快照,部署成功(内核健康)后把这次实际生效的选择原子提交入库;
	// 失败/回滚/取消不提交,待生效选择保留到下一次成功操作。
	SnapshotSelections func() (snapshot map[string]any, pending map[string]any, err error)
	CommitSelections   func(ctx context.Context, base, applied map[string]any) error
	// MigrateSelections 可选:内核启动成功后把旧选择迁移 / 恢复到新配置的 selector,返回最终生效选择。
	MigrateSelections func(ctx context.Context, config map[string]any, base, applied map[string]any) (map[string]any, error)
	// RouterKernel 读当前路由器选择的内核(<ConfigDir>/router-kernel;system.ReadRouterKernel 满足)。
	// 非 nil 且选中 mihomo 时拒绝用 sing-box 的流程部署:两条内核的配置文件名、控制接口和密钥都不同,
	// 拿 sing-box 的配置去重启 mihomo 服务必然健康检查失败,而失败回滚会重启一次内核、打断正在用的连接
	// (真机联调时踩到过:2026-11-25,设备跑 mihomo,点「部署」后被回滚且服务没有恢复成原样)。
	// nil = 不检查(单内核的老用法)。
	RouterKernel func() (string, error)
	// KernelLog 返回内核最近的日志行(OpenWrt 的 logread -e sing-box;system.Services.KernelLogLines 满足)。
	// 重启前记一个标记,重启后失败时只认标记之后新进程留下的 FATAL,把原话放进失败提示(上游 deploy.mjs 的
	// readLastKernelFatal),并据它决定要不要原样再起一次(见 kernelfatal.go)。nil = 不读,行为与以前一致。
	KernelLog func(ctx context.Context) []string
	// Rebuild 按改过的档案重新生成一份配置,profilePatch 是要盖上去的那几项
	// (auto_redirect 起不来时用 map{"tun": {"autoRedirect": false}} 降级成纯 tun,上游 deploy.mjs 的 rebuild)。
	// nil = 不降级,按普通崩溃回滚。
	Rebuild func(ctx context.Context, profilePatch map[string]any) (*Built, error)

	HealthTimeout time.Duration
	StableFor     time.Duration
	Poll          time.Duration
	// VerifySettle 是「看第二眼」之前的等待,默认 3 秒(上游 VERIFY_SETTLE_MS)。测试里调小。
	VerifySettle time.Duration
	// NodeSelectionTimeout 是「读新内核的出站节点选择」最多等多久(上游 511 实测约 30 秒)。
	// 读不到只记一行日志、部署照常成功(见 waitNodeSelection)。
	NodeSelectionTimeout time.Duration

	mu sync.Mutex
	// gen 是部署代次:后台盯防据此判断「已经有新的部署开始了」(上游 deploy-runner 的 serial);
	// 新一代开始就什么都不做,免得它拿旧配置去回滚一次刚部署好的内核。
	gen atomic.Int64
}

func (d *Deployer) configPath() string {
	if d.ConfigFile != "" {
		return d.ConfigFile
	}
	return filepath.Join(d.ConfigDir, "config.json")
}

// PrevPath 是上一份配置的备份路径(每次替换前写,回滚用;进程在替换后、回滚前被杀时,人也能照它手动恢复)。
func (d *Deployer) PrevPath() string {
	p := d.configPath()
	return strings.TrimSuffix(p, filepath.Ext(p)) + ".prev" + filepath.Ext(p)
}

// RejectedPath 是「sing-box 校验没通过的那份配置」的留存路径(config.rejected.json,和正式配置同目录)。
// Check 校验完就删临时文件,没有它就看不到内核到底拒绝了什么;只在校验失败时写,下次校验通过或恢复出厂时清掉。
func (d *Deployer) RejectedPath() string {
	p := d.configPath()
	return strings.TrimSuffix(p, filepath.Ext(p)) + ".rejected" + filepath.Ext(p)
}

func fail(stage, msg string, bad []string) DeployResult {
	if bad == nil {
		bad = []string{}
	}
	return DeployResult{Stage: stage, Message: msg, BadTags: bad}
}

// ErrDeployBusy 表示已有一次部署正在进行(Exclusive 不等它,直接返回)。
var ErrDeployBusy = errors.New("已有一次部署正在进行")

// Exclusive 在部署的锁里执行 fn:fn 执行期间不会有部署开始,已有部署在进行时不等待、不执行 fn,返回 ErrDeployBusy。
// 给「恢复出厂设置」这类不能和部署交错的操作用。
func (d *Deployer) Exclusive(fn func() error) error {
	if !d.mu.TryLock() {
		return ErrDeployBusy
	}
	defer d.mu.Unlock()
	return fn()
}

// Deploy 执行一次部署。同一时刻只允许一次。
// 替换正式配置之后的所有步骤(重启、检查、回滚)不受 ctx 取消影响:请求断开不能把系统留在半截状态。
func (d *Deployer) Deploy(ctx context.Context) DeployResult {
	if !d.mu.TryLock() {
		r := fail(StageError, "已有一次部署正在进行,请稍后再试", nil)
		r.Busy = true
		return r
	}
	defer d.mu.Unlock()

	if d.Build == nil || d.Service == nil || d.ConfigDir == "" || d.ServiceName == "" {
		return fail(StageError, "部署没有配置完整(缺少配置生成、服务管理或目录)", nil)
	}
	d.gen.Add(1) // 新一代部署开始:上一代的后台盯防据此停手

	// 0. 当前路由器选中的内核不是 sing-box 时,这条流程（写 config.json、重启、按 sing-box 的控制接口
	// 做健康检查）一定跑不通:配置文件名、控制接口地址和密钥都不一样。拒绝比「重启一次再回滚」安全,
	// 因为回滚本身要再重启一次内核,会打断正在用的连接。要让改动生效请先在内核切换里切回 sing-box。
	if d.RouterKernel != nil {
		kernel, err := d.RouterKernel()
		if err != nil {
			return fail(StageError, "读不到当前路由器内核,为安全起见没有改动:"+err.Error(), nil)
		}
		if kernel != system.KernelSingBox {
			return fail(StageError, "当前路由器内核是 "+kernel+",这份配置只适用于 sing-box,没有部署(先切换内核再试)", nil)
		}
	}

	// 1. 冲突检测:别的代理工具在跑就不启动,一个文件都不写、内核不动(上游 deploy.mjs 第 1 步)。
	// 无条件检测 —— 内核自己在跑时也一样:两边都要接管防火墙、DNS 和路由,同时跑只会互相踩。
	if d.Conflicts != nil {
		if names, err := d.Conflicts(ctx); err == nil && len(names) > 0 {
			return fail(StageConflict, conflictMessage(names), nil)
		}
	}
	// 2. 先摸清现状:读不到服务状态就不动
	before, err := d.Service.Status(ctx, d.ServiceName)
	if err != nil {
		return fail(StageError, "读不到内核服务的状态,为安全起见没有改动:"+err.Error(), nil)
	}
	prev, err := os.ReadFile(d.configPath())
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return fail(StageError, "读不到当前的配置文件,为安全起见没有改动:"+err.Error(), nil)
	}
	hadPrev := err == nil

	// 2. 生成、落盘规则集、校验。到这里为止都没碰正式配置
	// 输入指纹必须在生成之前取:取完之后用户又改了东西,记录就比实际部署的旧,最多多报一次「待重启」,不会漏报
	fp := d.snapshot(ctx)
	baseSel := map[string]any{}
	if d.CommitSelections != nil && d.SnapshotSelections != nil {
		base, _, serr := d.SnapshotSelections()
		if serr != nil {
			return fail(StageError, "读取选中项失败,未应用:"+serr.Error(), nil)
		}
		if base != nil {
			baseSel = base
		}
	}
	built, err := d.Build.Build(ctx)
	if err != nil {
		return fail(StageValidate, "生成配置失败:"+err.Error(), nil)
	}
	// 入口旁路:先用随包规则库把计划核对成「哪些集合真能放行」,再据此写 obflip-byp-* 动态集。
	// 这一步以前没有,于是所有候选集合一律写满网段(包括此刻走代理的、以及被 FakeIP 占位段覆盖的),
	// 真机上表现为 sing-box 的入口把占位地址放走、终端连不上(「真实路由」超时、没有连接信息)。
	bypass := built.Bypass // 生成阶段(kernelgen)已经核对过就复用,不重复解码规则库
	if bypass == nil {
		var berr error
		bypass, berr = d.Files.ResolveBypass(ctx, built.BypassPlan, built.FakeIPPools)
		if berr != nil {
			return fail(StageValidate, "核对入口旁路集合失败,未应用:"+berr.Error(), nil)
		}
	}
	d.Files.Bypass = bypass
	built.Bypass = bypass
	rep, err := d.Files.WriteLocalSetsFlip(ctx, built.Config, built.DirectHosts, built.FlipFlags)
	if err != nil {
		return fail(StageError, "准备规则集文件被中断:"+err.Error(), nil)
	}
	if !rep.OK() {
		var bad []string
		var why []string
		for _, m := range rep.Missing {
			reason := m.Reason
			if r, ok := built.ListIssues[m.Tag]; ok {
				reason = r
			}
			bad = append(bad, m.Tag)
			why = append(why, m.Tag+"("+reason+")")
		}
		return fail(StageValidate, "配置引用的规则集还没准备好,未应用:"+strings.Join(why, "、"), bad)
	}
	// 部署后处理:规则集路径落盘之后再按目标分流给 dns-proxy 的上游写 detour
	// (上游 v0.1.511 的 applyProxyUpstreamRoutes 也在配置成形之后做)。
	if d.AfterBuild != nil {
		if werr := d.AfterBuild(ctx, built.Config); werr != nil {
			return fail(StageError, "dns 上游分流判定失败:"+werr.Error(), nil)
		}
		// 改过 Config 之后丢掉 core 的原始字节,否则写盘仍用旧内容
		built.InvalidateRaw()
	}
	data, err := built.JSON()
	if err != nil {
		return fail(StageValidate, "序列化配置失败:"+err.Error(), nil)
	}
	if err := Check(ctx, d.SingBox, d.ConfigDir, data); err != nil {
		var ce *CheckError
		switch {
		case errors.As(err, &ce):
			// 留一份被拒绝的配置(0600)供排查;写不成不影响失败结果,只是少一条线索
			note := ""
			if werr := store.WriteFileAtomic(d.RejectedPath(), data, 0o600); werr == nil {
				note = "(被拒绝的配置已存到 " + d.RejectedPath() + ")"
			}
			// 归因(上游 system/validate.mjs):先按完整配置定位内核报错说的是哪个出站 / endpoint;
			// 定位不到才把配置按节点逐个探测一遍,把坏节点 tag 塞进 badTags。
			raw := FirstLine(ce.Output)
			desc := DescribeConfigError(raw, built.Config, built.Nodes, built.Subscriptions, nil)
			if !desc.Located {
				bad, _ := AttributeBadNodes(ctx, d.SingBox, d.ConfigDir, built.Config)
				desc = DescribeConfigError(raw, built.Config, built.Nodes, built.Subscriptions, bad)
			}
			return fail(StageValidate, "sing-box 校验未通过:"+desc.Message+note, desc.BadTags)
		case errors.Is(err, ErrNoSingBox):
			return fail(StageValidate, err.Error(), nil)
		}
		return fail(StageValidate, "校验配置失败:"+err.Error(), nil)
	}
	// 这份配置校验通过了:上一次留下的被拒绝配置已经过时,删掉(里面有节点信息,不留着)
	_ = os.Remove(d.RejectedPath())

	// 校验通过、还没动系统:排队或校验期间用户点了停止,就到这里为止(上游 deploy.mjs 第 3 步
	// 之后那个检查点)。一个文件都没写,内核也没动,所以不需要回滚。
	if deploycancel.Cancelled(ctx) {
		return fail(StageCancelled, "部署被「停止」取消,没有改动系统", nil)
	}

	// 3. 应用。从这里起不再理会请求取消
	actx, cancel := context.WithTimeout(context.WithoutCancel(ctx), d.applyBudget())
	defer cancel()

	// 3a. 落盘。旧配置留一份 .prev 供人工恢复;失败回滚是「回直连」,不换回旧配置(上游同一语义)。
	if hadPrev {
		if err := store.WriteFileAtomic(d.PrevPath(), prev, 0o600); err != nil {
			return fail(StageError, "备份旧配置失败,未应用:"+err.Error(), nil)
		}
	}
	// 配置与入口文件成对落盘:任一写入失败都要把两者恢复成落盘前的样子,不能留下
	// 「配置已换、入口还是旧的」或「配置回滚、入口已删」的半截状态。
	writeSnaps := store.CaptureFiles(d.configPath(), d.EntryFile)
	if err := store.WriteFileAtomic(d.configPath(), data, 0o600); err != nil {
		_ = store.RestoreFiles(writeSnaps)
		return fail(StageError, "写入新配置失败,未应用:"+err.Error(), nil)
	}
	// 入口旁路与配置一起生效:服务脚本在内核启动前读这个文件,晚写就只能等下一次重启。
	if d.EntryFile != "" {
		if err := writeEntryFile(d.EntryFile, built.Entry); err != nil {
			// 配置已替换,但内核还没重启(动作在后面),把配置与入口都放回去,不必重启
			_ = store.RestoreFiles(writeSnaps)
			return fail(StageError, "写入入口规则失败,未重启内核:"+err.Error(), nil)
		}
	}

	// 3b. DNS 接管(上游第 5 步:写盘之后、重启之前)。失败就回直连,不留「内核在跑、DNS 没接管」。
	if d.AfterWrite != nil {
		if err := d.AfterWrite(actx); err != nil {
			return d.toDirect(actx, StageError, "接管 DNS 失败:"+err.Error())
		}
	}

	// 第一层判定写进 config.meta.json(上游在 DNS 接管之后重写元数据,规则路由原样回传它)。
	// 这一步在 DNS 接管之后:失败同样必须回滚到直连,不能把 dnsmasq 留在半接管状态。
	if d.RecordFirstLayer != nil && built.FirstLayer != nil {
		if err := d.RecordFirstLayer(built.FirstLayer); err != nil {
			return d.toDirect(actx, StageError, "写入第一层判定失败:"+err.Error())
		}
	}
	// 3c. 防火墙(上游第 6 步):六类规则各自对齐,全部改完只 commit + reload 一次。
	if d.Firewall != nil {
		if err := d.Firewall(actx, tunDeviceOf(built.Config)); err != nil {
			return d.toDirect(actx, StageError, "对齐防火墙规则失败:"+err.Error())
		}
	}

	// 3d. 重启之前预检(上游第 7 步):procd 的 rc_procd 会吞掉 start_service 的返回码,
	// 二进制 / 配置缺失时 start 仍可能退出 0 且以零实例注册,所以这里自己先看一眼。
	//
	// 预检之前先看「有没有被停止取消」:DNS / 防火墙已经按新配置改过了、内核还没起,这是半接管
	// 状态,被取消就得回滚到直连,不能留着(上游 deploy.mjs 第 6 步之后那个检查点)。
	if deploycancel.Cancelled(actx) {
		return d.toDirect(actx, StageCancelled, "部署被「停止」取消")
	}
	if msg := d.precheck(actx); msg != "" {
		return d.toDirect(actx, StageStart, msg)
	}

	// 4. 重启内核并确认它真的在跑(上游 v0.1.511 实测口径):重启前记日志标记;起完看两眼
	// (立刻、3 秒后),而不是一眼 —— procd 会把崩掉的内核立刻拉起来形成死循环,只看第一眼正好撞上
	// 「刚起来还没死」的那一瞬;崩了读新进程的 FATAL,按它决定原样再起一次 / 回滚。
	// 部署期也做 auto_redirect 降级(511 实测:0/1/2 秒带 auto-redirect FATAL、降级后不再崩时,
	// 原样再起一次仍崩就关掉 auto_redirect 重新生成并重启,成功返回 running + warning 字段;
	// 降级后还起不来才回滚 verify)。确认在跑之后的晚崩降级在后台盯防里(8 秒实测)。
	action := "start"
	if before.Running {
		action = "restart"
	}
	autoRedirect := autoRedirectOf(built.Config)
	warning := ""
	fallbackTried := false
	retry := startRetry{autoRedirect: autoRedirect}
	var logMark logMark
	for {
		logMark = d.kernelLogMark(actx)
		res, err := d.Service.Do(actx, d.ServiceName, action)
		if err != nil || !res.OK {
			return d.toDirect(actx, StageStart, "内核"+actionName(action)+"失败:"+describe(res, err))
		}
		// 面板刚重启过内核:看门狗在这之后的一小段时间里不把「没在跑」当异常(见 internal/kernelrestart)。
		kernelrestart.Mark()
		crashed := false
		for _, wait := range []time.Duration{0, d.verifySettle()} {
			if wait > 0 && !sleep(actx, wait) {
				return d.crashResult(actx, StageVerify, "")
			}
			// 内核已经起了:被停止取消的话交给排在后面的那个停止动作去停,这里只要别报成功、
			// 别开自启、别回滚(上游 deploy.mjs 验证循环里的检查点)。
			if deploycancel.Cancelled(actx) {
				return fail(StageCancelled, "部署被「停止」取消,内核由随后的停止动作处理", nil)
			}
			// 读不到状态按没在跑处理(上游 serviceStatus 在命令失败时也返回 running:false)
			if st, serr := d.Service.Status(actx, d.ServiceName); serr != nil || !st.Running {
				crashed = true
				break
			}
		}
		if !crashed {
			// 进程在跑:读新内核的出站节点选择。511 读不到只记一行日志、部署照常成功
			// (实测:内核在跑但控制接口永不答话时,511 仍然返回 running,部署约 38 秒)。
			if err := d.waitNodeSelection(actx, built.Config); err != nil {
				slog.Info("[deploy] 恢复节点选择未完成:无法读取新内核的出站节点选择", "error", err)
			}
			break
		}
		fatal := d.lastKernelFatal(actx, logMark)
		if wait, again := retry.next(fatal); again {
			if !sleep(actx, wait) {
				return d.crashResult(actx, StageVerify, fatal)
			}
			action = "restart"
			continue
		}
		// auto_redirect 起不来(原样再起一次仍失败):关掉 auto_redirect 重新生成、落盘、重启一次,
		// 降级成纯 tun 再确认。成功就带着 warning 继续走成功路径;降级后还崩才回滚。
		if autoRedirect && !fallbackTried && d.Rebuild != nil && kernelwatch.AutoRedirectFatal.MatchString(fatal) {
			nb, rerr := d.Rebuild(actx, map[string]any{"tun": map[string]any{"autoRedirect": false}})
			if rerr == nil {
				rerr = d.applyRebuilt(actx, nb)
			}
			if rerr != nil {
				slog.Warn("[deploy] auto_redirect 降级重新生成失败", "error", rerr)
			} else {
				built = nb
				autoRedirect = false
				fallbackTried = true
				warning = kernelwatch.FallbackWarning(fatal)
				action = "restart"
				continue
			}
		}
		// 进程没在跑、又没留下 FATAL(被杀 / OOM):上游那句「内核启动后未在运行」
		return d.crashResult(actx, StageVerify, fatal)
	}
	// 5. 部署成功 = 这台机器确实要用这个内核,打开它的开机自启。
	// 上游就是这么做的(装完/部署后重启路由器内核自己回来),否则用户每次重启后
	// 都要手动点一下「开机自启」——那样面板显示的自启状态和实际意图也不一致。
	// 失败不阻断部署:内核已经在跑了,只是重启后不会自动起来,记进提示里。
	enableNote := ""
	if _, eerr := d.Service.Do(actx, d.ServiceName, "enable"); eerr != nil {
		enableNote = "已运行,但设置开机自启失败:" + eerr.Error()
	}
	note := enableNote
	selApplied := built.Selections
	if d.MigrateSelections != nil {
		if migrated, merr := d.MigrateSelections(actx, built.Config, baseSel, selApplied); merr != nil {
			msg := "恢复节点选择失败:" + merr.Error()
			if note == "" {
				note = msg
			} else {
				note += ";" + msg
			}
		} else if migrated != nil {
			selApplied = migrated
		}
	}
	if d.CommitSelections != nil {
		if cerr := d.CommitSelections(actx, baseSel, selApplied); cerr != nil {
			msg := "选中项没保存成功:" + cerr.Error()
			if note == "" {
				note = msg
			} else {
				note += ";" + msg
			}
		}
	}
	d.recordApplied(fp)
	if d.SavePlan != nil {
		if err := d.SavePlan(built.Failover); err != nil {
			msg := "故障转移计划没保存成功,故障转移状态可能不准:" + err.Error()
			if note == "" {
				note = msg
			} else {
				note += ";" + msg
			}
		}
	}
	// 后台盯防:确认在跑之后继续盯,晚崩的照样降级或回滚(511 实测 3 秒崩约 +12 秒回滚、
	// 8 秒 auto_redirect 降级成纯 tun 并 running、20/50 秒不回收)。部署期已经降级过就记 fallbackTried,后台不再降级。
	watch := d.lateWatch(logMark, autoRedirect, fallbackTried)
	return DeployResult{OK: true, Stage: StageRunning, Message: note, Warning: warning, BadTags: []string{}, Watch: watch}
}

// toDirect 回滚到直连(上游 system/deploy.mjs 的 rollbackToDirect):停内核 → 还原 DNS →
// 撤掉代理侧防火墙规则。不换回旧配置 —— 用户要的是能上网,旧配置留在 .prev 里供人工恢复。
func (d *Deployer) toDirect(ctx context.Context, stage, reason string) DeployResult {
	// 上游的提示尾巴是 `${detail},${rollbackSummary}`:一个逗号接「已恢复直连」或没恢复成的那几步。
	return DeployResult{Stage: stage, BadTags: []string{}, RolledBack: true, Message: reason + "," + d.rollbackSummary(ctx)}
}

// crashResult 是「内核起来又没了」的回滚。读到 FATAL 就按上游那句
// 「内核启动后崩溃,<回滚结果>:<FATAL 原话>」写,用户不用再去翻 logread;
// 没读到(被杀 / OOM 没留日志)就写「内核启动后未在运行,<回滚结果>」。
func (d *Deployer) crashResult(ctx context.Context, stage, fatal string) DeployResult {
	return DeployResult{Stage: stage, BadTags: []string{}, RolledBack: true,
		Message: kernelwatch.CrashMessage(fatal, d.rollbackSummary(ctx))}
}

// rollbackSummary 回滚到直连并返回附在提示后面的一句话。
func (d *Deployer) rollbackSummary(ctx context.Context) string {
	if d.Rollback != nil {
		summary, _ := d.Rollback(ctx)
		return summary
	}
	if res, err := d.Service.Do(ctx, d.ServiceName, "stop"); err != nil || !res.OK {
		// 步骤名与 deployflow.RollbackToDirect(上游 rollbackToDirect 的 stop-core)一致
		return "恢复直连未完成（stop-core: " + describe(res, err) + "）"
	}
	return "已恢复直连"
}

// precheck 是重启前的核对(上游 deploy.mjs 第 7 步):二进制、配置文件在不在,再问 tun 设备。
// 返回非空就是起不来的原因。
func (d *Deployer) precheck(ctx context.Context) string {
	// 文案与上游逐字一致:procd 的 rc_procd 会吞掉 start_service 的返回码,这里主动归因,
	// 把「内核启动后未在运行」收窄成「文件缺失」。
	if _, err := os.Stat(d.SingBox); err != nil {
		return "sing-box 二进制或配置文件缺失"
	}
	if _, err := os.Stat(d.configPath()); err != nil {
		return "sing-box 二进制或配置文件缺失"
	}
	if d.Precheck != nil {
		if err := d.Precheck(ctx); err != nil {
			return err.Error()
		}
	}
	return ""
}

// tunDeviceOf 取这份配置里 tun 入站的接口名(防火墙的 forward / input 两条规则按它写)。
func tunDeviceOf(cfg map[string]any) string {
	list, _ := cfg["inbounds"].([]any)
	for _, e := range list {
		m, ok := e.(map[string]any)
		if !ok || m["type"] != "tun" {
			continue
		}
		name, _ := m["interface_name"].(string)
		return name
	}
	return ""
}

// conflictMessage 是检测到别的代理工具在跑时给用户看的话(与上游 system/conflicts.mjs 同一句)。
func conflictMessage(names []string) string {
	joined := strings.Join(names, "、")
	return "检测到 " + joined + " 正在运行。同一台路由器上不能同时运行两个代理工具,会互相冲突,Open-Box 不启动内核。请先停用 " + joined + "(关掉它的主开关或卸载)再启动。"
}

func joinNote(msg, note string) string {
	if note == "" {
		return msg
	}
	return msg + ";" + note
}

func actionName(a string) string {
	if a == "restart" {
		return "重启"
	}
	return "启动"
}

func describe(res system.ActionResult, err error) string {
	switch {
	case err != nil:
		return err.Error()
	case res.Stderr != "":
		return res.Stderr
	}
	return "退出码 " + strconv.Itoa(res.Code)
}

// applyBudget 是应用阶段(重启 + 检查 + 可能的回滚)的总时限,免得卡死时一直占着部署锁。
func (d *Deployer) applyBudget() time.Duration {
	return 2*d.healthTimeout() + 3*time.Minute
}

func (d *Deployer) healthTimeout() time.Duration {
	if d.HealthTimeout > 0 {
		return d.HealthTimeout
	}
	return 20 * time.Second
}

// nodeSelectionTimeout 是「读新内核的出站节点选择」最多等多久(511 实测约 30 秒)。
func (d *Deployer) nodeSelectionTimeout() time.Duration {
	if d.NodeSelectionTimeout > 0 {
		return d.NodeSelectionTimeout
	}
	return 30 * time.Second
}

// waitNodeSelection 读新内核的出站节点选择(控制接口答话)。511 只拿它恢复节点选择,读不到记一行
// 「恢复节点选择未完成:无法读取新内核的出站节点选择」就继续,部署照常算成功 —— 所以这里不查服务
// 状态(崩没崩由前面的两眼和后面的后台盯防负责),也不做「稳定一小会儿」的复核。
func (d *Deployer) waitNodeSelection(ctx context.Context, cfg map[string]any) error {
	health := d.Health
	if health == nil {
		health = DefaultHealth
	}
	deadline := time.Now().Add(d.nodeSelectionTimeout())
	var last error
	for {
		if last = health(ctx, cfg); last == nil {
			return nil
		}
		if time.Now().After(deadline) {
			return last
		}
		if !sleep(ctx, d.poll()) {
			return ctx.Err()
		}
	}
}

func (d *Deployer) stableFor() time.Duration {
	if d.StableFor > 0 {
		return d.StableFor
	}
	return 3 * time.Second
}

func (d *Deployer) poll() time.Duration {
	if d.Poll > 0 {
		return d.Poll
	}
	return 500 * time.Millisecond
}

// waitHealthy 等到内核「在跑、健康检查通过、并且稳定了一小会儿还是在跑」。
// 稳定期是为了抓住「启动了几秒就崩」的情况。超时时返回最后一次的原因。
func (d *Deployer) waitHealthy(ctx context.Context, cfg map[string]any) error {
	health := d.Health
	if health == nil {
		health = DefaultHealth
	}
	probe := func() error {
		st, err := d.Service.Status(ctx, d.ServiceName)
		if err != nil {
			return fmt.Errorf("读不到服务状态:%w", err)
		}
		if !st.Running {
			return errors.New("内核没有在运行(可能启动后就退出了)")
		}
		return health(ctx, cfg)
	}
	deadline := time.Now().Add(d.healthTimeout())
	var last error
	for {
		if last = probe(); last == nil {
			break
		}
		if time.Now().After(deadline) {
			return last
		}
		if !sleep(ctx, d.poll()) {
			return ctx.Err()
		}
	}
	if !sleep(ctx, d.stableFor()) {
		return ctx.Err()
	}
	if err := probe(); err != nil {
		return fmt.Errorf("刚启动时正常,%s 后又出问题:%w", d.stableFor(), err)
	}
	return nil
}

func sleep(ctx context.Context, d time.Duration) bool {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-t.C:
		return true
	}
}

// rollback 换回旧配置并让服务回到部署前的状态:
//   - 有旧配置:写回旧配置;部署前在跑就重启并确认它又健康了,没在跑就保持停止;
//   - 没有旧配置(第一次部署):删掉新配置,保持停止(部署前就没在跑)。
//
// 返回的结果带着失败原因和回滚结果;回滚本身失败要明说,因为这时系统状态不确定,需要人看一眼。
// writeEntryFile 写入入口旁路;内容为空表示这份配置不需要入口规则,把旧文件删掉,
// 否则服务脚本下一次启动还会把上一份规则装上去。
func writeEntryFile(path, content string) error {
	if strings.TrimSpace(content) == "" {
		if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		return nil
	}
	return store.WriteFileAtomic(path, []byte(strings.TrimRight(content, "\n")+"\n"), 0o644)
}

// ---------- 默认健康检查 ----------

// DefaultHealth 检查配置里声明的东西是否真的起来了:
//   - clash_api.external_controller 的 /version 要答 200(带上 secret),说明内核主循环在转;
//   - 常见的 TCP 入站(mixed / http / socks / redirect / tproxy)要能连上。
//
// 配置里没有这些就跳过对应项;进程是否在运行由调用方另外确认。
func DefaultHealth(ctx context.Context, cfg map[string]any) error {
	if addr, secret := controllerOf(cfg); addr != "" {
		if err := probeController(ctx, addr, secret); err != nil {
			return err
		}
	}
	for _, a := range tcpInbounds(cfg) {
		d := net.Dialer{Timeout: 2 * time.Second}
		c, err := d.DialContext(ctx, "tcp", a.addr)
		if err != nil {
			return fmt.Errorf("入站 %s(%s)连不上", a.tag, a.addr)
		}
		_ = c.Close()
	}
	return nil
}

func controllerOf(cfg map[string]any) (addr, secret string) {
	exp, _ := cfg["experimental"].(map[string]any)
	api, _ := exp["clash_api"].(map[string]any)
	ec, _ := api["external_controller"].(string)
	secret, _ = api["secret"].(string)
	return dialAddr(strings.TrimSpace(ec)), secret
}

// DialAddr 把监听地址换成本机能连的地址(空主机 / 0.0.0.0 / :: 换成回环);不是 host:port 返回空。
func DialAddr(listen string) string { return dialAddr(listen) }

// dialAddr 把监听地址换成本机能连的地址:空主机 / 0.0.0.0 / :: 都换成回环。
func dialAddr(listen string) string {
	if listen == "" {
		return ""
	}
	host, port, err := net.SplitHostPort(listen)
	if err != nil || port == "" {
		return ""
	}
	if ip := net.ParseIP(host); host == "" || (ip != nil && ip.IsUnspecified()) {
		host = "127.0.0.1"
	}
	return net.JoinHostPort(host, port)
}

type inboundAddr struct{ tag, addr string }

func tcpInbounds(cfg map[string]any) []inboundAddr {
	list, _ := cfg["inbounds"].([]any)
	var out []inboundAddr
	for _, e := range list {
		m, ok := e.(map[string]any)
		if !ok {
			continue
		}
		switch t, _ := m["type"].(string); t {
		case "mixed", "http", "socks", "redirect", "tproxy":
		default:
			continue
		}
		port, ok := m["listen_port"].(float64)
		if !ok || port <= 0 {
			continue
		}
		host, _ := m["listen"].(string)
		tag, _ := m["tag"].(string)
		if addr := dialAddr(net.JoinHostPort(host, strconv.Itoa(int(port)))); addr != "" {
			out = append(out, inboundAddr{tag: tag, addr: addr})
		}
	}
	return out
}

func probeController(ctx context.Context, addr, secret string) error {
	cctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	u := url.URL{Scheme: "http", Host: addr, Path: "/version"}
	req, err := http.NewRequestWithContext(cctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return err
	}
	if secret != "" {
		req.Header.Set("Authorization", "Bearer "+secret)
	}
	resp, err := kernelhttp.Do(req)
	if err != nil {
		return errors.New("控制接口还连不上")
	}
	_, _ = kernelhttp.ReadBody(resp, 4<<10)
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("控制接口返回 %d", resp.StatusCode)
	}
	return nil
}

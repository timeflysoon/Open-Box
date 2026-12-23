package mihomo

// 部署 mihomo:生成 → 写 mihomo.yaml 与伴生文件 → `mihomo -t` 校验 → 原子替换 → 重启 → 健康检查 → 失败回滚。
//
// 与 sing-box 那条流程(internal/singbox.Deployer)是**并列**的,不是替换:两条流程各自的配置文件名、
// 控制接口地址与密钥都不同,由调用方按 <ConfigDir>/router-kernel 选一条走(见 internal/api/deploy 的
// KernelDeployer)。结构照 sing-box 那套来,理由一样:先校验再应用、替换前留一份旧配置、重启后确认
// 控制接口真的答话,否则换回旧的再重启,并如实告诉调用方「回滚了」还是「回滚也失败了」。

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/timeflysoon/Open-Box/backend/internal/deploycancel"
	"github.com/timeflysoon/Open-Box/backend/internal/kernelhttp"
	"github.com/timeflysoon/Open-Box/backend/internal/kernelrestart"
	"github.com/timeflysoon/Open-Box/backend/internal/kernelwatch"
	"github.com/timeflysoon/Open-Box/backend/internal/singbox"
	"github.com/timeflysoon/Open-Box/backend/internal/store"
	"github.com/timeflysoon/Open-Box/backend/internal/system"
)

// 阶段名与 sing-box 那条一致(前端 OpenboxDeployResult.stage 只有这几个值)。
const (
	MihomoStageRunning  = "running"
	MihomoStageConflict = "conflict"
	MihomoStageValidate = "validate"
	// MihomoStageCancelled 是「这次部署被停止取消了」(上游 deploy-runner 的 stage 'cancelled')。
	// 与 sing-box 那条同名同义:不是失败,系统状态由那个停止动作决定。
	MihomoStageCancelled = "cancelled"
	MihomoStageStart     = "start"
	MihomoStageVerify    = "verify"
	MihomoStageError     = "error"
)

// DeployResult 与 singbox.DeployResult 同形(前端只认这个形状)。
type DeployResult struct {
	OK         bool     `json:"ok"`
	Stage      string   `json:"stage"`
	Message    string   `json:"message"`
	BadTags    []string `json:"badTags"`
	Warning    string   `json:"warning,omitempty"`
	Kernel     string   `json:"kernel,omitempty"`
	RolledBack bool     `json:"-"`
	Busy       bool     `json:"-"`
	// Watch 非 nil:部署已经成功,但内核可能过一会儿才崩(post-start 排在 DNS 解析之后,
	// 节点域名走超时时 nft 那步能拖到第 5 秒才 FATAL)。调用方负责在后台跑它,把结果写回部署状态。
	Watch func(ctx context.Context) *DeployResult `json:"-"`
}

// ServiceControl 是用到的服务管理(*system.Services 满足),与 sing-box 那条同一个接口形状。
type ServiceControl interface {
	Status(ctx context.Context, name string) (system.ServiceInfo, error)
	Do(ctx context.Context, name, action string) (system.ActionResult, error)
}

// Builder 装配一份 mihomo 配置(*kernelgen.Generator 的 MihomoBuild 经适配后满足)。
type Builder interface {
	BuildMihomo(ctx context.Context) (*BuildResult, error)
}

// Deployer 做一次完整的 mihomo 部署。零值字段用默认值:HealthTimeout 20 秒,Poll 500 毫秒。
type Deployer struct {
	Build Builder
	FS    FS
	Paths ArtifactPaths
	Meta  ArtifactMeta // 伴生文件口径(目前只有 DNSMasq)
	// DNSMode 读档案此刻的 dns.mode;给了就按它决定 Meta.DNSMasq(每次部署都读,改了模式不用重启后端)。
	DNSMode func(ctx context.Context) string
	Mihomo  string // mihomo 可执行文件(-t 校验与健康检查都用它)
	Home    string // mihomo 的工作目录(-d)
	// Platform 用来判断 OpenWrt 的 dnsmasq 伴生文件要不要写。
	Platform string

	Service     ServiceControl
	ServiceName string

	// KernelLog 读内核的日志行(syslog 里带 `mihomo[pid]:` 的那些)。没配置就跳过 FATAL 判定,
	// 起不来时只能报「内核没有进入运行状态」—— 用户看不到内核对什么不满。
	KernelLog func(ctx context.Context) []string

	// Conflicts 与 sing-box 那条同义(上游 deploy.mjs 第 1 步,无条件检测)。
	Conflicts func(ctx context.Context) ([]string, error)
	// AfterWrite / Firewall / Precheck / Rollback 与 sing-box 那条同义,顺序也一样:
	// 落盘 → DNS 接管 → 防火墙 → 重启前预检 → 重启 → 健康检查(上游 system/deploy.mjs 第 4~8 步)。
	AfterWrite func(ctx context.Context) error
	Firewall   func(ctx context.Context, tunDevice string) error
	Precheck   func(ctx context.Context) error
	Rollback   func(ctx context.Context) (summary string, ok bool)
	// SnapshotDNS 在改 DNS 接管之前捕获当前接管现场,返回恢复闭包;启动失败恢复原内核时
	// 用它把 dnsmasq 的接管形态也恢复回部署前(而不是留在新配置接管的状态)。
	SnapshotDNS func(ctx context.Context) (func(context.Context) error, error)
	// ExtraFiles 是部署过程中会被一并改写的伴随文件(config.meta.json、firewall-startup.conf 等),
	// 恢复原内核时和入口/router-kernel/dnsmasq 标记一起恢复。
	ExtraFiles []string
	// SaveSelections 非 nil:部署成功后存下这次装配出的选中项(旧接口,CommitSelections 为空时用)。
	SaveSelections func(map[string]any) error
	// SnapshotSelections / CommitSelections 是选择快照的事务提交(推荐):
	// 生成之前读基线快照,部署成功后把这次实际生效的选择原子提交入库;失败/回滚不提交。
	SnapshotSelections func() (snapshot map[string]any, pending map[string]any, err error)
	CommitSelections   func(ctx context.Context, base, applied map[string]any) error
	// Track 记录「这份配置是用哪些输入生成的」(与 sing-box 那条同义)。
	// 之前 mihomo 这条完全没有它,于是在 mihomo 内核下部署成功后 pendingRestart 永远清不掉
	// ——真机 2026-11-26:改 testUrl 后 pending:true,部署成功仍 pending:true(reasons:[nodes])。
	Track singbox.Tracker
	// SavePlan 非 nil:部署成功(内核健康)后调用,把这份配置对应的故障转移计划存下来
	// (与 sing-box 那条同义)。之前 mihomo 这条也漏了它,导致在 mihomo 下配了 failover 组、
	// 部署成功后 failover.json 仍是空的、failover/status 的 groups 也一直空
	// ——真机 2026-11-26 用带 lanes 的 failover 组复现。
	SavePlan func(failover any) error
	// RecordNodeDirect 把这次部署时解析出的「节点域名 → 直连 IP 段」写进 config.meta.json
	// (上游 system/deploy.mjs 里 mihomo 部署时写的那份)。nil = 不做记录(老调用方)。
	// 规则路由的内联要用它:config.json 里的 obnode-direct-ip 还是切内核之前的解析结果。
	RecordNodeDirect func(resolution any) error
	// RecordFirstLayer 在 DNS 接管之后(与上游写 config.meta.json 的时机一致)把这次部署的第一层判定
	// 写进 config.meta.json 的 firstLayer;nil = 不写(老调用方)。
	RecordFirstLayer func(firstLayer map[string]any) error

	// 下面四项是 mihomo 的 auto_redirect 降级(上游 462 index.mjs:105 的 $):
	// Rebuild 关掉 tun.autoRedirect 重新装配;EntryPreflight 做入口 nft 预检(462 :86 的 ci);
	// BypassPortsConfigured / ClientRoutesEnabled 是降级门槛里的「有绕过端口」「有启用的终端分流」。
	// 门槛里的版本(openbox>=8)与 tun.auto-redirect 为真由 Deployer 自己判断。
	Rebuild               func(ctx context.Context, patch map[string]any) (*BuildResult, error)
	EntryPreflight        func(ctx context.Context, entry string) error
	BypassPortsConfigured func(ctx context.Context) bool
	ClientRoutesEnabled   func(ctx context.Context) bool
	// Version 返回 mihomo -v 的第一行(解析 -openbox.N 门槛用);nil = 现跑 mihomo -v。
	Version func(ctx context.Context) string

	// HealthTimeout 是等控制接口答话的时限(零值 20 秒);Poll 是两次探测之间的间隔(零值 500 毫秒)。
	HealthTimeout time.Duration
	Poll          time.Duration

	mu sync.Mutex
}

func (d *Deployer) fs() FS {
	if d.FS != nil {
		return d.FS
	}
	return OSFS{}
}

func (d *Deployer) healthTimeout() time.Duration {
	if d.HealthTimeout > 0 {
		return d.HealthTimeout
	}
	return 20 * time.Second
}

func (d *Deployer) poll() time.Duration {
	if d.Poll > 0 {
		return d.Poll
	}
	return 500 * time.Millisecond
}

func (d *Deployer) applyBudget() time.Duration {
	return 2*d.healthTimeout() + 3*time.Minute
}

func mihomoFail(stage, msg string, bad []string) DeployResult {
	if bad == nil {
		bad = []string{}
	}
	return DeployResult{Stage: stage, Message: msg, BadTags: bad}
}

// PrevPath 是上一份配置的备份(替换前写)。
func (d *Deployer) PrevPath() string { return d.Paths.Config + ".prev" }

// Deploy 做一次完整部署。
func (d *Deployer) Deploy(ctx context.Context) DeployResult {
	if !d.mu.TryLock() {
		r := mihomoFail(MihomoStageError, "已有一次部署正在进行,请稍后再试", nil)
		r.Busy = true
		return r
	}
	defer d.mu.Unlock()

	if d.Build == nil || d.Service == nil || d.Paths.Config == "" || d.ServiceName == "" {
		return mihomoFail(MihomoStageError, "部署没有配置完整(缺少配置生成、服务管理或路径)", nil)
	}

	// 1. 冲突检测:别的代理工具在跑就不启动,一个文件都不写、内核不动(上游 deploy.mjs 第 1 步,
	// 无条件检测 —— 内核自己在跑时也一样:两边都要接管防火墙、DNS 和路由,同时跑只会互相踩)。
	if d.Conflicts != nil {
		if names, err := d.Conflicts(ctx); err == nil && len(names) > 0 {
			return mihomoFail(MihomoStageConflict, mihomoConflictMessage(names), nil)
		}
	}
	// 2. 先摸清现状
	before, err := d.Service.Status(ctx, d.ServiceName)
	if err != nil {
		return mihomoFail(MihomoStageError, "读不到内核服务的状态,为安全起见没有改动:"+err.Error(), nil)
	}
	prev, err := os.ReadFile(d.Paths.Config)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return mihomoFail(MihomoStageError, "读不到当前的配置文件,为安全起见没有改动:"+err.Error(), nil)
	}
	hadPrev := err == nil

	// 2. 取指纹 → 生成 → 先在临时路径落盘 → mihomo -t 校验。到这里都没碰正式配置。
	// 指纹必须在生成之前取:生成过程中会顺带刷新规则集等输入,事后再取就和这份配置对不上了。
	fp := d.snapshot(ctx)
	baseSel := map[string]any{}
	if d.CommitSelections != nil && d.SnapshotSelections != nil {
		base, _, serr := d.SnapshotSelections()
		if serr != nil {
			return mihomoFail(MihomoStageError, "读取选中项失败,未应用:"+serr.Error(), nil)
		}
		if base != nil {
			baseSel = base
		}
	}
	res, err := d.Build.BuildMihomo(ctx)
	if err != nil {
		return mihomoFail(MihomoStageValidate, "生成配置失败:"+err.Error(), nil)
	}
	text, err := MarshalYAML(res.Config)
	if err != nil {
		return mihomoFail(MihomoStageValidate, "序列化配置失败:"+err.Error(), nil)
	}
	tmp := d.Paths.Config + ".candidate"
	if err := d.fs().WriteFile(tmp, text, 0o600); err != nil {
		return mihomoFail(MihomoStageValidate, "写临时配置文件失败:"+err.Error(), nil)
	}
	defer os.Remove(tmp)
	if err := Check(ctx, d.Mihomo, tmp, d.Home, 0); err != nil {
		var ce *CheckError
		if !errors.As(err, &ce) {
			// 不是「配置不合法」:找不到 mihomo、超时、跑不起来。照实说,不归因。
			return mihomoFail(MihomoStageValidate, err.Error(), nil)
		}
		// 归因(与 sing-box 那条同两步,见 validate.go):先按完整配置定位内核报错说的是哪个节点 / 组;
		// 定位不到才把配置按节点逐个探测一遍,把坏节点名字塞进 badTags。
		raw := FirstLine(ce.Output)
		cfg, perr := ParseYAML(text)
		if perr != nil {
			return mihomoFail(MihomoStageValidate, ce.Error(), nil)
		}
		desc := DescribeConfigError(raw, cfg, res.Nodes, res.Subscriptions, nil)
		if !desc.Located {
			bad, _ := AttributeBadNodes(ctx, d.Mihomo, d.Home, filepath.Dir(d.Paths.Config), cfg)
			desc = DescribeConfigError(raw, cfg, res.Nodes, res.Subscriptions, bad)
		}
		return mihomoFail(MihomoStageValidate, "mihomo 校验未通过:"+desc.Message, desc.BadTags)
	}

	// 校验通过、还没动系统:排队或校验期间用户点了停止,就到这里为止(上游 deploy.mjs 第 3 步
	// 之后那个检查点)。一个文件都没写,内核也没动,所以不需要回滚。
	if deploycancel.Cancelled(ctx) {
		return mihomoFail(MihomoStageCancelled, "部署被「停止」取消,没有改动系统", nil)
	}

	// 入口 nft 预检(上游 462 index.mjs:86 的 ci):失败时按 511 口径尝试降级纯 TUN(index.mjs:105 的 $),
	// 降不了按 validate 失败报错(与 511 实测的 stage=validate 一致)。
	warning := ""
	if d.EntryPreflight != nil && strings.TrimSpace(res.Entry) != "" {
		if perr := d.EntryPreflight(ctx, res.Entry); perr != nil {
			nb, w, derr := d.degradeToPureTun(ctx, res, perr)
			if derr != nil {
				return mihomoFail(MihomoStageValidate, derr.Error(), nil)
			}
			res = nb
			warning = w
		}
	}

	// 3. 应用。从这里起不再理会请求取消
	actx, cancel := context.WithTimeout(context.WithoutCancel(ctx), d.applyBudget())
	defer cancel()

	if hadPrev {
		if err := store.WriteFileAtomic(d.PrevPath(), prev, 0o600); err != nil {
			return mihomoFail(MihomoStageError, "备份旧配置失败,未应用:"+err.Error(), nil)
		}
	}
	meta := d.artifactMeta(actx)
	// 原样保存这次会动到的伴生文件与伴随文件:启动失败要恢复「原内核 + 原入口 + 原 DNS/防火墙」时用。
	undo := &deployUndo{
		artifacts: captureFS(d.fs(), d.Paths.EntryBypass, d.Paths.RouterKernel, d.Paths.DNSMasq),
		extra:     store.CaptureFiles(d.ExtraFiles...),
	}
	if hadPrev {
		undo.artifacts = append(undo.artifacts, captureFS(d.fs(), d.Paths.Config)...)
	}
	if err := d.writeArtifacts(res, meta); err != nil {
		return mihomoFail(MihomoStageError, "写入新配置失败,未应用:"+err.Error(), nil)
	}
	if d.SnapshotDNS != nil {
		if restore, serr := d.SnapshotDNS(actx); serr == nil {
			undo.dnsRestore = restore
		}
	}

	// 3b. DNS 接管(上游第 5 步:写盘之后、重启之前)。失败就回直连。
	if d.AfterWrite != nil {
		if err := d.AfterWrite(actx); err != nil {
			return d.toDirect(actx, MihomoStageError, "接管 DNS 失败:"+err.Error())
		}
	}
	// 3b-2. 第一层判定写进 config.meta.json(上游在 DNS 接管之后重写元数据,规则路由原样回传它)。
	if d.RecordFirstLayer != nil && res.FirstLayer != nil {
		if err := d.RecordFirstLayer(res.FirstLayer); err != nil {
			return d.toDirect(actx, MihomoStageError, "写入第一层判定失败:"+err.Error())
		}
	}
	// 3c. 防火墙(上游第 6 步)。
	if d.Firewall != nil {
		if err := d.Firewall(actx, tunDevice); err != nil {
			return d.toDirect(actx, MihomoStageError, "对齐防火墙规则失败:"+err.Error())
		}
	}
	// 3d. 重启前预检(上游第 7 步):二进制 / 配置在不在,再问 tun 设备。
	//
	// 预检之前先看「有没有被停止取消」:DNS / 防火墙已经按新配置改过了、内核还没起,这是半接管
	// 状态,被取消就得回滚到直连(上游 deploy.mjs 第 6 步之后那个检查点)。
	if deploycancel.Cancelled(actx) {
		return d.toDirect(actx, MihomoStageCancelled, "部署被「停止」取消")
	}
	if err := d.precheck(actx); err != nil {
		return d.toDirect(actx, MihomoStageStart, err.Error())
	}

	action := "start"
	if before.Running {
		action = "restart"
	}
	// 4. 重启内核并确认它真的起来了(上游 v0.1.511 的 mihomo 路径):
	//   - 起完看一眼状态,再等控制接口答话;
	//   - 没有「3 秒后再看一眼」的第二眼,没有确认在跑之后的后台盯防,也没有 auto_redirect 降级
	//     (实测:0 秒崩 → 约 20 秒后判失败并恢复原内核设置;1/2/8/20/50 秒崩 → running,不回收);
	//   - 起不来时按内核原话决定要不要原样再起一次(tun / 瞬时错误),仍不行就恢复原内核设置。
	autoRedirect := autoRedirectOfMihomo(res.Config)
	retry := mihomoRetry{autoRedirect: autoRedirect}
	tunRetried := false
	var mark kernelwatch.Mark
	for {
		mark = d.logMark(actx)
		sres, serr := d.Service.Do(actx, d.ServiceName, action)
		if serr != nil || !sres.OK {
			return d.toDirect(actx, MihomoStageStart, "内核"+mihomoActionName(action)+"失败:"+describeService(sres, serr))
		}
		// 面板刚重启过内核:看门狗在这之后的一小段时间里不把「没在跑」当异常(见 internal/kernelrestart)。
		kernelrestart.Mark()
		// 内核已经起了:被停止取消的话交给排在后面的那个停止动作去停,这里只要别报成功、别开自启。
		if deploycancel.Cancelled(actx) {
			return mihomoFail(MihomoStageCancelled, "部署被「停止」取消,内核由随后的停止动作处理", nil)
		}
		reason, tunErr := d.startFailureDetail(actx)
		if reason == "" {
			break
		}
		// 上游 462 index.mjs:94 的 HE:启动期 TUN 错误可重试(vC)时停内核、等 1.5 秒、再起一次(只一次)。
		if tunErr != "" && !tunRetried && tunRetryableRe.MatchString(tunErr) {
			tunRetried = true
			if _, serr := d.Service.Do(actx, d.ServiceName, "stop"); serr != nil {
				return d.restoreKernel(actx, prev, hadPrev, reason, undo)
			}
			if !sleepCtx(actx, 1500*time.Millisecond) {
				return d.restoreKernel(actx, prev, hadPrev, reason, undo)
			}
			action = "restart"
			continue
		}
		// 上游 462 index.mjs:108:redirectTunFailure(TUN 报 auto-redirect/nftables 起不来)时降级一次纯 TUN。
		if tunErr != "" && warning == "" && redirectTunRe.MatchString(tunErr) {
			nb, w, derr := d.degradeToPureTun(actx, res, errors.New(reason))
			if derr == nil {
				res = nb
				warning = w
				meta = d.artifactMeta(actx)
				if werr := d.writeArtifacts(res, meta); werr != nil {
					return d.restoreKernel(actx, prev, hadPrev, reason, undo)
				}
				if _, serr := d.Service.Do(actx, d.ServiceName, "stop"); serr != nil {
					return d.restoreKernel(actx, prev, hadPrev, reason, undo)
				}
				action = "restart"
				continue
			}
		}
		fatal := d.lastFatal(actx, mark, false)
		if wait, again := retry.next(fatal); again {
			if !sleepCtx(actx, wait) {
				return d.restoreKernel(actx, prev, hadPrev, reason, undo)
			}
			action = "restart"
			continue
		}
		return d.restoreKernel(actx, prev, hadPrev, reason, undo)
	}

	note := ""
	// 部署成功 = 这台机器确实要用这个内核,打开它的开机自启(与 sing-box 那条同)。
	// 失败不阻断部署:内核已经在跑,只是重启后不会自动回来,记进提示里。
	if _, eerr := d.Service.Do(actx, d.ServiceName, "enable"); eerr != nil {
		note = "已运行,但设置开机自启失败:" + eerr.Error()
	}
	if err := WriteInputs(d.fs(), d.Paths.Inputs, res.Fingerprint); err != nil {
		m := "写入输入指纹失败:" + err.Error()
		if note == "" {
			note = m
		} else {
			note += ";" + m
		}
	}
	if d.CommitSelections != nil {
		if err := d.CommitSelections(actx, baseSel, res.SelectionsAny()); err != nil {
			msg := "选中项没保存成功:" + err.Error()
			if note == "" {
				note = msg
			} else {
				note += ";" + msg
			}
		}
	} else if d.SaveSelections != nil {
		if err := d.SaveSelections(res.SelectionsAny()); err != nil {
			msg := "选中项没保存成功:" + err.Error()
			if note == "" {
				note = msg
			} else {
				note += ";" + msg
			}
		}
	}
	// 部署成功:记下这次的输入指纹,service/status 的 pendingRestart 据此清零。
	// 之前 mihomo 这条完全没有这一步,真机上「改配置 → 部署」之后 pendingRestart 一直是真。
	d.recordApplied(fp)
	// 存故障转移计划(与 sing-box 那条同义)。漏了它,mihomo 下配了 failover 组也不会有计划。
	if d.RecordNodeDirect != nil {
		if err := d.RecordNodeDirect(res.NodeDirectResolution); err != nil {
			m := "节点直连解析结果没写进部署元数据:" + err.Error()
			if note == "" {
				note = m
			} else {
				note += ";" + m
			}
		}
	}
	if d.SavePlan != nil {
		if err := d.SavePlan(res.Failover); err != nil {
			m := "故障转移计划没保存成功,故障转移状态可能不准:" + err.Error()
			if note == "" {
				note = m
			} else {
				note += ";" + m
			}
		}
	}
	// 511 的 mihomo 路径没有「确认在跑之后继续盯」的后台盯防(实测 1/2/8/20/50 秒崩都不回收),
	// 所以这里不交出 Watch;晚崩交给面板的内核看门狗(internal/kernelwatchdog)按 511 的口径处理。
	return DeployResult{OK: true, Stage: MihomoStageRunning,
		Message: note, Warning: joinWarnings(warning, res.Warnings), BadTags: []string{}, Kernel: "mihomo"}
}

// 511 的两条失败原因(逐字):进程没起来 / 控制接口没答话。
const (
	reasonNotRunning   = "内核没有进入运行状态"
	reasonNoController = "未收到目标内核的控制接口响应"
)

// startFailureReason 起完内核看一眼:进程在不在跑、控制接口答不答话。
// 都通过返回空串;否则返回 511 那两条原因之一(实测文案逐字)。
// startFailureDetail 在 startFailureReason 的基础上,按 462 index.mjs:94 的口径问一次
// GET /openbox/tun(仅 openbox 构建 >=14):error 非空时返回 reason "mihomo TUN 启动失败：<text>"
// 与原始 error 文本(给 retryableTun / redirectTunFailure 分类用)。
func (d *Deployer) startFailureDetail(ctx context.Context) (string, string) {
	reason := d.startFailureReason(ctx)
	if reason != "" {
		return reason, ""
	}
	if d.openboxBuild(ctx) < 14 {
		return "", ""
	}
	addr, secret, err := ControllerFromFile(d.Paths.Config)
	if err != nil {
		return "", ""
	}
	txt := queryMihomoTunError(ctx, addr, secret)
	if txt == "" {
		return "", ""
	}
	return "mihomo TUN 启动失败：" + tunFailureText(txt), txt
}

func (d *Deployer) startFailureReason(ctx context.Context) string {
	// 读不到状态按没在跑处理(上游 serviceStatus 在命令失败时也返回 running:false)
	if st, err := d.Service.Status(ctx, d.ServiceName); err != nil || !st.Running {
		return reasonNotRunning
	}
	addr, secret, err := ControllerFromFile(d.Paths.Config)
	if err != nil {
		return reasonNoController
	}
	if err := d.waitController(ctx, addr, secret); err != nil {
		return reasonNoController
	}
	return ""
}

// waitController 等控制接口答话(511 的口径:答过就算起来,不做「稳定一小会儿再复核」——
// 实测 1/2 秒崩的内核只要控制接口在崩之前答过一次,511 照样判 running)。
func (d *Deployer) waitController(ctx context.Context, addr, secret string) error {
	deadline := time.Now().Add(d.healthTimeout())
	var last error
	for {
		if last = probeMihomoController(ctx, addr, secret); last == nil {
			return nil
		}
		if time.Now().After(deadline) {
			return last
		}
		if !sleepCtx(ctx, d.poll()) {
			return ctx.Err()
		}
	}
}

// deployUndo 是部署前原内核现场的快照:启动失败恢复原内核时把伴生文件、伴随文件和 DNS 接管一起还原。
type deployUndo struct {
	artifacts  []fsSnapshot
	extra      []store.FileSnapshot
	dnsRestore func(context.Context) error
}

// restoreKernel 起不来时恢复原内核设置:写回上一份配置、入口、router-kernel、dnsmasq 标记与伴随文件,
// 重启并确认原内核起来后,再把 DNS 接管恢复成部署前的样子。
// 提示按 511 的口径拼:<原因>,<恢复结果>;恢复本身没成功要如实说,免得界面报「已恢复」而内核其实没跑。
func (d *Deployer) restoreKernel(ctx context.Context, prev []byte, hadPrev bool, reason string, undo *deployUndo) DeployResult {
	outcome := "已恢复原内核设置"
	if undo != nil {
		if err := restoreFS(d.fs(), undo.artifacts); err != nil {
			return DeployResult{Stage: MihomoStageStart, Message: reason + "，恢复原内核失败：" + err.Error(), BadTags: []string{}}
		}
		if err := store.RestoreFiles(undo.extra); err != nil {
			return DeployResult{Stage: MihomoStageStart, Message: reason + "，恢复原内核失败：" + err.Error(), BadTags: []string{}}
		}
	} else if hadPrev {
		if err := store.WriteFileAtomic(d.Paths.Config, prev, 0o600); err != nil {
			return DeployResult{Stage: MihomoStageStart, Message: reason + "，恢复原内核失败：" + err.Error(), BadTags: []string{}}
		}
	}
	if res, err := d.Service.Do(ctx, d.ServiceName, "restart"); err != nil || !res.OK {
		return DeployResult{Stage: MihomoStageStart,
			Message: reason + "，恢复原内核失败：" + describeService(res, err), BadTags: []string{}}
	}
	if why := d.startFailureReason(ctx); why != "" {
		outcome = "恢复原内核失败：" + why
	} else if undo != nil && undo.dnsRestore != nil {
		if derr := undo.dnsRestore(ctx); derr != nil {
			outcome = "恢复原内核失败：恢复 DNS 接管失败: " + derr.Error()
		}
	}
	return DeployResult{Stage: MihomoStageStart, Message: reason + "，" + outcome, BadTags: []string{}}
}

// artifactMeta 是落盘伴生文件的口径:目前只需要知道是不是 OpenWrt 的 dnsmasq 模式。
// 正常部署与 auto_redirect 降级后的重新落盘共用一份算法,免得两处各写一遍还对不上。
func (d *Deployer) artifactMeta(ctx context.Context) ArtifactMeta {
	meta := d.Meta
	if d.DNSMode != nil {
		meta.DNSMasq = d.DNSMode(ctx) == "dnsmasq"
	}
	if meta.DNSMasq {
		meta.DNSMasq = d.Platform == "openwrt"
	}
	return meta
}

// writeArtifacts 先写配置/入口/内核标记,不写 mihomo.inputs:511 是内核启动成功后才写输入指纹,
// 失败/取消/回滚时旧指纹文件必须原样留着,否则会误判「配置已应用」。
func (d *Deployer) writeArtifacts(res *BuildResult, meta ArtifactMeta) error {
	paths := d.Paths
	paths.Inputs = ""
	return WriteArtifacts(d.fs(), paths, res, meta)
}

// waitHealthy 等到「服务在跑 + 控制接口答话 + 稳定一小会儿仍然如此」。
//
// 511 的 mihomo 路径不做「稳定一小会儿再复核」(实测 1/2 秒崩的内核只要控制接口答过一次就判 running),
// 所以部署流程用的是上面的 waitController;这个方法现在没有调用方,留着只会误导,删掉。

func sleepCtx(ctx context.Context, dur time.Duration) bool {
	t := time.NewTimer(dur)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-t.C:
		return true
	}
}

// probeMihomoController 问 mihomo 的 /version(带 secret)。200 才算控制接口真的起来了。
func probeMihomoController(ctx context.Context, addr, secret string) error {
	cctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	u := url.URL{Scheme: "http", Host: dialControllerAddr(addr), Path: "/version"}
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

// dialControllerAddr 把监听地址换成本机能连的:空主机 / 0.0.0.0 / :: 换成回环。
func dialControllerAddr(listen string) string {
	listen = strings.TrimSpace(listen)
	if listen == "" {
		return ""
	}
	host, port, err := net.SplitHostPort(listen)
	if err != nil || port == "" {
		return listen
	}
	if ip := net.ParseIP(host); host == "" || (ip != nil && ip.IsUnspecified()) {
		host = "127.0.0.1"
	}
	return net.JoinHostPort(host, port)
}

// toDirect 回滚到直连(上游 system/deploy.mjs 的 rollbackToDirect):停内核 → 还原 DNS →
// 撤掉代理侧防火墙规则。不换回旧配置 —— 旧配置留在 .prev 里供人工恢复。
func (d *Deployer) toDirect(ctx context.Context, stage, reason string) DeployResult {
	summary := "已恢复直连"
	if d.Rollback != nil {
		summary, _ = d.Rollback(ctx)
	} else if res, err := d.Service.Do(ctx, d.ServiceName, "stop"); err != nil || !res.OK {
		summary = "恢复直连未完成（stop-core: " + describeService(res, err) + "）"
	}
	return DeployResult{Stage: stage, BadTags: []string{}, RolledBack: true, Message: reason + "," + summary}
}

// precheck 是重启前的核对(上游 deploy.mjs 第 7 步):二进制、配置在不在,再问 tun 设备。
func (d *Deployer) precheck(ctx context.Context) error {
	if _, err := os.Stat(d.Mihomo); err != nil {
		return fmt.Errorf("mihomo 二进制或配置文件缺失")
	}
	if _, err := os.Stat(d.Paths.Config); err != nil {
		return fmt.Errorf("mihomo 二进制或配置文件缺失")
	}
	if d.Precheck != nil {
		return d.Precheck(ctx)
	}
	return nil
}

// mihomoConflictMessage 是检测到别的代理工具在跑时给用户看的话(与上游 system/conflicts.mjs 同一句)。
func mihomoConflictMessage(names []string) string {
	joined := strings.Join(names, "、")
	return "检测到 " + joined + " 正在运行。同一台路由器上不能同时运行两个代理工具,会互相冲突,Open-Box 不启动内核。请先停用 " + joined + "(关掉它的主开关或卸载)再启动。"
}

func describeService(res system.ActionResult, err error) string {
	switch {
	case err != nil:
		return err.Error()
	case res.Stderr != "":
		return res.Stderr
	}
	return fmt.Sprintf("退出码 %d", res.Code)
}

func mihomoActionName(a string) string {
	if a == "restart" {
		return "重启"
	}
	return "启动"
}

// snapshot 在生成配置之前取「这次部署用到的输入」的指纹;取不到只当作没有,部署照常进行
// (与 sing-box 那条同义:取不到就不判断 pendingRestart,而不是让部署失败)。
func (d *Deployer) snapshot(ctx context.Context) singbox.Fingerprint {
	if d.Track == nil {
		return nil
	}
	fp, err := d.Track.Snapshot(ctx)
	if err != nil {
		return nil
	}
	return fp
}

// recordApplied 在部署成功后存指纹。存失败不影响部署结果(系统已经变了,调用方必须拿到真实结果)。
func (d *Deployer) recordApplied(fp singbox.Fingerprint) {
	if d.Track == nil || fp == nil {
		return
	}
	_ = d.Track.Record(fp)
}

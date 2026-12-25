package hotapply

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/timeflysoon/Open-Box/backend/internal/hotswap"
	"github.com/timeflysoon/Open-Box/backend/internal/kernelhttp"
	"github.com/timeflysoon/Open-Box/backend/internal/singbox"
)

// Doer 是发一次内核控制接口请求(测试里换成假的)。
type Doer func(ctx context.Context, method, path string, body []byte, secret string) (status int, resp []byte, err error)

// DoHTTP 是真实的请求:走控制接口共享连接池(与其它控制接口调用一致),60 秒超时(上游同值)。
func DoHTTP(addr, secret string) Doer {
	return func(ctx context.Context, method, path string, body []byte, _ string) (int, []byte, error) {
		cctx, cancel := context.WithTimeout(ctx, 60*time.Second)
		defer cancel()
		u := url.URL{Scheme: "http", Host: addr}
		if i := strings.IndexByte(path, '?'); i >= 0 {
			// 控制接口的查询参数(如 mihomo PUT /configs?force=true)不能塞进 Path:
			// url.URL.String 会把 ? 编码成 %3F,服务器按路径匹配直接回 404。
			u.Path, u.RawQuery = path[:i], path[i+1:]
		} else {
			u.Path = path
		}
		req, err := http.NewRequestWithContext(cctx, method, u.String(), bytes.NewReader(body))
		if err != nil {
			return 0, nil, err
		}
		if body != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		if secret != "" {
			req.Header.Set("Authorization", "Bearer "+secret)
		}
		resp, err := kernelhttp.Do(req)
		if err != nil {
			return 0, nil, err
		}
		data, rerr := kernelhttp.ReadBody(resp, 1<<20)
		if rerr != nil {
			return 0, nil, rerr
		}
		return resp.StatusCode, data, nil
	}
}

// SingBoxSwap 是 sing-box 的在线换出站流程。
type SingBoxSwap struct {
	// ConfigFile 是正式配置(config.json):既是「内核正在跑的」,也是换成功之后要写回去的。
	ConfigFile string
	// Build 按此刻的设置现算一份配置。
	Build func(ctx context.Context) (*singbox.Built, error)
	// Check 把一份待应用的配置交给 `sing-box check`。
	Check func(ctx context.Context, data []byte) error
	// WriteConfig 原子写 ConfigFile(0600)。
	WriteConfig func(data []byte) error
	// WriteNodeDirect 重写「订阅和节点站点直连」的规则集(内容变了才写),返回改写过的 tag。
	WriteNodeDirect func(ctx context.Context, cfg map[string]any, direct any) ([]string, error)
	// Controller 从正式配置里读控制地址和 secret。
	Controller func() (addr, secret string, err error)
	// Do 发请求(默认见 DoHTTP)。
	Do Doer
	// SyncPlan 非 nil:换成功之后把新的故障转移计划交给调用方(它负责比对、落盘、让管理器重载)。
	// 组的成员列表跟着节点走,节点增删之后计划里留着旧 tag,故障转移会去选一个内核里不存在的名字。
	SyncPlan func(ctx context.Context, plan any)
	// SnapshotSelections 非 nil 时在生成配置之前读取当前快照(并发提交时用于比对,防止覆盖新选择)。
	SnapshotSelections func() (snapshot map[string]any, pending map[string]any, err error)
	// CommitSelections 非 nil 时,在成功应用之后把这次实际生效的选择原子提交进持久化存储;
	// 失败会回滚内核与配置,不留下半截状态。
	CommitSelections func(ctx context.Context, base, applied map[string]any) error
	// MigrateSelections 非 nil 时,在配置生效后把旧选择迁移 / 恢复到内核 selector(组重建后默认值可能变了)。
	// 返回最终实际生效的选择(供 CommitSelections 提交);失败会回滚内核与配置。
	MigrateSelections func(ctx context.Context, config map[string]any, base, applied map[string]any) (map[string]any, error)
	// EntryFile / ApplyEntry 非 nil 时:热更新顺带把入口旁路(mihomo/sing-box entry nft)在线换成
	// 这次装配出的 built.Entry;失败连同出站/配置/选择一起回滚。
	EntryFile  string
	ApplyEntry func(ctx context.Context, entry string) error
	// DNSForward 非 nil 时:出站/入口更新成功后按当前选择重算 dnsmasq 转发名单(Reflow);
	// 失败时把入口、DNS 接管与开关状态恢复回更新前。
	DNSForward  func(ctx context.Context) error
	SnapshotDNS func(ctx context.Context) (func(context.Context) error, error)
}

// Apply 跑一次。失败时 config.json 一个字节都不动。
func (s *SingBoxSwap) Apply(ctx context.Context, track NodeTracker, deploying func() bool) Result {
	raw, err := os.ReadFile(s.ConfigFile)
	if err != nil {
		// 内核在跑但没有配置:不是我们能判断的情形,交给「待重启」那套
		return Result{OK: true, Skipped: "not-deployed"}
	}
	var deployed map[string]any
	if err := json.Unmarshal(raw, &deployed); err != nil {
		return Result{OK: true, Skipped: "not-deployed"}
	}
	baseSnapshot := map[string]any{}
	pendingSelections := map[string]any{}
	hasPendingInfo := false
	if s.CommitSelections != nil && s.SnapshotSelections != nil {
		base, pending, serr := s.SnapshotSelections()
		if serr != nil {
			return Result{OK: false, Reason: "error", Message: "读取选中项失败:" + serr.Error()}
		}
		hasPendingInfo = true
		if base != nil {
			baseSnapshot = base
		}
		pendingSelections = pending
	}
	built, err := s.Build(ctx)
	if err != nil {
		return Result{OK: false, Reason: "generate", Message: err.Error()}
	}
	if built == nil || built.Config == nil {
		return Result{OK: false, Reason: "generate", Message: "没有生成出配置"}
	}
	fresh := built.Config
	// 新增或更换节点专用 DNS 解析器:当前配置引用了部署态内核里还没有的解析器/tag,在线换出站
	// 和规则热换代都带不进去;必须重启。仅退役(停用/删除订阅后旧解析器闲置)不算变化。
	if hotswap.NodeDNSServersChanged(deployed, fresh) {
		reason, msg := singbox.InfraChange([]string{singbox.DetailDNSNodeResolver})
		return Result{OK: false, Reason: reason, Message: msg}
	}
	// 目标分流解锁筛选:规则目标从策略名改成 __uf: 派生组(或派生组指纹变化)是规则结构变化,
	// 只换出站的内核接口改不了;保留运行中的安全配置并提示需要重启部署。
	if singbox.UnlockStructureChanged(deployed, fresh, built.Profile) {
		return Result{OK: false, Reason: "route", Message: "目标分流解锁规则结构已变更，需要重启内核后生效"}
	}
	applied := map[string]any{}
	for k, v := range built.Selections {
		if name, ok := v.(string); ok && k != "" && name != "" {
			applied[k] = name
		}
	}

	plan, err := hotswap.PlanOutboundUpdate(deployed, fresh)
	if err != nil {
		// 没法在线换(endpoint/出站换种类、依赖成环):留给重启
		return Result{OK: false, Reason: "plan", Message: err.Error()}
	}
	total := plan.Total()

	routeChanged, dnsChanged, runtimeAllowed := hotswap.RuntimeRuleUpdate(deployed, fresh)
	wantRuntime := runtimeAllowed && (routeChanged || dnsChanged)
	oldRouteRules := sectionRules(deployed, "route")
	oldDNSRules := sectionRules(deployed, "dns")
	newRouteRules := sectionRules(fresh, "route")
	newDNSRules := sectionRules(fresh, "dns")

	var (
		next           = deployed
		do             Doer
		secret         string
		configWritten  bool
		runtimeApplied bool
	)
	if total > 0 || wantRuntime {
		if wantRuntime {
			addr, sec, cerr := s.Controller()
			if cerr != nil {
				return Result{OK: false, Reason: "kernel", Message: cerr.Error()}
			}
			secret = sec
			do = s.Do
			if do == nil {
				do = DoHTTP(addr, secret)
			}
			// 老内核没有 /openbox/runtime 或 rules 不为 1:不冒充规则热换代,按原路径只换出站。
			st, body, rerr := do(ctx, http.MethodGet, "/openbox/runtime", nil, secret)
			supported := false
			if rerr == nil && st >= 200 && st < 300 {
				var cap struct {
					Rules int `json:"rules"`
				}
				if json.Unmarshal(body, &cap) == nil && cap.Rules >= 1 {
					supported = true
				}
			}
			if !supported {
				wantRuntime = false
			}
		}
		if total > 0 || wantRuntime {
			if total > 0 {
				next = hotswap.WithOutbounds(deployed, fresh)
			}
			if wantRuntime {
				next = hotswap.WithRuntimeRules(next, fresh, routeChanged, dnsChanged)
			}
			data, err := json.Marshal(next)
			if err != nil {
				return Result{OK: false, Reason: "generate", Message: "序列化配置失败:" + err.Error()}
			}
			if err := s.Check(ctx, data); err != nil {
				return Result{OK: false, Reason: "validate", Message: "sing-box 校验未通过:" + err.Error()}
			}
			if do == nil {
				addr, sec, cerr := s.Controller()
				if cerr != nil {
					return Result{OK: false, Reason: "kernel", Message: cerr.Error()}
				}
				secret = sec
				do = s.Do
				if do == nil {
					do = DoHTTP(addr, secret)
				}
			}
			body := plan.Body()
			if wantRuntime {
				body = plan.BodyWithRuntime(newRouteRules, newDNSRules)
			}
			status, resp, err := do(ctx, http.MethodPut, "/openbox/outbounds", body, secret)
			if err != nil {
				return Result{OK: false, Reason: "kernel", Message: "内核接口不通:" + err.Error()}
			}
			// 老内核(tcp12 及以前)没有这个接口:只能重启
			if status == http.StatusNotFound {
				return Result{OK: false, Reason: "kernel-old", Message: "内核版本太老,不支持在线替换节点"}
			}
			if status < 200 || status >= 300 {
				// 409 / 400:内核核对没过,什么都没动;500:建到一半失败,前面的已经换了 —— 两种都留给重启收拾,
				// 配置文件不动(运行中的配置和新的还是不一样,「待重启」会提示)
				return Result{OK: false, Reason: "kernel-error", Message: kernelMessage(resp, status)}
			}
			if wantRuntime {
				var rr struct {
					Runtime *bool `json:"runtime"`
				}
				if json.Unmarshal(resp, &rr) == nil && rr.Runtime != nil && !*rr.Runtime {
					return Result{OK: false, Reason: "kernel-error", Message: "内核未确认规则热加载"}
				}
				runtimeApplied = true
			}
			if deploying != nil && deploying() {
				// 部署刚好开始了:它会按同一批输入重写 config.json,这次不写(内核里的出站已经是新的,
				// 盘上那份交给部署;它部署成功时会整份记指纹,不会留下「待重启」)
				return Result{OK: true, Changed: total}
			}
			if err := s.WriteConfig(data); err != nil {
				// 内核已经换了、盘上写不回去:尝试把内核恢复成应用前的出站/规则,避免运行态与磁盘分叉。
				if rerr := s.rollbackOutboundsAndRules(ctx, do, secret, fresh, deployed, oldRouteRules, oldDNSRules, runtimeApplied); rerr != nil {
					return Result{OK: false, Reason: "error", RollbackFailed: true,
						Message: "配置文件写不回去:" + err.Error() + ";内核回滚失败:" + rerr.Error()}
				}
				return Result{OK: false, Reason: "error", RolledBack: true, Message: "配置文件写不回去:" + err.Error()}
			}
			configWritten = true
		}
	}

	oldEntry := ""
	if s.EntryFile != "" {
		if b, rerr := os.ReadFile(s.EntryFile); rerr == nil {
			oldEntry = strings.TrimSpace(string(b))
		}
	}
	entryChanged := false
	desiredEntry := strings.TrimSpace(built.Entry)
	if s.EntryFile != "" && s.ApplyEntry != nil && desiredEntry != oldEntry {
		entryChanged = true
	}
	var dnsRestore func(context.Context) error
	dnsApplied := false
	rollback := func(reason string) Result {
		if entryChanged && s.ApplyEntry != nil {
			_ = s.ApplyEntry(ctx, oldEntry)
		}
		if dnsApplied && dnsRestore != nil {
			if rerr := dnsRestore(ctx); rerr != nil {
				reason += ";DNS 回滚失败:" + rerr.Error()
			}
		}
		if total == 0 && !runtimeApplied {
			return Result{OK: false, Reason: "error", RolledBack: entryChanged || dnsApplied, Message: reason}
		}
		if rerr := s.rollbackOutboundsAndRules(ctx, do, secret, fresh, deployed, oldRouteRules, oldDNSRules, runtimeApplied); rerr != nil {
			return Result{OK: false, Reason: "error", RollbackFailed: true,
				Message: reason + ";内核回滚失败:" + rerr.Error()}
		}
		if configWritten {
			if werr := s.WriteConfig(raw); werr != nil {
				return Result{OK: false, Reason: "error", RollbackFailed: true,
					Message: reason + ";内核已回滚但旧配置写不回去:" + werr.Error()}
			}
		}
		return Result{OK: false, Reason: "error", RolledBack: true, Message: reason}
	}
	if (entryChanged || s.DNSForward != nil) && s.SnapshotDNS != nil {
		if fn, serr := s.SnapshotDNS(ctx); serr == nil {
			dnsRestore = fn
		}
	}

	// 只在出站配置确实变化时迁移选择:配置没变(total == 0)时选择器结构没变,再去 PUT 选择既没必要,
	// 也会在面板重启重用旧快照时把用户 / 故障转移刚切换的选择改回去。没有待生效信息(旧调用方 / 测试)
	// 或无待生效选择时,未变化的配置不再写选择快照。有待生效选择时仍要提交以消费它。
	selectionWork := total > 0 || !hasPendingInfo || len(pendingSelections) > 0
	if total > 0 && s.MigrateSelections != nil {
		migrated, merr := s.MigrateSelections(ctx, next, baseSnapshot, applied)
		if merr != nil {
			return rollback("恢复节点选择失败:" + merr.Error())
		}
		if migrated != nil {
			applied = migrated
		}
	}

	// 订阅和节点站点直连的规则集:内容变了才写,内核自己重新加载(source 格式 + fswatch)
	var nodeDirect []string
	if built.DirectHosts != nil && s.WriteNodeDirect != nil {
		written, err := s.WriteNodeDirect(ctx, next, built.DirectHosts)
		if err != nil {
			return rollback("写节点直连规则集失败:" + err.Error())
		}
		nodeDirect = written
	}

	if entryChanged {
		if err := s.ApplyEntry(ctx, desiredEntry); err != nil {
			return rollback("更新入口规则失败:" + err.Error())
		}
	}
	if s.DNSForward != nil && (entryChanged || total > 0) {
		dnsApplied = true
		if err := s.DNSForward(ctx); err != nil {
			return rollback("更新 DNS 转发失败:" + err.Error())
		}
	}

	if selectionWork && s.CommitSelections != nil {
		if err := s.CommitSelections(ctx, baseSnapshot, applied); err != nil {
			return rollback("保存选中项失败:" + err.Error())
		}
	}

	if total > 0 && s.SyncPlan != nil {
		s.SyncPlan(ctx, built.Failover)
	}

	if total == 0 && len(nodeDirect) == 0 && !entryChanged && !dnsApplied && !runtimeApplied {
		// 运行中的配置已经和本次输入一致(比如多订阅共享同一条代理路由,只改了其中一个订阅的
		// 直连开关/代理出口,生成的规则没变):如果「待重启」还挂着 nodes,把它清掉;没挂就
		// 什么都不做(不白写一次记录)。规则确实变了但没走成 runtime 时不能清。
		if !routeChanged && !dnsChanged && track != nil {
			if pt, ok := track.(interface {
				Pending(context.Context) (singbox.PendingRestart, error)
			}); ok {
				if pr, err := pt.Pending(ctx); err == nil && pr.Pending {
					for _, r := range pr.Reasons {
						if r == singbox.ReasonNodes {
							_ = track.RecordNodes(ctx)
							break
						}
					}
				}
			}
		}
		return Result{OK: true}
	}
	// 内核里的出站已经是新的(或者节点直连的名单已经写进规则集):把「节点」这一组记成已应用。
	// DNS / 分流 / 入站还是旧配置,那几组继续报。
	if track != nil {
		// 记不上只影响右上角提示(会多报一次重启),不影响这次换的结果
		_ = track.RecordNodes(ctx)
		if runtimeApplied {
			if rt, ok := track.(RuntimeRulesTracker); ok {
				_ = rt.RecordRuntimeRules(ctx, routeChanged, dnsChanged)
			}
		}
		if entryChanged {
			if et, ok := track.(EntryTracker); ok {
				_ = et.RecordEntry(ctx, singbox.DetailBypassPorts)
			}
		}
	}
	changedCount := total
	if runtimeApplied {
		if routeChanged {
			changedCount++
		}
		if dnsChanged {
			changedCount++
		}
	}
	if entryChanged {
		changedCount++
	}
	return Result{
		OK: true, Changed: changedCount,
		Created: plan.Created, Replaced: plan.Replaced, Removed: plan.Remove,
		NodeDirect: nodeDirect,
	}
}

func sectionRules(cfg map[string]any, section string) any {
	m, _ := cfg[section].(map[string]any)
	if m == nil {
		return []any{}
	}
	if r, ok := m["rules"]; ok && r != nil {
		return r
	}
	return []any{}
}

// rollbackOutboundsAndRules 按 reverse plan 回滚出站，并在本次做过 runtime 规则热换代时一并恢复旧规则。
func (s *SingBoxSwap) rollbackOutboundsAndRules(ctx context.Context, do Doer, secret string, current, target map[string]any, oldRouteRules, oldDNSRules any, runtimeApplied bool) error {
	if do == nil {
		return fmt.Errorf("没有内核控制接口")
	}
	plan, err := hotswap.PlanOutboundUpdate(current, target)
	if err != nil {
		return fmt.Errorf("无法规划回滚:%w", err)
	}
	if !runtimeApplied {
		if plan.Total() == 0 {
			return nil
		}
		status, resp, err := do(ctx, http.MethodPut, "/openbox/outbounds", plan.Body(), secret)
		if err != nil {
			return err
		}
		if status < 200 || status >= 300 {
			return fmt.Errorf("%s", kernelMessage(resp, status))
		}
		return nil
	}
	status, resp, err := do(ctx, http.MethodPut, "/openbox/outbounds", plan.BodyWithRuntime(oldRouteRules, oldDNSRules), secret)
	if err != nil {
		return err
	}
	if status < 200 || status >= 300 {
		return fmt.Errorf("%s", kernelMessage(resp, status))
	}
	return nil
}

// rollbackOutbounds 用 reverse plan 把内核出站从 current 恢复回 target。
// 失败返回错误(调用方据此标记 RollbackFailed / Fail-Open 风险)。
func (s *SingBoxSwap) rollbackOutbounds(ctx context.Context, do Doer, secret string, current, target map[string]any) error {
	if do == nil {
		return fmt.Errorf("没有内核控制接口")
	}
	plan, err := hotswap.PlanOutboundUpdate(current, target)
	if err != nil {
		return fmt.Errorf("无法规划回滚:%w", err)
	}
	if plan.Total() == 0 {
		return nil
	}
	status, resp, err := do(ctx, http.MethodPut, "/openbox/outbounds", plan.Body(), secret)
	if err != nil {
		return err
	}
	if status < 200 || status >= 300 {
		return fmt.Errorf("%s", kernelMessage(resp, status))
	}
	return nil
}

// kernelMessage 从内核的响应里抠出 message(老内核的 404 不是 JSON,这里兜住)。
func kernelMessage(resp []byte, status int) string {
	var body struct {
		Message string `json:"message"`
	}
	if err := json.Unmarshal(resp, &body); err == nil && body.Message != "" {
		return body.Message
	}
	return fmt.Sprintf("HTTP %d", status)
}

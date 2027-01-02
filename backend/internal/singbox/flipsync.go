package singbox

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/timeflysoon/Open-Box/backend/internal/store"
)

// FlipSyncer 让 DNS 解析的方向(热切换开关 obflip-*)跟着内核此刻的节点选择走。
//
// 为什么需要:每个站点集在 DNS 里有「走代理(FakeIP / 代理侧解析)」和「走直连」两支,由开关文件决定此刻哪支生效。
// 开关只在部署时写一次,按当时的选择算;用户随后在代理页(或故障转移)改了选择,连接方向变了,
// 开关却没人翻面——于是连接走代理、域名却仍由直连 DNS 解析,境外域名拿到被污染的真实地址,
// 终端连过去超时。上游由 Node 端在选择变化时重写开关文件,自研版此前只在部署时写。
//
// 做法:平时由选择变化事件(Trigger:代理页手动切换、故障转移自动切换、在线热更新完成)立即触发一次检查;
// 另外每隔 Interval 做一次兜底检查(防止漏掉外部改选择/内核重启)。检查只读一次本机 GET /proxies,
// 只在选择和上次不同(或刚启动、内核刚起来)时才重新装配,把新的开关状态写回已部署配置引用的开关文件;
// 有文件真的变了,再重算 dnsmasq 的转发名单(见 DNSForward)、清一次 DNS 缓存。
type FlipSyncer struct {
	// Selections 读内核此刻的选择;内核没在跑返回 error。
	Selections func(ctx context.Context) (map[string]any, error)
	// Build 按当前档案和内核此刻的选择装配(*Generator.Build,已接 WithSelections)。
	Build func(ctx context.Context) (*Built, error)
	// Config 读已部署的配置(开关文件路径取自它,和内核实际引用的一致)。
	Config func() (map[string]any, error)
	Files  Files
	// Active 为假(例如当前内核是 mihomo)时什么也不做;nil = 总是启用。
	Active func() bool
	// AfterChange 在有开关文件被改写、转发名单也跟上了之后调用(清 DNS 缓存);可为 nil。
	AfterChange func(ctx context.Context)

	// RoutingHash 现算「此刻分流设置」的指纹(core 的 routingFingerprint)。与 DeployedHash 成对使用;
	// 任一为 nil = 不设闸(行为与以前完全一致)。
	RoutingHash func(ctx context.Context) (string, error)
	// DeployedHash 读「部署成功 / 内核启动时记下的指纹」(config.meta.json 的 routingHash);
	// 没有记录返回 ok=false —— 没有记录就不判断,照常写(上游 applyHotFlip 同一个口径)。
	DeployedHash func() (string, bool)
	// OnStale 指纹不一致 / 算不出指纹时调用(交给调用方走现有的重新部署路径);可为 nil = 只打日志。
	OnStale func(ctx context.Context)

	// DNSForward 在有开关文件真的被改写之后调用:dnsmasq 模式下按此刻的选择重算转发名单
	// (与元数据里计划阶段的形态比,有变化才应用)。可为 nil = 不重算。
	// 返回 error 表示名单没跟上:这时回滚开关文件/入口/DNS 快照,不清缓存,下次 Tick 重试。
	DNSForward func(ctx context.Context) error
	// EntryFile / EntryApply 非 nil 时:翻面后如果入口旁路(mihomo-entry-bypass.nft 等)随选择变了,
	// 在线应用新入口规则;失败连同开关文件与 DNS 快照一起回滚。
	EntryFile  string
	EntryApply func(ctx context.Context, entry string) error
	// SnapshotDNS 在改 DNS 转发前捕获接管现场,失败时恢复。
	SnapshotDNS func(ctx context.Context) (func(context.Context) error, error)

	// Interval 是兜底检查间隔,默认 5 分钟;选择变化由 Trigger 立即触发,失败后退避 Backoff,默认 30 秒。
	Interval time.Duration
	Backoff  time.Duration
	Log      *slog.Logger

	trigger     chan struct{}
	triggerOnce sync.Once
	last        string
	holdUntil   time.Time
	now         func() time.Time // 测试用
}

func (s *FlipSyncer) clock() time.Time {
	if s.now != nil {
		return s.now()
	}
	return time.Now()
}

// hold 进入退避期并记一条警告。
func (s *FlipSyncer) hold(msg string, err error) {
	b := s.Backoff
	if b <= 0 {
		b = 30 * time.Second
	}
	s.holdUntil = s.clock().Add(b)
	if s.Log != nil {
		if err != nil {
			s.Log.Warn(msg, "error", err)
		} else {
			s.Log.Warn(msg)
		}
	}
}

func (s *FlipSyncer) signal() chan struct{} {
	s.triggerOnce.Do(func() { s.trigger = make(chan struct{}, 1) })
	return s.trigger
}

// Trigger 让正在 Run 的同步器尽快做一次检查(非阻塞,多次触发合并成一次)。
// 选择切换/自动切换/热更新完成时调用;没在 Run 时触发会留给第一次 Run 立刻再检查一次。
func (s *FlipSyncer) Trigger() {
	if s == nil {
		return
	}
	select {
	case s.signal() <- struct{}{}:
	default:
	}
}

// Run 一直运行到 ctx 取消。
func (s *FlipSyncer) Run(ctx context.Context) {
	iv := s.Interval
	if iv <= 0 {
		iv = 5 * time.Minute
	}
	t := time.NewTicker(iv)
	defer t.Stop()
	trig := s.signal()
	for {
		s.Tick(ctx)
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		case <-trig:
		}
	}
}

// stale 判断「分流设置改过、而内核还在跑按老设置生成的配置」——这时按当前档案算开关会写错文件
// (上游 api/deploy-runner.mjs 的 applyHotFlip 第 262 行那道 routingHash 闸)。
// 返回 true 表示这次一个开关文件都不该写。
func (s *FlipSyncer) stale(ctx context.Context) bool {
	if s.RoutingHash == nil || s.DeployedHash == nil {
		return false
	}
	deployed, ok := s.DeployedHash()
	if !ok {
		return false // 没有记录:不判断,不猜「分流改过」
	}
	cur, err := s.RoutingHash(ctx)
	if err != nil {
		// 算不出此刻的指纹:不确定就不写(写错文件比不写糟得多)
		s.hold("算不出此刻分流设置的指纹,这次不写开关文件", err)
		if s.OnStale != nil {
			s.OnStale(ctx)
		}
		return true
	}
	if cur == deployed {
		return false
	}
	s.hold("分流设置改过、内核还没重新部署,这次不写任何开关文件", nil)
	if s.OnStale != nil {
		s.OnStale(ctx)
	}
	return true
}

// Tick 做一次检查,选择没变就什么也不做。
func (s *FlipSyncer) Tick(ctx context.Context) {
	if s.Active != nil && !s.Active() {
		s.last = ""
		return
	}
	sel, err := s.Selections(ctx)
	if err != nil {
		s.last = "" // 内核没在跑:等它起来之后重新对一次
		return
	}
	key := selectionKey(sel)
	if key == s.last || s.clock().Before(s.holdUntil) {
		return
	}
	// 闸在装配之前:不一致就一个文件都不写,也不更新 last(下次到点再对一次,重新部署之后自然放行)
	if s.stale(ctx) {
		return
	}
	cfg, cerr := s.Config()
	if cerr != nil {
		s.hold("热切换开关没能跟上内核当前的节点选择,稍后重试", cerr)
		return
	}
	built, berr := s.Build(ctx)
	if berr != nil {
		s.hold("热切换开关没能跟上内核当前的节点选择,稍后重试", berr)
		return
	}
	if built == nil || built.FlipFlags == nil {
		s.last = key
		return
	}
	flagSnaps := store.CaptureFiles(FlipFlagFiles(cfg)...)
	entrySnap := store.CaptureFile(s.EntryFile)
	oldEntry := entrySnapText(s.EntryFile)
	entryChanged := false
	desiredEntry := ""
	if s.EntryFile != "" && s.EntryApply != nil {
		desiredEntry = strings.TrimSpace(built.Entry)
		if desiredEntry != strings.TrimSpace(oldEntry) {
			entryChanged = true
		}
	}
	var dnsRestore func(context.Context) error
	if (entryChanged || len(flagSnaps) > 0) && s.SnapshotDNS != nil {
		if fn, serr := s.SnapshotDNS(ctx); serr == nil {
			dnsRestore = fn
		}
	}
	rollback := func() {
		_ = store.RestoreFiles(flagSnaps)
		if entryChanged && s.EntryApply != nil {
			_ = s.EntryApply(ctx, oldEntry)
		}
		_ = entrySnap.Restore()
		if dnsRestore != nil {
			if rerr := dnsRestore(ctx); rerr != nil && s.Log != nil {
				s.Log.Warn("热切换失败后恢复 DNS 接管失败", "error", rerr)
			}
		}
	}
	changed, werr := s.Files.WriteFlipFlags(cfg, built.FlipFlags)
	if werr != nil {
		rollback()
		s.hold("热切换开关没能跟上内核当前的节点选择,稍后重试", werr)
		return
	}
	if entryChanged {
		if eerr := s.EntryApply(ctx, desiredEntry); eerr != nil {
			rollback()
			s.hold("热切换入口规则没能跟上内核当前的节点选择,稍后重试", eerr)
			return
		}
	}
	if len(changed) > 0 || entryChanged {
		if s.Log != nil {
			s.Log.Info("热切换开关已按内核当前的节点选择重写", "files", len(changed))
		}
		// dnsmasq 模式:走代理的域名名单跟着翻面变(上游 applyHotFlip 里 applyDnsForwardNow 那一步)
		if s.DNSForward != nil {
			if ferr := s.DNSForward(ctx); ferr != nil {
				rollback()
				s.hold("翻面后重算 dnsmasq 转发名单失败,已回滚开关与入口文件", ferr)
				return
			}
		}
		s.last = key
		if s.AfterChange != nil {
			s.AfterChange(ctx)
		}
		return
	}
	s.last = key
}

func entrySnapText(path string) string {
	if path == "" {
		return ""
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(b))
}

// SyncOnce 装配一次并把开关状态写回,返回被改写的文件。core 没给 flipFlags(旧版本)时什么也不做。
func (s *FlipSyncer) SyncOnce(ctx context.Context) ([]string, error) {
	built, err := s.Build(ctx)
	if err != nil {
		return nil, err
	}
	if built == nil || built.FlipFlags == nil {
		return nil, nil
	}
	cfg, err := s.Config()
	if err != nil {
		return nil, err
	}
	if cfg == nil {
		return nil, errors.New("没有已部署的配置")
	}
	return s.Files.WriteFlipFlags(cfg, built.FlipFlags)
}

// selectionKey 是选择的规范化表示(map 序列化按键排序,同样的选择得到同样的串)。
func selectionKey(sel map[string]any) string {
	b, err := json.Marshal(sel)
	if err != nil {
		return ""
	}
	return string(b)
}

// Package egresscoord 协调同一出口上的手动/后台带宽测速与解锁检测。
//
// 语义对齐上游 v0.1.522 的 EgressActivityTracker：
//   - 带宽与解锁是两个互斥域，同域内的任务可以并行；
//   - 资源重叠（WAN 相同或节点指纹有交集）且跨域时，后台任务让路，前台任务可抢占后台任务；
//   - 两个前台任务冲突时后来者最多等待 AcquireForeground 的 timeout，超时返回 ErrManualConflict；
//   - 被抢占的后台任务会收到 cancelPreempt，并可通过 Claim.HadInterference() 知道自己被打断。
package egresscoord

import (
	"context"
	"errors"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// 活动类型字符串与上游保持一致。
const (
	KindBandwidthManual = "bandwidth_manual"
	KindBandwidthBg     = "bandwidth_bg"
	KindUnlockManual    = "unlock_manual"
	KindUnlockBg        = "unlock_bg"
)

// DefaultWAN 是未指定出口接口时使用的默认 WAN 名称。
const DefaultWAN = "default-wan"

// ErrManualConflict 是前台等待超时后返回的冲突哨兵（与上游文案一致）。
var ErrManualConflict = errors.New("manual probe already owns this egress")

var closedNotify = func() chan struct{} {
	ch := make(chan struct{})
	close(ch)
	return ch
}()

// ResourceSet 描述一次探测占用的出口资源。
type ResourceSet struct {
	NodeFingerprints []string `json:"nodeFingerprints,omitempty"`
	WANInterface     string   `json:"wanInterface,omitempty"`
}

// NormalizeResources 去除空白、空指纹与重复指纹；WAN 为空时回落 default-wan。
func NormalizeResources(in ResourceSet) ResourceSet {
	out := ResourceSet{WANInterface: strings.TrimSpace(in.WANInterface)}
	if out.WANInterface == "" {
		out.WANInterface = DefaultWAN
	}
	if len(in.NodeFingerprints) > 0 {
		seen := make(map[string]bool, len(in.NodeFingerprints))
		for _, raw := range in.NodeFingerprints {
			fp := strings.TrimSpace(raw)
			if fp == "" || seen[fp] {
				continue
			}
			seen[fp] = true
			out.NodeFingerprints = append(out.NodeFingerprints, fp)
		}
	}
	return out
}

// ResourcesForNode 构造单节点资源集。
func ResourcesForNode(fingerprint string) ResourceSet {
	return NormalizeResources(ResourceSet{NodeFingerprints: []string{fingerprint}})
}

func resourcesOverlap(a, b ResourceSet) bool {
	if a.WANInterface != "" && a.WANInterface == b.WANInterface {
		return true
	}
	for _, x := range a.NodeFingerprints {
		for _, y := range b.NodeFingerprints {
			if x == y {
				return true
			}
		}
	}
	return false
}

type claimDomain uint8

const (
	domainBandwidth claimDomain = iota + 1
	domainOther
)

func domainOf(kind string) claimDomain {
	if strings.HasPrefix(kind, "bandwidth_") {
		return domainBandwidth
	}
	return domainOther
}

func isForegroundKind(kind string) bool {
	return kind == KindBandwidthManual || kind == KindUnlockManual
}

// Claim 是一次成功占用的句柄。Release 幂等；被前台抢占后 HadInterference 为真。
type Claim struct {
	tracker       *Tracker
	id            uint64
	kind          string
	resources     ResourceSet
	cancelPreempt func()
	interfered    atomic.Bool
	once          sync.Once
}

// HadInterference 报告该占用是否被前台任务抢占。
func (c *Claim) HadInterference() bool {
	return c != nil && c.interfered.Load()
}

// Release 释放占用并唤醒等待中的前台任务。nil Claim 与重复调用都是安全的。
func (c *Claim) Release() {
	if c == nil {
		return
	}
	c.once.Do(func() {
		if c.tracker != nil {
			c.tracker.release(c)
		}
	})
}

// Tracker 记录当前活动占用并协调冲突。nil Tracker 按无协调放行。
type Tracker struct {
	mu     sync.Mutex
	nextID uint64
	claims map[uint64]*Claim
	waitCh chan struct{}
}

// NewTracker 创建协调器。
func NewTracker() *Tracker {
	return &Tracker{claims: map[uint64]*Claim{}, waitCh: make(chan struct{})}
}

func (t *Tracker) ensureLocked() {
	if t.claims == nil {
		t.claims = map[uint64]*Claim{}
	}
	if t.waitCh == nil {
		t.waitCh = make(chan struct{})
	}
}

// TryAcquire 尝试立即获取一个占用，不等待。
// 跨域资源重叠时：新任务为后台 -> 失败；现有任务为前台 -> 失败；
// 新任务为前台且现有任务为后台 -> 抢占所有冲突后台任务并成功。
func (t *Tracker) TryAcquire(kind string, resources ResourceSet, cancelPreempt func()) (*Claim, bool) {
	res := NormalizeResources(resources)
	if t == nil {
		return &Claim{kind: kind, resources: res}, true
	}
	foreground := isForegroundKind(kind)
	domain := domainOf(kind)

	var preempt []*Claim
	t.mu.Lock()
	t.ensureLocked()
	for _, cur := range t.claims {
		if cur == nil || domainOf(cur.kind) == domain {
			continue
		}
		if !resourcesOverlap(res, cur.resources) {
			continue
		}
		if !foreground || isForegroundKind(cur.kind) {
			t.mu.Unlock()
			return nil, false
		}
		preempt = append(preempt, cur)
	}

	var cancels []func()
	for _, cur := range preempt {
		if !cur.interfered.Swap(true) && cur.cancelPreempt != nil {
			cancels = append(cancels, cur.cancelPreempt)
		}
	}
	t.nextID++
	claim := &Claim{
		tracker:       t,
		id:            t.nextID,
		kind:          kind,
		resources:     res,
		cancelPreempt: cancelPreempt,
	}
	t.claims[claim.id] = claim
	t.mu.Unlock()

	for _, cancel := range cancels {
		cancel()
	}
	return claim, true
}

// AcquireForeground 获取前台占用；遇其他前台占用时等待释放通知，直到 timeout 或 ctx 取消。
func (t *Tracker) AcquireForeground(ctx context.Context, kind string, timeout time.Duration, resources ResourceSet) (*Claim, error) {
	if t == nil {
		return &Claim{kind: kind, resources: NormalizeResources(resources)}, nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	deadline := time.Now().Add(timeout)
	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if claim, ok := t.TryAcquire(kind, resources, nil); ok {
			return claim, nil
		}
		remaining := time.Until(deadline)
		if remaining <= 0 {
			return nil, ErrManualConflict
		}
		wait := t.NotifyCh()
		timer := time.NewTimer(remaining)
		select {
		case <-ctx.Done():
			stopTimer(timer)
			return nil, ctx.Err()
		case <-wait:
			stopTimer(timer)
		case <-timer.C:
			return nil, ErrManualConflict
		}
	}
}

func stopTimer(t *time.Timer) {
	if !t.Stop() {
		select {
		case <-t.C:
		default:
		}
	}
}

// NotifyCh 返回下一次占用释放时会关闭的通道；没有活动占用时返回已关闭通道。
func (t *Tracker) NotifyCh() <-chan struct{} {
	if t == nil {
		return closedNotify
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if len(t.claims) == 0 {
		return closedNotify
	}
	t.ensureLocked()
	return t.waitCh
}

func (t *Tracker) release(c *Claim) {
	t.mu.Lock()
	defer t.mu.Unlock()
	cur, ok := t.claims[c.id]
	if !ok || cur != c {
		return
	}
	delete(t.claims, c.id)
	if t.waitCh != nil {
		close(t.waitCh)
	}
	t.waitCh = make(chan struct{})
}

// HasConflict 报告给定任务若现在启动是否会与跨域占用冲突（不区分前后台）。
func (t *Tracker) HasConflict(kind string, resources ResourceSet) bool {
	if t == nil {
		return false
	}
	res := NormalizeResources(resources)
	domain := domainOf(kind)
	t.mu.Lock()
	defer t.mu.Unlock()
	for _, cur := range t.claims {
		if cur == nil || domainOf(cur.kind) == domain {
			continue
		}
		if resourcesOverlap(res, cur.resources) {
			return true
		}
	}
	return false
}

// HasActiveForeground 报告是否有前台占用（手动带宽或手动解锁）正在运行。
func (t *Tracker) HasActiveForeground() bool {
	if t == nil {
		return false
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	for _, cur := range t.claims {
		if cur != nil && isForegroundKind(cur.kind) {
			return true
		}
	}
	return false
}

// HasActiveClaims 报告当前是否有任何活动占用。
func (t *Tracker) HasActiveClaims() bool {
	if t == nil {
		return false
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	return len(t.claims) > 0
}

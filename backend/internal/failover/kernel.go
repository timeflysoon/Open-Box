package failover

import (
	"context"
	"strings"
	"time"

	"github.com/timeflysoon/Open-Box/backend/internal/singbox"
)

// ProxyPoint 是内核记的一次测速结果(时间 + 毫秒延迟)。
type ProxyPoint struct {
	At    time.Time
	Delay time.Duration
}

// ProxyState 是内核里一个代理此刻的样子:组的话,Now 是它当前选中的成员、All 是全部成员;
// 节点 / 组都可能带一条最新的测速记录(内核只留最新一次,失败时删掉)。
type ProxyState struct {
	Now    string
	All    []string
	Latest *ProxyPoint
}

// DelayOptions 是一次节点测速的参数(和上游面板发给内核的一样)。
type DelayOptions struct {
	URL      string
	Timeout  time.Duration
	Force    bool          // 不用缓存,强制真测
	Since    time.Time     // 只要比这个时刻更新的结果
	Interval time.Duration // 去重周期
	Priority string        // critical / interactive / background
	Expected string        // 可接受状态码
}

// DelayResult 是一次节点测速的结果。OK 为 nil 表示「测速本身出了问题」(接口不通、参数不对等),既不算通过也不算失败。
type DelayResult struct {
	OK     *bool     `json:"ok"`
	Delay  *int      `json:"delay"`
	At     int64     `json:"at"`
	Reason *string   `json:"reason"`
	Kind   *string   `json:"kind,omitempty"`
	Error  *string   `json:"error,omitempty"`
	Reused bool      `json:"-"`
	When   time.Time `json:"-"`
}

// Kernel 是管理器对运行中内核的动作。
type Kernel interface {
	// Selected 返回各代理当前选中的出站(代理名 → 它此刻选的);读不到(内核没在运行等)返回 error。
	Selected(ctx context.Context) (map[string]string, error)
	// Proxies 一次读出全部代理的选择、成员和最新测速记录;读不到返回 error。
	Proxies(ctx context.Context) (map[string]ProxyState, error)
	// Delay 让内核经出站 name 测一次速。基础设施问题用 OK=nil 表达(不返回 error)。
	Delay(ctx context.Context, name string, o DelayOptions) DelayResult
	// Reselect 让一个节点组只按已有结果重选,不重新测。
	Reselect(ctx context.Context, group, testURL string, timeout time.Duration, expected string) bool
	// Select 把 selector group 的当前选择改成 choice。
	Select(ctx context.Context, group, choice string) error
}

// ClashKernel 是 Kernel 的真实实现:经已部署配置里的控制接口(Clash API)读选择、测延迟、改选择。
// 内核没在运行 / 没开控制接口时,动作都失败,管理器据此「不测不切」。
type ClashKernel struct {
	// ConfigFile 是已部署的正式配置(从里面取控制接口的地址和 secret)。
	// 单内核旧调用点 / 单测用;Control 非空时以 Control 为准。
	ConfigFile string
	// Control 每次按当前内核返回控制接口地址与 secret(双内核:sing-box 读 config.json,
	// mihomo 读 mihomo.yaml,由 controllerproxy.KernelResolver 选择)。nil 时从 ConfigFile 读。
	Control func() (addr, secret string, err error)
}

var _ Kernel = ClashKernel{}

func (c ClashKernel) controller() (string, string, error) {
	if c.Control != nil {
		return c.Control()
	}
	return singbox.ControllerFromFile(c.ConfigFile)
}

// Selected 读各代理当前选中的出站(只有节点组有「当前选中」,别的代理对应空串)。
func (c ClashKernel) Selected(ctx context.Context) (map[string]string, error) {
	ps, err := c.Proxies(ctx)
	if err != nil {
		return nil, err
	}
	out := make(map[string]string, len(ps))
	for name, p := range ps {
		out[name] = p.Now
	}
	return out, nil
}

// Proxies 读全部代理的选择、成员和最新测速记录。
func (c ClashKernel) Proxies(ctx context.Context) (map[string]ProxyState, error) {
	addr, secret, err := c.controller()
	if err != nil {
		return nil, err
	}
	ps, err := singbox.KernelProxiesAt(ctx, addr, secret)
	if err != nil {
		return nil, err
	}
	out := make(map[string]ProxyState, len(ps))
	for _, p := range ps {
		st := ProxyState{Now: p.Now, All: p.All}
		if n := len(p.History); n > 0 {
			h := p.History[n-1]
			if t, err := time.Parse(time.RFC3339Nano, h.Time); err == nil {
				st.Latest = &ProxyPoint{At: t, Delay: time.Duration(h.Delay) * time.Millisecond}
			}
		}
		out[p.Name] = st
	}
	return out, nil
}

// Delay 让内核经出站 name 测一次速(地址按用户给的协议原样用)。
func (c ClashKernel) Delay(ctx context.Context, name string, o DelayOptions) DelayResult {
	at := time.Now()
	so := singbox.DelayOptions{
		URL: o.URL, Timeout: o.Timeout, Force: o.Force, Since: o.Since,
		Interval: o.Interval, Priority: o.Priority, Expected: o.Expected,
	}
	addr, secret, cerr := c.controller()
	if cerr != nil {
		reason := clip(cerr.Error())
		return DelayResult{At: at.UnixMilli(), Reason: &reason, When: at}
	}
	out, err := singbox.KernelDelayAt(ctx, addr, secret, name, so)
	if err != nil {
		reason := clip(err.Error())
		return DelayResult{At: at.UnixMilli(), Reason: &reason, When: at}
	}
	r := DelayResult{At: out.CompletedAt.UnixMilli(), Reused: out.Reused, When: out.CompletedAt}
	if out.Passed() {
		ok, d := true, int(out.Delay/time.Millisecond)
		r.OK, r.Delay = &ok, &d
		return r
	}
	if out.Failed() {
		ok := false
		r.OK = &ok
		reason, kind := "failed", KindError
		if out.Status == 504 {
			reason, kind = "timeout", KindTimeout
		} else if msg := clip(out.ErrorText); msg != "" {
			r.Error = &msg
			kind = classifyKind(out.ErrorText)
		}
		r.Reason, r.Kind = &reason, &kind
		return r
	}
	reason := "http-" + itoa(out.Status)
	if out.Status == 0 {
		reason = "no-response"
	}
	r.Reason = &reason
	return r
}

// classifyKind 把内核给的原始报错归到前端认得的几类。
func classifyKind(msg string) string {
	lower := strings.ToLower(msg)
	switch {
	case strings.Contains(lower, "timeout") || strings.Contains(lower, "deadline"):
		return KindTimeout
	case strings.Contains(lower, "not found") || strings.Contains(lower, "404"):
		return KindNotFound
	}
	return KindError
}

// Reselect 让节点组只按已有结果重选。
func (c ClashKernel) Reselect(ctx context.Context, group, testURL string, timeout time.Duration, expected string) bool {
	addr, secret, err := c.controller()
	if err != nil {
		return false
	}
	ok, err := singbox.KernelReselectAt(ctx, addr, secret, group, testURL, timeout, expected)
	return err == nil && ok
}

// Select 把 selector 组的当前选择改成 choice。
func (c ClashKernel) Select(ctx context.Context, group, choice string) error {
	addr, secret, err := c.controller()
	if err != nil {
		return err
	}
	return singbox.KernelSelectAt(ctx, addr, secret, group, choice)
}

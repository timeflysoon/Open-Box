package singbox

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/timeflysoon/Open-Box/backend/internal/kernelhttp"
)

// 对正在运行的 sing-box 的几个操作(Clash API):
//   - KernelDelay / KernelDelayEx:让内核经某个出站去访问一个地址,量端到端延迟(GET /proxies/<名>/delay);
//   - KernelReselect:让一个节点组只按已有测速结果重选,不重新测(GET /group/<组>/delay?reselect_only=true);
//   - KernelSelect:改一个 selector 组当前选中的出站(PUT /proxies/<组>)。
// 故障转移管理器靠它们做检测、确认和切换。控制地址和 secret 取自正式配置,和 KernelProxies 一样。
//
// 以下几点是沙箱里跑真实内核实测的:
//   - 超时回 504 {"message":"Timeout"};其它失败(连不上 / 握手失败等)回 503 {"message":"An error occurred in the delay test"},
//     后者分不出具体原因。
//   - 名字不存在回 404;名字里的斜杠、空格、中文要按路径转义。
//   - 改选择成功回 204;选的名字不在组里回 400 "Selector update error: not found";对象不是 selector 回 400 "Must be a Selector";组不存在回 404。
//
// 随包内核(1.14.4-openbox 系列)另外支持 /delay 的几个可选参数,和上游面板用法一致:
//   - force=true:不用内核缓存的结果,强制真测一次;
//   - since=<毫秒时间戳>:只要比这个时刻更新的结果(内核自己 10 秒后复查同一节点时复用);
//   - interval=<毫秒>:这次测速在去重时按这个周期算;
//   - priority=critical|interactive|background:在所有调用方共用的一份测速名额里排哪一档;
//   - expected=204 或 200-299/302:可接受状态码,回别的状态码按失败算(老内核不认,照常测)。
// 老内核不认这些参数也照常回话;地址自己带什么协议就用什么协议(内核保留用户指定的协议、主机和路径)。

// KernelError 是内核控制接口回了非成功状态:Status 是 HTTP 状态码,Message 是它给的 message(没有就空)。
type KernelError struct {
	Status  int
	Message string
}

func (e *KernelError) Error() string {
	if e.Message == "" {
		return fmt.Sprintf("控制接口返回 %d", e.Status)
	}
	return fmt.Sprintf("控制接口返回 %d: %s", e.Status, e.Message)
}

// IsNotFound 报告 err 是不是「内核里没有这个名字」(404)。
func IsNotFound(err error) bool {
	var ke *KernelError
	return errors.As(err, &ke) && ke.Status == http.StatusNotFound
}

// IsTimeout 报告 err 是不是「内核说这次测速超时了」(504)。
func IsTimeout(err error) bool {
	var ke *KernelError
	return errors.As(err, &ke) && ke.Status == http.StatusGatewayTimeout
}

// DelayOptions 是一次节点测速的参数。
type DelayOptions struct {
	URL      string        // 测速地址(按用户给的协议原样用)
	Timeout  time.Duration // 内核等多久,1 毫秒到 60 秒
	Force    bool          // 不用缓存,强制真测
	Since    time.Time     // 只要比这个时刻更新的结果(零值 = 不带)
	Interval time.Duration // 去重周期(零值 = 不带)
	Priority string        // critical / interactive / background(空 = 不带)
	Expected string        // 可接受状态码(空 = 不限)
}

// DelayOutcome 是内核回的一次测速结果。Status 是内核给的状态码;ErrorText 是内核附带的原始说明。
// 判定(和上游、手动测速同一套):200 且 delay>0 = 通过;503 / 504 = 这个节点失败;其它状态码 = 测速基础设施的问题。
type DelayOutcome struct {
	Delay       time.Duration
	Reused      bool // 这次是内核缓存里别人刚测完的结果,不是新发的请求
	CompletedAt time.Time
	Status      int
	ErrorText   string
}

// Passed 说明这次测速算不算通过。
func (o DelayOutcome) Passed() bool { return o.Status == http.StatusOK && o.Delay > 0 }

// Failed 说明这次测速是不是把这个节点判成了失败(内核明确说连不上 / 超时)。
func (o DelayOutcome) Failed() bool {
	return o.Status == http.StatusServiceUnavailable || o.Status == http.StatusGatewayTimeout
}

// KernelDelay 让内核经出站 name 访问 testURL,返回端到端延迟。等价于不带可选参数的 KernelDelayEx。
// 失败返回 *KernelError(超时:504,IsTimeout;其它测失败:503;没有这个出站:404,IsNotFound),或「控制接口连不上」之类的错误。
func KernelDelay(ctx context.Context, configFile, name, testURL string, timeout time.Duration) (time.Duration, error) {
	out, err := KernelDelayEx(ctx, configFile, name, DelayOptions{URL: testURL, Timeout: timeout})
	if err != nil {
		return 0, err
	}
	if out.Status != http.StatusOK {
		return 0, &KernelError{Status: out.Status, Message: out.ErrorText}
	}
	if out.Delay <= 0 {
		// 200 但没给 delay(或给了负数):老接口按失败报,不然调用方会当成 0 毫秒通过。
		return 0, &KernelError{Status: out.Status, Message: "内核没有返回有效的延迟"}
	}
	return out.Delay, nil
}

// KernelDelayEx 是带全部可选参数的一次节点测速。只有「控制接口连不上 / 参数不合法」才返回 error;
// 内核明确回了失败(503 / 504 / 404 等)时用 DelayOutcome 里的 Status 表达,和上游一样交给调用方判。
func KernelDelayEx(ctx context.Context, configFile, name string, o DelayOptions) (DelayOutcome, error) {
	addr, secret, err := ControllerFromFile(configFile)
	if err != nil {
		return DelayOutcome{}, err
	}
	return KernelDelayAt(ctx, addr, secret, name, o)
}

// KernelDelayAt 与 KernelDelayEx 相同,但控制接口的地址与 secret 由调用方给:当前内核可能是 mihomo,
// 它的地址 / 密钥不在 config.json 里(controllerproxy.KernelResolver 已经按当前内核选好了一份)。
func KernelDelayAt(ctx context.Context, addr, secret, name string, o DelayOptions) (DelayOutcome, error) {
	if name == "" {
		return DelayOutcome{}, errors.New("没有指定要测的出站")
	}
	if u, err := url.Parse(o.URL); err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") {
		return DelayOutcome{}, errors.New("延迟测试的地址必须是 http:// 或 https:// 开头")
	}
	if o.Timeout < time.Millisecond || o.Timeout > time.Minute {
		return DelayOutcome{}, errors.New("延迟测试的超时要在 1 毫秒到 60 秒之间")
	}
	q := url.Values{"url": {o.URL}, "timeout": {strconv.FormatInt(o.Timeout.Milliseconds(), 10)}}
	if o.Force {
		q.Set("force", "true")
	}
	if !o.Since.IsZero() {
		q.Set("since", strconv.FormatInt(o.Since.UnixMilli(), 10))
	}
	if o.Interval > 0 {
		q.Set("interval", strconv.FormatInt(o.Interval.Milliseconds(), 10))
	}
	if o.Priority != "" {
		q.Set("priority", o.Priority)
	}
	if o.Expected != "" {
		q.Set("expected", o.Expected)
	}
	// 内核自己按 timeout 收尾;我们多等一会儿,免得把内核的超时回答截断成「连不上」。
	// 时限与上游 node-latency 一致:排队不占节点自己的超时,不强制测要留 120 秒等内核那一批测完;
	// 强制测留 20 秒(内核拿到名额就开始计时,不用等别人)。
	wait := o.Timeout + 120*time.Second
	if o.Force {
		wait = o.Timeout + 20*time.Second
	}
	status, body, err := controllerRequestAt(ctx, addr, secret, http.MethodGet, "/proxies/"+url.PathEscape(name)+"/delay", q, nil, wait)
	if err != nil {
		return DelayOutcome{}, err
	}
	out := DelayOutcome{Status: status, CompletedAt: time.Now()}
	var doc struct {
		Delay   *int64 `json:"delay"`
		Time    string `json:"time"`
		Reused  bool   `json:"reused"`
		Error   string `json:"error"`
		Message string `json:"message"`
	}
	_ = json.Unmarshal(body, &doc)
	out.Reused = doc.Reused
	out.ErrorText = strings.TrimSpace(doc.Error)
	if out.ErrorText == "" {
		out.ErrorText = strings.TrimSpace(doc.Message)
	}
	if t, err := time.Parse(time.RFC3339Nano, doc.Time); err == nil {
		out.CompletedAt = t
	}
	if status == http.StatusOK && doc.Delay != nil && *doc.Delay >= 0 {
		out.Delay = time.Duration(*doc.Delay) * time.Millisecond
	}
	return out, nil
}

// KernelReselect 让节点组 group 只按已有的测速结果重选(不重新测):GET /group/<组>/delay?force=false&reselect_only=true。
// 内核回 200 = 重选完成(它自己会挑当前结果里最快的)。
func KernelReselect(ctx context.Context, configFile, group, testURL string, timeout time.Duration, expected string) (bool, error) {
	if group == "" {
		return false, errors.New("没有指定要重选的组")
	}
	addr, secret, err := ControllerFromFile(configFile)
	if err != nil {
		return false, err
	}
	return KernelReselectAt(ctx, addr, secret, group, testURL, timeout, expected)
}

// KernelReselectAt 与 KernelReselect 相同,但直接用给定的控制接口地址与 secret(双内核:当前可能是 mihomo,
// 它的控制地址 / 密钥不在 config.json 里,由 controllerproxy.KernelResolver 按当前内核给出)。
func KernelReselectAt(ctx context.Context, addr, secret, group, testURL string, timeout time.Duration, expected string) (bool, error) {
	if group == "" {
		return false, errors.New("没有指定要重选的组")
	}
	q := url.Values{"url": {testURL}, "timeout": {strconv.FormatInt(timeout.Milliseconds(), 10)}, "force": {"false"}, "reselect_only": {"true"}}
	if expected != "" {
		q.Set("expected", expected)
	}
	status, _, err := controllerRequestAt(ctx, addr, secret, http.MethodGet, "/group/"+url.PathEscape(group)+"/delay", q, nil, 10*time.Second)
	if err != nil {
		return false, err
	}
	return status == http.StatusOK, nil
}

// KernelSelect 把 selector 组 group 当前选中的出站改成 choice。
// 组不存在是 404(IsNotFound);choice 不在组里、或 group 不是 selector 是 400,都以 *KernelError 返回。
func KernelSelect(ctx context.Context, configFile, group, choice string) error {
	if group == "" || choice == "" {
		return errors.New("组名和要选的出站名都不能为空")
	}
	addr, secret, err := ControllerFromFile(configFile)
	if err != nil {
		return err
	}
	return KernelSelectAt(ctx, addr, secret, group, choice)
}

// KernelSelectAt 与 KernelSelect 相同,但直接用给定的控制接口地址与 secret。
func KernelSelectAt(ctx context.Context, addr, secret, group, choice string) error {
	if group == "" || choice == "" {
		return errors.New("组名和要选的出站名都不能为空")
	}
	body, _ := json.Marshal(map[string]string{"name": choice})
	status, resp, err := controllerRequestAt(ctx, addr, secret, http.MethodPut, "/proxies/"+url.PathEscape(group), nil, body, 8*time.Second)
	if err != nil {
		return err
	}
	if status != http.StatusNoContent && status != http.StatusOK {
		return kernelErrorOf(status, resp)
	}
	return nil
}

func kernelErrorOf(status int, body []byte) error {
	var doc struct {
		Message string `json:"message"`
	}
	_ = json.Unmarshal(body, &doc)
	return &KernelError{Status: status, Message: strings.TrimSpace(doc.Message)}
}

// controllerRequest 向控制接口发一个请求,rawPath 已经是转义好的路径(如 /proxies/x%2Fy/delay)。返回状态码和(限长的)响应体;
// 只有连不上、配置读不到、没开控制接口这类才返回 error,HTTP 状态码不对由调用方判断。
func controllerRequest(ctx context.Context, configFile, method, rawPath string, query url.Values, body []byte, wait time.Duration) (int, []byte, error) {
	addr, secret, err := ControllerFromFile(configFile)
	if err != nil {
		return 0, nil, err
	}
	return controllerRequestAt(ctx, addr, secret, method, rawPath, query, body, wait)
}

// controllerRequestAt 与 controllerRequest 相同,但直接用给定的控制接口地址与 secret。
func controllerRequestAt(ctx context.Context, addr, secret, method, rawPath string, query url.Values, body []byte, wait time.Duration) (int, []byte, error) {
	target := "http://" + addr + rawPath
	if len(query) > 0 {
		target += "?" + query.Encode()
	}
	cctx, cancel := context.WithTimeout(ctx, wait)
	defer cancel()
	var rd io.Reader
	if body != nil {
		rd = strings.NewReader(string(body))
	}
	req, err := http.NewRequestWithContext(cctx, method, target, rd)
	if err != nil {
		return 0, nil, err
	}
	if secret != "" {
		req.Header.Set("Authorization", "Bearer "+secret)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := kernelhttp.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return 0, nil, ctx.Err()
		}
		return 0, nil, errors.New("控制接口连不上(内核没在运行?)")
	}
	b, _ := kernelhttp.ReadBody(resp, 1<<20)
	return resp.StatusCode, b, nil
}

// kernelRequest 是 controllerRequest 的旧包装:/proxies/ + 转义后的 name + suffix。
func kernelRequest(ctx context.Context, configFile, method, name, suffix string, query url.Values, body []byte, wait time.Duration) (int, []byte, error) {
	return controllerRequest(ctx, configFile, method, "/proxies/"+url.PathEscape(name)+suffix, query, body, wait)
}

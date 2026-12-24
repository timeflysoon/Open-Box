package subs

import (
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"

	"github.com/timeflysoon/Open-Box/backend/internal/sub"
)

// parsedDiagnosticRank 对应 526 configapi.parsedDiagnosticRank:
// 识别成功且有 skipped 线索(3) > 识别成功零节点(2) > 未识别但正文非空(1) > 正文为空/未识别(0)。
func parsedDiagnosticRank(format string, skipped int, bodyEmpty bool) int {
	if format == "" || format == "unknown" {
		if bodyEmpty {
			return 0
		}
		return 1
	}
	if skipped > 0 {
		return 3
	}
	return 2
}

// emptyDiagnostic 保存多 UA 尝试中评分最高的空解析结果。
type emptyDiagnostic struct {
	result    *sub.Result
	origin    error // sub.ErrEmpty / sub.ErrUnrecognized;识别格式零节点时为 nil
	bodyEmpty bool
	rank      int
}

func (d *emptyDiagnostic) failure() error {
	if d == nil {
		return nil
	}
	if d.origin != nil {
		if errors.Is(d.origin, sub.ErrEmpty) || errors.Is(d.origin, sub.ErrUnrecognized) {
			return sub.ErrUnrecognized
		}
		return d.origin
	}
	if d.result == nil {
		return sub.ErrUnrecognized
	}
	if d.result.Format == "" || d.result.Format == "unknown" {
		return sub.ErrUnrecognized
	}
	return &sub.FetchError{Msg: describeEmpty(d.result)}
}

// fetchErrorStatus 识别一次拉取错误是否是 HTTP 非 2xx,并取出状态码。
// 优先读 sub.FetchError.StatusCode;兼容测试/自定义 Fetcher 返回的 "HTTP 403" 文本。
func fetchErrorStatus(err error) (int, bool) {
	var fe *sub.FetchError
	if errors.As(err, &fe) && fe.StatusCode > 0 {
		return fe.StatusCode, true
	}
	msg := err.Error()
	i := strings.Index(msg, "HTTP ")
	if i < 0 {
		return 0, false
	}
	rest := msg[i+len("HTTP "):]
	digits := 0
	for digits < len(rest) && rest[digits] >= '0' && rest[digits] <= '9' {
		digits++
	}
	if digits == 0 {
		return 0, true
	}
	n, e := strconv.Atoi(rest[:digits])
	if e != nil {
		return 0, true
	}
	return n, true
}

// describeRejection 对应 526 configapi.DescribeRejection:
// 首次请求 429 直接限流文案;其余状态码去重、剔除 429、升序后用 " / " 串起。
func describeRejection(statuses []int, tried int) string {
	if len(statuses) > 0 && statuses[0] == 429 {
		return "订阅服务器限流了(HTTP 429,请求太频繁),过一会儿再刷新"
	}
	seen := make(map[int]bool, len(statuses))
	codes := make([]int, 0, len(statuses))
	for _, c := range statuses {
		if c == 429 || seen[c] {
			continue
		}
		seen[c] = true
		codes = append(codes, c)
	}
	sort.Ints(codes)
	parts := make([]string, len(codes))
	for i, c := range codes {
		parts[i] = strconv.Itoa(c)
	}
	codeText := "HTTP " + strings.Join(parts, " / ")
	allRejected := len(codes) > 0
	for _, c := range codes {
		if c != 401 && c != 403 && c != 404 && c != 410 {
			allRejected = false
			break
		}
	}
	if allRejected {
		return fmt.Sprintf("订阅链接被机场拒绝(%s,换了 %d 种客户端标识都一样):可能是访问策略、请求标识或订阅链接权限问题,不能据此判断节点失效。请检查订阅链接,或联系机场确认请求限制", codeText, tried)
	}
	allServerError := len(codes) > 0
	for _, c := range codes {
		if c < 500 {
			allServerError = false
			break
		}
	}
	if allServerError {
		return fmt.Sprintf("订阅服务器出错(%s),稍后再试;一直这样请联系机场", codeText)
	}
	return fmt.Sprintf("订阅服务器拒绝了请求(%s,换了 %d 种客户端标识都不行),请联系机场确认是否限制第三方客户端", codeText, tried)
}

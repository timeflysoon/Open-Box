package rulelist

import (
	"context"
	"errors"
	"net/http"

	"github.com/timeflysoon/Open-Box/backend/internal/sysctx"
)

// FetchLimited 按 maxBytes 读远程名单，超限时返回 actual>0 供上层拼“已达 X”提示。
func FetchLimited(ctx context.Context, client *http.Client, raw string, maxBytes int64) (body []byte, actual int64, err error) {
	b, tooLarge, n, err := fetchRead(ctx, client, raw, maxBytes)
	if err != nil {
		return nil, 0, err
	}
	if tooLarge {
		return nil, n, nil
	}
	return b, 0, nil
}

// FetchForSys 对齐上游 v0.1.526 FetchRuleListForSys 的设备内存保护：
// 先按当前设备可用内存算单份名单上限，再拉取；超限时给出与上游相同的提示。
func FetchForSys(ctx context.Context, client *http.Client, raw string, env sysctx.Env) ([]byte, error) {
	maxBytes, budget, ok, err := sysctx.RuleListMaxBytesForSys(env)
	if err != nil {
		return nil, err
	}
	body, actual, err := FetchLimited(ctx, client, raw, maxBytes)
	if err != nil {
		return nil, err
	}
	if actual > 0 {
		return nil, errors.New(sysctx.FormatRuleListLimitError(maxBytes, budget, ok, actual))
	}
	return body, nil
}

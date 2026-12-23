package failover

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/timeflysoon/Open-Box/backend/internal/kernelhttp"
)

// FailedConnectionsRequest 是切离一个失败出站后请 mihomo 内核断开旧连接的请求(对应上游 526 的
// POST /openbox/failover/connections 内部接口)。字段名与上游一致。
type FailedConnectionsRequest struct {
	Group    string `json:"group"`
	Previous string `json:"previous"`
	Selected string `json:"selected"`
	URL      string `json:"url"`
	Expected string `json:"expected"`
	MaxAgeMS int64  `json:"maxAgeMS"`
	Reason   string `json:"reason,omitempty"`
}

var (
	connectionAttempts       = 3
	connectionAttemptTimeout = 10 * time.Second
	connectionRetryDelay     = time.Second
)

// CloseFailedConnectionsHTTP 调用 mihomo 内核的内部连接清理接口,最多重试 3 次(每次间隔 1 秒,
// 每次请求 10 秒超时;调用方给的总超时通常 30 秒)。成功返回 nil;重试耗尽返回带 HTTP 状态码的错误。
func CloseFailedConnectionsHTTP(ctx context.Context, addr, secret string, req FailedConnectionsRequest) error {
	if strings.TrimSpace(addr) == "" {
		return errors.New("没有控制接口地址")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	bodyMap := map[string]any{
		"group":    req.Group,
		"previous": req.Previous,
		"selected": req.Selected,
		"url":      req.URL,
		"expected": req.Expected,
		"maxAgeMS": req.MaxAgeMS,
	}
	// 与上游一致:reason 为空或默认的 lane-failed 时不带,其它原因才写进请求体。
	if req.Reason != "" && req.Reason != "lane-failed" {
		bodyMap["reason"] = req.Reason
	}
	body, _ := json.Marshal(bodyMap)
	target := "http://" + addr + "/openbox/failover/connections"

	var lastErr error
	var lastStatus int
	for attempt := 0; attempt < connectionAttempts; attempt++ {
		if attempt > 0 {
			t := time.NewTimer(connectionRetryDelay)
			select {
			case <-ctx.Done():
				t.Stop()
				if lastErr != nil {
					return lastErr
				}
				return ctx.Err()
			case <-t.C:
			}
		}
		actx, cancel := context.WithTimeout(ctx, connectionAttemptTimeout)
		hreq, err := http.NewRequestWithContext(actx, http.MethodPost, target, bytes.NewReader(body))
		if err != nil {
			cancel()
			return err
		}
		if secret != "" {
			hreq.Header.Set("Authorization", "Bearer "+secret)
		}
		hreq.Header.Set("Content-Type", "application/json")
		resp, derr := kernelhttp.Do(hreq)
		if derr != nil {
			cancel()
			if ctx.Err() != nil {
				if lastErr != nil {
					return lastErr
				}
				return ctx.Err()
			}
			lastErr = derr
			continue
		}
		respBody, rerr := kernelhttp.ReadBody(resp, 1<<20)
		status := resp.StatusCode
		cancel()
		if status < 200 || status >= 300 {
			lastStatus = status
			lastErr = fmt.Errorf("HTTP %d", status)
			continue
		}
		if rerr != nil {
			lastErr = rerr
			continue
		}
		if len(bytes.TrimSpace(respBody)) > 0 {
			var doc map[string]any
			if err := json.Unmarshal(respBody, &doc); err != nil {
				lastErr = errors.New("返回格式不对")
				continue
			}
			// 与上游一致:2xx 且带 {"ok":false} 视为失败,需要重试。
			if ok, has := doc["ok"].(bool); has && !ok {
				lastStatus = status
				lastErr = fmt.Errorf("HTTP %d", status)
				continue
			}
		}
		return nil
	}
	if lastErr != nil {
		if lastStatus != 0 && !strings.HasPrefix(lastErr.Error(), "HTTP ") {
			return fmt.Errorf("HTTP %d", lastStatus)
		}
		return lastErr
	}
	return errors.New("断开故障连接失败")
}

package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"sync"

	"github.com/timeflysoon/Open-Box/backend/internal/dnsplan"
	"github.com/timeflysoon/Open-Box/backend/internal/system"
)

// expandMemo 记住上一次「DNS 转发计划展开」的结果。
//
// 部署时 dnssync 会在重启内核前(BeforeRestart)和内核起来后(AfterKernelStart)各算一次 DNS 计划,
// 两次的输入一样;Expand 对计划里每份要展开的规则集都要起一次 `sing-box rule-set decompile`。
// 不记的话同一份计划要解两遍(改 DNS 过滤、翻面重算时还会再解),白白多起好几个进程。
// 键 = 整份计划 + 每份待展开规则集文件的大小/修改时间:任何一样变了就重算,没变就原样复用。
type expandMemo struct {
	inner *dnsplan.Expander
	mu    sync.Mutex
	key   string
	val   system.TakeoverPlan
}

func (m *expandMemo) Expand(ctx context.Context, plan system.TakeoverPlan) system.TakeoverPlan {
	key := m.planKey(plan)
	if key != "" {
		m.mu.Lock()
		if m.key != "" && m.key == key {
			v := m.val
			m.mu.Unlock()
			return v
		}
		m.mu.Unlock()
	}
	v := m.inner.Expand(ctx, plan)
	// 展不开而降级成 all 的结果不记:那多半是这次的规则集文件/解码器有问题,下次该重试。
	downgraded := plan.Mode == "domains" && v.Mode != "domains"
	if key != "" && !downgraded {
		m.mu.Lock()
		m.key, m.val = key, v
		m.mu.Unlock()
	}
	return v
}

// planKey 把计划本身和它引用的规则集文件的状态一起摘成一个键;摘不出来(计划序列化失败)返回空,当没缓存。
func (m *expandMemo) planKey(plan system.TakeoverPlan) string {
	b, err := json.Marshal(plan)
	if err != nil {
		return ""
	}
	h := sha256.New()
	_, _ = h.Write(b)
	if plan.Mode == "domains" && len(plan.Expand) > 0 && m.inner != nil && m.inner.RuleSetPath != nil {
		for _, item := range plan.Expand {
			path, perr := m.inner.RuleSetPath(item.Tag)
			if perr != nil || path == "" {
				fmt.Fprintf(h, "|missing:%s", item.Tag)
				continue
			}
			fi, serr := os.Stat(path)
			if serr != nil {
				fmt.Fprintf(h, "|missing:%s", item.Tag)
				continue
			}
			fmt.Fprintf(h, "|%s:%d:%d", path, fi.Size(), fi.ModTime().UnixNano())
		}
	}
	return hex.EncodeToString(h.Sum(nil))
}

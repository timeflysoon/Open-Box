// Package selectors 在配置变化后把「用户选中的出站」迁移 / 恢复到正在运行的内核。
//
// 对应上游 v0.1.526 的 MigrateSelectorChoicesDetailed:热更新 / 部署重建 selector 组之后,
// 新组可能回到默认第一项;这里按新配置里每个 selector 的成员表核对有效选择,并通过控制接口
// PUT /proxies/<组> 把仍然有效的旧选择恢复回去。只动配置里真实存在、且选择仍在成员表里的组,
// 因此组被删掉 / 选项失效时不会写出脏选择。
package selectors

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"sort"
	"strings"
)

// Doer 发一次内核控制接口请求(与 hotapply.Doer 同形,方便适配)。
type Doer func(ctx context.Context, method, path string, body []byte) (status int, resp []byte, err error)

// ParseSingBox 从 sing-box 配置里取每个 selector 出站的成员:{tag: [成员...]}。
func ParseSingBox(cfg map[string]any) map[string][]string {
	out := map[string][]string{}
	list, _ := cfg["outbounds"].([]any)
	for _, item := range list {
		m, _ := item.(map[string]any)
		if m == nil {
			continue
		}
		if typ, _ := m["type"].(string); typ != "selector" {
			continue
		}
		tag, _ := m["tag"].(string)
		// 目标分流解锁派生组(__uf:)是内部组:不参与选择迁移/快照,避免把内部节点选择写回持久化。
		if tag == "" || strings.HasPrefix(tag, "__uf:") {
			continue
		}
		members := stringList(m["outbounds"])
		if len(members) > 0 {
			out[tag] = members
		}
	}
	return out
}

// ParseMihomo 从 mihomo 配置(JSON 形态 map)里取每个 select 组的成员。
func ParseMihomo(cfg map[string]any) map[string][]string {
	out := map[string][]string{}
	list, _ := cfg["proxy-groups"].([]any)
	for _, item := range list {
		m, _ := item.(map[string]any)
		if m == nil {
			continue
		}
		typ, _ := m["type"].(string)
		if typ != "select" && typ != "selector" {
			continue
		}
		name, _ := m["name"].(string)
		if name == "" || strings.HasPrefix(name, "__uf:") {
			continue
		}
		members := stringList(m["proxies"])
		if len(members) > 0 {
			out[name] = members
		}
	}
	return out
}

func stringList(v any) []string {
	raw, _ := v.([]any)
	out := make([]string, 0, len(raw))
	for _, x := range raw {
		if s, ok := x.(string); ok && s != "" {
			out = append(out, s)
		}
	}
	return out
}

// ParseProxyNow 从 GET /proxies 的响应里取每个组当前的 now 选择。
func ParseProxyNow(resp []byte) (map[string]string, error) {
	var doc struct {
		Proxies map[string]struct {
			Now string `json:"now"`
		} `json:"proxies"`
	}
	if err := json.Unmarshal(resp, &doc); err != nil {
		return nil, fmt.Errorf("控制接口返回格式不对: %w", err)
	}
	out := map[string]string{}
	for name, p := range doc.Proxies {
		if name != "" && p.Now != "" {
			out[name] = p.Now
		}
	}
	return out, nil
}

// Migrate 核对并恢复选择:
//   - desired 是期望选择(通常 = 已应用选择 + 快照 + 待生效覆盖,后者优先);
//   - 对配置里的每个 selector,期望值有效就用期望值,否则保留内核当前有效值;
//   - 与内核当前 now 不同时 PUT /proxies/<组> {"name": 目标} 切换,失败返回错误;
//   - 返回最终每个 selector 的有效选择(供调用方原子提交进快照)。
func Migrate(ctx context.Context, groups map[string][]string, desired map[string]any, do Doer) (map[string]any, error) {
	if len(groups) == 0 {
		return map[string]any{}, nil
	}
	if do == nil {
		return nil, fmt.Errorf("没有内核控制接口")
	}
	status, resp, err := do(ctx, http.MethodGet, "/proxies", nil)
	if err != nil {
		return nil, fmt.Errorf("读取内核出站选择失败: %w", err)
	}
	if status < 200 || status >= 300 {
		return nil, fmt.Errorf("读取内核出站选择失败: HTTP %d", status)
	}
	live, err := ParseProxyNow(resp)
	if err != nil {
		return nil, err
	}
	names := make([]string, 0, len(groups))
	for name := range groups {
		names = append(names, name)
	}
	sort.Strings(names)
	type change struct{ group, from, to string }
	var changes []change
	put := func(group, target string) error {
		body, _ := json.Marshal(map[string]string{"name": target})
		st, rp, perr := do(ctx, http.MethodPut, "/proxies/"+url.PathEscape(group), body)
		if perr != nil {
			return fmt.Errorf("恢复「%s」的选择「%s」失败: %w", group, target, perr)
		}
		if st < 200 || st >= 300 {
			msg := strings.TrimSpace(string(rp))
			if len(msg) > 200 {
				msg = msg[:200]
			}
			if msg == "" {
				msg = fmt.Sprintf("HTTP %d", st)
			}
			return fmt.Errorf("恢复「%s」的选择「%s」失败: %s", group, target, msg)
		}
		return nil
	}
	applied := map[string]any{}
	for _, group := range names {
		members := groups[group]
		want, _ := desired[group].(string)
		target := ""
		if want != "" && contains(members, want) {
			target = want
		} else if cur := live[group]; cur != "" && contains(members, cur) {
			target = cur
		}
		if target == "" {
			continue
		}
		applied[group] = target
		if live[group] == target {
			continue
		}
		from := live[group]
		if from == "" && len(members) > 0 {
			from = members[0]
		}
		if perr := put(group, target); perr != nil {
			// 迁移中途失败:把已经切过的组恢复成迁移前状态,避免留下半迁移结果。
			var rbErrs []string
			for i := len(changes) - 1; i >= 0; i-- {
				c := changes[i]
				if rerr := put(c.group, c.from); rerr != nil {
					rbErrs = append(rbErrs, rerr.Error())
				}
			}
			if len(rbErrs) > 0 {
				return nil, fmt.Errorf("%v;迁移回滚失败: %s", perr, strings.Join(rbErrs, "; "))
			}
			return nil, perr
		}
		changes = append(changes, change{group, from, target})
		live[group] = target
	}
	return applied, nil
}
func contains(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

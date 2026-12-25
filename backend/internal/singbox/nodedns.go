package singbox

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/url"
	"sort"
	"strconv"
	"strings"

	"github.com/timeflysoon/Open-Box/backend/internal/subs"
)

// coreNodeDNS 把面板存的节点 DNS({url:"tls://host[:port]", bootstrap})改写成 core 认的 DoT 写法
// {protocol:"tls", server, port?, bootstrap}。core 对没写 protocol 的 url 一律按 DoH 校验,tls:// 会被当成坏地址、
// 整条节点 DNS 被悄悄丢掉;所以在交给 core 之前由这里转一次。
// https:// 原样不动;tcp:// / udp:// core 本来就不生成解析器,也原样不动(不改写、不报错)。
func coreNodeDNS(nd map[string]any) map[string]any {
	raw, _ := nd["url"].(string)
	raw = strings.TrimSpace(raw)
	if len(raw) < 6 || !strings.EqualFold(raw[:6], "tls://") {
		return nd
	}
	if p, _ := nd["protocol"].(string); strings.TrimSpace(p) != "" {
		return nd // 已经是 core 的写法
	}
	u, err := url.Parse(raw)
	if err != nil || u.Hostname() == "" {
		return nd
	}
	out := map[string]any{"protocol": "tls", "server": u.Hostname()}
	if ps := u.Port(); ps != "" {
		if n, err := strconv.Atoi(ps); err == nil {
			out["port"] = float64(n)
		}
	}
	if bs, ok := nd["bootstrap"].(string); ok {
		out["bootstrap"] = bs
	}
	return out
}

// nodeDNSResolverRef 是一份订阅 nodeDns 的规范身份(sha256),用于比较
// 「当前启用订阅需要的解析器」是否已存在于部署态内核进程里。非法/空值返回空串。
func nodeDNSResolverRef(nd map[string]any) string {
	if len(nd) == 0 || subs.ValidateNodeDNS(nd) != nil {
		return ""
	}
	norm := coreNodeDNS(nd)
	canonical := map[string]any{}
	for _, k := range []string{"protocol", "url", "server", "port", "bootstrap", "path"} {
		v, ok := norm[k]
		if !ok || v == nil {
			continue
		}
		if s, ok := v.(string); ok {
			s = strings.TrimSpace(s)
			if s == "" {
				continue
			}
			canonical[k] = s
			continue
		}
		canonical[k] = v
	}
	if len(canonical) == 0 {
		return ""
	}
	b, err := json.Marshal(canonical)
	if err != nil {
		return ""
	}
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

// activeNodeDNSMembers 返回当前启用订阅实际需要的节点专用 DNS 解析器身份(去重、排序)。
// 同解析器被多个订阅共用只算一份;停用订阅不参与。core 去重同 tag,比较口径按集合。
func activeNodeDNSMembers(in FingerprintInput) []string {
	seen := map[string]bool{}
	for _, r := range in.Subs {
		if !r.Enabled || len(r.NodeDNS) == 0 {
			continue
		}
		if ref := nodeDNSResolverRef(r.NodeDNS); ref != "" {
			seen[ref] = true
		}
	}
	out := make([]string, 0, len(seen))
	for ref := range seen {
		out = append(out, ref)
	}
	sort.Strings(out)
	return out
}

// nodeDNSMetaValue 把当前所需解析器集合作为元数据放进指纹;applied-config 保存的是部署态
// 内核进程里仍可用的集合,比较时只认「当前集合是否是保留集合的子集」来判断新增/变更。
const nodeDNSResolversKey = "meta:node_dns_resolvers"

func nodeDNSMetaValue(in FingerprintInput) string {
	b, _ := json.Marshal(activeNodeDNSMembers(in))
	return string(b)
}

func parseNodeDNSMeta(v string) (map[string]bool, bool) {
	if strings.TrimSpace(v) == "" {
		return nil, false
	}
	var list []string
	if err := json.Unmarshal([]byte(v), &list); err != nil {
		return nil, false
	}
	out := make(map[string]bool, len(list))
	for _, ref := range list {
		if ref != "" {
			out[ref] = true
		}
	}
	return out, true
}

func subsetNodeDNS(cur, retained map[string]bool) bool {
	for ref := range cur {
		if !retained[ref] {
			return false
		}
	}
	return true
}

// subsForCore 返回订阅列表的副本,其中每条订阅的 nodeDns 已按 coreNodeDNS 改写;不改传入的 map。
func subsForCore(list []any) []any {
	out := make([]any, len(list))
	for i, v := range list {
		m, ok := v.(map[string]any)
		if !ok {
			out[i] = v
			continue
		}
		nd, ok := m["nodeDns"].(map[string]any)
		if !ok {
			out[i] = v
			continue
		}
		cp := make(map[string]any, len(m))
		for k, x := range m {
			cp[k] = x
		}
		cp["nodeDns"] = coreNodeDNS(nd)
		out[i] = cp
	}
	return out
}

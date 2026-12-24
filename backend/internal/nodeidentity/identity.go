// Package nodeidentity 追踪订阅节点在自动重命名序号漂移时的身份。
//
// 对齐上游 v0.1.516 engine.NodeFingerprint / matchesAutoRenameBase / dedupeTagRoot /
// computeIdentityRenamesBuckets 的可观察语义:同一订阅里连接指纹相同的节点按
// (tag、originalTag、autoRenameBase、去重根)配对,自动编号变化时旧引用仍跟随同一
// 物理节点;手工改名(没有 autoRenameBase)的节点不会被自动编号模式误配。
package nodeidentity

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"math"
	"net/netip"
	"sort"
	"strings"

	"github.com/timeflysoon/Open-Box/backend/internal/sub"
)

const seqPlaceholder = "{seq}"

// StripOneDedupeSuffix 去掉 tag 末尾唯一的一层自动去重后缀「-N」(N 为不含前导零、
// 且不小于 2 的整数,与 unique 从 -2 开始编号一致)。没有这种后缀返回 false。
func StripOneDedupeSuffix(tag string) (string, bool) {
	i := strings.LastIndexByte(tag, '-')
	if i <= 0 || i+1 >= len(tag) {
		return tag, false
	}
	digits := tag[i+1:]
	if digits[0] == '0' {
		return tag, false
	}
	if len(digits) == 1 && digits[0] == '1' {
		return tag, false
	}
	for j := 0; j < len(digits); j++ {
		if digits[j] < '0' || digits[j] > '9' {
			return tag, false
		}
	}
	return tag[:i], true
}

// DedupeTagRoot 反复剥掉末尾的 -N 去重后缀,得到不受 dedupe 序号影响的根名。
func DedupeTagRoot(tag string) string {
	for {
		next, ok := StripOneDedupeSuffix(tag)
		if !ok {
			return tag
		}
		tag = next
	}
}

// MatchesAutoRenameBase 判断 tag 是否匹配 autoRenameBase 模式(把模式里的 {seq}
// 换成一个或多个十进制数字)。tag 末尾带自动去重后缀(-2/-3...)时逐层剥掉再试。
func MatchesAutoRenameBase(tag, base string) bool {
	if tag == "" || base == "" {
		return false
	}
	prefix, suffix, ok := strings.Cut(base, seqPlaceholder)
	if !ok {
		return false
	}
	matches := func(t string) bool {
		if len(t) < len(prefix)+len(suffix)+1 {
			return false
		}
		if !strings.HasPrefix(t, prefix) || !strings.HasSuffix(t, suffix) {
			return false
		}
		mid := t[len(prefix) : len(t)-len(suffix)]
		if mid == "" {
			return false
		}
		for i := 0; i < len(mid); i++ {
			if mid[i] < '0' || mid[i] > '9' {
				return false
			}
		}
		return true
	}
	cur := tag
	for {
		if matches(cur) {
			return true
		}
		next, ok := StripOneDedupeSuffix(cur)
		if !ok {
			return false
		}
		cur = next
	}
}

var secretFingerprintKeys = map[string]bool{
	"password": true, "passwd": true, "uuid": true, "auth_str": true, "auth_strs": true,
	"private_key": true, "pre_shared_key": true, "psk": true, "token": true,
	"obfs-password": true, "obfs_password": true, "username": true,
}

var metaFingerprintKeys = map[string]bool{
	"tag": true, "originaltag": true, "autorenamebase": true, "subscriptionid": true,
	"regioncode": true, "regionname": true, "rate": true, "source": true,
	"name": true, "group": true,
}

var lowerValueKeys = map[string]bool{
	"type": true, "method": true, "security": true, "network": true, "protocol": true,
	"sni": true, "server_name": true, "servername": true, "host": true,
	"fingerprint": true, "congestion_controller": true, "ip_stack": true,
	"flow": true, "mode": true,
}

func canonicalType(s string) string {
	t := strings.ToLower(strings.TrimSpace(s))
	switch t {
	case "ss":
		return "shadowsocks"
	case "hy2":
		return "hysteria2"
	}
	return t
}

func canonicalHost(s string) string {
	h := strings.ToLower(strings.TrimSpace(s))
	h = strings.TrimPrefix(h, "[")
	h = strings.TrimSuffix(h, "]")
	if i := strings.LastIndexByte(h, '%'); i > 0 {
		h = h[:i]
	}
	if ip, err := netip.ParseAddr(h); err == nil {
		return ip.Unmap().String()
	}
	return strings.TrimSuffix(h, ".")
}

func canonicalScalar(key string, v any) any {
	switch x := v.(type) {
	case nil:
		return nil
	case string:
		s := strings.TrimSpace(x)
		if lowerValueKeys[key] || strings.HasSuffix(key, "host") || strings.HasSuffix(key, "sni") {
			s = strings.ToLower(s)
		}
		return s
	case bool:
		return x
	case float64:
		if x == math.Trunc(x) {
			return int64(x)
		}
		return x
	case float32:
		return canonicalScalar(key, float64(x))
	case int:
		return int64(x)
	case int64:
		return x
	case int32:
		return int64(x)
	case uint:
		return int64(x)
	case uint64:
		return int64(x)
	case json.Number:
		if i, err := x.Int64(); err == nil {
			return i
		}
		if f, err := x.Float64(); err == nil {
			return canonicalScalar(key, f)
		}
		return strings.TrimSpace(x.String())
	case []string:
		out := make([]any, 0, len(x))
		for _, s := range x {
			out = append(out, canonicalScalar(key, s))
		}
		return out
	case []any:
		out := make([]any, 0, len(x))
		for _, e := range x {
			out = append(out, canonicalScalar("", e))
		}
		return out
	case map[string]any:
		return canonicalMap(x, true)
	default:
		// 其他结构转一圈 JSON,保证 map 键有序、数字类型统一。
		b, err := json.Marshal(v)
		if err != nil {
			return strings.TrimSpace(strings.ToLower(strings.TrimSpace(stringOf(v))))
		}
		var anyV any
		if err := json.Unmarshal(b, &anyV); err == nil {
			return canonicalScalar(key, anyV)
		}
		return strings.TrimSpace(string(b))
	}
}

func stringOf(v any) string {
	b, _ := json.Marshal(v)
	return string(b)
}

func canonicalMap(in map[string]any, stripSecrets bool) map[string]any {
	out := make(map[string]any, len(in))
	for k, v := range in {
		lk := strings.ToLower(strings.TrimSpace(k))
		if metaFingerprintKeys[lk] || (stripSecrets && secretFingerprintKeys[lk]) {
			continue
		}
		if m, ok := v.(map[string]any); ok {
			out[k] = canonicalMap(m, true)
			continue
		}
		out[k] = canonicalScalar(lk, v)
	}
	return out
}

// Fingerprint 用节点的连接结构算稳定指纹(16 位小写十六进制):类型、规范化主机、端口
// 与协议字段(不包含名字/地区/倍率/订阅 id 与密码、UUID 等客户端凭据)。
func Fingerprint(n sub.Node) string {
	fields := canonicalMap(n.Fields, true)
	if fields == nil {
		fields = map[string]any{}
	}
	payload := map[string]any{
		"type":   canonicalType(n.Type),
		"server": canonicalHost(n.Server),
		"port":   n.ServerPort,
		"fields": fields,
	}
	b, err := json.Marshal(payload)
	if err != nil {
		return ""
	}
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:8])
}

type ident struct {
	node sub.Node
	tag  string
	orig string
	base string
	root string
}

func makeIdent(n sub.Node) ident {
	tag := n.Tag
	orig := n.OriginalTag
	return ident{node: n, tag: tag, orig: orig, base: n.AutoRenameBase, root: DedupeTagRoot(tag)}
}

type bucketKey struct {
	subID string
	fp    string
}

type bucket struct {
	items []ident
}

func addBucket(buckets map[bucketKey]*bucket, order *[]bucketKey, k bucketKey, it ident) {
	b := buckets[k]
	if b == nil {
		b = &bucket{}
		buckets[k] = b
		*order = append(*order, k)
	}
	b.items = append(b.items, it)
}

func pairScore(o, n ident) int {
	if o.tag == "" || n.tag == "" {
		return 0
	}
	bothOrig := o.orig != "" && n.orig != ""
	sameOrig := bothOrig && o.orig == n.orig
	bothAuto := o.base != "" && n.base != ""
	sameBase := bothAuto && o.base == n.base &&
		MatchesAutoRenameBase(o.tag, o.base) && MatchesAutoRenameBase(n.tag, n.base)
	sameTag := o.tag == n.tag

	score := 0
	if sameOrig {
		score += 100
	}
	if sameBase {
		score += 80
	}
	if sameTag {
		// 原始名字不同的两个节点刚好同名(如同指纹重复项被新节点顶替名字)不能只靠
		// tag 相等认作同一身份;双自动模式同 base 或原始名字相同才允许。
		if !bothOrig || sameOrig || sameBase {
			score += 60
		}
	}
	if !bothAuto && o.root != "" && o.root == n.root {
		if !bothOrig || sameOrig {
			score += 20
		}
	}
	return score
}

func matchBucket(oldItems, newItems []ident) map[string]string {
	type pair struct {
		oi, ni, score int
	}
	var pairs []pair
	for i, o := range oldItems {
		for j, n := range newItems {
			if s := pairScore(o, n); s > 0 {
				pairs = append(pairs, pair{i, j, s})
			}
		}
	}
	sort.SliceStable(pairs, func(a, b int) bool {
		if pairs[a].score != pairs[b].score {
			return pairs[a].score > pairs[b].score
		}
		if pairs[a].oi != pairs[b].oi {
			return pairs[a].oi < pairs[b].oi
		}
		return pairs[a].ni < pairs[b].ni
	})
	usedOld := make([]bool, len(oldItems))
	usedNew := make([]bool, len(newItems))
	out := map[string]string{}
	for _, p := range pairs {
		if usedOld[p.oi] || usedNew[p.ni] {
			continue
		}
		usedOld[p.oi], usedNew[p.ni] = true, true
		recordPair(out, oldItems[p.oi], newItems[p.ni])
	}
	// 桶内剩余节点按原顺序配对兜底：连接指纹相同(同一订阅里的同一物理连接)时,
	// 即使 provider 改了原始名(originalTag 变了)也跟随物理节点迁移。自动命名与手工
	// 改名混在一起且原始名不同(旧手工节点 vs 新自动编号节点)不兜底配对,避免把手工
	// 改名节点误认成另一个自动编号节点。
	var remOld, remNew []int
	for i := range oldItems {
		if !usedOld[i] {
			remOld = append(remOld, i)
		}
	}
	for j := range newItems {
		if !usedNew[j] {
			remNew = append(remNew, j)
		}
	}
	for k := 0; k < len(remOld) && k < len(remNew); k++ {
		o, n := oldItems[remOld[k]], newItems[remNew[k]]
		bothManual := o.base == "" && n.base == ""
		bothAuto := o.base != "" && n.base != ""
		if !bothManual && !bothAuto {
			continue
		}
		recordPair(out, o, n)
	}
	return out
}

func recordPair(out map[string]string, o, n ident) {
	if o.tag == "" || n.tag == "" || o.tag == n.tag {
		return
	}
	if _, exists := out[o.tag]; !exists {
		out[o.tag] = n.tag
	}
}

// Renames 比较全量旧节点池与新节点池,返回仍能确认是同一物理节点但 tag 发生变化的
// 旧 tag→新 tag 一步映射。节点按 (subscriptionId, 指纹) 分桶,避免不同订阅或不同
// 连接结构的节点互相顶替;桶内优先原始名字(originalTag)一致,其次自动命名模式
// (autoRenameBase + {seq})一致,再退到精确同名/去重根;手工改名节点不参与自动
// 模式匹配,不会被误配到别的自动编号节点。
func Renames(oldNodes, newNodes []sub.Node) map[string]string {
	if len(oldNodes) == 0 || len(newNodes) == 0 {
		return nil
	}
	oldBuckets := map[bucketKey]*bucket{}
	newBuckets := map[bucketKey]*bucket{}
	var oldOrder []bucketKey
	for _, n := range oldNodes {
		k := bucketKey{subID: n.SubscriptionID, fp: Fingerprint(n)}
		addBucket(oldBuckets, &oldOrder, k, makeIdent(n))
	}
	var newOrder []bucketKey
	for _, n := range newNodes {
		k := bucketKey{subID: n.SubscriptionID, fp: Fingerprint(n)}
		addBucket(newBuckets, &newOrder, k, makeIdent(n))
	}
	out := map[string]string{}
	for _, k := range oldOrder {
		nb := newBuckets[k]
		if nb == nil {
			continue
		}
		for oldTag, newTag := range matchBucket(oldBuckets[k].items, nb.items) {
			if _, exists := out[oldTag]; !exists {
				out[oldTag] = newTag
			}
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

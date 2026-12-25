package singbox

import (
	"context"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/timeflysoon/Open-Box/backend/internal/store"
	"github.com/timeflysoon/Open-Box/backend/internal/subs"
)

func nodeDNSRetireApplied(t *testing.T, in FingerprintInput) (*Applied, *store.Store, *fakeSource) {
	t.Helper()
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	src := &fakeSource{fp: fullFingerprint(in)}
	a := &Applied{Store: st, Source: src, Now: func() time.Time { return time.UnixMilli(1700000000000) }}
	fp, err := a.Snapshot(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if err := a.Record(fp); err != nil {
		t.Fatal(err)
	}
	return a, st, src
}

func setSourceFP(src *fakeSource, in FingerprintInput) {
	src.mu.Lock()
	src.fp = fullFingerprint(in)
	src.mu.Unlock()
}

func hasDetail(details []string, code string) bool {
	for _, d := range details {
		if d == code {
			return true
		}
	}
	return false
}

// 停用/删除带节点 DNS 的订阅只算解析器退役:不报 dns_node_resolver,不触发基础设施拦截;
// 同进程内重新启用同一解析器也不报;RecordNodes 会同步清掉旧明细。
func TestNodeDNSRetireAndReuseSameProcess(t *testing.T) {
	in := baseInput()
	in.Subs[0].NodeDNS = map[string]any{"url": "udp://223.5.5.5"}
	a, st, src := nodeDNSRetireApplied(t, in)
	ctx := context.Background()

	// 停用订阅:只有节点/订阅组变化,没有解析器新增/变更。
	disabled := baseInput()
	disabled.Subs[0].Enabled = false
	disabled.Nodes = nil
	disabled.Subs[0].NodeDNS = in.Subs[0].NodeDNS
	setSourceFP(src, disabled)
	p, err := a.Pending(ctx)
	if err != nil || !p.Pending || !reflect.DeepEqual(p.Reasons, []string{ReasonNodes}) {
		t.Fatalf("停用订阅应只报 nodes: %+v %v", p, err)
	}
	if hasDetail(p.Details, DetailDNSNodeResolver) {
		t.Fatalf("退役解析器不应报 dns_node_resolver: %v", p.Details)
	}
	if !reflect.DeepEqual(p.Details, []string{DetailNodesAndGroups}) {
		t.Fatalf("停用订阅明细只该剩节点组: %v", p.Details)
	}
	if reason, msg := InfraChange(p.Details); reason != "" || msg != "" {
		t.Fatalf("退役解析器不应触发 infra 拦截: %q %q", reason, msg)
	}
	if err := a.RecordNodes(ctx); err != nil {
		t.Fatal(err)
	}
	if p, _ := a.Pending(ctx); p.Pending {
		t.Fatalf("在线换出站后应清掉待重启: %+v", p)
	}

	// 同进程内(未完整部署)重新启用同一订阅/解析器:仍只是节点变化。
	setSourceFP(src, in)
	p, err = a.Pending(ctx)
	if err != nil || !p.Pending || hasDetail(p.Details, DetailDNSNodeResolver) {
		t.Fatalf("同进程重新启用同一解析器不应报 DNS 基础设施: %+v %v", p, err)
	}
	if reason, _ := InfraChange(p.Details); reason != "" {
		t.Fatalf("同进程重新启用同类解析器不应被拦截: %q", reason)
	}
	if err := a.RecordNodes(ctx); err != nil {
		t.Fatal(err)
	}
	if p, _ := a.Pending(ctx); p.Pending {
		t.Fatalf("重新启用热应用后应无待重启: %+v", p)
	}

	// 完整部署(内核重启,配置里不再有旧解析器):保留集合重置为当前空集合。
	disabledFP := fullFingerprint(disabled)
	if err := a.Record(disabledFP); err != nil {
		t.Fatal(err)
	}
	setSourceFP(src, in)
	p, err = a.Pending(ctx)
	if err != nil || !p.Pending || !hasDetail(p.Details, DetailDNSNodeResolver) {
		t.Fatalf("完整部署后重新启用原解析器应要求重启: %+v %v", p, err)
	}
	if reason, msg := InfraChange(p.Details); reason != InfraReasonDNS || msg != infraMsgNodeDNS {
		t.Fatalf("新增解析器 infra 文案不对: %q %q", reason, msg)
	}

	// 已部署态之外再确认 Record 带上了当前保留集合(非空)。
	var rec appliedFile
	if ok, err := st.Load(fileApplied, &rec); !ok || err != nil || rec.Fingerprint[ReasonNodes] == "" || rec.DetailVersion != detailSchemeVersion {
		t.Fatalf("应用记录形状: ok=%v err=%v %+v", ok, err, rec)
	}
}

// route / dns 规则在线热换代成功后,对应的待重启原因/明细要清掉(节点组之外)。
func TestRecordRuntimeRulesClearsRouteAndDNS(t *testing.T) {
	in := baseInput()
	a, _, src := nodeDNSRetireApplied(t, in)
	ctx := context.Background()

	routeChanged := baseInput()
	routeChanged.Profile["rejectQuic"] = true
	setSourceFP(src, routeChanged)
	p, _ := a.Pending(ctx)
	if !reflect.DeepEqual(p.Reasons, []string{ReasonRoute}) || !reflect.DeepEqual(p.Details, []string{DetailRejectQUIC}) {
		t.Fatalf("rejectQuic 待重启: %+v", p)
	}
	if err := a.RecordRuntimeRules(ctx, true, false); err != nil {
		t.Fatal(err)
	}
	if p, _ := a.Pending(ctx); p.Pending {
		t.Fatalf("route 规则热换代后应清掉 route 待重启: %+v", p)
	}

	dnsChanged := baseInput()
	dnsChanged.Profile["rejectQuic"] = true
	dnsChanged.Profile["dns"].(map[string]any)["rewrite"] = map[string]any{"enabled": true}
	setSourceFP(src, dnsChanged)
	p, _ = a.Pending(ctx)
	if !reflect.DeepEqual(p.Reasons, []string{ReasonDNS}) || !reflect.DeepEqual(p.Details, []string{DetailDNSRewrite}) {
		t.Fatalf("dns rewrite 待重启: %+v", p)
	}
	if err := a.RecordRuntimeRules(ctx, false, true); err != nil {
		t.Fatal(err)
	}
	if p, _ := a.Pending(ctx); p.Pending {
		t.Fatalf("dns 规则热换代后应清掉 dns 待重启: %+v", p)
	}
}

// 更换解析器(新解析器不在部署态保留集合里)仍要报 dns_node_resolver 并触发 infra 提示。
func TestNodeDNSChangedResolverStillInfra(t *testing.T) {
	in := baseInput()
	in.Subs[0].NodeDNS = map[string]any{"url": "udp://223.5.5.5"}
	a, _, src := nodeDNSRetireApplied(t, in)
	ctx := context.Background()

	changed := baseInput()
	changed.Subs[0].NodeDNS = map[string]any{"url": "udp://119.29.29.29"}
	setSourceFP(src, changed)
	p, err := a.Pending(ctx)
	if err != nil || !p.Pending || !hasDetail(p.Details, DetailDNSNodeResolver) {
		t.Fatalf("更换解析器应报 dns_node_resolver: %+v %v", p, err)
	}
	if !reflect.DeepEqual(p.Details, []string{DetailDNSNodeResolver, DetailNodesAndGroups}) {
		t.Fatalf("更换解析器明细应同时含 dns_node_resolver、nodes_and_groups: %v", p.Details)
	}
	if !reflect.DeepEqual(p.Reasons, []string{ReasonDNS, ReasonNodes}) {
		t.Fatalf("节点 DNS 变更应同时报 dns、nodes 且 dns 在前: %v", p.Reasons)
	}
	if reason, msg := InfraChange(p.Details); reason != InfraReasonDNS || msg != infraMsgNodeDNS {
		t.Fatalf("更换解析器 infra 文案不对: %q %q", reason, msg)
	}
	// 拦截失败时不能 RecordNodes 把 DNS 明细清掉。
	if p2, _ := a.Pending(ctx); !hasDetail(p2.Details, DetailDNSNodeResolver) {
		t.Fatalf("更换解析器待重启明细应保留: %+v", p2)
	}
	// 即使有后台在线换出站误触发 RecordNodes,只要当前需要新解析器,也不能清 nodes/DNS 待重启。
	if err := a.RecordNodes(ctx); err != nil {
		t.Fatalf("RecordNodes 不该报错: %v", err)
	}
	p3, _ := a.Pending(ctx)
	if !p3.Pending || !hasDetail(p3.Details, DetailDNSNodeResolver) || !reflect.DeepEqual(p3.Reasons, []string{ReasonDNS, ReasonNodes}) {
		t.Fatalf("新解析器未重启前 RecordNodes 不能清待重启: %+v", p3)
	}
}

// 两个订阅共用同一解析器:停用其中一个甚至全部,都只算退役;按解析器集合去重,不按订阅 id 计。
func TestNodeDNSTwoSubscriptionsShareResolver(t *testing.T) {
	in := baseInput()
	shared := map[string]any{"url": "udp://223.5.5.5"}
	in.Subs[0].NodeDNS = shared
	in.Subs = append(in.Subs, subs.Record{ID: "s3", Name: "C", URL: "https://c.example/sub", Enabled: true, NodeCount: 1, NodeDNS: shared})
	a, _, src := nodeDNSRetireApplied(t, in)
	ctx := context.Background()

	oneOff := baseInput()
	oneOff.Subs[0].NodeDNS = shared
	oneOff.Subs = append(oneOff.Subs, subs.Record{ID: "s3", Name: "C", URL: "https://c.example/sub", Enabled: false, NodeCount: 1, NodeDNS: shared})
	setSourceFP(src, oneOff)
	p, _ := a.Pending(ctx)
	if hasDetail(p.Details, DetailDNSNodeResolver) {
		t.Fatalf("停用共用解析器之一不应报 dns_node_resolver: %v", p.Details)
	}
	if err := a.RecordNodes(ctx); err != nil {
		t.Fatal(err)
	}

	allOff := baseInput()
	allOff.Subs[0].Enabled = false
	allOff.Subs[0].NodeDNS = shared
	allOff.Nodes = nil
	allOff.Subs = append(allOff.Subs, subs.Record{ID: "s3", Name: "C", URL: "https://c.example/sub", Enabled: false, NodeCount: 1, NodeDNS: shared})
	setSourceFP(src, allOff)
	p, _ = a.Pending(ctx)
	if hasDetail(p.Details, DetailDNSNodeResolver) {
		t.Fatalf("全部停用共用解析器仍是退役: %v", p.Details)
	}
	if reason, _ := InfraChange(p.Details); reason != "" {
		t.Fatalf("共用解析器全部退役不应触发 infra: %q", reason)
	}
}

// Mihomo 路径保持旧口径:关闭 SingBoxActive 后仍按原哈希差异报 dns_node_resolver。
func TestNodeDNSRetireDirectionOnlySingBox(t *testing.T) {
	in := baseInput()
	in.Subs[0].NodeDNS = map[string]any{"url": "udp://223.5.5.5"}
	a, _, src := nodeDNSRetireApplied(t, in)
	a.SingBoxActive = func() bool { return false }
	disabled := baseInput()
	disabled.Subs[0].Enabled = false
	disabled.Nodes = nil
	setSourceFP(src, disabled)
	p, err := a.Pending(context.Background())
	if err != nil || !p.Pending || !hasDetail(p.Details, DetailDNSNodeResolver) {
		t.Fatalf("非 sing-box 应保持原哈希比较: %+v %v", p, err)
	}
}

// 元数据按规范化解析器去重、忽略停用/非法值。
func TestNodeDNSMetaMembersDedupe(t *testing.T) {
	in := baseInput()
	nd := map[string]any{"url": "tls://dns.example:853", "bootstrap": "1.1.1.1"}
	in.Subs[0].NodeDNS = nd
	in.Subs = append(in.Subs, subs.Record{ID: "s3", Name: "C", Enabled: true, NodeDNS: nd})
	in.Subs = append(in.Subs, subs.Record{ID: "s4", Name: "D", Enabled: false, NodeDNS: map[string]any{"url": "udp://8.8.8.8"}})
	in.Subs = append(in.Subs, subs.Record{ID: "s5", Name: "E", Enabled: true, NodeDNS: map[string]any{"url": "bad://x"}})
	members := activeNodeDNSMembers(in)
	if len(members) != 1 {
		t.Fatalf("同解析器应去重且忽略停用/非法: %v", members)
	}
	encoded := nodeDNSMetaValue(in)
	if strings.TrimSpace(encoded) == "" || encoded == "[]" {
		t.Fatalf("元数据应非空: %q", encoded)
	}
	parsed, ok := parseNodeDNSMeta(encoded)
	if !ok || len(parsed) != 1 || !parsed[members[0]] {
		t.Fatalf("元数据解析失败: %q -> %v %v", encoded, parsed, ok)
	}
}

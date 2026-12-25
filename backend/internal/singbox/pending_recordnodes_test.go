package singbox

import (
	"context"
	"reflect"
	"testing"
	"time"

	"github.com/timeflysoon/Open-Box/backend/internal/store"
	"github.com/timeflysoon/Open-Box/backend/internal/subs"
)

// 在线换出站成功之后:只把 nodes 这组清掉,DNS / 分流继续报待重启;时间戳跟着更新。
func TestAppliedRecordNodesOnlyClearsNodes(t *testing.T) {
	dir := t.TempDir() + "/state"
	st, err := store.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	in := baseInput()
	src := &fakeSource{fp: fullFingerprint(in)}
	a := &Applied{Store: st, Source: src, Now: func() time.Time { return time.UnixMilli(1700000000000) }}
	ctx := context.Background()
	fp, _ := a.Snapshot(ctx)
	if err := a.Record(fp); err != nil {
		t.Fatal(err)
	}

	// 节点和 DNS 劫持方式都改了:两组都该提示
	in.Profile["dns"] = map[string]any{"region": "cn", "mode": "hijack", "filter": map[string]any{"enabled": false}}
	in.Nodes[0].Node.ServerPort = 9443
	src.mu.Lock()
	src.fp = fullFingerprint(in)
	src.mu.Unlock()
	if p, _ := a.Pending(ctx); !reflect.DeepEqual(p.Reasons, []string{ReasonDNS, ReasonNodes}) {
		t.Fatalf("改之前应同时报 nodes、dns: %+v", p)
	}

	// 出站已经换进内核:只记 nodes
	a.Now = func() time.Time { return time.UnixMilli(1700000009000) }
	if err := a.RecordNodes(ctx); err != nil {
		t.Fatal(err)
	}
	p, err := a.Pending(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(p.Reasons, []string{ReasonDNS}) {
		t.Fatalf("只该剩 dns: %+v", p)
	}
	if !reflect.DeepEqual(p.Details, []string{DetailDNSMode}) {
		t.Fatalf("明细也该只剩 dns_mode: %+v", p.Details)
	}

	// 时间戳更新了(否则下次启动会把 DNS 那条待重启当成已应用)
	var rec appliedFile
	if ok, err := st.Load(fileApplied, &rec); !ok || err != nil || rec.At != 1700000009000 {
		t.Fatalf("记录时间应更新:%v %v %+v", ok, err, rec)
	}
}

// 没有记录时什么都不做(从没通过本后端部署过,本来就不判断待重启)。
func TestAppliedRecordNodesWithoutRecord(t *testing.T) {
	a, _, _, _ := newApplied(t)
	if err := a.RecordNodes(context.Background()); err != nil {
		t.Fatalf("没有记录不该报错: %v", err)
	}
}

// 「订阅和节点站点直连」关着时,改订阅地址不该提示重启(地址不进配置的任何一段);
// 开着时相反:地址变了要么换出站、要么重写直连规则集,两边都由在线更新收掉。
func TestFingerprintSubscriptionURLOnlyMattersWhenDirectNodesOn(t *testing.T) {
	base := baseInput()
	base.Profile["directForNodes"] = false
	before := ComputeFingerprint(base)

	withURL := baseInput()
	withURL.Profile["directForNodes"] = false
	withURL.Subs[0].URL = "https://new.example/sub"
	if got := ComputeFingerprint(withURL); got[ReasonNodes] != before[ReasonNodes] {
		t.Fatal("直连总开关关着:改订阅地址不该进指纹")
	}

	on := baseInput()
	on.Profile["directForNodes"] = true
	onBefore := ComputeFingerprint(on)
	on.Subs = append([]subs.Record{}, on.Subs...)
	on.Subs[0].URL = "https://new.example/sub"
	if got := ComputeFingerprint(on); got[ReasonNodes] == onBefore[ReasonNodes] {
		t.Fatal("直连总开关开着:改订阅地址要进指纹(否则换完出站规则集没重写也没人知道)")
	}
}

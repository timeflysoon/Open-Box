package dnsqlog

import (
	"fmt"
	"reflect"
	"sort"
	"testing"
	"time"
)

var t0 = time.Date(2026, 10, 28, 10, 15, 0, 0, time.UTC)

func feed(l *Log, at time.Time, msg string) { l.Feed("Oct 28 10:15:00 dnsmasq[1]: "+msg, at) }

func TestQueryAnswerCorrelation(t *testing.T) {
	l := New()
	l.Classify = func(d, _ string) (bool, string) { return d == "ads.example.com", "AdList" }
	feed(l, t0, "query[A] ok.example.com from 192.168.1.5")
	feed(l, t0.Add(20*time.Millisecond), "forwarded ok.example.com to 127.0.0.1")
	feed(l, t0.Add(48*time.Millisecond), "reply ok.example.com is 1.2.3.4")
	feed(l, t0.Add(time.Second), "query[A] ads.example.com from 192.168.1.5")
	feed(l, t0.Add(time.Second+10*time.Millisecond), "reply ads.example.com is NXDOMAIN")
	feed(l, t0.Add(2*time.Second), "query[A] nope.example.com from 192.168.1.6")
	feed(l, t0.Add(2*time.Second+5*time.Millisecond), "reply nope.example.com is NXDOMAIN")
	feed(l, t0.Add(3*time.Second), "query[A] ok.example.com from 192.168.1.5")
	feed(l, t0.Add(3*time.Second), "cached ok.example.com is 1.2.3.4")
	feed(l, t0.Add(4*time.Second), "query[A] router.lan from 192.168.1.5")
	feed(l, t0.Add(4*time.Second), "config router.lan is 192.168.1.1")
	feed(l, t0.Add(5*time.Second), "query[A] bad.example.com from 192.168.1.5")
	feed(l, t0.Add(5*time.Second), "reply bad.example.com is SERVFAIL")
	feed(l, t0.Add(6*time.Second), "query[A] lost.example.com from 192.168.1.5")

	p := l.Records(Query{})
	if p.Total != 7 || p.Page != 1 || p.PageSize != 20 {
		t.Fatalf("分页信息不对: %+v", p)
	}
	got := map[string]Record{}
	for _, r := range p.Rows {
		got[fmt.Sprintf("%s/%s", r.Domain, r.Result)] = r
	}
	for _, k := range []string{"ok.example.com/allowed", "ads.example.com/blocked", "nope.example.com/allowed", "ok.example.com/cached", "router.lan/local", "bad.example.com/error", "lost.example.com/unknown"} {
		if _, ok := got[k]; !ok {
			t.Errorf("缺少记录 %s;现有 %v", k, got)
		}
	}
	if r := got["ads.example.com/blocked"]; r.List != "AdList" || r.Via != "dnsmasq" || r.Source != "192.168.1.5" || r.QType != "A" {
		t.Errorf("被拦记录: %+v", r)
	}
	if r := got["ok.example.com/allowed"]; r.Elapsed == nil || *r.Elapsed != 48 {
		t.Errorf("上游应答的耗时应是 48ms: %+v", r.Elapsed)
	}
	if r := got["ok.example.com/cached"]; r.Elapsed != nil {
		t.Errorf("缓存应答不记耗时: %v", *r.Elapsed)
	}
	if p.Rows[0].Domain != "lost.example.com" {
		t.Errorf("新的应在前: %s", p.Rows[0].Domain)
	}
}

func TestClassifyUsesQueryType(t *testing.T) {
	l := New()
	var seen []string
	l.Classify = func(d, qtype string) (bool, string) {
		seen = append(seen, d+"/"+qtype)
		return d == "qt.example.com" && qtype == "A", "AdList"
	}
	for i, qt := range []string{"A", "AAAA"} {
		at := t0.Add(time.Duration(i) * time.Second)
		feed(l, at, "query["+qt+"] qt.example.com from 192.168.1.5")
		feed(l, at.Add(time.Millisecond), "reply qt.example.com is NXDOMAIN")
	}
	p := l.Records(Query{})
	got := map[string]Record{}
	for _, r := range p.Rows {
		got[r.QType] = r
	}
	if r := got["A"]; r.Result != ResultBlocked || r.List != "AdList" {
		t.Fatalf("A 查询应命中 $dnstype 规则: %+v", r)
	}
	if r := got["AAAA"]; r.Result != ResultAllowed || r.List != "" {
		t.Fatalf("AAAA 查询不应命中 A-only 规则: %+v", r)
	}
	if len(seen) != 2 || seen[0] != "qt.example.com/A" || seen[1] != "qt.example.com/AAAA" {
		t.Fatalf("分类器应收到配对的查询类型: %v", seen)
	}
	if s := l.Summarize(t0.Add(2 * time.Second)); s.Blocked != 1 || s.Queries != 2 {
		t.Fatalf("统计应按实际拦截计数: %+v", s)
	}
}

func TestRecordFilters(t *testing.T) {
	l := New()
	l.Classify = func(d, _ string) (bool, string) { return d == "ads.example.com", "AdList" }
	for _, c := range []struct{ d, src, ans string }{
		{"ads.example.com", "192.168.1.5", "NXDOMAIN"}, {"ok.example.com", "192.168.1.6", "1.2.3.4"}, {"a.org", "192.168.1.5", "5.6.7.8"},
	} {
		feed(l, t0, "query[A] "+c.d+" from "+c.src)
		feed(l, t0.Add(time.Millisecond), "reply "+c.d+" is "+c.ans)
	}
	feed(l, t0, "query[A] a.org from 192.168.1.5")
	feed(l, t0, "cached a.org is 5.6.7.8")
	cases := []struct {
		q    Query
		want int
	}{
		{Query{Result: "blocked"}, 1}, {Query{Result: "allowed"}, 2}, {Query{Result: "dnsmasq"}, 1}, {Query{Result: "error"}, 0},
		{Query{Search: "EXAMPLE"}, 2}, {Query{Search: "192.168.1.6"}, 1}, {Query{Search: "adlist"}, 1}, {Query{Search: "zzz"}, 0},
	}
	for _, c := range cases {
		if got := l.Records(c.q).Total; got != c.want {
			t.Errorf("%+v: total=%d want %d", c.q, got, c.want)
		}
	}
	p := l.Records(Query{Page: 99, PageSize: 2})
	if p.Page != 2 || len(p.Rows) != 2 || p.PageSize != 2 {
		t.Errorf("页码应收回到最后一页: %+v", p)
	}
	if p := l.Records(Query{PageSize: 100000}); p.PageSize != 1000 {
		t.Errorf("每页上限 1000: %d", p.PageSize)
	}
	if p := l.Records(Query{Page: -3}); p.Page != 1 {
		t.Errorf("页码下限 1: %d", p.Page)
	}
}

func TestRingKeepsNewest(t *testing.T) {
	l := New()
	for i := 0; i < MaxRecords+50; i++ {
		feed(l, t0, fmt.Sprintf("query[A] d%d.org from 1.1.1.1", i))
	}
	p := l.Records(Query{PageSize: 100})
	if p.Total != MaxRecords || p.Rows[0].Domain != fmt.Sprintf("d%d.org", MaxRecords+49) {
		t.Errorf("total=%d first=%s", p.Total, p.Rows[0].Domain)
	}
	// 统计不受记录条数上限影响
	if s := l.Summarize(t0); s.Queries != MaxRecords+50 {
		t.Errorf("统计的查询数应是全部: %d", s.Queries)
	}
}

func TestPendingExpires(t *testing.T) {
	l := New()
	feed(l, t0, "query[A] slow.org from 1.1.1.1")
	feed(l, t0.Add(pendingTTL+time.Second), "reply slow.org is 1.2.3.4") // 太晚,不再配给那条查询
	if r := l.Records(Query{}).Rows[0]; r.Result != ResultUnknown || r.Elapsed != nil {
		t.Errorf("超时的查询应保持 unknown: %+v", r)
	}
	l.mu.Lock()
	n := len(l.pending)
	l.mu.Unlock()
	if n != 0 {
		t.Errorf("过期的等待应被清掉: %d", n)
	}
}

func TestSummarize(t *testing.T) {
	l := New()
	l.Classify = func(d, _ string) (bool, string) { return d == "ads.org", "L" }
	at := t0 // 10:15
	for i := 0; i < 3; i++ {
		feed(l, at, "query[A] ok.org from 1.1.1.1")
		feed(l, at.Add(40*time.Millisecond), "reply ok.org is 1.1.1.1")
	}
	feed(l, at, "query[A] ads.org from 1.1.1.1")
	feed(l, at.Add(10*time.Millisecond), "reply ads.org is NXDOMAIN")
	prev := at.Add(-3 * time.Hour) // 07:15
	feed(l, prev, "query[A] old.org from 1.1.1.1")
	feed(l, prev.Add(20*time.Millisecond), "reply old.org is 1.1.1.1")
	feed(l, at.Add(-30*time.Hour), "query[A] ancient.org from 1.1.1.1") // 超出 24 小时

	s := l.Summarize(at.Add(10 * time.Minute))
	if len(s.Hourly) != 24 {
		t.Fatalf("hourly 应恒为 24 项: %d", len(s.Hourly))
	}
	if s.Queries != 5 || s.Blocked != 1 {
		t.Errorf("queries=%d blocked=%d", s.Queries, s.Blocked)
	}
	last := s.Hourly[23]
	if last.Hour != time.Date(2026, 10, 28, 10, 0, 0, 0, time.UTC).UnixMilli() || last.Queries != 4 || last.Blocked != 1 || last.Timed != 3 || last.Elapsed != 120 {
		t.Errorf("最后一个桶: %+v", last)
	}
	if s.Hourly[20].Queries != 1 || s.Hourly[0].Queries != 0 {
		t.Errorf("早先的桶: %+v / %+v", s.Hourly[20], s.Hourly[0])
	}
	if s.AverageMs == nil || *s.AverageMs != (3*40+20)/4.0 {
		t.Errorf("平均耗时(被拦截应答不计入 timed/elapsed): %v", s.AverageMs)
	}
	if len(s.TopDomains) != 1 || s.TopDomains[0] != (Domain{"ads.org", 1}) {
		t.Errorf("热门域名只统计被拦截的: %+v", s.TopDomains)
	}
	for _, d := range s.TopDomains {
		if d.Domain == "ancient.org" {
			t.Errorf("24 小时之外的域名不应出现")
		}
	}
	if e := New().Summarize(at); e.AverageMs != nil || e.Queries != 0 || len(e.Hourly) != 24 || e.TopDomains == nil {
		t.Errorf("空统计: %+v", e)
	}
}

func TestSnapshotRoundTrip(t *testing.T) {
	l := New()
	feed(l, t0, "query[A] a.org from 1.1.1.1")
	feed(l, t0.Add(time.Millisecond), "reply a.org is 1.1.1.1")
	s, ok := l.Snapshot()
	if !ok {
		t.Fatal("有变化应给出快照")
	}
	if _, ok := l.Snapshot(); ok {
		t.Error("没有新变化不应再给")
	}
	n := New()
	n.Restore(s)
	feed(n, t0, "query[A] b.org from 1.1.1.1")
	p := n.Records(Query{})
	if p.Total != 2 || p.Rows[0].ID <= p.Rows[1].ID {
		t.Errorf("恢复后 id 应接着往后: %+v", p.Rows)
	}
	if sm := n.Summarize(t0); sm.Queries != 2 {
		t.Errorf("恢复后的统计: %d", sm.Queries)
	}
	n.Restore(Snapshot{Version: 99, Records: []*Record{{Domain: "x"}}}) // 版本不认识就当没有
	if n.Records(Query{}).Total != 2 {
		t.Error("不认识的版本不应载入")
	}
}

func refSummarize(l *Log, now time.Time) Summary {
	end := hourOf(now)
	out := Summary{Hourly: make([]Hour, 0, 24), TopDomains: []Domain{}}
	counts := map[string]int{}
	for i := 23; i >= 0; i-- {
		h := end - int64(i)*hourMillis
		row := Hour{Hour: h}
		if b := l.hours[h]; b != nil {
			row.Queries, row.Blocked, row.Elapsed, row.Timed = b.Queries, b.Blocked, b.Elapsed, b.Timed
			for d, n := range b.Domains {
				counts[d] += n
			}
		}
		out.Queries += row.Queries
		out.Blocked += row.Blocked
		out.Elapsed += row.Elapsed
		out.Timed += row.Timed
		out.Hourly = append(out.Hourly, row)
	}
	if out.Timed > 0 {
		avg := out.Elapsed / float64(out.Timed)
		out.AverageMs = &avg
	}
	for d, n := range counts {
		out.TopDomains = append(out.TopDomains, Domain{d, n})
	}
	sort.Slice(out.TopDomains, func(i, j int) bool {
		a, b := out.TopDomains[i], out.TopDomains[j]
		if a.Count != b.Count {
			return a.Count > b.Count
		}
		return a.Domain < b.Domain
	})
	if len(out.TopDomains) > TopN {
		out.TopDomains = out.TopDomains[:TopN]
	}
	return out
}

func assertSummaryEqual(t *testing.T, got, want Summary) {
	t.Helper()
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("汇总与逐次全量重算不一致:\n got=%+v\nwant=%+v", got, want)
	}
}

func TestSummarizeTopFiveTieAndBlockedOnly(t *testing.T) {
	l := New()
	blocked := map[string]bool{"a.org": true, "b.org": true, "c.org": true, "d.org": true, "e.org": true, "f.org": true}
	l.Classify = func(d, _ string) (bool, string) { return blocked[d], "L" }
	at := t0
	for i := 0; i < 10; i++ {
		d := fmt.Sprintf("allowed%d.org", i)
		feed(l, at, "query[A] "+d+" from 1.1.1.1")
		feed(l, at.Add(time.Millisecond), "reply "+d+" is 1.1.1.1")
	}
	counts := []struct {
		d string
		n int
	}{{"c.org", 5}, {"e.org", 5}, {"a.org", 3}, {"b.org", 3}, {"d.org", 1}, {"f.org", 1}}
	for _, c := range counts {
		for i := 0; i < c.n; i++ {
			at = at.Add(time.Second)
			feed(l, at, "query[A] "+c.d+" from 1.1.1.1")
			feed(l, at.Add(time.Millisecond), "reply "+c.d+" is NXDOMAIN")
		}
	}
	s := l.Summarize(at.Add(time.Minute))
	want := []Domain{{"c.org", 5}, {"e.org", 5}, {"a.org", 3}, {"b.org", 3}, {"d.org", 1}}
	if !reflect.DeepEqual(s.TopDomains, want) {
		t.Fatalf("TopDomains=%+v, want=%+v", s.TopDomains, want)
	}
	for _, d := range s.TopDomains {
		if len(d.Domain) >= 7 && d.Domain[:7] == "allowed" {
			t.Errorf("allowed 域名不应进排行: %+v", d)
		}
	}
}

func TestSummarizeTopFiveBaselineCandidateOverlay(t *testing.T) {
	l := New()
	blocked := map[string]bool{"a.org": true, "b.org": true, "c.org": true, "d.org": true, "e.org": true, "z.org": true}
	l.Classify = func(d, _ string) (bool, string) { return blocked[d], "L" }
	cur := t0.Truncate(time.Hour)
	closed := cur.Add(-time.Hour)
	at := closed.Add(time.Minute)
	for _, c := range []struct {
		d string
		n int
	}{{"a.org", 6}, {"b.org", 5}, {"c.org", 4}, {"d.org", 3}, {"e.org", 2}, {"z.org", 1}} {
		for i := 0; i < c.n; i++ {
			at = at.Add(time.Second)
			feed(l, at, "query[A] "+c.d+" from 1.1.1.1")
			feed(l, at.Add(time.Millisecond), "reply "+c.d+" is NXDOMAIN")
		}
	}
	_ = l.Summarize(closed.Add(30 * time.Minute)) // 建好关闭小时基线:Top 内没有 z.org
	at = cur.Add(time.Minute)
	for i := 0; i < 10; i++ {
		at = at.Add(time.Second)
		feed(l, at, "query[A] z.org from 1.1.1.1")
		feed(l, at.Add(time.Millisecond), "reply z.org is NXDOMAIN")
	}
	s := l.Summarize(cur.Add(20 * time.Minute))
	want := []Domain{{"z.org", 11}, {"a.org", 6}, {"b.org", 5}, {"c.org", 4}, {"d.org", 3}}
	if !reflect.DeepEqual(s.TopDomains, want) {
		t.Fatalf("当前小时叠加后 TopDomains=%+v, want=%+v", s.TopDomains, want)
	}
	assertSummaryEqual(t, s, refSummarize(l, cur.Add(20*time.Minute)))
}

func TestSummarizeBaselineOverlayInvalidationAndCacheIsolation(t *testing.T) {
	l := New()
	blocked := map[string]bool{"ads-old.org": true, "ads-new.org": true, "late.org": true}
	l.Classify = func(d, _ string) (bool, string) { return blocked[d], "L" }
	cur := t0.Truncate(time.Hour)
	h1, h2 := cur.Add(-time.Hour), cur.Add(-2*time.Hour)
	at := h2.Add(5 * time.Minute)
	feed(l, at, "query[A] ads-old.org from 1.1.1.1")
	feed(l, at.Add(10*time.Millisecond), "reply ads-old.org is NXDOMAIN")
	at = h1.Add(5 * time.Minute)
	feed(l, at, "query[A] ok-old.org from 1.1.1.1")
	feed(l, at.Add(40*time.Millisecond), "reply ok-old.org is 1.1.1.1")
	at = h1.Add(6 * time.Minute)
	feed(l, at, "query[A] ads-old.org from 1.1.1.1")
	feed(l, at.Add(20*time.Millisecond), "reply ads-old.org is NXDOMAIN")
	feed(l, h1.Add(59*time.Minute+50*time.Second), "query[A] late.org from 1.1.1.1") // 应答在汇总之后、15s TTL 内迟到
	at = cur.Add(500 * time.Millisecond)
	feed(l, at, "query[A] ads-new.org from 1.1.1.1")
	feed(l, at.Add(30*time.Millisecond), "reply ads-new.org is NXDOMAIN")
	at = cur.Add(600 * time.Millisecond)
	feed(l, at, "query[A] ok-new.org from 1.1.1.1")
	feed(l, at.Add(20*time.Millisecond), "reply ok-new.org is 1.1.1.1")
	now := cur.Add(time.Second)
	got := l.Summarize(now)
	assertSummaryEqual(t, got, refSummarize(l, now))
	if !l.summaryReady || l.summaryBase.end != hourOf(now) {
		t.Fatalf("基线未建立: ready=%v", l.summaryReady)
	}
	at = now.Add(time.Second)
	feed(l, at, "query[A] ads-new.org from 1.1.1.1")
	feed(l, at.Add(time.Millisecond), "reply ads-new.org is NXDOMAIN")
	got = l.Summarize(at.Add(time.Second))
	assertSummaryEqual(t, got, refSummarize(l, at.Add(time.Second)))
	if !l.summaryReady {
		t.Fatal("当前小时变更不应让关闭小时基线失效")
	}
	feed(l, at.Add(2*time.Second), "reply late.org is NXDOMAIN")
	if l.summaryReady {
		t.Fatal("过去小时迟到应答应让基线失效")
	}
	got = l.Summarize(at.Add(3 * time.Second))
	assertSummaryEqual(t, got, refSummarize(l, at.Add(3*time.Second)))
	if got.Hourly[22].Blocked != 2 || got.Hourly[22].Timed != 1 || got.Hourly[22].Elapsed != 40 {
		t.Fatalf("上一小时桶应叠加 ads-old+late 两个 blocked 且只计 ok-old 耗时: %+v", got.Hourly[22])
	}
	got2 := l.Summarize(at.Add(4 * time.Second))
	got2.Hourly[0].Queries = 9999
	if len(got2.TopDomains) > 0 {
		got2.TopDomains[0].Count = 9999
	}
	got3 := l.Summarize(at.Add(5 * time.Second))
	assertSummaryEqual(t, got3, refSummarize(l, at.Add(5*time.Second)))
	next := cur.Add(time.Hour + 5*time.Minute)
	got = l.Summarize(next)
	assertSummaryEqual(t, got, refSummarize(l, next))
	if got.Hourly[23].Hour != hourOf(next) || got.Hourly[0].Hour != hourOf(next)-23*hourMillis {
		t.Fatalf("跨小时候应重排: first=%+v last=%+v", got.Hourly[0], got.Hourly[23])
	}
}

func TestSummarizeReadDoesNotDirtyAndResetRestoreInvalidate(t *testing.T) {
	l := New()
	feed(l, t0, "query[A] a.org from 1.1.1.1")
	feed(l, t0.Add(time.Millisecond), "reply a.org is 1.1.1.1")
	if _, ok := l.Snapshot(); !ok {
		t.Fatal("喂入后应有脏快照")
	}
	_ = l.Summarize(t0)
	if _, ok := l.Snapshot(); ok {
		t.Fatal("Summarize 读取不应置 dirty/触发落盘")
	}
	l.Reset()
	if s := l.Summarize(t0); s.Queries != 0 || s.Blocked != 0 || s.Timed != 0 || len(s.TopDomains) != 0 || len(s.Hourly) != 24 {
		t.Fatalf("Reset 后汇总应为空: %+v", s)
	}
	src := New()
	src.Classify = func(d, _ string) (bool, string) { return d == "ads.org", "L" }
	feed(src, t0, "query[A] ads.org from 1.1.1.1")
	feed(src, t0.Add(time.Second), "reply ads.org is NXDOMAIN")
	snap, _ := src.Snapshot()
	dst := New()
	dst.Classify = src.Classify
	feed(dst, t0, "query[A] other.org from 1.1.1.1")
	feed(dst, t0.Add(time.Second), "reply other.org is 1.1.1.1")
	_ = dst.Summarize(t0)
	dst.Restore(snap)
	got := dst.Summarize(t0)
	assertSummaryEqual(t, got, refSummarize(dst, t0))
	if got.Blocked != 1 || len(got.TopDomains) != 1 || got.TopDomains[0].Domain != "ads.org" {
		t.Fatalf("Restore 后应使缓存失效并反映快照: %+v", got)
	}
}

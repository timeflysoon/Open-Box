package subs

import (
	"context"
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"github.com/timeflysoon/Open-Box/backend/internal/sub"
)

func TestRefreshAutoRenameSequenceDriftMigratesReferences(t *testing.T) {
	st := testStore(t)
	ctx := context.Background()
	body := "trojan://pw@10.0.0.1:443#香港A\ntrojan://pw@10.0.0.2:443#香港B\n"
	s := New(st, func(context.Context, string, string) (*sub.Fetched, error) {
		return &sub.Fetched{Body: []byte(body)}, nil
	})
	name := "机场"
	saved, err := s.Create(ctx, Input{Name: &name, Source: &Source{URL: "http://example.test/sub"}})
	if err != nil {
		t.Fatal(err)
	}
	assertTagsAndBase := func(wantTags []string) {
		t.Helper()
		_, nodes, err := s.loadAll()
		if err != nil {
			t.Fatal(err)
		}
		ns := nodes[saved.ID]
		got := make([]string, len(ns))
		for i, n := range ns {
			got[i] = n.Tag
			if n.AutoRenameBase != "香港-{seq}" {
				t.Fatalf("节点 %s 的 autoRenameBase = %q", n.Tag, n.AutoRenameBase)
			}
		}
		if !reflect.DeepEqual(got, wantTags) {
			t.Fatalf("节点 tag = %v,期望 %v", got, wantTags)
		}
	}
	assertTagsAndBase([]string{"香港-01", "香港-02"})

	if err := st.Save("profile", map[string]any{
		"chainProxies": []any{map[string]any{"id": "c1", "name": "链", "upstream": "香港-01"}},
		"routing": map[string]any{
			"fallbackDefault": "香港-02",
			"policies":        []any{map[string]any{"name": "P", "default": "香港-01"}},
			"custom": map[string]any{
				"tabs":  []any{map[string]any{"id": "t1", "outbound": "香港-02"}},
				"rules": []any{map[string]any{"id": "r1", "outbound": "香港-02", "tabId": "t1"}},
			},
		},
		"clientRoutes": []any{map[string]any{"id": "cr", "outbound": "香港-01"}},
		"servers":      []any{map[string]any{"id": "srv", "name": "S", "protocol": "mixed", "port": float64(1080), "outbound": "香港-02"}},
	}); err != nil {
		t.Fatal(err)
	}
	if err := st.Save("groups", []any{map[string]any{"id": "g1", "name": "G", "type": "selector", "members": []any{"香港-01", "香港-02"}}}); err != nil {
		t.Fatal(err)
	}
	if err := st.Save("selections", map[string]any{"P": "香港-01", "Q": "香港-02"}); err != nil {
		t.Fatal(err)
	}
	if err := st.Save("selections-pending", map[string]any{"P": "香港-02"}); err != nil {
		t.Fatal(err)
	}

	// provider 在最前面插入一个新节点:两台旧节点自动序号整体后移一位。
	body = "trojan://pw@10.0.0.3:443#香港0\ntrojan://pw@10.0.0.1:443#香港A\ntrojan://pw@10.0.0.2:443#香港B\n"
	if _, err := s.Refresh(ctx, saved.ID, nil); err != nil {
		t.Fatal(err)
	}
	assertTagsAndBase([]string{"香港-01", "香港-02", "香港-03"})

	var prof map[string]any
	if _, err := st.Load("profile", &prof); err != nil {
		t.Fatal(err)
	}
	if prof["chainProxies"].([]any)[0].(map[string]any)["upstream"] != "香港-02" {
		t.Fatalf("chain upstream 未迁移: %v", prof["chainProxies"])
	}
	rt := prof["routing"].(map[string]any)
	if rt["fallbackDefault"] != "香港-03" || rt["policies"].([]any)[0].(map[string]any)["default"] != "香港-02" {
		t.Fatalf("routing 默认出口未迁移: %v", rt)
	}
	if rt["custom"].(map[string]any)["tabs"].([]any)[0].(map[string]any)["outbound"] != "香港-03" ||
		rt["custom"].(map[string]any)["rules"].([]any)[0].(map[string]any)["outbound"] != "香港-03" {
		t.Fatalf("custom 分流未迁移: %v", rt["custom"])
	}
	if prof["clientRoutes"].([]any)[0].(map[string]any)["outbound"] != "香港-02" ||
		prof["servers"].([]any)[0].(map[string]any)["outbound"] != "香港-03" {
		t.Fatalf("终端/共享服务器引用未迁移: %v", prof)
	}
	var groups []any
	if _, err := st.Load("groups", &groups); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(groups[0].(map[string]any)["members"], []any{"香港-02", "香港-03"}) {
		t.Fatalf("节点组成员未迁移: %v", groups)
	}
	var sel map[string]any
	if _, err := st.Load("selections", &sel); err != nil {
		t.Fatal(err)
	}
	if sel["P"] != "香港-02" || sel["Q"] != "香港-03" {
		t.Fatalf("选择快照未迁移: %v", sel)
	}
	var pend map[string]any
	if _, err := st.Load("selections-pending", &pend); err != nil {
		t.Fatal(err)
	}
	if pend["P"] != "香港-03" {
		t.Fatalf("待生效选择未迁移: %v", pend)
	}
}

func TestRefreshManualOverrideIsNotMismatchedByAutoNumbering(t *testing.T) {
	st := testStore(t)
	ctx := context.Background()
	body := "trojan://pw@10.0.0.1:443#香港A\ntrojan://pw@10.0.0.2:443#香港B\n"
	s := New(st, func(context.Context, string, string) (*sub.Fetched, error) {
		return &sub.Fetched{Body: []byte(body)}, nil
	})
	name := "机场"
	saved, err := s.Create(ctx, Input{
		Name: &name, Source: &Source{URL: "http://example.test/sub"},
		Rename: map[string]any{"overrides": map[string]any{"香港A": "我的节点"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	_, nodes, err := s.loadAll()
	if err != nil {
		t.Fatal(err)
	}
	if nodes[saved.ID][0].Tag != "我的节点" || nodes[saved.ID][0].AutoRenameBase != "" {
		t.Fatalf("手工改名节点: %+v", nodes[saved.ID][0])
	}
	if nodes[saved.ID][1].Tag != "香港-01" || nodes[saved.ID][1].AutoRenameBase != "香港-{seq}" {
		t.Fatalf("自动命名节点: %+v", nodes[saved.ID][1])
	}
	if err := st.Save("profile", map[string]any{"routing": map[string]any{
		"fallbackDefault": "我的节点",
		"policies":        []any{map[string]any{"name": "P", "default": "我的节点"}},
	}}); err != nil {
		t.Fatal(err)
	}
	if err := st.Save("selections", map[string]any{"P": "我的节点", "Q": "香港-01"}); err != nil {
		t.Fatal(err)
	}
	// provider 插入新节点并重排:旧自动节点 香港-01(server2) 变为 香港-02;
	// 手工节点仍叫「我的节点」,不能被新自动节点「香港-01」(server3) 抢走引用。
	body = "trojan://pw@10.0.0.3:443#香港C\ntrojan://pw@10.0.0.1:443#香港A\ntrojan://pw@10.0.0.2:443#香港B\n"
	if _, err := s.Refresh(ctx, saved.ID, nil); err != nil {
		t.Fatal(err)
	}
	_, nodes, err = s.loadAll()
	if err != nil {
		t.Fatal(err)
	}
	tags := []string{}
	for _, n := range nodes[saved.ID] {
		tags = append(tags, n.Tag+"|"+n.AutoRenameBase)
	}
	// 输入顺序 C(01), A(手工), B(02): 自动节点 B 成 香港-02。
	if !reflect.DeepEqual(tags, []string{"香港-01|香港-{seq}", "我的节点|", "香港-02|香港-{seq}"}) {
		t.Fatalf("刷新后节点 = %v", tags)
	}
	var sel map[string]any
	if _, err := st.Load("selections", &sel); err != nil {
		t.Fatal(err)
	}
	if sel["P"] != "我的节点" || sel["Q"] != "香港-02" {
		t.Fatalf("手工节点引用不应被新自动节点抢走: %v", sel)
	}
	var prof map[string]any
	if _, err := st.Load("profile", &prof); err != nil {
		t.Fatal(err)
	}
	if prof["routing"].(map[string]any)["fallbackDefault"] != "我的节点" ||
		prof["routing"].(map[string]any)["policies"].([]any)[0].(map[string]any)["default"] != "我的节点" {
		t.Fatalf("手工节点默认出口不应被迁移: %v", prof)
	}
}

func TestAutoRenameBaseJSONRoundTrip(t *testing.T) {
	n := sub.Node{Tag: "香港-01", OriginalTag: "HK1", AutoRenameBase: "香港-{seq}", Type: "trojan", Server: "a.test", ServerPort: 443}
	raw, err := json.Marshal(n)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), `"autoRenameBase":"香港-{seq}"`) {
		t.Fatalf("JSON 缺 autoRenameBase: %s", raw)
	}
	var back sub.Node
	if err := json.Unmarshal(raw, &back); err != nil || back.AutoRenameBase != "香港-{seq}" {
		t.Fatalf("反序列化丢了 autoRenameBase: %+v %v", back, err)
	}
	empty, _ := json.Marshal(sub.Node{Tag: "A"})
	if strings.Contains(string(empty), "autoRenameBase") {
		t.Fatalf("空值应省略: %s", empty)
	}
}

func TestUpdateAutoRenameDriftMigratesRefs(t *testing.T) {
	st := testStore(t)
	ctx := context.Background()
	body := "trojan://pw@10.0.0.1:443#香港A\ntrojan://pw@10.0.0.2:443#香港B\n"
	s := New(st, func(context.Context, string, string) (*sub.Fetched, error) {
		return &sub.Fetched{Body: []byte(body)}, nil
	})
	name := "机场"
	saved, err := s.Create(ctx, Input{Name: &name, Source: &Source{URL: "http://example.test/sub"}})
	if err != nil {
		t.Fatal(err)
	}
	if err := st.Save("selections", map[string]any{"P": "香港-01", "Q": "香港-02"}); err != nil {
		t.Fatal(err)
	}
	body = "trojan://pw@10.0.0.0:443#香港0\ntrojan://pw@10.0.0.1:443#香港A\ntrojan://pw@10.0.0.2:443#香港B\n"
	src := Source{URL: "http://example.test/sub2"}
	if _, err := s.Update(ctx, saved.ID, Input{Source: &src}); err != nil {
		t.Fatal(err)
	}
	var sel map[string]any
	if _, err := st.Load("selections", &sel); err != nil {
		t.Fatal(err)
	}
	if sel["P"] != "香港-02" || sel["Q"] != "香港-03" {
		t.Fatalf("慢更新重命名序号漂移后选择未迁移: %v", sel)
	}
}

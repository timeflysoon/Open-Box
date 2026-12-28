package groups

import (
	"encoding/json"
	"reflect"
	"testing"
)

func TestNormalizeFailoverDynamicLaneFields(t *testing.T) {
	raw := []any{map[string]any{
		"id": "f", "name": "F", "type": "failover",
		"lanes": []any{
			map[string]any{
				"id": "l1", "name": " D ", "icon": "hk", "mode": "dynamic", "manual": true,
				"keywords": []any{" US ", " "}, "keywordMode": "and",
				"excludeKeywords": []any{"bad", " "}, "excludeKeywordMode": "and",
				"subscriptionIds": []any{"sub", "sub", " "},
			},
			map[string]any{
				"id": "l2", "mode": "dynamic", "keywords": []any{"JP"}, "keywordMode": "or",
				"excludeKeywords": []any{}, "excludeKeywordMode": "or", "subscriptionId": " sub ",
			},
			map[string]any{
				"id": "l3", "mode": "static", "members": []any{"A", " A "},
				"keywords": []any{"x"}, "keywordMode": "and",
				"excludeKeywords": []any{"y"}, "excludeKeywordMode": "and", "subscriptionIds": []any{},
			},
		},
	}}
	for _, g := range NormalizeGroups(raw) {
		if g.ID != "f" {
			continue
		}
		got, err := json.Marshal(g.Lanes)
		if err != nil {
			t.Fatal(err)
		}
		want := `[` +
			`{"id":"l1","name":"D","icon":"hk","members":[],"manual":true,"mode":"dynamic","keywordMode":"and","keywords":["US"],"excludeKeywordMode":"and","excludeKeywords":["bad"],"subscriptionIds":["sub"]},` +
			`{"id":"l2","name":"","icon":"","members":[],"mode":"dynamic","keywords":["JP"],"subscriptionId":"sub"},` +
			`{"id":"l3","name":"","icon":"","members":["A"],"keywordMode":"and","keywords":["x"],"excludeKeywordMode":"and","excludeKeywords":["y"]}` +
			`]`
		if string(got) != want {
			t.Errorf("lanes\n有 %s\n要 %s", got, want)
		}
		return
	}
	t.Fatal("没有归一出故障转移组 f")
}

func TestEmitFailoverDynamicLanes(t *testing.T) {
	nodes := []any{
		map[string]any{"tag": "US1", "subscriptionId": "sub1"},
		map[string]any{"tag": "US2", "subscriptionId": "sub2"},
		map[string]any{"tag": "JP1", "subscriptionId": "sub1"},
		map[string]any{"tag": "US-C", "chain": true, "detour": "US1"},
		map[string]any{"tag": "US-R", "chain": true, "detour": "F"},
	}
	groupsRaw := []any{map[string]any{
		"id": "f", "name": "F", "type": "failover",
		"lanes": []any{
			// 动态:限定订阅 + 手动选择;链式节点不在订阅范围里
			map[string]any{
				"id": "l1", "name": "D1", "mode": "dynamic", "manual": true,
				"subscriptionIds": []any{"sub1"},
			},
			// 动态:关键词 US、不限范围;收录不绕回 F 的链式节点 US-C,排除绕回 F 的 US-R
			map[string]any{"id": "l2", "name": "D2", "mode": "dynamic", "keywords": []any{"US"}},
			// 静态:关键词不影响静态成员;失效成员保留在 members、不进 valid
			map[string]any{"id": "l3", "name": "S", "members": []any{"US1", "gone"}, "keywords": []any{"NOPE"}},
		},
	}}
	res, err := EmitUserGroups(groupsRaw, nodes, map[string]any{})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Failover) != 1 {
		t.Fatalf("failover 计划 %d 个,要 1", len(res.Failover))
	}
	fo := res.Failover[0]
	if fo.Tag != "F" || len(fo.Lanes) != 3 {
		t.Fatalf("计划不对: %+v", fo)
	}
	lanes := fo.Lanes
	if lanes[0].Mode != "selector" || !reflect.DeepEqual(lanes[0].Members, []string{"US1", "JP1"}) ||
		!reflect.DeepEqual(lanes[0].Valid, []string{"US1", "JP1"}) || lanes[0].SubTag == nil || *lanes[0].SubTag != "__fo:f:l1" {
		t.Errorf("动态手动页签不对: %+v", lanes[0])
	}
	if lanes[1].Mode != "urltest" || !reflect.DeepEqual(lanes[1].Members, []string{"US1", "US2", "US-C"}) ||
		!reflect.DeepEqual(lanes[1].Valid, []string{"US1", "US2", "US-C"}) || lanes[1].SubTag == nil || *lanes[1].SubTag != "__fo:f:l2" {
		t.Errorf("动态自动页签不对: %+v", lanes[1])
	}
	if lanes[2].Mode != "single" || !reflect.DeepEqual(lanes[2].Members, []string{"US1", "gone"}) ||
		!reflect.DeepEqual(lanes[2].Valid, []string{"US1"}) || lanes[2].Ref == nil || *lanes[2].Ref != "US1" || lanes[2].SubTag != nil {
		t.Errorf("静态页签不对: %+v", lanes[2])
	}

	byTag := map[string]Outbound{}
	for _, o := range res.Outbounds {
		byTag[o.Tag] = o
	}
	if o := byTag["__fo:f:l1"]; o.Type != "selector" || !reflect.DeepEqual(o.Outbounds, []string{"US1", "JP1"}) || o.Default != "US1" {
		t.Errorf("动态手动子组不对: %+v", o)
	}
	if o := byTag["__fo:f:l2"]; o.Type != "urltest" || !reflect.DeepEqual(o.Outbounds, []string{"US1", "US2", "US-C"}) || o.Tolerance == nil || *o.Tolerance != 100 {
		t.Errorf("动态自动子组不对: %+v", o)
	}
	if o := byTag["F"]; o.Type != "selector" || !reflect.DeepEqual(o.Outbounds, []string{"__fo:f:l1", "__fo:f:l2", "US1", "拒绝"}) || o.Default != "__fo:f:l1" {
		t.Errorf("故障转移选择器不对: %+v", o)
	}
}

func TestEmitFailoverDynamicLaneLegacyScopeAndEmpty(t *testing.T) {
	nodes := []any{
		map[string]any{"tag": "US1", "subscriptionId": "sub1"},
		map[string]any{"tag": "US2", "subscriptionId": "sub2"},
	}
	groupsRaw := []any{map[string]any{
		"id": "f", "name": "F", "type": "failover",
		"lanes": []any{
			// 旧单订阅字段 subscriptionId 也能当范围用
			map[string]any{"id": "l1", "mode": "dynamic", "subscriptionId": "sub1"},
			// 匹配不到节点的动态页签:empty,不占 ref;members 是 [] 而不是 null
			map[string]any{"id": "l2", "mode": "dynamic", "keywords": []any{"NOPE"}},
		},
	}}
	res, err := EmitUserGroups(groupsRaw, nodes, map[string]any{})
	if err != nil {
		t.Fatal(err)
	}
	lanes := res.Failover[0].Lanes
	if lanes[0].Mode != "single" || !reflect.DeepEqual(lanes[0].Members, []string{"US1"}) {
		t.Errorf("旧订阅范围动态页签不对: %+v", lanes[0])
	}
	if lanes[1].Mode != "empty" || lanes[1].Members == nil || len(lanes[1].Members) != 0 || lanes[1].Ref != nil {
		t.Errorf("空动态页签不对: %+v", lanes[1])
	}
	byTag := map[string]Outbound{}
	for _, o := range res.Outbounds {
		byTag[o.Tag] = o
	}
	if o := byTag["F"]; !reflect.DeepEqual(o.Outbounds, []string{"US1", "拒绝"}) || o.Default != "US1" {
		t.Errorf("故障转移选择器不对: %+v", o)
	}
}

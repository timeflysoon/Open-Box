package main

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"github.com/timeflysoon/Open-Box/backend/internal/dnsplan"
	"github.com/timeflysoon/Open-Box/backend/internal/system"
)

func mustJSON(t *testing.T, v any) string {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// withDocFiles 把几份规则集 JSON 落到临时目录,返回按 tag 找路径的函数和 tag→路径 表。
func withDocFiles(t *testing.T, docs map[string]any) (func(string) (string, error), map[string]string) {
	t.Helper()
	dir := t.TempDir()
	files := map[string]string{}
	for tag, doc := range docs {
		p := filepath.Join(dir, tag+".json")
		if err := os.WriteFile(p, []byte(mustJSON(t, doc)), 0o644); err != nil {
			t.Fatal(err)
		}
		files[tag] = p
	}
	return func(tag string) (string, error) {
		p, ok := files[tag]
		if !ok {
			return "", os.ErrNotExist
		}
		return p, nil
	}, files
}

func TestExpandMemoReusesUnchangedPlan(t *testing.T) {
	docs := map[string]any{
		"geosite-youtube": map[string]any{"rules": []any{map[string]any{"domain_suffix": []any{"youtube.com", "googlevideo.com"}}}},
	}
	ruleSetPath, files := withDocFiles(t, docs)
	decompiles := 0
	inner := &dnsplan.Expander{
		SingBox:     "unused",
		DataDir:     t.TempDir(),
		RuleSetPath: ruleSetPath,
		Decompile: func(_ context.Context, srs, out string) error {
			decompiles++
			b, err := os.ReadFile(srs)
			if err != nil {
				return err
			}
			return os.WriteFile(out, b, 0o644)
		},
	}
	memo := &expandMemo{inner: inner}
	plan := system.TakeoverPlan{
		Mode:    "domains",
		Domains: []string{"api.example.com"},
		Expand:  []system.ExpandItem{{Tag: "geosite-youtube", Owner: "站点集「Youtube」"}},
	}
	first := memo.Expand(context.Background(), plan)
	if decompiles != 1 || first.Mode != "domains" || len(first.Domains) != 3 {
		t.Fatalf("第一次应真展开: decompiles=%d plan=%+v", decompiles, first)
	}
	// 同一份计划再问一次(部署里的 AfterKernelStart):结果一样,不再起 decompile。
	second := memo.Expand(context.Background(), plan)
	if decompiles != 1 {
		t.Fatalf("同一份计划不应重复 decompile,实际 %d", decompiles)
	}
	if !reflect.DeepEqual(first, second) {
		t.Fatalf("复用结果应与第一次一致:\nfirst=%+v\nsecond=%+v", first, second)
	}
	// 计划变了(换了规则集、多了个文件)→ 重算。
	p2 := filepath.Join(filepath.Dir(files["geosite-youtube"]), "geosite-x.json")
	if err := os.WriteFile(p2, []byte(mustJSON(t, map[string]any{
		"rules": []any{map[string]any{"domain_suffix": []any{"x.example"}}},
	})), 0o644); err != nil {
		t.Fatal(err)
	}
	oldPath := inner.RuleSetPath
	inner.RuleSetPath = func(tag string) (string, error) {
		if tag == "geosite-x" {
			return p2, nil
		}
		return oldPath(tag)
	}
	plan2 := system.TakeoverPlan{Mode: "domains", Domains: []string{}, Expand: []system.ExpandItem{{Tag: "geosite-x", Owner: "站点集「X」"}}}
	third := memo.Expand(context.Background(), plan2)
	if decompiles != 2 || third.Mode != "domains" || len(third.Domains) != 1 {
		t.Fatalf("计划变了应重算: decompiles=%d plan=%+v", decompiles, third)
	}
	// 规则集文件内容变了(size/mtime 变了)→ 同一份计划也要重算。
	time.Sleep(10 * time.Millisecond)
	if err := os.WriteFile(files["geosite-youtube"], []byte(mustJSON(t, map[string]any{
		"rules": []any{map[string]any{"domain_suffix": []any{"youtube.com", "googlevideo.com", "ytimg.com"}}},
	})), 0o644); err != nil {
		t.Fatal(err)
	}
	inner.RuleSetPath = oldPath
	fourth := memo.Expand(context.Background(), plan)
	if decompiles != 3 || len(fourth.Domains) != 4 {
		t.Fatalf("规则集文件变了应重算: decompiles=%d plan=%+v", decompiles, fourth)
	}
}

func TestExpandMemoDoesNotCacheDowngrade(t *testing.T) {
	// 规则集文件缺失 → 降级 all;不能把它记住:文件补上之后要能重新展开。
	ruleSetPath, _ := withDocFiles(t, map[string]any{})
	decompiles := 0
	inner := &dnsplan.Expander{
		SingBox:     "unused",
		DataDir:     t.TempDir(),
		RuleSetPath: ruleSetPath,
		Decompile:   func(context.Context, string, string) error { decompiles++; return nil },
	}
	memo := &expandMemo{inner: inner}
	plan := system.TakeoverPlan{Mode: "domains", Domains: []string{}, Expand: []system.ExpandItem{{Tag: "geosite-missing", Owner: "站点集「缺」"}}}
	r := memo.Expand(context.Background(), plan)
	if r.Mode != "all" {
		t.Fatalf("缺文件应降级: %+v", r)
	}
	if memo.key != "" {
		t.Fatalf("降级结果不应进缓存")
	}
	// 没有要展开的(纯 all):原样返回,不碰 decompile。
	r2 := memo.Expand(context.Background(), system.TakeoverPlan{Mode: "all", Domains: []string{}, Reason: "x"})
	if r2.Mode != "all" || r2.Reason != "x" || decompiles != 0 {
		t.Fatalf("all 计划应原样返回: %+v decompiles=%d", r2, decompiles)
	}
}

package contentfilter

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	cf "github.com/timeflysoon/Open-Box/backend/internal/contentfilter"
	"github.com/timeflysoon/Open-Box/backend/internal/rulelist"
	"github.com/timeflysoon/Open-Box/backend/internal/store"
)

func newMux(t *testing.T) *http.ServeMux {
	t.Helper()
	st, err := store.Open(filepath.Join(t.TempDir(), "d"))
	if err != nil {
		t.Fatal(err)
	}
	// 测试结束关掉共享连接:Windows 上不关会让 t.TempDir 清理撞上文件占用
	t.Cleanup(func() { _ = st.Close() })
	svc := &cf.Service{
		Store: st, Dir: filepath.Join(t.TempDir(), "cf"),
		Fetch: func(_ context.Context, u string) ([]byte, error) {
			switch u {
			case "https://x/r":
				return []byte("#!arguments=h:a.com\n[MITM]\nhostname = a.com\n[URL Rewrite]\n^https://{{{h}}}/ reject\n"), nil
			case "https://x/bad":
				return nil, &rulelist.InputError{Msg: "坏链接"}
			}
			return nil, &rulelist.FetchError{Msg: "无法连接"}
		},
		// 单测不依赖随包默认集(全新安装会自动铺那三份),这里当成「默认集为空」测接口本身。
		Defaults: func() ([]cf.Default, error) { return nil, nil },
	}
	mux := http.NewServeMux()
	Register(mux, Deps{Service: svc})
	return mux
}

func call(t *testing.T, mux *http.ServeMux, method, path, body string) (int, map[string]any) {
	t.Helper()
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	var m map[string]any
	if rec.Body.Len() > 0 {
		// 路由层 404 是纯文本(上游 v0.1.509 同样如此),不是 JSON,不算失败
		if err := json.Unmarshal(rec.Body.Bytes(), &m); err != nil && !strings.HasPrefix(rec.Body.String(), "404 page not found") {
			t.Fatalf("%s %s 响应不是 JSON: %q", method, path, rec.Body.String())
		}
	}
	return rec.Code, m
}

func TestFullFlow(t *testing.T) {
	mux := newMux(t)
	code, m := call(t, mux, "GET", "/api/openbox/content-filter", "")
	if code != 200 || len(m["sets"].([]any)) != 0 || m["sha256"] == "" {
		t.Fatalf("空列表: %d %v", code, m)
	}

	code, m = call(t, mux, "POST", "/api/openbox/content-filter/preview", `{"dialect":"surge","sourceUrl":"https://x/r","arguments":{"h":"a.com"}}`)
	if code != 200 || !strings.Contains(fmt.Sprint(m["text"]), "a.com") {
		t.Fatalf("预览: %d %v", code, m)
	}

	code, m = call(t, mux, "POST", "/api/openbox/content-filter", `{"name":"甲","dialect":"surge","sourceUrl":"https://x/r","arguments":{"h":"a.com"}}`)
	sets := m["sets"].([]any)
	if code != 200 || len(sets) != 1 {
		t.Fatalf("保存: %d %v", code, m)
	}
	s := sets[0].(map[string]any)
	id := s["id"].(string)
	if s["enabled"] != true || s["ruleCount"] != float64(1) || s["scriptCount"] != float64(0) || s["arguments"].(map[string]any)["values"].(map[string]any)["h"] != "a.com" {
		t.Fatalf("记录: %v", s)
	}
	// 对齐 v0.1.509:skipped 是 0 也照样带出来(官方面板的返回就是这个形状)
	if s["skipped"] != float64(0) {
		t.Fatalf("skipped 应为 0: %v", s["skipped"])
	}
	for _, k := range []string{"sourceUrl", "hostnames", "arguments"} {
		if _, has := s[k]; !has {
			t.Fatalf("字段 %q 应始终存在: %v", k, s)
		}
	}

	code, m = call(t, mux, "GET", "/api/openbox/content-filter/"+id+"/source", "")
	if code != 200 || !strings.Contains(fmt.Sprint(m["text"]), "{{{h}}}") && !strings.Contains(fmt.Sprint(m["text"]), "a.com") {
		t.Fatalf("source: %d %v", code, m)
	}

	_, before := call(t, mux, "GET", "/api/openbox/content-filter", "")
	code, m = call(t, mux, "PATCH", "/api/openbox/content-filter/"+id, `{"enabled":false}`)
	if code != 200 || m["sets"].([]any)[0].(map[string]any)["enabled"] != false || m["sha256"] == before["sha256"] {
		t.Fatalf("停用: %d %v", code, m)
	}

	// 恢复默认:这个测试的默认集是空的(见 newMux),按 DESIGN 第 8 节 = 清空列表。
	// 「随包默认三份与官方 v0.1.509 一致」在 internal/contentfilter/official509_test.go 里验。
	code, m = call(t, mux, "POST", "/api/openbox/content-filter/restore-defaults", "")
	if code != 200 || len(m["sets"].([]any)) != 0 {
		t.Fatalf("默认集为空时恢复默认应清空列表: %d %v", code, m)
	}
	if code, _ = call(t, mux, "DELETE", "/api/openbox/content-filter/"+id, ""); code != 200 {
		t.Fatalf("已清空,再删应幂等 200: %d", code)
	}
}

func TestErrorStatuses(t *testing.T) {
	mux := newMux(t)
	cases := []struct {
		name, method, path, body string
		want                     int
	}{
		{"没名字", "POST", "/api/openbox/content-filter", `{"dialect":"surge","text":"DOMAIN,a"}`, 400},
		{"格式不认识", "POST", "/api/openbox/content-filter", `{"name":"a","dialect":"clash","text":"DOMAIN,a"}`, 400},
		{"链接格式错(来自抓取层)", "POST", "/api/openbox/content-filter/preview", `{"dialect":"surge","sourceUrl":"https://x/bad"}`, 400},
		{"抓取失败", "POST", "/api/openbox/content-filter/preview", `{"dialect":"surge","sourceUrl":"https://down/x"}`, 400},
		{"JSON 坏了", "POST", "/api/openbox/content-filter", `{`, 400},
		{"更新不存在的", "POST", "/api/openbox/content-filter", `{"id":"nope","name":"a","dialect":"surge","text":"DOMAIN,a"}`, 400},
		{"缺 enabled(不存在 id)", "PATCH", "/api/openbox/content-filter/x", `{}`, 404},
		{"启停不存在的", "PATCH", "/api/openbox/content-filter/x", `{"enabled":true}`, 404},
		{"取不存在的文本", "GET", "/api/openbox/content-filter/x/source", "", 404},
		{"方法不对", "PUT", "/api/openbox/content-filter", "", 404},
		{"preview 不收 GET", "GET", "/api/openbox/content-filter/preview", "", 404},
	}
	for _, c := range cases {
		code, m := call(t, mux, c.method, c.path, c.body)
		if code != c.want {
			t.Errorf("%s: 得到 %d %v,期望 %d", c.name, code, m, c.want)
		}
		if c.want >= 400 && c.want != 404 && m["error"] == nil {
			t.Errorf("%s: 错误响应要带 error 字段: %v", c.name, m)
		}
	}
}

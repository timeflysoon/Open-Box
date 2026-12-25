package clientapp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/timeflysoon/Open-Box/backend/internal/clientapp"
)

type fakeShare struct {
	gotLinks              map[string]string
	gotIDs                []string
	gotSID, gotGen, gotIP string
	out                   map[string]clientapp.ShareSeal
	res                   clientapp.ShareResult
	rotated               clientapp.ShareRotated
	gotRotate             []string
	err                   error
}

func (f *fakeShare) ShareCodes(_ context.Context, links map[string]string) (map[string]clientapp.ShareSeal, error) {
	f.gotLinks = links
	return f.out, f.err
}

func (f *fakeShare) ShareCodesByServerIDs(_ context.Context, ids []string) (map[string]clientapp.ShareSeal, error) {
	f.gotIDs = ids
	return f.out, f.err
}

func (f *fakeShare) Share(_ context.Context, sid, gen, ip string) (clientapp.ShareResult, error) {
	f.gotSID, f.gotGen, f.gotIP = sid, gen, ip
	return f.res, f.err
}

func (f *fakeShare) SharePairGet(context.Context, string, string) (string, error) {
	return "", f.err
}
func (f *fakeShare) SharePairPost(context.Context, string, string, string, string) (string, error) {
	return "", f.err
}
func (f *fakeShare) RotateShare(_ context.Context, sid string) (clientapp.ShareRotated, error) {
	f.gotRotate = append(f.gotRotate, sid)
	return f.rotated, f.err
}

func TestShareCodesOK(t *testing.T) {
	f := &fakeShare{out: map[string]clientapp.ShareSeal{"a": {PairCode: "AB2D", Gen: "0000000000000001", Sealed: `{"v":1}`}}}
	rec := callPath(t, Deps{Share: f}, http.MethodPost, "/api/openbox/client-app/share-codes", `{"links":{"a":"ss://x","b":""}}`)
	if rec.Code != 200 || rec.Header().Get("Cache-Control") != "" {
		t.Fatalf("%d %v %s", rec.Code, rec.Header(), rec.Body)
	}
	if f.gotLinks["a"] != "ss://x" || len(f.gotLinks) != 2 {
		t.Fatalf("链接原样交给服务层: %+v", f.gotLinks)
	}
	var got map[string]map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if got["a"]["pairCode"] != "AB2D" || got["a"]["gen"] != "0000000000000001" || got["a"]["sealed"] != `{"v":1}` || len(got) != 1 {
		t.Fatalf("形状应与前端 OpenboxShareCodeSeal 一致: %s", rec.Body)
	}
	// 一台都没出码时是 {} 而不是 null
	rec = callPath(t, Deps{Share: &fakeShare{out: map[string]clientapp.ShareSeal{}}}, http.MethodPost, "/api/openbox/client-app/share-codes", `{"links":{}}`)
	if rec.Code != 200 || strings.TrimSpace(rec.Body.String()) != "{}" {
		t.Fatalf("空结果: %d %s", rec.Code, rec.Body)
	}
}

func TestShareCodesErrors(t *testing.T) {
	post := func(d Deps, body string) *httptest.ResponseRecorder {
		return callPath(t, d, http.MethodPost, "/api/openbox/client-app/share-codes", body)
	}
	f := &fakeShare{}
	for name, body := range map[string]string{
		"不是 JSON":      `nope`,
		"没有 links":     `{}`,
		"links 是 null": `{"links":null}`,
		"links 不是对象":   `{"links":[1]}`,
		"值不是字符串":       `{"links":{"a":5}}`,
	} {
		rec := post(Deps{Share: f}, body)
		// 上游 v0.1.509 对这些一律回 400 {"error":"links required"},不区分原因
		if rec.Code != 400 || strings.TrimSpace(rec.Body.String()) != `{"error":"links required"}` {
			t.Errorf("%s: %d %s", name, rec.Code, rec.Body)
		}
	}
	if f.gotLinks != nil {
		t.Error("请求体不合格不该碰服务层")
	}
	// 请求体超过 64 KiB 也是 400 links required(实测 .5:65563 字节 400、60027 字节 200),不是 413
	big := `{"links":{"a":"ss://` + strings.Repeat("x", 65536) + `"}}`
	if rec := post(Deps{Share: f}, big); rec.Code != 400 || !strings.Contains(rec.Body.String(), "links required") {
		t.Errorf("超大请求体: %d %s", rec.Code, rec.Body)
	}
	if f.gotLinks != nil {
		t.Error("超大请求体不该碰服务层")
	}
	if rec := post(Deps{Share: &fakeShare{err: &clientapp.InputError{Msg: "一次最多 64 台服务器"}}}, `{"links":{}}`); rec.Code != 400 || !strings.Contains(rec.Body.String(), "最多 64") {
		t.Errorf("输入错误: %d %s", rec.Code, rec.Body)
	}
	if rec := post(Deps{Share: &fakeShare{err: errors.New("磁盘满了")}}, `{"links":{}}`); rec.Code != 500 {
		t.Errorf("内部错误: %d %s", rec.Code, rec.Body)
	}
	if rec := post(Deps{}, `{"links":{}}`); rec.Code != 503 {
		t.Errorf("没接服务: %d", rec.Code)
	}
	if rec := callPath(t, Deps{Share: f}, http.MethodGet, "/api/openbox/client-app/share-codes", ""); rec.Code != 404 {
		t.Errorf("GET: %d", rec.Code)
	}
}

func TestShareRotateOK(t *testing.T) {
	f := &fakeShare{rotated: clientapp.ShareRotated{PairCode: "AB2D", Gen: "0000000000000002",
		Server: map[string]any{"id": "a", "name": "A", "protocol": "hysteria2", "port": 7001, "password": "new"}, Applied: "restarted"}}
	rec := callPath(t, Deps{Share: f}, http.MethodPost, "/api/openbox/client-app/share-codes/a/rotate", "")
	if rec.Code != 200 || rec.Header().Get("Cache-Control") != "" {
		t.Fatalf("%d %v %s", rec.Code, rec.Header(), rec.Body)
	}
	if len(f.gotRotate) != 1 || f.gotRotate[0] != "a" {
		t.Fatalf("路径里的 id 交给服务层: %v", f.gotRotate)
	}
	var got map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	// 形状与前端 OpenboxShareCodeRotated 一致:pairCode / gen / server / applied;没有 message 时不出现这个键
	if got["pairCode"] != "AB2D" || got["gen"] != "0000000000000002" || got["applied"] != "restarted" || got["server"].(map[string]any)["password"] != "new" {
		t.Fatalf("形状: %s", rec.Body)
	}
	if _, has := got["message"]; has {
		t.Fatalf("没有 message 时不该出现: %s", rec.Body)
	}
	// 部署失败不是 HTTP 错误:200,applied=failed,message 写原因
	f2 := &fakeShare{rotated: clientapp.ShareRotated{PairCode: "AB2D", Gen: "0000000000000002", Server: map[string]any{"id": "a"}, Applied: "failed", Message: "sing-box check 没通过"}}
	rec = callPath(t, Deps{Share: f2}, http.MethodPost, "/api/openbox/client-app/share-codes/a/rotate", "")
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), `"applied":"failed"`) || !strings.Contains(rec.Body.String(), "sing-box check") {
		t.Fatalf("部署失败也是 200: %d %s", rec.Code, rec.Body)
	}
	// id 在路径里是转义的:%2D 解码后交给服务层
	f3 := &fakeShare{}
	callPath(t, Deps{Share: f3}, http.MethodPost, "/api/openbox/client-app/share-codes/srv%2D1/rotate", "")
	if len(f3.gotRotate) != 1 || f3.gotRotate[0] != "srv-1" {
		t.Fatalf("id 应已解码: %v", f3.gotRotate)
	}
}

func TestShareRotateErrors(t *testing.T) {
	path := "/api/openbox/client-app/share-codes/a/rotate"
	var ie error = &clientapp.InputError{Msg: "第 2 台服务器: 端口必须是 1–65535 的整数"}
	for _, c := range []struct {
		name string
		err  error
		code int
		want string
	}{
		{"服务器不存在", clientapp.ErrServerNotFound, 404, "not found"},
		{"包了一层的不存在", fmt.Errorf("x: %w", clientapp.ErrServerNotFound), 404, "not found"},
		{"没接档案修改", clientapp.ErrUnavailable, 503, "不可用"},
		{"别的服务器不合格", ie, 400, "第 2 台服务器"},
		{"内部错误", errors.New("磁盘满了"), 500, "更换配对码失败"},
	} {
		rec := callPath(t, Deps{Share: &fakeShare{err: c.err}}, http.MethodPost, path, "")
		if rec.Code != c.code || !strings.Contains(rec.Body.String(), c.want) || !strings.Contains(rec.Body.String(), `"error"`) {
			t.Errorf("%s: %d %s", c.name, rec.Code, rec.Body)
		}
		if rec.Header().Get("Cache-Control") != "" {
			t.Errorf("%s: 错误响应也要 no-store", c.name)
		}
	}
	if rec := callPath(t, Deps{}, http.MethodPost, path, ""); rec.Code != 503 {
		t.Errorf("没接服务: %d", rec.Code)
	}
	f := &fakeShare{}
	if rec := callPath(t, Deps{Share: f}, http.MethodGet, path, ""); rec.Code != 404 || len(f.gotRotate) != 0 {
		t.Errorf("GET: %d", rec.Code)
	}
	// 别的子路径回 JSON 404,不落到前端页面,也不碰服务层
	for _, p := range []string{
		"/api/openbox/client-app/share-codes/a",
		"/api/openbox/client-app/share-codes/a/rotate/x",
		"/api/openbox/client-app/share-codes/a/other",
		"/api/openbox/client-app/share-codes/",
	} {
		rec := callPath(t, Deps{Share: f}, http.MethodPost, p, "")
		// 路由层 404 与上游 v0.1.509 一致:纯文本 "404 page not found"
		if rec.Code != 404 || !strings.Contains(rec.Body.String(), "404 page not found") {
			t.Errorf("%s: %d %s", p, rec.Code, rec.Body)
		}
	}
	if len(f.gotRotate) != 0 {
		t.Errorf("别的路径不该走到服务层: %v", f.gotRotate)
	}
}

func shareCall(t *testing.T, f *fakeShare, path string) *httptest.ResponseRecorder {
	t.Helper()
	mux := http.NewServeMux()
	Register(mux, Deps{Share: f})
	req := httptest.NewRequest(http.MethodGet, path, nil)
	req.RemoteAddr = "192.168.5.20:51234"
	req.Header.Set("X-Forwarded-For", "6.6.6.6")
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	return rec
}

func TestShareCodesByServerIDs(t *testing.T) {
	f := &fakeShare{out: map[string]clientapp.ShareSeal{"a": {PairCode: "AB2D", Gen: "0000000000000001", Sealed: `{"v":1}`}}}
	rec := callPath(t, Deps{Share: f}, http.MethodPost, "/api/openbox/client-app/share-codes", `{"serverIds":["a","","ghost"]}`)
	if rec.Code != 200 || f.gotIDs == nil || len(f.gotIDs) != 3 || f.gotIDs[0] != "a" {
		t.Fatalf("serverIds 应原样交给服务层: %d %s %+v", rec.Code, rec.Body, f.gotIDs)
	}
	if f.gotLinks != nil {
		t.Fatal("serverIds 模式不应调用 links 版本")
	}
	if rec := callPath(t, Deps{Share: f}, http.MethodPost, "/api/openbox/client-app/share-codes", `{"serverIds":"a"}`); rec.Code != 400 || strings.TrimSpace(rec.Body.String()) != `{"error":"links required"}` {
		t.Fatalf("serverIds 类型不对: %d %s", rec.Code, rec.Body)
	}
}

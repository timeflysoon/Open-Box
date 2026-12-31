package activation

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func call(t *testing.T, d Deps, method, path, body string) *httptest.ResponseRecorder {
	t.Helper()
	mux := http.NewServeMux()
	Register(mux, d)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(method, path, strings.NewReader(body)))
	return rec
}

func TestActivationIsFixedForEveryMethod(t *testing.T) {
	d := Deps{Version: "v0.1.369-main.1", SingBoxVersion: func(context.Context) string { return "1.14.4" }}
	for _, c := range []struct{ method, body string }{
		{http.MethodGet, ""},
		{http.MethodPost, `{"code":"随便","left":"a","right":"b"}`},
		{http.MethodPut, `{"left":"自己的","right":"文字"}`},
		{http.MethodDelete, ""},
	} {
		rec := call(t, d, c.method, "/api/openbox/activation", c.body)
		if rec.Code != 200 {
			t.Fatalf("%s: %d %s", c.method, rec.Code, rec.Body)
		}
		var got map[string]any
		if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
			t.Fatal(err)
		}
		def := got["defaults"].(map[string]any)
		if got["activated"] != true || got["left"] != "" || got["right"] != "" ||
			def["left"] != "Open-Box v0.1.369-main.1" || def["right"] != "sing-box 1.14.4" {
			t.Errorf("%s 应回固定状态且不保存请求里的文字: %s", c.method, rec.Body)
		}
	}
	// 写过之后读到的仍然是固定的
	rec := call(t, d, http.MethodGet, "/api/openbox/activation", "")
	if strings.Contains(rec.Body.String(), "自己的") {
		t.Error("不该保存任何东西")
	}
}

func TestActivationDefaultsWithoutVersions(t *testing.T) {
	rec := call(t, Deps{}, http.MethodGet, "/api/openbox/activation", "")
	if !strings.Contains(rec.Body.String(), `"defaults":{"left":"Open-Box","right":"sing-box"}`) {
		t.Errorf("没有版本信息时只显示名字: %s", rec.Body)
	}
	// 本地构建的 dev 版本也不显示(没有发布 tag)
	if rec := call(t, Deps{Version: "dev"}, http.MethodGet, "/api/openbox/activation", ""); !strings.Contains(rec.Body.String(), `"left":"Open-Box"`) {
		t.Errorf("dev 版本不该带上: %s", rec.Body)
	}
	d := Deps{SingBoxVersion: func(context.Context) string { return "" }}
	if rec := call(t, d, http.MethodGet, "/api/openbox/activation", ""); !strings.Contains(rec.Body.String(), `"right":"sing-box"}`) {
		t.Errorf("读不到内核版本不该带空格或报错: %s", rec.Body)
	}
}

func TestActivationRejectsOtherMethods(t *testing.T) {
	if rec := call(t, Deps{}, http.MethodPatch, "/api/openbox/activation", ""); rec.Code != 404 {
		t.Errorf("PATCH 应 404: %d", rec.Code)
	}
}

func TestActivationShowsSelectedKernelVersion(t *testing.T) {
	kernel := "sing-box"
	var kernelErr error
	mihomo := "Mihomo Meta v1.19.34-openbox.27 linux amd64 with go1.27 Wed Dec 2"
	d := Deps{
		RouterKernel:   func() (string, error) { return kernel, kernelErr },
		SingBoxVersion: func(context.Context) string { return "1.14.4-openbox-66" },
		MihomoVersion:  func(context.Context) string { return mihomo },
	}
	mux := http.NewServeMux()
	Register(mux, d)
	right := func() string {
		t.Helper()
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/openbox/activation", nil))
		var got state
		if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
			t.Fatal(err)
		}
		return got.Defaults.Right
	}
	check := func(want string) {
		t.Helper()
		if got := right(); got != want {
			t.Errorf("right = %q,应为 %q", got, want)
		}
	}
	check("sing-box 1.14.4-openbox-66")
	kernel = "mihomo"
	check("mihomo 1.19.34-openbox-27")
	mihomo = "Mihomo Meta v1.19.0 linux arm64"
	check("mihomo 1.19.0")
	mihomo = "custom build"
	check("mihomo custom build")
	mihomo = ""
	check("mihomo")
	kernel = "sing-box"
	check("sing-box 1.14.4-openbox-66")
	kernelErr = errors.New("路由器内核选择文件无效")
	check("")
}

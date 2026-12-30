package main

import (
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	neturl "net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/timeflysoon/Open-Box/backend/internal/system"
)

// 整体装配冒烟测试:首次运行 → 设置密码 → 受保护接口 → 重启后仍保留密码。
func TestAppWiring(t *testing.T) {
	root := t.TempDir()
	web := filepath.Join(root, "web")
	_ = os.MkdirAll(web, 0o755)
	_ = os.WriteFile(filepath.Join(web, "index.html"), []byte("<html>PANEL</html>"), 0o644)
	cfg := system.Config{Paths: system.Paths{DataDir: filepath.Join(root, "data"), ConfigDir: filepath.Join(root, "conf"), WebDir: web},
		// 服务名必须填:机器上有 systemd / procd 时状态接口会真去查它,空名字会被校验拒绝(回 500);
		// 用不存在的名字,查到的就是「没在运行」,不碰机器上真实的服务
		CoreService: "openbox-test-no-such-service", PanelService: "openbox-test-no-such-panel"}
	log := slog.New(slog.NewTextHandler(io.Discard, nil))

	start := func() (*httptest.Server, *http.Client) {
		srv, _, err := newApp(cfg, log)
		if err != nil {
			t.Fatal(err)
		}
		ts := httptest.NewServer(srv.Handler())
		t.Cleanup(ts.Close)
		jar, _ := cookiejar.New(nil)
		return ts, &http.Client{Jar: jar}
	}
	get := func(c *http.Client, url string) (int, string) {
		resp, err := c.Get(url)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, string(b)
	}

	ts, c := start()
	if code, body := get(c, ts.URL+"/"); code != 200 || !strings.Contains(body, "PANEL") {
		t.Fatalf("首页: %d %s", code, body)
	}
	if code, _ := get(c, ts.URL+"/api/health"); code != 200 {
		t.Fatalf("health: %d", code)
	}
	if code, body := get(c, ts.URL+"/api/anything"); code != 403 || !strings.Contains(body, "PASSWORD_SETUP_REQUIRED") {
		t.Fatalf("未设密码访问受保护接口: %d %s", code, body)
	}
	resp, err := c.Post(ts.URL+"/api/auth/setup", "application/json", strings.NewReader(`{"password":"secret-1"}`))
	if err != nil || resp.StatusCode != 200 {
		t.Fatalf("设置密码: %v %v", err, resp)
	}
	resp.Body.Close()
	// 路由层 404 与上游 v0.1.509 一致:纯文本 "404 page not found"
	if code, body := get(c, ts.URL+"/api/anything"); code != 404 || !strings.Contains(body, "404 page not found") {
		t.Fatalf("登录后未知接口应为 404: %d %s", code, body)
	}

	// 上游 DNS 接口已装配:登录后可读,读不到文件时也是 {"servers":[...]} 而不是 404
	if code, body := get(c, ts.URL+"/api/openbox/dns/wan"); code != 200 || !strings.Contains(body, `"servers":[`) {
		t.Fatalf("dns/wan: %d %s", code, body)
	}

	if code, body := get(c, ts.URL+"/api/openbox/dns/region-detect"); code != 200 || !strings.Contains(body, `"pending":false`) || !strings.Contains(body, `"region":"cn"`) {
		t.Fatalf("dns/region-detect: %d %s", code, body)
	}

	// 服务状态已装配:带 pendingRestart(从没部署过 / 内核没在运行时恒为没有,reasons / details 是空数组而不是 null)
	if code, body := get(c, ts.URL+"/api/openbox/service/status"); code != 200 || !strings.Contains(body, `"pendingRestart":{"details":[],"pending":false,"reasons":[]}`) {
		t.Fatalf("service/status: %d %s", code, body)
	}

	// 清 DNS 缓存已装配:POST 才有;测试机上没有可清的层时是 503 + error,而不是 404 / 404
	// 组件更新:没联网也能回状态;升级(run)立即返回 200,进度靠轮询 status(提交那一步还没接上,M6-6)
	if code, body := get(c, ts.URL+"/api/openbox/update/status"); code != 200 || !strings.Contains(body, `"version":"dev"`) || !strings.Contains(body, `"stage":"idle"`) {
		t.Errorf("update/status: %d %s", code, body)
	}
	if resp, err := c.Post(ts.URL+"/api/openbox/update/run", "application/json", strings.NewReader(`{"channel":"auto"}`)); err != nil || resp.StatusCode != 200 {
		t.Errorf("update/run 应回 200: %v %v", err, resp)
	}
	if code, _ := get(c, ts.URL+"/api/openbox/dns/flush-cache"); code != 404 {
		t.Fatalf("dns/flush-cache GET: %d", code)
	}

	// 每日流量已装配:526 没有数据时也列出当月全部自然日,日均分母是截至今天的当月天数;后台采集器随 background 启动,没有内核时只是采样失败,不影响接口
	mcode, mbody := get(c, ts.URL+"/api/openbox/traffic/month")
	var monthResp struct {
		Days    []struct{ Day string } `json:"days"`
		AvgDays int                    `json:"avgDays"`
	}
	now := time.Now()
	if err := json.Unmarshal([]byte(mbody), &monthResp); mcode != 200 || err != nil || len(monthResp.Days) != time.Date(now.Year(), now.Month()+1, 0, 0, 0, 0, 0, now.Location()).Day() || monthResp.AvgDays != now.Day() {
		t.Fatalf("traffic/month: %d %s", mcode, mbody)
	}
	if code, body := get(c, ts.URL+"/api/openbox/traffic/usage"); code != 200 || !strings.Contains(body, `"days":0`) {
		t.Fatalf("traffic/usage: %d %s", code, body)
	}
	// 上游 v0.1.509 的 day 缺省取今天(462 那版才是必填)
	if code, body := get(c, ts.URL+"/api/openbox/traffic/day"); code != 200 || !strings.Contains(body, `"day":"`) {
		t.Fatalf("traffic/day 缺 day: %d %s", code, body)
	}

	// 客户端 App 信息已装配:路由器 ID 第一次读时生成,之后(含重启后)不变;POST 不被接受
	var first, second struct {
		RouterID     string `json:"routerId"`
		RouterName   string `json:"routerName"`
		ShareRegions []any  `json:"shareRegions"`
	}
	// routerName 是主机名(上游 issued() / handleClientConfigGet 都是 os.hostname),不是档案里的显示名
	wantName, nameErr := os.Hostname()
	if wantName = strings.TrimSpace(wantName); nameErr != nil || wantName == "" {
		wantName = "Open-Box"
	}
	code, body := get(c, ts.URL+"/api/openbox/client-app/info")
	if code != 200 || json.Unmarshal([]byte(body), &first) != nil || len(first.RouterID) != 32 || first.RouterName != wantName || len(first.ShareRegions) != 3 {
		t.Fatalf("client-app/info: %d %s", code, body)
	}
	if resp, err := c.Post(ts.URL+"/api/openbox/client-app/info", "application/json", strings.NewReader("{}")); err != nil || resp.StatusCode != 404 {
		t.Fatalf("client-app/info POST: %v %v", err, resp)
	}

	// 备份导出 / 导入已装配。核心随面板进程内链接(core/engine),不依赖测试机上有 openbox-core 二进制:
	// 导出回 200 且是备份 JSON;把它原样导回应成功(而不是 404 / 501)。
	code, exported := get(c, ts.URL+"/api/openbox/backup?subscriptions=1")
	if code != 200 || !strings.Contains(exported, `"format":"open-box-backup"`) {
		t.Fatalf("backup 导出: %d %.200s", code, exported)
	}
	resp, err = c.Post(ts.URL+"/api/openbox/backup/import?subscriptions=replace", "application/json",
		strings.NewReader(exported))
	if err != nil {
		t.Fatal(err)
	}
	imported, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != 200 {
		t.Fatalf("backup 导入应成功: %d %.400s", resp.StatusCode, imported)
	}

	// 重启:密码保留,旧 Cookie 仍有效
	ts2, _ := start()
	jar, _ := cookiejar.New(nil)
	u, _ := http.NewRequest("GET", ts2.URL, nil)
	jar.SetCookies(u.URL, c.Jar.Cookies(mustURL(t, ts.URL)))
	c2 := &http.Client{Jar: jar}
	var st map[string]any
	resp, _ = c2.Get(ts2.URL + "/api/auth/status")
	_ = json.NewDecoder(resp.Body).Decode(&st)
	resp.Body.Close()
	if st["passwordSet"] != true || st["authenticated"] != true {
		t.Fatalf("重启后状态不对: %v", st)
	}
	resp, err = c2.Get(ts2.URL + "/api/openbox/client-app/info")
	if err != nil {
		t.Fatal(err)
	}
	_ = json.NewDecoder(resp.Body).Decode(&second)
	resp.Body.Close()
	if second.RouterID != first.RouterID {
		t.Fatalf("重启后路由器 ID 变了: %s → %s", first.RouterID, second.RouterID)
	}
}

func mustURL(t *testing.T, s string) *neturl.URL {
	t.Helper()
	req, err := http.NewRequest("GET", s, nil)
	if err != nil {
		t.Fatal(err)
	}
	return req.URL
}

// 全新安装:后端启动时把随包的面板设置快照与默认背景图写进库,面板首屏就是上游 v0.1.509
// 那套默认(圆角 16、透明度 75、模糊 7、默认背景图)。已经设置过的安装不该被改(另有单测)。
func TestFreshInstallSeedsPanelDefaults(t *testing.T) {
	root := t.TempDir()
	web := filepath.Join(root, "web")
	_ = os.MkdirAll(web, 0o755)
	_ = os.WriteFile(filepath.Join(web, "index.html"), []byte("<html>PANEL</html>"), 0o644)
	cfg := system.Config{Paths: system.Paths{DataDir: filepath.Join(root, "data"), ConfigDir: filepath.Join(root, "conf"), WebDir: web},
		CoreService: "openbox-test-no-such-service", PanelService: "openbox-test-no-such-panel"}
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	srv, _, err := newApp(cfg, log)
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(srv.Handler())
	t.Cleanup(ts.Close)
	jar, _ := cookiejar.New(nil)
	c := &http.Client{Jar: jar}
	resp, err := c.Post(ts.URL+"/api/auth/setup", "application/json", strings.NewReader(`{"password":"secret-1"}`))
	if err != nil || resp.StatusCode != 200 {
		t.Fatalf("设置密码: %v %v", err, resp)
	}
	resp.Body.Close()

	resp, err = c.Get(ts.URL + "/api/storage")
	if err != nil {
		t.Fatal(err)
	}
	var snap struct {
		Entries map[string]string `json:"entries"`
	}
	_ = json.NewDecoder(resp.Body).Decode(&snap)
	resp.Body.Close()
	var keys []string
	for k := range snap.Entries {
		if !strings.HasPrefix(k, "config/access-") {
			keys = append(keys, k)
		}
	}
	if len(keys) != 81 {
		t.Fatalf("/api/storage 返回 %d 条默认设置(不含 access-*),应为 81 条", len(keys))
	}
	for k, want := range map[string]string{
		"config/corner-radius":             "16",
		"config/dashboard-transparent":     "75",
		"config/blur-intensity":            "7",
		"config/custom-background-enabled": "true",
		"config/custom-background-image":   "local-image-1788361724032",
	} {
		if got := snap.Entries[k]; got != want {
			t.Errorf("%s = %q,应为 %q", k, got, want)
		}
	}

	resp, err = c.Get(ts.URL + "/api/background-image")
	if err != nil {
		t.Fatal(err)
	}
	var img struct {
		Image string `json:"image"`
	}
	_ = json.NewDecoder(resp.Body).Decode(&img)
	resp.Body.Close()
	if !strings.HasPrefix(img.Image, "data:image/jpeg;base64,") {
		t.Fatalf("默认背景图没写进库: %.60q", img.Image)
	}
}

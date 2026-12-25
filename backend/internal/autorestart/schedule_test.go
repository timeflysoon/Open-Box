package autorestart

import (
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestParsePlan(t *testing.T) {
	// 没有 autoRestart 时：关闭、04:00、每天
	if p := ParsePlan(map[string]any{}); p.Enabled || p.Hour != 4 || p.Days != 1 {
		t.Errorf("默认值: %+v", p)
	}
	// JSON 数字是 float64
	p := ParsePlan(map[string]any{"autoRestart": map[string]any{
		"enabled": true, "hour": float64(23), "days": float64(30),
	}})
	if !p.Enabled || p.Hour != 23 || p.Days != 30 {
		t.Errorf("合法值: %+v", p)
	}
	// 越界/类型不对退回默认值
	p = ParsePlan(map[string]any{"autoRestart": map[string]any{
		"enabled": "yes", "hour": float64(24), "days": float64(0),
	}})
	if p.Enabled || p.Hour != 4 || p.Days != 1 {
		t.Errorf("非法值应退回默认: %+v", p)
	}
	p = ParsePlan(map[string]any{"autoRestart": map[string]any{
		"enabled": true, "hour": float64(1.5), "days": true,
	}})
	if !p.Enabled || p.Hour != 4 || p.Days != 1 {
		t.Errorf("非整数应退回默认: %+v", p)
	}
	// int 也认（测试/内部 map）
	p = ParsePlan(map[string]any{"autoRestart": map[string]any{
		"enabled": true, "hour": 0, "days": 3,
	}})
	if !p.Enabled || p.Hour != 0 || p.Days != 3 {
		t.Errorf("int 值: %+v", p)
	}
}

func TestPlanChanged(t *testing.T) {
	a := Plan{Enabled: true, Hour: 4, Days: 1}
	if a.Changed(a) {
		t.Error("相同计划不应报告变化")
	}
	for _, b := range []Plan{{false, 4, 1}, {true, 5, 1}, {true, 4, 2}} {
		if !a.Changed(b) {
			t.Errorf("%+v 与 %+v 应报告变化", a, b)
		}
	}
}

func TestStateRoundTripPreservesOtherFields(t *testing.T) {
	path := filepath.Join(t.TempDir(), "data", "schedule-state.json")
	raw := `{"subscriptions":{"sub1":{"lastRefreshAt":"2026-11-25T04:00:00+08:00","lastResult":"ok"}},"openboxUpdate":{"lastAt":"x"},"autoRestartDay":"2026-11-24","autoRestartLastAt":"2026-11-24T04:00:00+08:00","autoRestartLastTryAt":"2026-11-24T04:00:00+08:00","autoRestartResult":"ok"}`
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(raw), 0o644); err != nil {
		t.Fatal(err)
	}
	st := LoadState(path)
	if st.AutoRestartDay != "2026-11-24" || st.AutoRestartResult != "ok" {
		t.Fatalf("读取状态: %+v", st)
	}
	st.AutoRestartResult = "busy:update-running"
	if err := SaveState(path, st); err != nil {
		t.Fatal(err)
	}
	got := LoadState(path)
	if got.Subscriptions["sub1"] == nil {
		t.Errorf("subscriptions 段丢了: %+v", got)
	}
	if len(got.Extra["openboxUpdate"]) == 0 {
		t.Errorf("openbox* 字段丢了: %+v", got.Extra)
	}
	if got.AutoRestartResult != "busy:update-running" {
		t.Errorf("autoRestartResult=%q", got.AutoRestartResult)
	}
	if runtime.GOOS != "windows" {
		fi, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		if perm := fi.Mode().Perm(); perm != 0o600 {
			t.Errorf("权限 %o,要 0600", perm)
		}
	}
	// 损坏文件当作空状态，不能报错或覆盖其它字段之外的数据
	var m map[string]any
	b, _ := os.ReadFile(path)
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatalf("落盘不是合法 JSON: %v", err)
	}
	if _, ok := m["subscriptions"]; !ok {
		t.Errorf("落盘缺少 subscriptions: %s", b)
	}
	if err := os.WriteFile(path, []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	if st := LoadState(path); st.AutoRestartDay != "" || st.AutoRestartResult != "" {
		t.Errorf("坏文件应为空状态: %+v", st)
	}
}

func TestClearAutoRestartOnlyClearsFourFields(t *testing.T) {
	st := State{
		Subscriptions:  map[string]any{"s": "keep"},
		AutoRestartDay: "2026-11-25", AutoRestartLastAt: "a", AutoRestartLastTryAt: "b", AutoRestartResult: "c",
		Extra: map[string]json.RawMessage{"openboxUpdate": json.RawMessage(`{"x":1}`)},
	}
	if !ClearAutoRestart(&st) {
		t.Fatal("应报告有改动")
	}
	if st.AutoRestartDay != "" || st.AutoRestartLastAt != "" || st.AutoRestartLastTryAt != "" || st.AutoRestartResult != "" {
		t.Errorf("没清干净: %+v", st)
	}
	if st.Subscriptions["s"] != "keep" || len(st.Extra["openboxUpdate"]) == 0 {
		t.Errorf("其它字段不该动: %+v", st)
	}
	if ClearAutoRestart(&st) {
		t.Error("已经为空时不应报告有改动")
	}
}

func TestLocalCalendarDaysSinceDST(t *testing.T) {
	ny, err := time.LoadLocation("America/New_York")
	if err != nil {
		t.Skip("没有 tzdata:", err)
	}
	// 2026-03-08 纽约夏令时开始（当地时间只有 23 小时）
	from := time.Date(2026, 3, 7, 4, 0, 0, 0, ny)
	to := time.Date(2026, 3, 8, 4, 0, 0, 0, ny)
	if got := localCalendarDaysSince(from, to, ny); got != 1 {
		t.Errorf("跨 DST 应差 1 个日历日，得到 %d", got)
	}
	// 2026-11-01 夏令时结束（25 小时）
	from = time.Date(2026, 10, 31, 4, 0, 0, 0, ny)
	to = time.Date(2026, 11, 1, 4, 0, 0, 0, ny)
	if got := localCalendarDaysSince(from, to, ny); got != 1 {
		t.Errorf("跨 DST 结束应差 1 个日历日，得到 %d", got)
	}
}

func TestPanelRestartScriptSelection(t *testing.T) {
	for _, platform := range []string{"openwrt", "container", "systemd", "unknown"} {
		script, svc, err := PanelRestartScript(platform, "  /etc/init.d/openbox-panel  ")
		if err != nil {
			t.Fatalf("%s: %v", platform, err)
		}
		if svc != "/etc/init.d/openbox-panel" {
			t.Errorf("%s: service 没 trim: %q", platform, svc)
		}
		if script == "" {
			t.Errorf("%s: 空脚本", platform)
		}
	}
	if _, _, err := PanelRestartScript("openwrt", ""); err == nil {
		t.Error("空 service 应报错")
	}
	systemd, _, _ := PanelRestartScript("systemd", "x")
	if !strings.Contains(systemd, "systemctl --no-block restart openbox-panel.service") {
		t.Errorf("systemd 脚本: %s", systemd)
	}
	container, _, _ := PanelRestartScript("container", "x")
	if strings.Contains(container, "systemctl") || !strings.Contains(container, "trap '' HUP INT TERM") {
		t.Errorf("container 脚本: %s", container)
	}
}

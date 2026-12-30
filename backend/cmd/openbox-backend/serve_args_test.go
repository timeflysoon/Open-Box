package main

import (
	"strings"
	"testing"
)

// serveArgs 把上游 /etc/init.d/openbox-panel 的启动契约(PORT / HOST / OPENBOX_ROOT)
// 翻成本程序自己的参数。这里钉住换算规则,尤其是 HOST=:: 的双栈写法 ——
// 早先的判断把 "::" 当成「已是完整地址」,直接拿 PORT 当监听地址,启动时报
// `missing port in address`。
func TestServeArgs(t *testing.T) {
	env := func(m map[string]string) func(string) string {
		return func(k string) string { return m[k] }
	}
	listenOf := func(args []string) string {
		for i := 0; i < len(args)-1; i++ {
			if args[i] == "-listen" {
				return args[i+1]
			}
		}
		return ""
	}

	cases := []struct {
		name string
		env  map[string]string
		want string
	}{
		{"HOST=:: 是双栈,用空 host", map[string]string{"PORT": "2026", "HOST": "::", "OPENBOX_ROOT": "/opt/open-box"}, ":2026"},
		{"HOST=0.0.0.0 原样用", map[string]string{"PORT": "3036", "HOST": "0.0.0.0"}, "0.0.0.0:3036"},
		{"PORT 本身是完整地址", map[string]string{"PORT": "0.0.0.0:8080"}, "0.0.0.0:8080"},
		{"只给 PORT", map[string]string{"PORT": "9000"}, ":9000"},
		{"HOST 是带方括号的 IPv6", map[string]string{"PORT": "2026", "HOST": "[::1]"}, "[::1]:2026"},
		{"没给 PORT 就不出 -listen", map[string]string{"OPENBOX_ROOT": "/opt/open-box"}, ""},
	}
	for _, c := range cases {
		got := listenOf(serveArgs(env(c.env)))
		if got != c.want {
			t.Errorf("%s: listen=%q 想要 %q", c.name, got, c.want)
		}
	}
}

// 安装根的各个子目录与默认服务名都要派生正确。
// 用 path.Join 而不是 filepath.Join:root 是目标机的 Unix 绝对路径,
// filepath.Join 在 Windows 上会拼成 \opt\open-box\etc,交叉编译时把错路径写进服务参数。
func TestServeArgsDerivesFromRoot(t *testing.T) {
	env := func(k string) string {
		if k == "OPENBOX_ROOT" {
			return "/opt/open-box"
		}
		return ""
	}
	got := serveArgs(env)

	has := func(want string) bool {
		for _, s := range got {
			if s == want {
				return true
			}
		}
		return false
	}
	for _, want := range []string{
		"/opt/open-box/etc",
		"/opt/open-box/data",
		"/opt/open-box/panel/dist",
		"/opt/open-box/panel/server/resources/geodata",
		"/opt/open-box/bin/sing-box",
		"/opt/open-box/bin/mihomo",
		"/opt/open-box/bin/openbox-core",
		"/opt/open-box",
	} {
		if !has(want) {
			t.Errorf("参数里缺少 %q:%v", want, got)
		}
	}
	if !has("openbox") || !has("openbox-panel") {
		t.Errorf("内核 / 面板服务名应为 openbox / openbox-panel:%v", got)
	}

	joined := strings.Join(got, " ")
	if strings.Contains(joined, `\`) {
		t.Fatalf("路径里出现了反斜杠(Windows 分隔符),交叉编译会出错:%s", joined)
	}
}

// deployJSON 是 openwrt/bin/open-box 抠 message / warning 的依据:
// 它用 `sed -n 's/.*"message":"\([^"]*\)".*/\1/p'` 取最后一行的 JSON。
// 字段名一旦改了,LuCI 点「启动」就只会显示「启动失败」而没有原因。
func TestDeployJSONShape(t *testing.T) {
	ok := deployJSON(true, "", "")
	if !strings.Contains(ok, `"ok":true`) {
		t.Fatalf("成功时应带 ok:true,实际 %s", ok)
	}
	fail := deployJSON(false, "生成配置失败:节点 xxx 缺 password", "")
	for _, want := range []string{`"ok":false`, `"message":"生成配置失败`, `"warning":""`} {
		if !strings.Contains(fail, want) {
			t.Fatalf("应含 %s,实际 %s", want, fail)
		}
	}
	// 必须是单行:open-box 用 tail -n 1 取,多行会把 JSON 截断
	if strings.Contains(fail, "\n") {
		t.Fatalf("不能带换行:%q", fail)
	}
}

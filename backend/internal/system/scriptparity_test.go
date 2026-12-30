package system

import (
	"os"
	"strings"
	"testing"
)

// openbox_clear_wan_rules 在 openwrt/initd/openbox、debian/bin/openbox-ctl、scripts/uninstall.sh、
// scripts/update.sh 四份脚本里必须逐字一致(上游 v0.1.526 起由 panel/server/system/script-parity.test.mjs
// 守着;自研后端没有那套 Node 测试,这里用 Go 测试守住同一件事)。
//
// 只做无状态多 WAN 清理:按实际归属精准删 Open-Box 受管的策略路由、清 table 5101..5163、删
// table inet openbox_wan、还原 src_valid_mark。四份里任何一份改了另一份没跟着改,这里就红。
func TestWanClearRulesBlockParity(t *testing.T) {
	files := []string{
		"../../../openwrt/initd/openbox",
		"../../../debian/bin/openbox-ctl",
		"../../../scripts/uninstall.sh",
		"../../../scripts/update.sh",
	}
	const start = "# ---- openbox-clear-wan-rules:start ----"
	const end = "# ---- openbox-clear-wan-rules:end ----"

	var first string
	firstFile := ""
	for _, f := range files {
		raw, err := os.ReadFile(f)
		if err != nil {
			t.Fatalf("读 %s 失败:%v", f, err)
		}
		s := string(raw)
		if n := strings.Count(s, start); n != 1 {
			t.Fatalf("%s 里 %q 应出现 1 次,实际 %d 次", f, start, n)
		}
		if n := strings.Count(s, end); n != 1 {
			t.Fatalf("%s 里 %q 应出现 1 次,实际 %d 次", f, end, n)
		}
		a := strings.Index(s, start)
		b := strings.Index(s, end)
		if b < a {
			t.Fatalf("%s 里 openbox-clear-wan-rules 的 start / end 标记顺序不对", f)
		}
		block := s[a : b+len(end)]
		if !strings.Contains(block, "\nopenbox_clear_wan_rules() {\n") {
			t.Fatalf("%s 的 openbox-clear-wan-rules 段里没有 openbox_clear_wan_rules() 函数", f)
		}
		if first == "" {
			first, firstFile = block, f
			continue
		}
		if block != first {
			t.Errorf("%s 的 openbox_clear_wan_rules 段与 %s 不一致(四处必须逐字一致)", f, firstFile)
		}
	}
	if !strings.Contains(first, "return 0\n}\n") {
		t.Error("openbox_clear_wan_rules 段不像完整的函数")
	}
}

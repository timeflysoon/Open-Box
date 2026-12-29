package singbox

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLoadConfigSummaryCachesAndInvalidates(t *testing.T) {
	dir := t.TempDir()
	f := filepath.Join(dir, "config.json")
	write := func(body string) {
		t.Helper()
		if err := os.WriteFile(f, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write(`{"experimental":{"clash_api":{"external_controller":"127.0.0.1:19091","secret":"s1"}},"outbounds":[{"type":"direct","tag":"直连"}]}`)
	addr, secret, direct, err := loadConfigSummary(f)
	if err != nil || addr != "127.0.0.1:19091" || secret != "s1" || len(direct) != 1 || direct[0] != "直连" {
		t.Fatalf("addr=%q secret=%q direct=%v err=%v", addr, secret, direct, err)
	}
	direct[0] = "改调用方的副本"
	if _, _, again, err := loadConfigSummary(f); err != nil || again[0] != "直连" {
		t.Fatalf("缓存不能被调用方改掉:%v %v", again, err)
	}
	write(`{"experimental":{"clash_api":{"external_controller":"127.0.0.1:29092","secret":""}},"outbounds":[{"type":"direct","tag":"DIRECT2"},{"type":"direct","tag":"DIRECT3"}]}`)
	addr, secret, direct, err = loadConfigSummary(f)
	if err != nil || addr != "127.0.0.1:29092" || secret != "" || strings.Join(direct, ",") != "DIRECT2,DIRECT3" {
		t.Fatalf("配置变了应重新解析: addr=%q secret=%q direct=%v err=%v", addr, secret, direct, err)
	}
	write(`{not json`)
	if _, _, _, err := loadConfigSummary(f); err == nil || !strings.Contains(err.Error(), "不是合法 JSON") {
		t.Fatalf("坏配置错误:%v", err)
	}
	write(`{"outbounds":[]}`)
	if _, _, _, err := loadConfigSummary(f); err == nil || !strings.Contains(err.Error(), "没有开启控制接口") {
		t.Fatalf("缺控制接口错误:%v", err)
	}
}

package singbox

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"testing"
	"time"
)

func fakeBin(t *testing.T, script string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "sing-box")
	if err := os.WriteFile(p, []byte("#!/bin/sh\n"+script+"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestReadKernelVersion(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("假 sing-box 是 /bin/sh 脚本,Windows 上跑不了")
	}
	v := ReadKernelVersion(context.Background(), fakeBin(t, `printf 'sing-box version 1.14.0-openbox-tcp5\n\nEnvironment: go1.25 linux/arm64\n'`))
	if !v.OK || v.Version != "1.14.0-openbox-tcp5" || v.Raw == "" {
		t.Fatalf("%+v", v)
	}
	// 能运行但输出不认识
	v = ReadKernelVersion(context.Background(), fakeBin(t, `echo hello`))
	if v.OK || v.Version != "" || v.Raw != "hello\n" {
		t.Fatalf("%+v", v)
	}
	// 退出码非 0
	v = ReadKernelVersion(context.Background(), fakeBin(t, `echo broken >&2; exit 2`))
	if v.OK || v.Raw != "broken\n" {
		t.Fatalf("%+v", v)
	}
	// 找不到
	if v = ReadKernelVersion(context.Background(), "no-such-sing-box"); v.OK || v.Version != "" || v.Raw != "" {
		t.Fatalf("%+v", v)
	}
}

func TestReadKernelVersionRealBinary(t *testing.T) {
	bin, err := exec.LookPath("sing-box")
	if err != nil {
		t.Skip("没有 sing-box,跳过")
	}
	v := ReadKernelVersion(context.Background(), bin)
	if !v.OK || v.Version == "" {
		t.Fatalf("%+v", v)
	}
}

func TestReadMihomoVersion(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("假 mihomo 是 /bin/sh 脚本,Windows 上跑不了")
	}
	ctx := context.Background()
	// 第一行整行就是版本(面板自己整理成 mihomo-1.19.0-openbox-2)
	v := ReadMihomoVersion(ctx, fakeBin(t, `printf 'Mihomo Meta v1.19.0-openbox.2 linux arm64 with go1.25 Fri Nov 20\nUse tags: with_gvisor\n'`))
	if !v.OK || v.Version != "Mihomo Meta v1.19.0-openbox.2 linux arm64 with go1.25 Fri Nov 20" || v.Raw == "" {
		t.Fatalf("%+v", v)
	}
	// 能运行但没有输出:不算读到
	if v = ReadMihomoVersion(ctx, fakeBin(t, `exit 0`)); v.OK || v.Version != "" {
		t.Fatalf("%+v", v)
	}
	// 退出码非 0:版本留空,原始输出(含标准错误)保留
	if v = ReadMihomoVersion(ctx, fakeBin(t, `echo Mihomo; echo broken >&2; exit 2`)); v.OK || v.Version != "" || v.Raw != "Mihomo\nbroken\n" {
		t.Fatalf("%+v", v)
	}
	// 找不到
	if v = ReadMihomoVersion(ctx, "no-such-mihomo"); v.OK || v.Version != "" || v.Raw != "" {
		t.Fatalf("%+v", v)
	}
}

func TestReadMihomoVersionRealBinary(t *testing.T) {
	bin, err := exec.LookPath("mihomo")
	if err != nil {
		t.Skip("没有 mihomo,跳过")
	}
	v := ReadMihomoVersion(context.Background(), bin)
	// 真实输出第一行形如「Mihomo Meta v1.19.34 linux amd64 with go1.26 …」,面板按这个格式整理成 mihomo-1.19.34
	if !v.OK || !regexp.MustCompile(`^Mihomo(?: Meta)? v?\d`).MatchString(v.Version) {
		t.Fatalf("%+v", v)
	}
}

// 版本探测结果按「二进制 path+size+mtime」缓存:同一份二进制第二次不再起子进程;换成新二进制后重新探测。
func TestVersionCacheInvalidatesOnBinaryChange(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("假 sing-box 是 /bin/sh 脚本,Windows 上跑不了")
	}
	dir := t.TempDir()
	counter := filepath.Join(dir, "count")
	bin := filepath.Join(dir, "sing-box")
	script := "#!/bin/sh\necho x >> " + counter + "\nprintf 'sing-box version 1.14.0\n'\n"
	if err := os.WriteFile(bin, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	if v := ReadKernelVersion(context.Background(), bin); !v.OK || v.Version != "1.14.0" {
		t.Fatalf("%+v", v)
	}
	_ = ReadKernelVersion(context.Background(), bin)
	b, _ := os.ReadFile(counter)
	if got := strings.Count(strings.TrimSpace(string(b)), "x"); got != 1 {
		t.Errorf("同一二进制第二次应命中缓存,version 只应起 1 次: %d", got)
	}
	// 换成新版本(内容、大小/时间都变)后要重新探测
	script2 := "#!/bin/sh\necho x >> " + counter + "\nprintf 'sing-box version 1.15.0\n'\n"
	if err := os.WriteFile(bin, []byte(script2), 0o755); err != nil {
		t.Fatal(err)
	}
	later := time.Now().Add(2 * time.Second)
	_ = os.Chtimes(bin, later, later)
	if v := ReadKernelVersion(context.Background(), bin); !v.OK || v.Version != "1.15.0" {
		t.Fatalf("升级内核后应重新探测: %+v", v)
	}
	b, _ = os.ReadFile(counter)
	if got := strings.Count(strings.TrimSpace(string(b)), "x"); got != 2 {
		t.Errorf("升级后应重新起一次: %d", got)
	}
}

// 请求取消导致的失败不能缓存:否则一次被取消的页面请求会让之后所有版本查询一直失败。
func TestVersionProbeCanceledFailureNotCached(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("假 sing-box 是 /bin/sh 脚本,Windows 上跑不了")
	}
	canceled, cancel := context.WithCancel(context.Background())
	cancel()

	sb := fakeBin(t, `printf 'sing-box version 1.14.0-openbox-72\n'`)
	if v := ReadKernelVersion(canceled, sb); v.OK {
		t.Fatalf("已取消的请求不应成功: %+v", v)
	}
	if v := ReadKernelVersion(context.Background(), sb); !v.OK || v.Version != "1.14.0-openbox-72" {
		t.Fatalf("取消后的下一次探测应恢复成功: %+v", v)
	}

	mh := fakeBin(t, `printf 'Mihomo Meta v1.19.34-openbox.33 linux amd64\n'`)
	if v := ReadMihomoVersion(canceled, mh); v.OK {
		t.Fatalf("已取消的请求不应成功: %+v", v)
	}
	if v := ReadMihomoVersion(context.Background(), mh); !v.OK || !strings.HasPrefix(v.Version, "Mihomo Meta v1.19.34") {
		t.Fatalf("取消后的下一次 mihomo 探测应恢复成功: %+v", v)
	}
}

// 同一个二进制(大小/mtime 都不变)第一次探测遇到瞬时启动失败,下一次应重新执行而不是命中失败缓存。
func TestVersionProbeTransientFailureRetried(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("假 sing-box 是 /bin/sh 脚本,Windows 上跑不了")
	}
	dir := t.TempDir()
	marker := filepath.Join(dir, "started-once")
	bin := filepath.Join(dir, "sing-box")
	script := "#!/bin/sh\nif [ -f " + marker + " ]; then printf 'sing-box version 1.14.0\\n'; else : > " + marker + "; exit 1; fi\n"
	if err := os.WriteFile(bin, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	if v := ReadKernelVersion(context.Background(), bin); v.OK {
		t.Fatalf("第一次应故意失败: %+v", v)
	}
	if v := ReadKernelVersion(context.Background(), bin); !v.OK || v.Version != "1.14.0" {
		t.Fatalf("同一二进制瞬时失败后应重试成功: %+v", v)
	}
}

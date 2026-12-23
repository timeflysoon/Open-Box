package kernelswitch

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/timeflysoon/Open-Box/backend/internal/kernelgen"
	"github.com/timeflysoon/Open-Box/backend/internal/singbox"
)

func TestSwitchCancelledDoesNotTouchAnything(t *testing.T) {
	dir := t.TempDir()
	kf := filepath.Join(dir, "router-kernel")
	if err := os.WriteFile(kf, []byte("mihomo\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	svc := &fakeService{}
	d := SwitchDeps{
		Engine:   New(Deps{KernelFile: kf, Platform: "openwrt"}),
		Gen:      kernelgen.New(kernelgen.Deps{}),
		Sbx:      &singbox.Generator{},
		Services: svc, ServiceName: "open-box", KernelFile: kf,
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	r := d.Switch(ctx, "sing-box")
	if r.OK || !strings.Contains(r.Stderr, "取消") {
		t.Fatalf("取消应直接返回: %+v", r)
	}
	if svc.calls != 0 {
		t.Fatalf("取消时不能动服务: %d", svc.calls)
	}
	if got, _ := os.ReadFile(kf); string(got) != "mihomo\n" {
		t.Fatalf("router-kernel 被改动: %q", got)
	}
}

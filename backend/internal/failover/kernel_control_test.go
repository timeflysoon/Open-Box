package failover

import (
	"context"
	"errors"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestClashKernelUsesControlResolverWhenSet(t *testing.T) {
	fc := newFakeClash()
	fc.secret = "mihomo-secret"
	srv := httptest.NewServer(fc.handler())
	defer srv.Close()
	addr := strings.TrimPrefix(srv.URL, "http://")
	k := ClashKernel{
		ConfigFile: filepath.Join(t.TempDir(), "missing-config.json"), // 不会被读
		Control: func() (string, string, error) {
			return addr, "mihomo-secret", nil
		},
	}
	ctx := context.Background()
	ps, err := k.Proxies(ctx)
	if err != nil || ps["故障转移"].Now != "HK-01" || ps["__fo:g1:l2"].Now != "JP-01" {
		t.Fatalf("Control 解析的控制接口应可用: %+v %v", ps, err)
	}
	if err := k.Select(ctx, "故障转移", "__fo:g1:l2"); err != nil {
		t.Fatal(err)
	}
	if fc.selected("故障转移") != "__fo:g1:l2" {
		t.Fatalf("Select 未生效: %s", fc.selected("故障转移"))
	}
	if !k.Reselect(ctx, "__fo:g1:l2", "https://x/204", time.Second, "") {
		t.Fatal("Reselect 应可用")
	}
	// Control 失败时所有动作都失败,不退回读 ConfigFile
	bad := ClashKernel{ConfigFile: clashConfig(t, srv, "mihomo-secret"), Control: func() (string, string, error) {
		return "", "", errors.New("no controller")
	}}
	if _, err := bad.Proxies(ctx); err == nil || !strings.Contains(err.Error(), "no controller") {
		t.Fatalf("Control 失败应返回错误: %v", err)
	}
	if err := bad.Select(ctx, "故障转移", "HK-01"); err == nil {
		t.Fatal("Control 失败时 Select 应失败")
	}
}

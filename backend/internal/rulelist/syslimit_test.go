package rulelist

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/timeflysoon/Open-Box/backend/internal/sysctx"
)

func envMem(totalKB string) sysctx.Env {
	return sysctx.Env{ReadFile: func(p string) ([]byte, error) {
		if p == "/proc/meminfo" {
			return []byte("MemTotal: " + totalKB + " kB\n"), nil
		}
		return nil, errors.New("not found")
	}}
}

func TestFetchForSysLowBudgetRejectsBeforeHTTP(t *testing.T) {
	hits := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hits++
		_, _ = w.Write([]byte("example.com\n"))
	}))
	defer srv.Close()
	_, err := FetchForSys(context.Background(), srv.Client(), srv.URL, envMem("35839"))
	if err == nil || !strings.Contains(err.Error(), "当前设备可用内存仅 35 MB，无法安全加载远程名单") {
		t.Fatalf("err=%v", err)
	}
	if hits != 0 {
		t.Fatalf("HTTP 不应被调用，hits=%d", hits)
	}
}

func TestFetchForSysOverLimitAndOK(t *testing.T) {
	body := strings.Repeat("a", 1<<20)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(body))
	}))
	defer srv.Close()
	_, err := FetchForSys(context.Background(), srv.Client(), srv.URL, envMem("36864")) // 36MB → 上限 932067
	if err == nil || !strings.Contains(err.Error(), "超出设备内存限制：名单过大（当前设备可用内存约 36 MB，单份名单最多安全读取约 910 KB") {
		t.Fatalf("err=%v", err)
	}
	// 小名单放行
	small := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("example.com\n"))
	}))
	defer small.Close()
	b, err := FetchForSys(context.Background(), small.Client(), small.URL, envMem("36864"))
	if err != nil || string(b) != "example.com\n" {
		t.Fatalf("b=%q err=%v", b, err)
	}
}

func TestFetchForSysContainerUnreadable(t *testing.T) {
	e := sysctx.Env{CgroupDir: "/cg", ReadFile: func(p string) ([]byte, error) {
		if p == "/cg/memory.max" {
			return []byte("104857600\n"), nil
		}
		return nil, errors.New("not found")
	}}
	_, err := FetchForSys(context.Background(), nil, "http://127.0.0.1:1/x", e)
	if err == nil || err.Error() != "无法读取容器内存用量，暂缓加载名单，请稍后重试" {
		t.Fatalf("err=%v", err)
	}
}

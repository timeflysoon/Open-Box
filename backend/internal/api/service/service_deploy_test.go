package service

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/timeflysoon/Open-Box/backend/internal/singbox"
	"github.com/timeflysoon/Open-Box/backend/internal/system"
)

// fakeDeploy 记录被调了几次、拿到的 ctx 是否已取消,并回放预设结果。
type fakeDeploy struct {
	calls int
	res   singbox.DeployResult
	// ctxErr 是 Run 里观察到的 ctx 状态(用来验证「脱离请求取消」)
	ctxErr error
}

func (f *fakeDeploy) Run(ctx context.Context) singbox.DeployResult {
	f.calls++
	f.ctxErr = ctx.Err()
	return f.res
}

// setupDeploy 起一个接了部署的服务分组。
func setupDeploy(f *fake, d *fakeDeploy) *http.ServeMux {
	mux := http.NewServeMux()
	deps := Deps{Services: f, Kind: system.InitOpenWrt, CoreService: "openbox", PanelName: "openbox-backend", Arch: "arm64"}
	if d != nil {
		deps.Deploy = d
	}
	Register(mux, deps)
	return mux
}

// 启动 / 重启必须走「生成配置并应用」,不能只 init.d restart——否则改了节点或分流,
// 点多少次重启都不会生效(真机:内核里 2 个节点,面板里 12 个)。
func TestActionStartAndRestartDeploy(t *testing.T) {
	for _, action := range []string{"start", "restart"} {
		t.Run(action, func(t *testing.T) {
			f := &fake{result: system.ActionResult{OK: true}}
			d := &fakeDeploy{res: singbox.DeployResult{OK: true, Stage: singbox.StageRunning}}
			rec := do(setupDeploy(f, d), http.MethodPost, "/api/openbox/service/core/"+action)

			if rec.Code != 200 {
				t.Fatalf("code=%d", rec.Code)
			}
			if d.calls != 1 {
				t.Fatalf("应该部署 1 次,实际 %d", d.calls)
			}
			// 关键:不能退化成裸的 init.d 动作
			if len(f.did) != 0 {
				t.Fatalf("走部署时不该再单独调服务动作:%v", f.did)
			}
			var got actionResponse
			if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
				t.Fatal(err)
			}
			if !got.OK {
				t.Fatalf("应该成功:%+v", got)
			}
		})
	}
}

// 部署失败时要把 stage / message / 坏节点原样交给前端,而不是只说「失败了」。
func TestActionRestartDeployFailureSurfacesReason(t *testing.T) {
	f := &fake{result: system.ActionResult{OK: true}}
	d := &fakeDeploy{res: singbox.DeployResult{
		Stage:   singbox.StageValidate,
		Message: "生成配置失败:节点 xxx 缺 password",
		BadTags: []string{"xxx"},
	}}
	rec := do(setupDeploy(f, d), http.MethodPost, "/api/openbox/service/core/restart")
	if rec.Code != 200 {
		t.Fatalf("code=%d", rec.Code)
	}
	var got actionResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if got.OK {
		t.Fatal("部署失败时 ok 必须是 false")
	}
	for _, want := range []string{"配置校验失败", "缺 password", "xxx"} {
		if !strings.Contains(got.Stderr, want) {
			t.Fatalf("stderr 里应含 %q,实际 %q", want, got.Stderr)
		}
	}
}

// 回滚过要说清楚,否则用户以为内核已经换成新配置了。
func TestActionRestartDeployRollbackNoted(t *testing.T) {
	f := &fake{}
	d := &fakeDeploy{res: singbox.DeployResult{
		Stage: singbox.StageVerify, Message: "健康检查没通过", RolledBack: true,
	}}
	rec := do(setupDeploy(f, d), http.MethodPost, "/api/openbox/service/core/restart")
	var got actionResponse
	_ = json.Unmarshal(rec.Body.Bytes(), &got)
	if !strings.Contains(got.Stderr, "已回滚") {
		t.Fatalf("应提示已回滚,实际 %q", got.Stderr)
	}
}

// 停止仍然只是服务控制:不能因为接了部署就把 stop 也做成部署。
func TestActionStopDoesNotDeploy(t *testing.T) {
	f := &fake{result: system.ActionResult{OK: true}}
	d := &fakeDeploy{res: singbox.DeployResult{OK: true}}
	rec := do(setupDeploy(f, d), http.MethodPost, "/api/openbox/service/core/stop")

	if rec.Code != 200 {
		t.Fatalf("code=%d", rec.Code)
	}
	if d.calls != 0 {
		t.Fatalf("stop 不该触发部署,实际 %d 次", d.calls)
	}
	if len(f.did) != 2 || !strings.Contains(f.did[0], "stop") || !strings.Contains(f.did[1], "disable") {
		t.Fatalf("stop 应该走服务控制并关闭开机自启:%v", f.did)
	}
}

// 没接部署(老装配 / 测试)时退回纯服务控制,行为与以前一致。
func TestActionWithoutDeployerFallsBackToService(t *testing.T) {
	f := &fake{result: system.ActionResult{OK: true}}
	rec := do(setupDeploy(f, nil), http.MethodPost, "/api/openbox/service/core/restart")

	if rec.Code != 200 {
		t.Fatalf("code=%d", rec.Code)
	}
	if len(f.did) != 1 || !strings.Contains(f.did[0], "restart") {
		t.Fatalf("没有部署能力时应走服务控制:%v", f.did)
	}
}

// 部署可能跑几分钟(生成 → 校验 → 重启 → 健康检查 → 回滚),浏览器中途关掉不能把它打断在半路。
func TestActionDeploySurvivesClientDisconnect(t *testing.T) {
	f := &fake{}
	d := &fakeDeploy{res: singbox.DeployResult{OK: true}}
	mux := setupDeploy(f, d)

	ctx, cancel := context.WithCancel(context.Background())
	req := httptest.NewRequest(http.MethodPost, "/api/openbox/service/core/restart", nil).WithContext(ctx)
	cancel() // 模拟请求已断开
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)

	if d.calls != 1 {
		t.Fatalf("部署应该照样跑,实际 %d 次", d.calls)
	}
	if errors.Is(d.ctxErr, context.Canceled) {
		t.Fatalf("部署不能拿到已取消的 ctx(会被打断在半路)")
	}
}

// stopDeploy 是「停止前先把正在跑的那次部署叫停、并等它收手」用的假件。
type stopDeploy struct {
	invalidated int
	waited      bool
	// seq 与 fake.did 共用一条时间线:停止动作写进去时要能看出它排在 wait 之后
	seq *[]string
}

func (s *stopDeploy) Run(context.Context) singbox.DeployResult {
	return singbox.DeployResult{OK: true, Stage: singbox.StageRunning}
}

func (s *stopDeploy) Invalidate() {
	s.invalidated++
	*s.seq = append(*s.seq, "invalidate")
}

func (s *stopDeploy) WaitIdle(context.Context, time.Duration) bool {
	s.waited = true
	*s.seq = append(*s.seq, "wait")
	return true
}

// 停止内核之前必须先作废正在跑的那次部署、等它收手,然后再停:否则旧部署会在停止之后
// 接着把内核拉起来、打开自启(上游 api/service.mjs 的 cancelPendingDeploys + runExclusive)。
func TestStopCancelsRunningDeployBeforeStopping(t *testing.T) {
	var seq []string
	f := &fake{result: system.ActionResult{OK: true}}
	// fake.Do 里记的 name+action 也走同一条时间线
	f.seq = &seq
	d := &stopDeploy{seq: &seq}
	mux := http.NewServeMux()
	Register(mux, Deps{
		Services: f, Kind: system.InitOpenWrt, CoreService: "openbox",
		PanelName: "openbox-backend", Arch: "arm64", Deploy: d,
	})
	rec := do(mux, http.MethodPost, "/api/openbox/service/core/stop")
	if rec.Code != 200 {
		t.Fatalf("code=%d", rec.Code)
	}
	if d.invalidated != 1 || !d.waited {
		t.Fatalf("该作废一次并等一次: invalidated=%d waited=%v", d.invalidated, d.waited)
	}
	if got := strings.Join(seq, ","); got != "invalidate,wait,openbox stop,openbox disable" {
		t.Fatalf("顺序该是 invalidate,wait,stop,disable,实际 %s", got)
	}
}

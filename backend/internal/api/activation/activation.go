// Package activation 实现 /api/openbox/activation(四个方法)。
// 激活接口是前端留下的、后端没有对应概念的接口,按 DESIGN 的 D9 和第 8 节的默认做法处理:
// 激活接口只返回固定的「无需激活」状态,不保存任何东西。
// 响应形状取自前端 api/clientApp.ts 的 OpenboxActivation 和 DESIGN 第 8 节,没有参照上游。
package activation

import (
	"context"
	"net/http"
	"regexp"
	"strings"

	"github.com/timeflysoon/Open-Box/backend/internal/httpx"
	"github.com/timeflysoon/Open-Box/backend/internal/system"
)

// Deps 是本分组的依赖。
type Deps struct {
	// Version 是本机安装的版本号(发布包里由构建时注入,等于发布 tag),用来拼概览顶栏左边的默认文字
	// 「Open-Box <版本>」;空或 dev(本地构建)时只显示「Open-Box」。
	Version string
	// RouterKernel 返回当前选中的路由器内核(sing-box / mihomo),决定右边的默认文字显示哪个内核。
	// 为 nil = 一直是 sing-box;返回错误(选择文件无效 / 读不了)时右边留空,不猜。
	RouterKernel func() (string, error)
	// SingBoxVersion 返回 sing-box 内核版本号(如 1.14.4),读不到返回空串。可为 nil。
	SingBoxVersion func(ctx context.Context) string
	// MihomoVersion 返回 `mihomo -v` 的第一行(如「Mihomo Meta v1.19.34-openbox.27 linux amd64 …」),
	// 读不到返回空串。可为 nil。
	MihomoVersion func(ctx context.Context) string
}

// state 对应前端的 OpenboxActivation。activated 恒为真(没有激活机制,等于一直解锁),
// left / right 恒为空串(留空 = 概览顶栏显示 defaults)。
type state struct {
	Activated bool     `json:"activated"`
	Left      string   `json:"left"`
	Right     string   `json:"right"`
	Defaults  defaults `json:"defaults"`
}

type defaults struct {
	Left  string `json:"left"`
	Right string `json:"right"`
}

// Register 把接口挂到 mux 上。
func Register(mux *http.ServeMux, d Deps) {
	// 四个方法都回同一份固定状态:POST(激活码随便给)、PUT(改两边文字)、DELETE(取消激活)都不保存也不报错,
	// 前端据此不会出现「激活码不对」之类的提示。
	fixed := func(w http.ResponseWriter, r *http.Request) {
		httpx.JSON(w, http.StatusOK, d.state(r.Context()))
	}
	mux.HandleFunc("/api/openbox/activation", httpx.Methods(map[string]http.HandlerFunc{
		http.MethodGet: fixed, http.MethodPost: fixed, http.MethodPut: fixed, http.MethodDelete: fixed,
	}))
}

func (d Deps) state(ctx context.Context) state {
	// 概览顶栏左边:main 有意不显示上游的市场推广(例外 B),显示「Open-Box」加本机安装的版本号。
	// 不查线上发布:两边显示的都是这台设备上装着的东西。本地构建(dev)没有版本号,只留名字。
	left := "Open-Box"
	if v := strings.TrimSpace(d.Version); v != "" && v != "dev" {
		left += " " + v
	}
	return state{Activated: true, Defaults: defaults{Left: left, Right: d.kernelText(ctx)}}
}

// kernelText 是概览顶栏右边的文字:当前内核名加它的版本号,如「sing-box 1.14.4-openbox-66」、
// 「mihomo 1.19.34-openbox-27」;版本读不到只显示内核名。每次请求都重新读内核选择,切换后立即跟着变。
func (d Deps) kernelText(ctx context.Context) string {
	kernel := system.KernelSingBox
	if d.RouterKernel != nil {
		k, err := d.RouterKernel()
		if err != nil {
			return ""
		}
		kernel = k
	}
	read := d.SingBoxVersion
	if kernel == system.KernelMihomo {
		read = d.MihomoVersion
	}
	if read == nil {
		return kernel
	}
	v := strings.TrimSpace(read(ctx))
	if kernel == system.KernelMihomo {
		v = shortMihomoVersion(v)
	}
	if v == "" {
		return kernel
	}
	return kernel + " " + v
}

var (
	mihomoVersionRe = regexp.MustCompile(`(?i)^Mihomo(?: Meta)?\s+v?(\d\S*)`)
	mihomoPatchRe   = regexp.MustCompile(`(?i)-openbox\.(\d+)($|[+-])`)
)

// shortMihomoVersion 从 `mihomo -v` 的第一行取版本号,写法与设置页内核卡片(KernelServiceCard.vue)
// 一致:「v1.19.34-openbox.27」→「1.19.34-openbox-27」。认不出格式就原样返回,不丢信息。
func shortMihomoVersion(line string) string {
	m := mihomoVersionRe.FindStringSubmatch(line)
	if m == nil {
		return line
	}
	return mihomoPatchRe.ReplaceAllString(m[1], "-openbox-${1}${2}")
}

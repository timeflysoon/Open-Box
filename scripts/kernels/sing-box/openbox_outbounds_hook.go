package clashapi

import (
	stdjson "encoding/json"
	"net/http"
	"sync"
	"time"

	"github.com/sagernet/sing-box/adapter"
	"github.com/sagernet/sing-box/log"
	"github.com/sagernet/sing-box/option"
	"github.com/sagernet/sing-box/protocol/group"
	E "github.com/sagernet/sing/common/exceptions"
	F "github.com/sagernet/sing/common/format"
	"github.com/sagernet/sing/common/json"

	"github.com/go-chi/chi/v5"
	"github.com/go-chi/render"
)

// Open-Box(tcp13):运行中新增 / 替换 / 删除出站和 endpoint,订阅刷新、改节点组、改链式代理不用重启内核。
//
// PUT /openbox/outbounds {"endpoints":[…],"outbounds":[…],"remove":["tag",…]}
//   - endpoints / outbounds:完整的出站定义(和配置文件里一样),同名的替换、没有的新增,按给的顺序建——被依赖的
//     (组的成员、detour 指向的)要排在前面;
//   - remove:建完之后按顺序删掉的出站 / endpoint。
//
// 组(selector / urltest)启动时按名字取成员、之后一直拿着那个对象,所以成员换了或删了,组也必须一起发来重建;
// 没发的话整个请求拒绝,什么都不动。detour 不用:拨号时按名字取当前那个(common/dialer/detour.go 的补丁)。
// 重建的 selector 从缓存文件恢复原来的选择;替换 / 删除的节点清掉延迟历史,新定义重新测。动手之前先把能查的
// 都查完(解析、名字、依赖),中途建失败才会留下前面已经换好的那部分,错误里带着已经做了什么
var openboxOutboundsAccess sync.Mutex

func openboxRouter(server *Server, logFactory log.ObservableFactory) http.Handler {
	r := chi.NewRouter()
	r.Put("/outbounds", openboxUpdateOutbounds(server, logFactory))
	r.Get("/runtime", func(w http.ResponseWriter, r *http.Request) {
		render.JSON(w, r, render.M{"rules": 1})
	})
	// tcp14:内核全局测速排队的现状(common/urltest/pacer.go),面板据此提示手动测速在排队
	r.Post("/probes/snapshot", openboxProbeSnapshot(server))
	r.Put("/bandwidth", openboxBandwidthUpdate(server))
	r.Post("/bandwidth/probe", openboxBandwidthProbe(server))
	r.Put("/wan-exits", openboxUpdateWanExits(server))
	r.Post("/wan-probe", openboxWanProbe(server))
	r.Get("/probes", func(w http.ResponseWriter, r *http.Request) {
		render.JSON(w, r, server.urlTestHistory.ProbeQueue())
	})
	r.Get("/business-preference", func(w http.ResponseWriter, r *http.Request) {
		now := time.Now()
		groups := make(map[string]*group.BusinessPreferenceStatus)
		selected := make(map[string]string)
		for _, outbound := range server.outbound.Outbounds() {
			switch outbound := outbound.(type) {
			case *group.URLTest:
				if status := outbound.BusinessPreferenceStatus(now); status != nil {
					groups[outbound.Tag()] = status
				}
			case *group.LoadBalance:
				if status := outbound.BusinessPreferenceStatus(now); status != nil {
					groups[outbound.Tag()] = status
				}
			case *group.Selector:
				if active := outbound.Selected("tcp"); active != nil {
					selected[outbound.Tag()] = active.Tag()
				}
			}
		}
		w.Header().Set("Cache-Control", "no-store")
		render.JSON(w, r, render.M{"windowMinutes": group.BusinessPreferenceWindowMinutes, "groups": groups, "selected": selected})
	})
	return r
}

type openboxOutboundsRequest struct {
	Endpoints []stdjson.RawMessage   `json:"endpoints"`
	Outbounds []stdjson.RawMessage   `json:"outbounds"`
	Remove    []string               `json:"remove"`
	Runtime   *openboxRuntimeRequest `json:"runtime,omitempty"`
}

type openboxOutboundsResult struct {
	Created             []string `json:"created"`
	Replaced            []string `json:"replaced"`
	Removed             []string `json:"removed"`
	Ms                  int64    `json:"ms"`
	Message             string   `json:"message,omitempty"`
	Runtime             bool     `json:"runtime,omitempty"`
	DirectAnswerManaged bool     `json:"directAnswerManaged,omitempty"`
}

type openboxPendingOutbound struct {
	endpoint     bool
	tag          string
	outboundType string
	options      any
	dependencies []string
}

func openboxUpdateOutbounds(server *Server, logFactory log.ObservableFactory) func(w http.ResponseWriter, r *http.Request) {
	return func(w http.ResponseWriter, r *http.Request) {
		var request openboxOutboundsRequest
		if err := render.DecodeJSON(r.Body, &request); err != nil {
			render.Status(r, http.StatusBadRequest)
			render.JSON(w, r, ErrBadRequest)
			return
		}
		openboxOutboundsAccess.Lock()
		defer openboxOutboundsAccess.Unlock()
		startedAt := time.Now()
		result, status, err := openboxApplyOutbounds(server, logFactory, request)
		result.Ms = time.Since(startedAt).Milliseconds()
		if err != nil {
			result.Message = err.Error()
			server.logger.Error("open-box: hot outbound update: ", err)
			render.Status(r, status)
			render.JSON(w, r, result)
			return
		}
		server.logger.Info("open-box: hot outbound update: created ", len(result.Created), ", replaced ", len(result.Replaced), ", removed ", len(result.Removed), " in ", result.Ms, " ms")
		render.JSON(w, r, result)
	}
}

func openboxApplyOutbounds(server *Server, logFactory log.ObservableFactory, request openboxOutboundsRequest) (openboxOutboundsResult, int, error) {
	result := openboxOutboundsResult{Created: []string{}, Replaced: []string{}, Removed: []string{}}
	pending, err := openboxParseOutbounds(server, request)
	if err != nil {
		return result, http.StatusBadRequest, err
	}
	if err = openboxCheckOutbounds(server, pending, request.Remove); err != nil {
		return result, http.StatusConflict, err
	}
	commitRuntime, discardRuntime, err := openboxPrepareRuntime(server, request.Runtime)
	if err != nil {
		return result, http.StatusConflict, err
	}
	defer discardRuntime()
	for _, item := range pending {
		_, existed := server.outbound.Outbound(item.tag)
		ctx := adapter.WithContext(server.ctx, &adapter.InboundContext{Outbound: item.tag})
		if item.endpoint {
			err = server.endpoint.Create(ctx, server.router, logFactory.NewLogger(F.ToString("endpoint/", item.outboundType, "[", item.tag, "]")), item.tag, item.outboundType, item.options)
		} else {
			err = server.outbound.Create(ctx, server.router, logFactory.NewLogger(F.ToString("outbound/", item.outboundType, "[", item.tag, "]")), item.tag, item.outboundType, item.options)
		}
		if err != nil {
			return result, http.StatusInternalServerError, E.Cause(err, "create ", item.tag, " (", openboxDone(result), ")")
		}
		if existed {
			result.Replaced = append(result.Replaced, item.tag)
			// 旧定义测出来的延迟不算新定义的;组重建后第一次检查会重新测它
			server.urlTestHistory.Bandwidth().Forget(item.tag)
			server.urlTestHistory.DeleteURLTestHistory(item.tag)
		} else {
			result.Created = append(result.Created, item.tag)
		}
	}
	// New targets exist before publishing rules; old targets are removed only
	// after the complete rule update has succeeded.
	if err = commitRuntime(); err != nil {
		return result, http.StatusInternalServerError, err
	}
	result.Runtime = request.Runtime != nil
	// commitRuntime has either fenced and cleared the previous DNS generation,
	// or verified the DNS rules are unchanged. A second reset by the panel
	// would discard leases obtained immediately after publishing these rules.
	result.DirectAnswerManaged = result.Runtime
	for _, tag := range request.Remove {
		if _, isEndpoint := server.endpoint.Get(tag); isEndpoint {
			err = server.endpoint.Remove(tag)
		} else {
			err = server.outbound.Remove(tag)
		}
		if err != nil {
			return result, http.StatusInternalServerError, E.Cause(err, "remove ", tag, " (", openboxDone(result), ")")
		}
		server.urlTestHistory.Bandwidth().Forget(tag)
		server.urlTestHistory.DeleteURLTestHistory(tag)
		result.Removed = append(result.Removed, tag)
	}
	return result, http.StatusOK, nil
}

func openboxDone(result openboxOutboundsResult) string {
	return F.ToString("already created ", len(result.Created), ", replaced ", len(result.Replaced), ", removed ", len(result.Removed))
}

func openboxParseOutbounds(server *Server, request openboxOutboundsRequest) ([]openboxPendingOutbound, error) {
	pending := make([]openboxPendingOutbound, 0, len(request.Endpoints)+len(request.Outbounds))
	for i, raw := range request.Endpoints {
		endpointOptions, err := json.UnmarshalExtendedContext[option.Endpoint](server.ctx, raw)
		if err != nil {
			return nil, E.Cause(err, "parse endpoints[", i, "]")
		}
		pending = append(pending, openboxPendingOutbound{
			endpoint:     true,
			tag:          endpointOptions.Tag,
			outboundType: endpointOptions.Type,
			options:      endpointOptions.Options,
			dependencies: openboxDependencies(endpointOptions.Options),
		})
	}
	for i, raw := range request.Outbounds {
		outboundOptions, err := json.UnmarshalExtendedContext[option.Outbound](server.ctx, raw)
		if err != nil {
			return nil, E.Cause(err, "parse outbounds[", i, "]")
		}
		pending = append(pending, openboxPendingOutbound{
			tag:          outboundOptions.Tag,
			outboundType: outboundOptions.Type,
			options:      outboundOptions.Options,
			dependencies: openboxDependencies(outboundOptions.Options),
		})
	}
	return pending, nil
}

// 一个出站启动时要按名字取到的别的出站:组的成员、拨号的 detour
func openboxDependencies(options any) []string {
	switch groupOptions := options.(type) {
	case *option.SelectorOutboundOptions:
		return groupOptions.Outbounds
	case *option.LoadBalanceOutboundOptions:
		return groupOptions.Outbounds
	case *option.URLTestOutboundOptions:
		return groupOptions.Outbounds
	}
	if wrapper, isWrapper := options.(option.DialerOptionsWrapper); isWrapper {
		if detour := wrapper.TakeDialerOptions().Detour; detour != "" {
			return []string{detour}
		}
	}
	return nil
}

func openboxCheckOutbounds(server *Server, pending []openboxPendingOutbound, remove []string) error {
	exists := func(tag string) bool {
		_, loaded := server.outbound.Outbound(tag)
		return loaded
	}
	creating := make(map[string]bool)
	removing := make(map[string]bool)
	for _, tag := range remove {
		if tag == "" || removing[tag] {
			return E.New("invalid or duplicate tag to remove: ", tag)
		}
		if !exists(tag) {
			return E.New("outbound to remove not found: ", tag)
		}
		removing[tag] = true
	}
	if defaultOutbound := server.outbound.Default(); defaultOutbound != nil && removing[defaultOutbound.Tag()] {
		return E.New("cannot remove the default outbound: ", defaultOutbound.Tag())
	}
	// 被替换 / 删除的:手里拿着它们的组必须一起重建
	changed := make(map[string]bool)
	for tag := range removing {
		changed[tag] = true
	}
	for _, item := range pending {
		if item.tag == "" || creating[item.tag] {
			return E.New("invalid or duplicate tag to create: ", item.tag)
		}
		if _, isEndpoint := server.endpoint.Get(item.tag); exists(item.tag) && isEndpoint != item.endpoint {
			return E.New("cannot change tag between endpoint and outbound: ", item.tag)
		}
		if removing[item.tag] {
			return E.New("tag both created and removed: ", item.tag)
		}
		for _, dependency := range item.dependencies {
			if dependency == item.tag {
				return E.New("outbound[", item.tag, "] depends on itself")
			}
			// 依赖要么是这次在它前面建的,要么此刻就在、且不会被删
			if creating[dependency] {
				continue
			}
			if removing[dependency] || !exists(dependency) {
				return E.New("outbound[", item.tag, "] needs ", dependency, ", which is neither running nor sent before it")
			}
		}
		if exists(item.tag) {
			changed[item.tag] = true
		}
		creating[item.tag] = true
	}
	for _, outbound := range server.outbound.Outbounds() {
		tag := outbound.Tag()
		if creating[tag] || removing[tag] {
			continue
		}
		if group, isGroup := outbound.(interface{ All() []string }); isGroup {
			for _, member := range group.All() {
				if changed[member] {
					return E.New("group[", tag, "] holds ", member, ", which is being replaced or removed; send the group as well")
				}
			}
		}
		for _, dependency := range outbound.Dependencies() {
			if removing[dependency] {
				return E.New("outbound[", tag, "] still depends on ", dependency, ", which is being removed")
			}
		}
	}
	for _, endpoint := range server.endpoint.Endpoints() {
		tag := endpoint.Tag()
		if creating[tag] || removing[tag] {
			continue
		}
		for _, dependency := range endpoint.Dependencies() {
			if removing[dependency] {
				return E.New("endpoint[", tag, "] still depends on ", dependency, ", which is being removed")
			}
		}
	}
	return nil
}

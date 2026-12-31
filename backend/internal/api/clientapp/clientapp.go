// Package clientapp 实现 /api/openbox/client-app/* 和 /api/openbox/client-config*:
// 客户端信息与地区分流、共享网络配对码、内容过滤同步、导出文件与令牌配置等接口。
// 响应形状与行为对齐上游 v0.1.511 的 panel 二进制及前端 api/clientApp.ts。
package clientapp

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/timeflysoon/Open-Box/backend/internal/apikeys"
	"github.com/timeflysoon/Open-Box/backend/internal/clientapp"
	"github.com/timeflysoon/Open-Box/backend/internal/httpx"
)

// Service 是本分组要用的功能(*clientapp.Service 满足)。
type Service interface {
	Info(ctx context.Context) (clientapp.Info, error)
}

// ConfigService 是本地分流同步状态要用的功能(*clientapp.Service 满足)。
type ConfigService interface {
	ClientConfig(ctx context.Context) (clientapp.Issue, error)
	Issued(ctx context.Context) (clientapp.Issue, error)
	SetClientConfigEnabled(ctx context.Context, enabled bool) (bool, error)
	RotateClientConfig(ctx context.Context) (clientapp.Issue, error)
}

type DeviceService interface {
	RenameLocalDevice(ctx context.Context, id, name string) (clientapp.DeviceView, error)
	DeleteLocalDevice(ctx context.Context, id string) error
}

type ShareDeviceService interface {
	ShareDevices(ctx context.Context) ([]clientapp.ShareDeviceView, error)
	RenameShareDevice(ctx context.Context, id, name string) (clientapp.ShareDeviceView, error)
	DeleteShareDevice(ctx context.Context, id string) error
}

// FileService 是导出文件要用的功能(*clientapp.Service 满足)。
type FileService interface {
	ExportFile(ctx context.Context, lan, publicBase string) (clientapp.Bundle, error)
}

// PairService 是上游口径的 App 在线配对与按 token 拉配置(*clientapp.Service 满足)。
type PairService interface {
	PairGet(ctx context.Context, routerID string) (nonce string, err error)
	PairPost(ctx context.Context, routerID, nonce, proof string) (sealed string, err error)
	ConfigByToken(ctx context.Context, routerID, token, ip string) (clientapp.TokenBundle, error)
	// RuleSetPath / Background 是 config/:token 下面的子资源:规则集文件路径、面板背景图。
	RuleSetPath(ctx context.Context, routerID, token, tag string) (string, error)
	Background(ctx context.Context, routerID, token string) (*clientapp.BackgroundImage, error)
	TokenContentFilterMeta(ctx context.Context, routerID, token string) (clientapp.TokenBundle, error)
	TokenContentFilterDoc(ctx context.Context, routerID, token, hash string) (clientapp.TokenBundle, error)
	Home(ctx context.Context, routerID string) error
	Regions(ctx context.Context, routerID string) (clientapp.RegionsPayload, error)
	PublicBackground(ctx context.Context, routerID string) (*clientapp.BackgroundImage, error)
	PublicGeoPath(ctx context.Context, routerID, tag string) (string, error)
}

// ShareService 是共享网络服务器的 App 码要用的功能(*clientapp.Service 满足)。
type ShareService interface {
	ShareCodes(ctx context.Context, links map[string]string) (map[string]clientapp.ShareSeal, error)
	ShareCodesByServerIDs(ctx context.Context, ids []string) (map[string]clientapp.ShareSeal, error)
	Share(ctx context.Context, sid, gen, ip string) (clientapp.ShareResult, error)
	RotateShare(ctx context.Context, sid string) (clientapp.ShareRotated, error)
	SharePairGet(ctx context.Context, routerID, serverID string) (nonce string, err error)
	SharePairPost(ctx context.Context, routerID, serverID, nonce, proof string) (sealed string, err error)
}

// EgressService 是按出口 IP 判国家要用的功能(*clientapp.Service 满足)。
type EgressService interface {
	DetectEgressCountry(ctx context.Context) (clientapp.EgressCountry, error)
}

// Deps 是本分组的依赖。Config 为 nil 时 client-config* 回 503,File 为 nil 时 client-config/file 回 503,Share 为 nil 时 share-codes(含 {id}/rotate)和 /client/v1/share 回 503,Egress 为 nil 时 egress-country 回 503。
type Deps struct {
	Service      Service
	Config       ConfigService
	File         FileService
	Pair         PairService
	Share        ShareService
	Devices      DeviceService
	ShareDevices ShareDeviceService
	Egress       EgressService
}

// maxEnabledBody 是 PUT client-config/enabled 的请求体上限:只有一个布尔值。
const maxEnabledBody = 1 << 10

// Register 把接口挂到 mux 上。
func Register(mux *http.ServeMux, d Deps) {
	mux.HandleFunc("/api/openbox/client-app/info", httpx.Methods(map[string]http.HandlerFunc{
		http.MethodGet: d.info,
	}))
	mux.HandleFunc("/api/openbox/client-app/egress-country", httpx.Methods(map[string]http.HandlerFunc{
		http.MethodPost: d.egressCountry,
	}))
	mux.HandleFunc("/api/openbox/client-config", httpx.Methods(map[string]http.HandlerFunc{
		http.MethodGet: d.configGet,
	}))
	mux.HandleFunc("/api/openbox/client-config/enabled", httpx.Methods(map[string]http.HandlerFunc{
		http.MethodPut: d.configEnabled,
	}))
	mux.HandleFunc("/api/openbox/client-config/file", httpx.Methods(map[string]http.HandlerFunc{
		http.MethodPost: d.configFile,
	}))
	// App 用的公开接口:路径在 /api/ 之外,不过登录鉴权(鉴权只拦 /api/)。
	// 511：/client/v1/share 已无公开 GET 路由，未知 /client/v1/* 由 clientV1Fallback 返回纯文本 404。
	mux.HandleFunc("/client/v1/{routerId}/share/{serverId}/pair", httpx.Methods(map[string]http.HandlerFunc{
		http.MethodGet:  d.sharePairGet,
		http.MethodPost: d.sharePairPost,
	}))
	// 对齐上游 v0.1.402 App 路径
	mux.HandleFunc("/client/v1/{routerId}/pair", httpx.Methods(map[string]http.HandlerFunc{
		http.MethodGet:  d.pairGet,
		http.MethodPost: d.pairPost,
	}))
	mux.HandleFunc("/client/v1/{routerId}/config/{token}", httpx.Methods(map[string]http.HandlerFunc{
		http.MethodGet: d.configByToken,
	}))
	mux.HandleFunc("/client/v1/{routerId}/config/{token}/rule-set/{tag}", httpx.Methods(map[string]http.HandlerFunc{
		http.MethodGet: d.ruleSetGet,
	}))
	mux.HandleFunc("/client/v1/{routerId}/config/{token}/background", httpx.Methods(map[string]http.HandlerFunc{
		http.MethodGet: d.backgroundGet,
	}))
	mux.HandleFunc("/client/v1/{routerId}/config/{token}/content-filter", httpx.Methods(map[string]http.HandlerFunc{
		http.MethodGet: d.contentFilterMeta,
	}))
	mux.HandleFunc("/client/v1/{routerId}/config/{token}/content-filter/{hash}", httpx.Methods(map[string]http.HandlerFunc{
		http.MethodGet: d.contentFilterDoc,
	}))
	mux.HandleFunc("/client/v1/{routerId}/regions", httpx.Methods(map[string]http.HandlerFunc{
		http.MethodGet: d.regionsGet,
	}))
	mux.HandleFunc("/client/v1/{routerId}/background", httpx.Methods(map[string]http.HandlerFunc{
		http.MethodGet: d.publicBackgroundGet,
	}))
	mux.HandleFunc("/client/v1/{routerId}/geodata/{tag}", httpx.Methods(map[string]http.HandlerFunc{
		http.MethodGet: d.publicGeodataGet,
	}))
	// home 与 {routerId}/… 通配冲突,放进回落处理:GET /client/v1/home/:routerId
	mux.HandleFunc("/client/v1/", d.clientV1Fallback)
	mux.HandleFunc("/api/openbox/client-config/rotate", httpx.Methods(map[string]http.HandlerFunc{
		http.MethodPost: d.configRotate,
	}))
	mux.HandleFunc("/api/openbox/client-app/share-codes", httpx.Methods(map[string]http.HandlerFunc{
		http.MethodPost: d.shareCodes,
	}))
	// share-codes/{id}/rotate:换这台服务器的配对码,密码一起换并立即应用(路径里的 id 已被 ServeMux 解码)。别的子路径回 JSON 404,不落到前端的 index.html
	mux.HandleFunc("/api/openbox/client-app/share-codes/{id}/rotate", httpx.Methods(map[string]http.HandlerFunc{
		http.MethodPost: d.shareRotate,
	}))
	mux.HandleFunc("/api/openbox/client-app/share-codes/", httpx.NotFound)
	mux.HandleFunc("/api/openbox/client-config/devices/{id}", httpx.Methods(map[string]http.HandlerFunc{
		http.MethodPatch: d.localDevicePatch, http.MethodDelete: d.localDeviceDelete,
	}))
	mux.HandleFunc("/api/openbox/client-config/devices", httpx.NotFound)
	mux.HandleFunc("/api/openbox/client-app/share-devices", httpx.Methods(map[string]http.HandlerFunc{
		http.MethodGet: d.shareDevicesGet,
	}))
	mux.HandleFunc("/api/openbox/client-app/share-devices/{id}", httpx.Methods(map[string]http.HandlerFunc{
		http.MethodPatch: d.shareDevicePatch, http.MethodDelete: d.shareDeviceDelete,
	}))
}

func deviceNameFromBody(w http.ResponseWriter, r *http.Request) (string, bool) {
	var raw map[string]any
	if !httpx.DecodeJSON(w, r, &raw, maxEnabledBody) {
		return "", false
	}
	v, ok := raw["name"]
	if !ok {
		httpx.JSON(w, http.StatusBadRequest, map[string]string{"error": "name is required"})
		return "", false
	}
	s, ok := v.(string)
	if !ok {
		httpx.JSON(w, http.StatusBadRequest, map[string]string{"error": "name must be a string"})
		return "", false
	}
	s = strings.TrimSpace(s)
	return s, true
}

func (d Deps) localDevicePatch(w http.ResponseWriter, r *http.Request) {
	if d.Devices == nil {
		httpx.Error(w, http.StatusServiceUnavailable, "客户端设备服务不可用")
		return
	}
	name, ok := deviceNameFromBody(w, r)
	if !ok {
		return
	}
	view, err := d.Devices.RenameLocalDevice(r.Context(), r.PathValue("id"), name)
	if err != nil {
		writeDeviceError(w, err)
		return
	}
	httpx.JSONSorted(w, http.StatusOK, map[string]any{"device": view})
}

func (d Deps) localDeviceDelete(w http.ResponseWriter, r *http.Request) {
	if d.Devices == nil {
		httpx.Error(w, http.StatusServiceUnavailable, "客户端设备服务不可用")
		return
	}
	id := r.PathValue("id")
	if err := d.Devices.DeleteLocalDevice(r.Context(), id); err != nil {
		writeDeviceError(w, err)
		return
	}
	httpx.JSONSorted(w, http.StatusOK, map[string]any{"id": id, "ok": true})
}

func (d Deps) shareDevicesGet(w http.ResponseWriter, r *http.Request) {
	if d.ShareDevices == nil {
		httpx.Error(w, http.StatusServiceUnavailable, "共享设备服务不可用")
		return
	}
	list, err := d.ShareDevices.ShareDevices(r.Context())
	if err != nil {
		httpx.Error(w, http.StatusInternalServerError, "读取共享设备失败: "+err.Error())
		return
	}
	if list == nil {
		list = []clientapp.ShareDeviceView{}
	}
	httpx.JSONSorted(w, http.StatusOK, map[string]any{"devices": list})
}

func (d Deps) shareDevicePatch(w http.ResponseWriter, r *http.Request) {
	if d.ShareDevices == nil {
		httpx.Error(w, http.StatusServiceUnavailable, "共享设备服务不可用")
		return
	}
	name, ok := deviceNameFromBody(w, r)
	if !ok {
		return
	}
	view, err := d.ShareDevices.RenameShareDevice(r.Context(), r.PathValue("id"), name)
	if err != nil {
		writeDeviceError(w, err)
		return
	}
	httpx.JSONSorted(w, http.StatusOK, map[string]any{"device": view})
}

func (d Deps) shareDeviceDelete(w http.ResponseWriter, r *http.Request) {
	if d.ShareDevices == nil {
		httpx.Error(w, http.StatusServiceUnavailable, "共享设备服务不可用")
		return
	}
	id := r.PathValue("id")
	if err := d.ShareDevices.DeleteShareDevice(r.Context(), id); err != nil {
		writeDeviceError(w, err)
		return
	}
	httpx.JSONSorted(w, http.StatusOK, map[string]any{"id": id, "ok": true})
}

func writeDeviceError(w http.ResponseWriter, err error) {
	if errors.Is(err, clientapp.ErrDeviceNotFound) {
		httpx.JSON(w, http.StatusNotFound, map[string]string{"error": "device not found"})
		return
	}
	httpx.Error(w, http.StatusInternalServerError, err.Error())
}

// info 对应前端 fetchClientAppInfo。路由器 ID 第一次读时生成并保存,所以这是个「读时可能写一次」的 GET,
// 只写自己的数据文件,不碰系统。
func (d Deps) info(w http.ResponseWriter, r *http.Request) {
	if d.Service == nil {
		httpx.Error(w, http.StatusServiceUnavailable, "客户端 App 服务不可用")
		return
	}
	info, err := d.Service.Info(r.Context())
	if err != nil {
		httpx.Error(w, http.StatusInternalServerError, "读取客户端 App 信息失败: "+err.Error())
		return
	}
	httpx.JSONSorted(w, http.StatusOK, info)
}

// 配对码是凭据:响应一律 no-store,日志里不出现请求 / 响应内容(本服务的访问日志只记方法、路径和状态)。

// configGet 对应前端 fetchClientConfig。第一次读时生成并保存配对码,同步开关默认关。
func (d Deps) configGet(w http.ResponseWriter, r *http.Request) {
	if d.Config == nil {
		httpx.Error(w, http.StatusServiceUnavailable, "客户端配置服务不可用")
		return
	}
	is, err := d.Config.Issued(r.Context())
	if err != nil {
		httpx.Error(w, http.StatusInternalServerError, "读取客户端配置失败: "+err.Error())
		return
	}
	if apikeys.IsAPIKeyRequest(r.Context()) {
		// 配对码/nonce 是凭据,API Key 访问时脱敏(与上游 v0.1.526 实测一致)。
		httpx.JSONSorted(w, http.StatusOK, map[string]any{
			"enabled": is.Enabled, "lastSyncAt": is.LastSyncAt, "routerId": is.RouterID,
			"routerName": is.RouterName, "lanAddresses": is.LanAddresses, "panelPort": is.PanelPort,
		})
		return
	}
	httpx.JSONSorted(w, http.StatusOK, is)
}

// configEnabled 对应前端 setClientConfigEnabled。请求体必须是 {"enabled": true|false}。
func (d Deps) configEnabled(w http.ResponseWriter, r *http.Request) {
	if d.Config == nil {
		httpx.Error(w, http.StatusServiceUnavailable, "客户端配置服务不可用")
		return
	}
	// 511 实测:缺 enabled(含坏 JSON/数组)→ 400 "enabled must be a boolean";
	// 有该键但不是布尔值(如 "yes")→ 按 false 处理并保存。
	rawB, rerr := io.ReadAll(http.MaxBytesReader(w, r.Body, maxEnabledBody))
	var m map[string]any
	if rerr == nil {
		_ = json.Unmarshal(rawB, &m)
	}
	v, exists := m["enabled"]
	if !exists || v == nil {
		httpx.Error(w, http.StatusBadRequest, "enabled must be a boolean")
		return
	}
	enabled, _ := v.(bool)
	on, err := d.Config.SetClientConfigEnabled(r.Context(), enabled)
	if err != nil {
		httpx.Error(w, http.StatusInternalServerError, "保存同步开关失败: "+err.Error())
		return
	}
	httpx.JSON(w, http.StatusOK, map[string]bool{"enabled": on})
}

// configRotate 对应前端 rotateClientConfig:更换配对码,之前导入的设备和导出的文件都会失效。
func (d Deps) configRotate(w http.ResponseWriter, r *http.Request) {
	if d.Config == nil {
		httpx.Error(w, http.StatusServiceUnavailable, "客户端配置服务不可用")
		return
	}
	is, err := d.Config.RotateClientConfig(r.Context())
	if err != nil {
		httpx.Error(w, http.StatusInternalServerError, "更换配对码失败: "+err.Error())
		return
	}
	httpx.JSONSorted(w, http.StatusOK, is)
}

// maxFileBody 是 POST client-config/file 的请求体上限:只有 lan 和 publicBase 两个短字符串。
const maxFileBody = 8 << 10

// configFile 对应前端 fetchClientConfigFile:请求体 {lan, publicBase}(都可以空),返回封好的导出文件。
// 参数不合格 400;文件等于凭据,响应 no-store,不写日志。
func (d Deps) configFile(w http.ResponseWriter, r *http.Request) {
	if d.File == nil {
		httpx.Error(w, http.StatusServiceUnavailable, "客户端配置服务不可用")
		return
	}
	// 511 实测:请求体解析失败 / 超长 / 字段类型不对都不报错,按缺省空串继续生成;
	// lan / publicBase 只取字符串值,不做格式校验(与 462 的 typeof 判断同口径)。
	raw, _ := io.ReadAll(r.Body)
	var body map[string]any
	_ = json.Unmarshal(raw, &body)
	lan, _ := body["lan"].(string)
	publicBase, _ := body["publicBase"].(string)
	b, err := d.File.ExportFile(r.Context(), lan, publicBase)
	if err != nil {
		var ie *clientapp.InputError
		var tl *clientapp.ContentFilterTooLargeError
		switch {
		case errors.As(err, &ie):
			httpx.Error(w, http.StatusBadRequest, ie.Msg)
		case errors.As(err, &tl): // 启用的内容过滤规则太多:如实说,不截断
			httpx.Error(w, http.StatusConflict, tl.Error())
		default:
			httpx.Error(w, http.StatusInternalServerError, "导出客户端配置失败: "+err.Error())
		}
		return
	}
	httpx.JSON(w, http.StatusOK, b)
}

// maxShareCodesBody 是 POST share-codes 的请求体上限。实测 v0.1.509:请求体 60027 字节回 200、
// 65563 字节回 400 links required,边界就是 64 KiB(上游用 http.MaxBytesReader 的同一档)。
const maxShareCodesBody = 64 << 10

// shareCodes 对应前端 fetchShareCodeSeals:请求体 {links: {服务器 id: 节点分享链接}},返回 {服务器 id: {pairCode, gen, sealed}}。
// 档案里没有的服务器、链接为空或超过 4096 字符的,回包里没有。第一次为某台服务器出码时生成它的配对码,配对码属于凭据:
// 响应 no-store,不写日志。
func (d Deps) shareCodes(w http.ResponseWriter, r *http.Request) {
	if d.Share == nil {
		httpx.Error(w, http.StatusServiceUnavailable, "客户端配置服务不可用")
		return
	}
	var body struct {
		Links     map[string]string `json:"links"`
		ServerIDs json.RawMessage   `json:"serverIds"`
	}
	// 实测 v0.1.509:空请求体、坏 JSON、links 不是对象、请求体超 64 KiB 一律 400 {"error":"links required"},
	// 不区分原因、也不回 413。v0.1.462 在 links 是数组时反而回 200 {}、坏 JSON 回 express 的解析文案,
	// 两版不一致,按口径对齐 509。
	r.Body = http.MaxBytesReader(w, r.Body, maxShareCodesBody)
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		httpx.Error(w, http.StatusBadRequest, "links required")
		return
	}
	var (
		out map[string]clientapp.ShareSeal
		err error
	)
	if len(body.ServerIDs) > 0 && string(body.ServerIDs) != "null" {
		var ids []string
		if json.Unmarshal(body.ServerIDs, &ids) != nil {
			httpx.Error(w, http.StatusBadRequest, "links required")
			return
		}
		out, err = d.Share.ShareCodesByServerIDs(r.Context(), ids)
	} else {
		if body.Links == nil {
			httpx.Error(w, http.StatusBadRequest, "links required")
			return
		}
		out, err = d.Share.ShareCodes(r.Context(), body.Links)
	}
	if err != nil {
		var ie *clientapp.InputError
		if errors.As(err, &ie) {
			httpx.Error(w, http.StatusBadRequest, ie.Msg)
			return
		}
		httpx.Error(w, http.StatusInternalServerError, "生成共享服务器的配对码失败: "+err.Error())
		return
	}
	httpx.JSONSorted(w, http.StatusOK, out)
}

// shareRotate 对应前端 rotateShareCode:换这台服务器的配对码(代数加一,旧代数立刻失效),服务器密码一起换,并走部署让新密码生效。
// 返回 {pairCode, gen, server, applied: saved|restarted|failed, message?}:部署失败时配对码和密码仍已换,applied 是 failed、message 写原因(200,不是错误)。
// 服务器不存在 404;没接档案修改能力 503;档案里别的共享服务器有不合格的项(整份写回被校验拦下)400 带原因。
// 配对码和新密码是凭据:响应 no-store,不写日志(访问日志只记方法、路径和状态)。
func (d Deps) shareRotate(w http.ResponseWriter, r *http.Request) {
	if d.Share == nil {
		httpx.Error(w, http.StatusServiceUnavailable, "客户端配置服务不可用")
		return
	}
	out, err := d.Share.RotateShare(r.Context(), r.PathValue("id"))
	if err != nil {
		var ie *clientapp.InputError
		switch {
		case errors.Is(err, clientapp.ErrServerNotFound):
			// 实测 .5(v0.1.509)与 .7(v0.1.462)都是 404 {"error":"not found"},文案照上游。
			httpx.Error(w, http.StatusNotFound, "not found")
		case errors.Is(err, clientapp.ErrUnavailable):
			httpx.Error(w, http.StatusServiceUnavailable, "更换配对码不可用")
		case errors.As(err, &ie):
			httpx.Error(w, http.StatusBadRequest, ie.Msg)
		default:
			httpx.Error(w, http.StatusInternalServerError, "更换配对码失败: "+err.Error())
		}
		return
	}
	httpx.JSONSorted(w, http.StatusOK, out)
}

// shareGet 是 App 取回共享服务器节点配置的公开接口:GET /client/v1/share?sid=<服务器 id>&g=<代数>(码里的 sid 和 g)。
// 同步开关关着 403 {error:"disabled"},来源 IP 被限速 429 加 Retry-After,
// 服务器不存在 / 代数对不上 404,成功 200 返回封包(没有这台服务器的配对码解不开)。响应 no-store,日志不记 query。
func (d Deps) shareGet(w http.ResponseWriter, r *http.Request) {
	if d.Share == nil {
		httpx.Error(w, http.StatusServiceUnavailable, "客户端配置服务不可用")
		return
	}
	q := r.URL.Query()
	res, err := d.Share.Share(r.Context(), q.Get("sid"), q.Get("g"), peerIP(r))
	if err != nil {
		var le *clientapp.LimitedError
		switch {
		case errors.Is(err, clientapp.ErrDisabled):
			httpx.Error(w, http.StatusForbidden, "disabled")
		case errors.As(err, &le):
			secs := int((le.After + time.Second - 1) / time.Second)
			w.Header().Set("Retry-After", strconv.Itoa(max(secs, 1)))
			httpx.Error(w, http.StatusTooManyRequests, le.Error())
		case errors.Is(err, clientapp.ErrSyncNotFound):
			httpx.Error(w, http.StatusNotFound, "not found")
		default:
			httpx.Error(w, http.StatusInternalServerError, "取回失败")
		}
		return
	}
	httpx.JSON(w, http.StatusOK, res)
}

func peerIP(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}

// egressCountry 对应前端 detectEgressCountry:按出口公网 IP 判一次国家(只查不改设置),返回 {ip, country, at}。
// 出口 IP 没变就沿用上次的国家;内核没在运行 / 没接上判断 503;三家 IP 接口都问不到 502;别的错误 500。
func (d Deps) egressCountry(w http.ResponseWriter, r *http.Request) {
	if d.Egress == nil {
		httpx.Error(w, http.StatusServiceUnavailable, "出口国家判断不可用")
		return
	}
	e, err := d.Egress.DetectEgressCountry(r.Context())
	if err != nil {
		var de *clientapp.DetectError
		switch {
		case errors.Is(err, clientapp.ErrNotRunning), errors.Is(err, clientapp.ErrUnavailable):
			httpx.Error(w, http.StatusServiceUnavailable, err.Error())
		case errors.As(err, &de):
			httpx.Error(w, http.StatusBadGateway, de.Msg)
		case errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded):
			httpx.Error(w, http.StatusServiceUnavailable, "判断出口国家被取消或超时")
		default:
			httpx.Error(w, http.StatusInternalServerError, "判断出口国家失败: "+err.Error())
		}
		return
	}
	httpx.JSON(w, http.StatusOK, e)
}

func (d Deps) pairGet(w http.ResponseWriter, r *http.Request) {
	httpx.NoStore(w)
	if d.Pair == nil {
		httpx.Error(w, http.StatusServiceUnavailable, "客户端配置服务不可用")
		return
	}
	nonce, err := d.Pair.PairGet(r.Context(), r.PathValue("routerId"))
	if err != nil {
		writePairErr(w, err)
		return
	}
	httpx.JSON(w, http.StatusOK, map[string]string{"nonce": nonce})
}

func (d Deps) pairPost(w http.ResponseWriter, r *http.Request) {
	httpx.NoStore(w)
	if d.Pair == nil {
		httpx.Error(w, http.StatusServiceUnavailable, "客户端配置服务不可用")
		return
	}
	var body struct {
		Nonce       string `json:"nonce"`
		Proof       string `json:"proof"`
		ClientID    string `json:"clientId"`
		DeviceName  string `json:"deviceName"`
		DeviceModel string `json:"deviceModel"`
		Platform    string `json:"platform"`
		AppVersion  string `json:"appVersion"`
	}
	// 上游 v0.1.509 先认路由器、再看请求体:空请求体是 404 {"error":"unpaired"},不是 400。
	// 解析不出来就按空 nonce/proof 走,由服务层判「没配对」。530 起同一请求还可带设备信息。
	_ = httpx.DecodeJSONTolerant(w, r, &body, 2<<10)
	var sealed string
	var err error
	if pm, ok := d.Pair.(interface {
		PairPostWithMeta(context.Context, string, string, string, clientapp.DeviceMeta) (string, error)
	}); ok {
		sealed, err = pm.PairPostWithMeta(r.Context(), r.PathValue("routerId"), body.Nonce, body.Proof, clientapp.DeviceMeta{
			ClientID: body.ClientID, ReportedName: body.DeviceName, DeviceModel: body.DeviceModel,
			Platform: body.Platform, AppVersion: body.AppVersion,
		})
	} else {
		sealed, err = d.Pair.PairPost(r.Context(), r.PathValue("routerId"), body.Nonce, body.Proof)
	}
	if err != nil {
		writePairErr(w, err)
		return
	}
	httpx.JSON(w, http.StatusOK, map[string]string{"sealed": sealed})
}

func (d Deps) configByToken(w http.ResponseWriter, r *http.Request) {
	httpx.NoStore(w)
	if d.Pair == nil {
		httpx.Error(w, http.StatusServiceUnavailable, "客户端配置服务不可用")
		return
	}
	out, err := d.Pair.ConfigByToken(r.Context(), r.PathValue("routerId"), r.PathValue("token"), peerIP(r))
	if err != nil {
		writePairErr(w, err)
		return
	}
	httpx.JSONSorted(w, http.StatusOK, out)
}

// ruleSetGet 给 App 一份规则集文件(.srs 二进制)。tag 可带 .srs 后缀;名字不合格、文件不存在都是 404 not found。
func (d Deps) ruleSetGet(w http.ResponseWriter, r *http.Request) {
	httpx.NoStore(w)
	if d.Pair == nil {
		httpx.Error(w, http.StatusServiceUnavailable, "客户端配置服务不可用")
		return
	}
	path, err := d.Pair.RuleSetPath(r.Context(), r.PathValue("routerId"), r.PathValue("token"), r.PathValue("tag"))
	if err != nil {
		writePairErr(w, err)
		return
	}
	f, err := os.Open(path)
	if err != nil {
		httpx.Error(w, http.StatusNotFound, "not found")
		return
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		httpx.Error(w, http.StatusNotFound, "not found")
		return
	}
	w.Header().Set("Content-Type", "application/octet-stream")
	http.ServeContent(w, r, "", fi.ModTime(), f)
}

// backgroundGet 给 App 面板背景图,响应头 X-Openbox-Background-Version 是内容摘要;没有设置背景图是 404 not found。
func (d Deps) backgroundGet(w http.ResponseWriter, r *http.Request) {
	httpx.NoStore(w)
	if d.Pair == nil {
		httpx.Error(w, http.StatusServiceUnavailable, "客户端配置服务不可用")
		return
	}
	img, err := d.Pair.Background(r.Context(), r.PathValue("routerId"), r.PathValue("token"))
	if err != nil {
		writePairErr(w, err)
		return
	}
	w.Header().Set("X-Openbox-Background-Version", img.Version)
	w.Header().Set("Content-Type", img.Type)
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(img.Bytes)
}

func writePairErr(w http.ResponseWriter, err error) {
	var locked *clientapp.PairLockedError
	var bad *clientapp.PairBadCodeError
	switch {
	case errors.Is(err, clientapp.ErrPairUnpaired):
		httpx.Error(w, http.StatusNotFound, "unpaired")
	case errors.Is(err, clientapp.ErrPairDisabled):
		httpx.Error(w, http.StatusForbidden, "disabled")
	case errors.Is(err, clientapp.ErrPairExpired):
		httpx.Error(w, http.StatusGone, "expired")
	case errors.As(err, &locked):
		secs := int((locked.After + time.Second - 1) / time.Second)
		w.Header().Set("Retry-After", strconv.Itoa(max(secs, 1)))
		httpx.Error(w, http.StatusTooManyRequests, "locked")
	case errors.As(err, &bad):
		httpx.JSON(w, http.StatusForbidden, map[string]any{"error": "bad_code", "remaining": bad.Remaining})
	case errors.Is(err, clientapp.ErrTokenNotFound), errors.Is(err, clientapp.ErrSyncNotFound):
		httpx.Error(w, http.StatusNotFound, "not found")
	case errors.Is(err, clientapp.ErrSnapshotChanged):
		httpx.Error(w, http.StatusNotFound, "snapshot changed")
	default:
		httpx.Error(w, http.StatusInternalServerError, "同步失败")
	}
}

func (d Deps) contentFilterMeta(w http.ResponseWriter, r *http.Request) {
	httpx.NoStore(w)
	if d.Pair == nil {
		httpx.Error(w, http.StatusServiceUnavailable, "客户端配置服务不可用")
		return
	}
	out, err := d.Pair.TokenContentFilterMeta(r.Context(), r.PathValue("routerId"), r.PathValue("token"))
	if err != nil {
		writePairErr(w, err)
		return
	}
	httpx.JSONSorted(w, http.StatusOK, out)
}

func (d Deps) contentFilterDoc(w http.ResponseWriter, r *http.Request) {
	httpx.NoStore(w)
	if d.Pair == nil {
		httpx.Error(w, http.StatusServiceUnavailable, "客户端配置服务不可用")
		return
	}
	out, err := d.Pair.TokenContentFilterDoc(r.Context(), r.PathValue("routerId"), r.PathValue("token"), r.PathValue("hash"))
	if err != nil {
		writePairErr(w, err)
		return
	}
	httpx.JSONSorted(w, http.StatusOK, out)
}

func (d Deps) sharePairGet(w http.ResponseWriter, r *http.Request) {
	httpx.NoStore(w)
	if d.Share == nil {
		httpx.Error(w, http.StatusServiceUnavailable, "客户端配置服务不可用")
		return
	}
	nonce, err := d.Share.SharePairGet(r.Context(), r.PathValue("routerId"), r.PathValue("serverId"))
	if err != nil {
		writePairErr(w, err)
		return
	}
	httpx.JSON(w, http.StatusOK, map[string]string{"nonce": nonce})
}

func (d Deps) sharePairPost(w http.ResponseWriter, r *http.Request) {
	httpx.NoStore(w)
	if d.Share == nil {
		httpx.Error(w, http.StatusServiceUnavailable, "客户端配置服务不可用")
		return
	}
	var body struct {
		Nonce       string `json:"nonce"`
		Proof       string `json:"proof"`
		ClientID    string `json:"clientId"`
		DeviceName  string `json:"deviceName"`
		DeviceModel string `json:"deviceModel"`
		Platform    string `json:"platform"`
		AppVersion  string `json:"appVersion"`
	}
	// 同上:共享服务器的 pair 也是先认路由器/服务器,空请求体走 404,不报 400。
	_ = httpx.DecodeJSONTolerant(w, r, &body, 2<<10)
	var sealed string
	var err error
	if sm, ok := d.Share.(interface {
		SharePairPostWithMeta(context.Context, string, string, string, string, clientapp.DeviceMeta) (string, error)
	}); ok {
		sealed, err = sm.SharePairPostWithMeta(r.Context(), r.PathValue("routerId"), r.PathValue("serverId"), body.Nonce, body.Proof, clientapp.DeviceMeta{
			ClientID: body.ClientID, ReportedName: body.DeviceName, DeviceModel: body.DeviceModel,
			Platform: body.Platform, AppVersion: body.AppVersion,
		})
	} else {
		sealed, err = d.Share.SharePairPost(r.Context(), r.PathValue("routerId"), r.PathValue("serverId"), body.Nonce, body.Proof)
	}
	if err != nil {
		writePairErr(w, err)
		return
	}
	httpx.JSON(w, http.StatusOK, map[string]string{"sealed": sealed})
}

func (d Deps) clientV1Fallback(w http.ResponseWriter, r *http.Request) {
	// 511:/client/v1 未知路径是纯文本 404,不带 Cache-Control(no-store 只在已匹配的设备接口上)。
	// GET /client/v1/home/:routerId
	if r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/client/v1/home/") {
		id := strings.Trim(strings.TrimPrefix(r.URL.Path, "/client/v1/home/"), "/")
		if id != "" && !strings.Contains(id, "/") {
			if d.Pair == nil {
				httpx.Error(w, http.StatusServiceUnavailable, "客户端配置服务不可用")
				return
			}
			if err := d.Pair.Home(r.Context(), id); err != nil {
				writePairErr(w, err)
				return
			}
			httpx.JSON(w, http.StatusOK, map[string]bool{"ok": true})
			return
		}
	}
	// 其余 /client/v1/* 一律纯文本 404,与上游 v0.1.509 一致(462 会回落到前端入口页,509 不会)
	httpx.NotFound(w, r)
}

func (d Deps) regionsGet(w http.ResponseWriter, r *http.Request) {
	httpx.NoStore(w)
	if d.Pair == nil {
		httpx.Error(w, http.StatusServiceUnavailable, "客户端配置服务不可用")
		return
	}
	out, err := d.Pair.Regions(r.Context(), r.PathValue("routerId"))
	if err != nil {
		writePairErr(w, err)
		return
	}
	httpx.JSONSorted(w, http.StatusOK, out)
}

func (d Deps) publicBackgroundGet(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodHead {
		// 511 实测 HEAD /client/v1/:id/background 是纯文本 404(其他 GET 接口兼容 HEAD)。
		httpx.NotFound(w, r)
		return
	}
	httpx.NoStore(w)
	if d.Pair == nil {
		httpx.Error(w, http.StatusServiceUnavailable, "客户端配置服务不可用")
		return
	}
	img, err := d.Pair.PublicBackground(r.Context(), r.PathValue("routerId"))
	if err != nil {
		writePairErr(w, err)
		return
	}
	w.Header().Set("X-Openbox-Background-Version", img.Version)
	w.Header().Set("Content-Type", img.Type)
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(img.Bytes)
}

func (d Deps) publicGeodataGet(w http.ResponseWriter, r *http.Request) {
	httpx.NoStore(w)
	if d.Pair == nil {
		httpx.Error(w, http.StatusServiceUnavailable, "客户端配置服务不可用")
		return
	}
	path, err := d.Pair.PublicGeoPath(r.Context(), r.PathValue("routerId"), r.PathValue("tag"))
	if err != nil {
		writePairErr(w, err)
		return
	}
	http.ServeFile(w, r, path)
}

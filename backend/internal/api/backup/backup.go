// Package backup 实现 GET /api/openbox/backup(导出)和 POST /api/openbox/backup/import(导入)。
// 文件格式见 internal/backup 的包说明,导入的规则见 internal/backup/import.go。
package backup

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"

	"github.com/timeflysoon/Open-Box/backend/internal/apikeys"
	"github.com/timeflysoon/Open-Box/backend/internal/backup"
	"github.com/timeflysoon/Open-Box/backend/internal/httpx"
	"github.com/timeflysoon/Open-Box/backend/internal/nodegroups"
	"github.com/timeflysoon/Open-Box/backend/internal/subs"
)

// maxImportBody 是导入请求体上限:背景图最大 12 MiB,加上订阅节点和档案,32 MiB 足够。
const maxImportBody = 32 << 20

// Exporter 是导出功能(*backup.Service 满足)。
type Exporter interface {
	Export(ctx context.Context, opts backup.Options) (*backup.Backup, error)
}

// Importer 是导入功能(*backup.Service 满足)。
type Importer interface {
	Import(ctx context.Context, f *backup.ImportFile, mode subs.RestoreMode) (*backup.ImportResult, error)
}

// Deps 是本分组的依赖。Importer 为空时导入回 501。
type Deps struct {
	Exporter Exporter
	Importer Importer
}

// Register 把接口挂到 mux 上。
func Register(mux *http.ServeMux, d Deps) {
	h := &handlers{e: d.Exporter, i: d.Importer}
	mux.HandleFunc("/api/openbox/backup", httpx.Methods(map[string]http.HandlerFunc{http.MethodGet: h.export}))
	mux.HandleFunc("/api/openbox/backup/import", httpx.Methods(map[string]http.HandlerFunc{http.MethodPost: h.importBackup}))
}

type handlers struct {
	e Exporter
	i Importer
}

// export:?subscriptions=&chainProxies=&clientRoutes=&servers=,取值 1 / 0(也认 true / false)。
// 没传的:链式代理按带上算(前端注释:老调用方不传按带上算),订阅、终端分流、共享网络按不带算。
func (h *handlers) export(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	subs := flag(q.Get("subscriptions"), true)
	opts := backup.Options{
		Subscriptions: subs,
		ChainProxies:  flag(q.Get("chainProxies"), subs),
		ClientRoutes:  flag(q.Get("clientRoutes"), true),
		Servers:       flag(q.Get("servers"), true),
	}
	b, err := h.e.Export(r.Context(), opts)
	if err != nil {
		httpx.Error(w, http.StatusInternalServerError, err.Error())
		return
	}
	// API Key 不能导出包含明文凭据的备份:共享服务器密码必须在查询里排除 servers=0。
	if apikeys.IsAPIKeyRequest(r.Context()) {
		if opts.Servers && backupHasServerSecret(b) {
			httpx.JSON(w, http.StatusForbidden, map[string]string{
				"code": "SCOPE_DENIED", "message": "禁止通过 API Key 导出包含共享服务器明文凭据的备份，请传 servers=0 或使用面板 Web 会话导出",
			})
			return
		}
		if opts.Subscriptions && backupHasSubscriptionLoginSecret(b) {
			httpx.JSON(w, http.StatusForbidden, map[string]string{
				"code": "SCOPE_DENIED", "message": "禁止通过 API Key 导出包含订阅登录明文凭据的备份，请传 subscriptions=0 或使用面板 Web 会话导出",
			})
			return
		}
	}
	httpx.JSON(w, http.StatusOK, b)
}

func backupHasServerSecret(b *backup.Backup) bool {
	if b == nil || b.Profile == nil {
		return false
	}
	list, _ := b.Profile["servers"].([]any)
	for _, e := range list {
		m, ok := e.(map[string]any)
		if !ok {
			continue
		}
		if v, _ := m["password"].(string); v != "" {
			return true
		}
		if v, _ := m["obfs"].(string); v != "" {
			return true
		}
		if v, _ := m["passwordSealed"].(string); v != "" {
			return true
		}
		if v, _ := m["obfsSealed"].(string); v != "" {
			return true
		}
	}
	return false
}

func backupHasSubscriptionLoginSecret(b *backup.Backup) bool {
	if b == nil {
		return false
	}
	for _, v := range []any{b.Subscriptions, b.Shares} {
		if v == nil {
			continue
		}
		if hasSecretField(v) {
			return true
		}
	}
	return false
}

func hasSecretField(v any) bool {
	switch x := v.(type) {
	case map[string]any:
		for k, val := range x {
			lk := strings.ToLower(k)
			if lk == "password" || lk == "loginpassword" || lk == "sealedpassword" || lk == "authorization" {
				if s, ok := val.(string); ok && s != "" {
					return true
				}
			}
			if hasSecretField(val) {
				return true
			}
		}
	case []any:
		for _, e := range x {
			if hasSecretField(e) {
				return true
			}
		}
	}
	return false
}

// importBackup:POST ?subscriptions=replace|append,请求体是备份文件(OpenboxBackup)。
// 状态码:400 文件有问题(什么都没写)、409 已有导入在进行、413 太大、503 核心不可用、
// 500 写入中途失败(信息里写明已经写到哪一步)。
func (h *handlers) importBackup(w http.ResponseWriter, r *http.Request) {
	if h.i == nil {
		httpx.Error(w, http.StatusNotImplemented, "导入备份没有接入")
		return
	}
	mode := subs.RestoreMode(strings.ToLower(strings.TrimSpace(r.URL.Query().Get("subscriptions"))))
	if mode == "" {
		mode = subs.RestoreReplace
	}
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxImportBody))
	if err != nil {
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			httpx.Error(w, http.StatusRequestEntityTooLarge, "备份文件太大了")
		} else {
			httpx.Error(w, http.StatusBadRequest, "读取备份文件失败")
		}
		return
	}
	var f backup.ImportFile
	if err := json.Unmarshal(body, &f); err != nil {
		var te *json.UnmarshalTypeError
		fallthroughGroups := false
		if errors.As(err, &te) && te.Field == "groups" {
			// 511:contentFilter 校验先于 groups 形状校验。groups 类型不对时不在这里直接报,
			// 去掉 groups 交给 Import 先校验 contentFilter,随后 checkFileShapes 再报 groups 应为数组。
			var m map[string]json.RawMessage
			if json.Unmarshal(body, &m) == nil && m != nil {
				delete(m, "groups")
				if b, merr := json.Marshal(m); merr == nil {
					f = backup.ImportFile{}
					if json.Unmarshal(b, &f) == nil {
						fallthroughGroups = true
					}
				}
			}
		}
		if !fallthroughGroups {
			if errors.As(err, &te) {
				msg := "备份文件不是有效 JSON"
				switch {
				case te.Field == "groups":
					msg = "groups 应为数组"
				case strings.HasPrefix(te.Field, "subscriptions") || strings.HasPrefix(te.Field, "nodes"):
					msg = "subscriptions / nodes 应为数组"
				case te.Field == "panelSettings":
					msg = "panelSettings 应为对象"
				case te.Field == "backgroundImage":
					msg = "backgroundImage 应为字符串"
				case te.Field == "subscriptionShares":
					msg = "subscriptionShares 应为数组"
				case te.Field == "profile":
					msg = "文件里没有档案（profile）"
				}
				httpx.Error(w, http.StatusBadRequest, msg)
			} else {
				httpx.Error(w, http.StatusBadRequest, "备份文件不是有效 JSON")
			}
			return
		}
	}
	res, err := h.i.Import(r.Context(), &f, mode)
	if err != nil {
		var ie *backup.InputError
		var pe *backup.PartialError
		switch {
		case errors.As(err, &ie):
			httpx.Error(w, http.StatusBadRequest, ie.Msg)
		case errors.Is(err, backup.ErrBusy):
			httpx.Error(w, http.StatusConflict, err.Error())
		case errors.As(err, &pe):
			httpx.Error(w, http.StatusInternalServerError, pe.Error())
		case errors.Is(err, nodegroups.ErrCoreUnavailable):
			httpx.Error(w, http.StatusServiceUnavailable, err.Error())
		default:
			httpx.Error(w, http.StatusInternalServerError, err.Error())
		}
		return
	}
	httpx.JSON(w, http.StatusOK, res)
}

func flag(s string, def bool) bool {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "1", "true":
		return true
	case "0", "false":
		return false
	}
	return def
}

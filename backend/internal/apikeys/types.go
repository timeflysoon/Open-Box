package apikeys

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"sort"
	"strings"
)

const (
	keysStoreName   = "api-keys"
	groupsStoreName = "api-key-groups"
	usageStoreName  = "api-keys-usage"
	auditStoreName  = "api-keys-audit"

	schemaVersion   = 1
	MaxKeys         = 32
	MaxGroups       = 32
	MaxAudit        = 300
	AccessReadOnly  = "read_only"
	AccessReadWrite = "read_write"
)

// ModuleDef 是 API Key 权限模块的元数据(与上游 v0.1.526 的 16 个模块一致)。
type ModuleDef struct {
	ID                      string `json:"id"`
	Category                string `json:"category"`
	SupportsWrite           bool   `json:"supportsWrite"`
	Sensitive               bool   `json:"sensitive"`
	HighRisk                bool   `json:"highRisk"`
	DefaultNonSensitiveRead bool   `json:"defaultNonSensitiveRead"`
}

var moduleDefs = []ModuleDef{
	{ID: "overview", Category: "workspace", SupportsWrite: true, Sensitive: false, HighRisk: false, DefaultNonSensitiveRead: true},
	{ID: "proxies", Category: "workspace", SupportsWrite: true, Sensitive: false, HighRisk: false, DefaultNonSensitiveRead: true},
	{ID: "routes", Category: "workspace", SupportsWrite: true, Sensitive: false, HighRisk: false, DefaultNonSensitiveRead: true},
	{ID: "connections", Category: "workspace", SupportsWrite: true, Sensitive: false, HighRisk: false, DefaultNonSensitiveRead: true},
	{ID: "logs", Category: "workspace", SupportsWrite: false, Sensitive: false, HighRisk: false, DefaultNonSensitiveRead: true},
	{ID: "subscriptions", Category: "settings", SupportsWrite: true, Sensitive: true, HighRisk: false, DefaultNonSensitiveRead: false},
	{ID: "groups", Category: "settings", SupportsWrite: true, Sensitive: false, HighRisk: false, DefaultNonSensitiveRead: true},
	{ID: "routing", Category: "settings", SupportsWrite: true, Sensitive: false, HighRisk: false, DefaultNonSensitiveRead: true},
	{ID: "clients", Category: "settings", SupportsWrite: true, Sensitive: false, HighRisk: false, DefaultNonSensitiveRead: true},
	{ID: "chain", Category: "settings", SupportsWrite: true, Sensitive: true, HighRisk: false, DefaultNonSensitiveRead: false},
	{ID: "share", Category: "settings", SupportsWrite: true, Sensitive: true, HighRisk: false, DefaultNonSensitiveRead: false},
	{ID: "client_apps", Category: "settings", SupportsWrite: true, Sensitive: true, HighRisk: false, DefaultNonSensitiveRead: false},
	{ID: "dns", Category: "settings", SupportsWrite: true, Sensitive: false, HighRisk: false, DefaultNonSensitiveRead: true},
	{ID: "panel", Category: "settings", SupportsWrite: true, Sensitive: false, HighRisk: false, DefaultNonSensitiveRead: true},
	{ID: "kernel", Category: "settings", SupportsWrite: true, Sensitive: false, HighRisk: true, DefaultNonSensitiveRead: true},
	{ID: "backup", Category: "settings", SupportsWrite: true, Sensitive: true, HighRisk: true, DefaultNonSensitiveRead: false},
}

func moduleByID(id string) (ModuleDef, bool) {
	for _, m := range moduleDefs {
		if m.ID == id {
			return m, true
		}
	}
	return ModuleDef{}, false
}

func moduleOrder(id string) int {
	for i, m := range moduleDefs {
		if m.ID == id {
			return i
		}
	}
	return len(moduleDefs)
}

// GroupItem 是接口返回的权限组。
type GroupItem struct {
	ID            string              `json:"id"`
	Name          string              `json:"name"`
	Description   string              `json:"description,omitempty"`
	AccessMode    string              `json:"accessMode"`
	Modules       map[string][]string `json:"modules"`
	Scopes        []string            `json:"scopes"`
	BoundKeyCount int                 `json:"boundKeyCount"`
	CreatedAt     string              `json:"createdAt"`
	UpdatedAt     string              `json:"updatedAt"`
}

type groupRecord struct {
	ID          string              `json:"id"`
	Name        string              `json:"name"`
	Description string              `json:"description"`
	AccessMode  string              `json:"accessMode"`
	Modules     map[string][]string `json:"modules"`
	CreatedAt   string              `json:"createdAt"`
	UpdatedAt   string              `json:"updatedAt"`
}

type keysFile struct {
	Schema int         `json:"schema"`
	Items  []keyRecord `json:"items"`
}

type groupsFile struct {
	Schema int           `json:"schema"`
	Items  []groupRecord `json:"items"`
}

type keyRecord struct {
	ID         string              `json:"id"`
	Name       string              `json:"name"`
	GroupID    string              `json:"groupId,omitempty"`
	AccessMode string              `json:"accessMode,omitempty"`
	Modules    map[string][]string `json:"modules,omitempty"`
	KeyPrefix  string              `json:"keyPrefix"`
	KeyHash    string              `json:"keyHash"`
	KeyCipher  string              `json:"keyCipher"`
	Enabled    bool                `json:"enabled"`
	ExpiresAt  string              `json:"expiresAt,omitempty"`
	CreatedAt  string              `json:"createdAt"`
	UpdatedAt  string              `json:"updatedAt"`
}

type KeyItem struct {
	ID            string              `json:"id"`
	Name          string              `json:"name"`
	GroupID       string              `json:"groupId"`
	GroupName     string              `json:"groupName"`
	AccessMode    string              `json:"accessMode"`
	Modules       map[string][]string `json:"modules"`
	KeyPrefix     string              `json:"keyPrefix"`
	Enabled       bool                `json:"enabled"`
	Expired       bool                `json:"expired"`
	ExpiresAt     string              `json:"expiresAt,omitempty"`
	CreatedAt     string              `json:"createdAt"`
	UpdatedAt     string              `json:"updatedAt"`
	LastUsedAt    string              `json:"lastUsedAt,omitempty"`
	LastUsedIP    string              `json:"lastUsedIp,omitempty"`
	RequestCount  int                 `json:"requestCount"`
	DeniedCount   int                 `json:"deniedCount"`
	ActiveStreams int                 `json:"activeStreams"`
}

type usageRecord struct {
	LastUsedAt   string `json:"lastUsedAt,omitempty"`
	LastUsedIP   string `json:"lastUsedIp,omitempty"`
	RequestCount int    `json:"requestCount"`
	DeniedCount  int    `json:"deniedCount"`
}

type usageFile struct {
	Schema int                    `json:"schema"`
	Items  map[string]usageRecord `json:"items"`
}

type AuditEntry struct {
	ID        string   `json:"id"`
	At        string   `json:"at"`
	Event     string   `json:"event"`
	KeyID     string   `json:"keyId,omitempty"`
	KeyName   string   `json:"keyName,omitempty"`
	GroupID   string   `json:"groupId,omitempty"`
	GroupName string   `json:"groupName,omitempty"`
	Method    string   `json:"method,omitempty"`
	Path      string   `json:"path,omitempty"`
	Status    int      `json:"status,omitempty"`
	ClientIP  string   `json:"clientIp,omitempty"`
	Detail    string   `json:"detail,omitempty"`
	Fields    []string `json:"fields,omitempty"`
}

type auditFile struct {
	Schema  int          `json:"schema"`
	Entries []AuditEntry `json:"entries"`
}

type Rejection struct {
	ClientIP   string `json:"clientIp"`
	Code       string `json:"code"`
	Count      int    `json:"count"`
	FirstAt    string `json:"firstAt"`
	LastAt     string `json:"lastAt"`
	SamplePath string `json:"samplePath"`
}

// normalizedModules 校验并规整模块权限:写权限隐含读权限,未知模块/非法取值报错。
func normalizedModules(in map[string][]string) (map[string][]string, error) {
	out := make(map[string][]string, len(in))
	for id, perms := range in {
		def, ok := moduleByID(id)
		if !ok {
			return nil, invalidPermissions(fmt.Sprintf("未知权限模块：%s", id))
		}
		hasRead, hasWrite := false, false
		for _, p := range perms {
			switch strings.TrimSpace(p) {
			case "read":
				hasRead = true
			case "write":
				hasWrite = true
			default:
				return nil, invalidPermissions(fmt.Sprintf("模块 %s 包含无效动作：%s", id, p))
			}
		}
		if hasWrite && !def.SupportsWrite {
			return nil, invalidPermissions(fmt.Sprintf("模块 %s 为纯只读模块，不支持写权限", id))
		}
		if hasWrite {
			hasRead = true
		}
		if !hasRead {
			continue
		}
		if hasWrite {
			out[id] = []string{"read", "write"}
		} else {
			out[id] = []string{"read"}
		}
	}
	if len(out) == 0 {
		return nil, invalidPermissions("权限组至少需要勾选一项模块权限")
	}
	return out, nil
}

func validAccessMode(mode string) bool {
	return mode == "" || mode == AccessReadOnly || mode == AccessReadWrite
}

func modulesEqual(a, b map[string][]string) bool {
	if len(a) != len(b) {
		return false
	}
	for id, pa := range a {
		pb, ok := b[id]
		if !ok || len(pa) != len(pb) {
			return false
		}
		for i := range pa {
			if pa[i] != pb[i] {
				return false
			}
		}
	}
	return true
}

func scopesOf(modules map[string][]string) []string {
	ids := make([]string, 0, len(modules))
	for id := range modules {
		ids = append(ids, id)
	}
	sort.Slice(ids, func(i, j int) bool { return moduleOrder(ids[i]) < moduleOrder(ids[j]) })
	out := []string{}
	for _, id := range ids {
		hasRead, hasWrite := false, false
		for _, p := range modules[id] {
			if p == "read" {
				hasRead = true
			}
			if p == "write" {
				hasWrite = true
			}
		}
		if hasRead {
			out = append(out, id+":read")
		}
		if hasWrite {
			out = append(out, id+":write")
		}
	}
	return out
}

func hasAnyWrite(modules map[string][]string) bool {
	for _, ps := range modules {
		for _, p := range ps {
			if p == "write" {
				return true
			}
		}
	}
	return false
}

func accessModeOf(modules map[string][]string) string {
	if hasAnyWrite(modules) {
		return AccessReadWrite
	}
	return AccessReadOnly
}

func hashSecret(secret string) string {
	h := sha256.Sum256([]byte(secret))
	return hex.EncodeToString(h[:])
}

package main

import (
	"context"
	"strings"
	"sync"
	"time"

	"github.com/timeflysoon/Open-Box/backend/internal/nodeunlock"
	"github.com/timeflysoon/Open-Box/backend/internal/sub"
	"github.com/timeflysoon/Open-Box/backend/internal/subs"
)

// unlockWiring 负责把解锁账本与节点目录/档案接起来:调度器探测哪些节点、
// 配置生成时用哪些节点与 token、节点改名前后的指纹如何对上。
type unlockWiring struct {
	ledger   *nodeunlock.Ledger
	subs     *subs.Service
	profiles interface {
		Get(ctx context.Context) (map[string]any, error)
	}
}

// nodeFingerprint 去掉名字/地区/倍率/订阅 id 等可变字段后的节点指纹(改名后 token 仍能继承)。
func nodeFingerprint(n sub.Node) string {
	payload := map[string]any{
		"type": n.Type, "server": n.Server, "port": n.ServerPort, "fields": n.Fields,
	}
	return nodeunlock.NodeFingerprint(payload)
}

func (w *unlockWiring) catalog(ctx context.Context) ([]nodeunlock.CatalogEntry, error) {
	if w == nil || w.subs == nil {
		return nil, nil
	}
	nodes, err := w.subs.PoolNodes(ctx)
	if err != nil {
		return nil, err
	}
	seen := map[string]bool{}
	out := make([]nodeunlock.CatalogEntry, 0, len(nodes))
	for _, n := range nodes {
		if n.Tag == "" || seen[n.Tag] {
			continue
		}
		seen[n.Tag] = true
		out = append(out, nodeunlock.CatalogEntry{Tag: n.Tag, Fingerprint: nodeFingerprint(n)})
	}
	if w.profiles != nil {
		if prof, perr := w.profiles.Get(ctx); perr == nil {
			if list, ok := prof["chainProxies"].([]any); ok {
				for _, raw := range list {
					m, _ := raw.(map[string]any)
					if m == nil {
						continue
					}
					if en, has := m["enabled"].(bool); has && !en {
						continue
					}
					name, _ := m["name"].(string)
					name = strings.TrimSpace(name)
					if name == "" || seen[name] {
						continue
					}
					link, _ := m["link"].(string)
					up, _ := m["upstream"].(string)
					seen[name] = true
					out = append(out, nodeunlock.CatalogEntry{
						Tag: name,
						Fingerprint: nodeunlock.NodeFingerprint(map[string]any{
							"chain": true, "link": link, "upstream": up,
						}),
					})
				}
			}
		}
	}
	return out, nil
}

// cachedUnlockTokens 把 token 回调包成只求值一次的只读快照(对齐上游 524 runDeploy 的
// DeploymentUnlockSnapshot / sync.OnceValues):升级脚本 `openbox-panel deploy` 在重启内核前
// 读一次已保存的有效解锁记录,整次生成都用同一份,避免生成过程中账本/目录变化导致派生组丢节点。
func cachedUnlockTokens(fn func(context.Context) map[string][]string) func(context.Context) map[string][]string {
	var once sync.Once
	var snap map[string][]string
	return func(ctx context.Context) map[string][]string {
		once.Do(func() {
			snap = fn(ctx)
		})
		return snap
	}
}

// unlockTokens 返回给配置生成器用的 tag → 已解锁平台列表。
// 节点改名后 tag 查不到账本时用指纹把旧节点的 token 对账过来。
func (w *unlockWiring) tokens(ctx context.Context) map[string][]string {
	out := map[string][]string{}
	if w == nil || w.ledger == nil {
		return out
	}
	entries, err := w.catalog(ctx)
	if err != nil {
		return out
	}
	for _, e := range entries {
		toks := w.ledger.PassedTokens(e.Tag)
		if len(toks) == 0 && e.Fingerprint != "" {
			toks = w.ledger.EffectiveTokensForFingerprint(e.Fingerprint)
		}
		// 复制首选项:某个平台历史通过但当前已失效时,只保留当前有效结论。
		if len(toks) > 0 {
			out[e.Tag] = toks
		}
	}
	return out
}

// fingerprintByTag 给单节点手动解锁写入账本用。
func (w *unlockWiring) fingerprintByTag(tag string) string {
	if w == nil || w.subs == nil {
		return ""
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	entries, err := w.catalog(ctx)
	if err != nil {
		return ""
	}
	for _, e := range entries {
		if e.Tag == tag {
			return e.Fingerprint
		}
	}
	return ""
}

// withoutInternalSelections 去掉内部解锁派生组(__uf:)的选择项:这些组由账本与配置生成,
// 不写选择快照、不参与默认出口回写,避免部署/热更新把内部节点选择或策略默认出口污染。
func withoutInternalSelections(m map[string]any) map[string]any {
	if m == nil {
		return nil
	}
	out := make(map[string]any, len(m))
	for k, v := range m {
		if strings.HasPrefix(k, unlockDerivedSelectionPrefix) {
			continue
		}
		out[k] = v
	}
	return out
}

const unlockDerivedSelectionPrefix = "__uf:"

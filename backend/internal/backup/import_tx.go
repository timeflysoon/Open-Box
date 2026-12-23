package backup

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/timeflysoon/Open-Box/backend/internal/nodegroups"
	"github.com/timeflysoon/Open-Box/backend/internal/store"
	"github.com/timeflysoon/Open-Box/backend/internal/subs"
	"github.com/timeflysoon/Open-Box/backend/internal/subshare"
)

// 事务版写入入口(由生产服务实现)。备份导入把整份文件的所有写入放进同一个 store.Tx。
type txProfiles interface {
	ReplaceTx(ctx context.Context, tx *store.Tx, in map[string]any, reserved []string) (map[string]any, error)
}
type reservedNames interface {
	ReservedNames(ctx context.Context) []string
}
type txSubs interface {
	RestoreTx(ctx context.Context, tx *store.Tx, in subs.RestoreInput) (*subs.RestoreResult, error)
	CatalogTx(ctx context.Context, tx *store.Tx) ([]subs.Record, []subs.CatalogNode, error)
	RestoreCommitted()
}
type txGroups interface {
	RestoreTx(ctx context.Context, tx *store.Tx, in []any, nodes []nodegroups.AvailableNode, tagSet map[string]bool, info nodegroups.NameInfo) (*nodegroups.SaveResult, error)
}
type txShares interface {
	ReplaceTx(ctx context.Context, tx *store.Tx, in []subshare.Share) error
}
type txPanel interface {
	ReplaceSettingsTx(ctx context.Context, tx *store.Tx, clean map[string]string) error
	SetBackgroundImageTx(ctx context.Context, tx *store.Tx, img string) error
}
type txContentFilter interface {
	RestoreBackupTx(ctx context.Context, tx *store.Tx, raw json.RawMessage) error
}

func errNoTx(part string) error {
	return fmt.Errorf("内部错误:%s服务不支持事务导入", part)
}

// importTx 在一个 SQLite 事务里完成所有写入。任何一步出错都整份回滚,不留下半截状态;
// 提交成功后才发订阅长轮询唤醒等提交后副作用。
func (s *Service) importTx(ctx context.Context, f *ImportFile, mode subs.RestoreMode, subIn *subs.RestoreInput, settings map[string]string, image string, hasContentFilter bool) (*ImportResult, error) {
	tProfiles, ok := s.Profiles.(txProfiles)
	if !ok {
		return nil, errNoTx("档案")
	}
	tSubs, ok := s.Subs.(txSubs)
	if !ok {
		return nil, errNoTx("订阅")
	}
	tGroups, ok := s.Groups.(txGroups)
	if !ok {
		return nil, errNoTx("节点组")
	}
	tPanel, ok := s.Panel.(txPanel)
	if !ok {
		return nil, errNoTx("面板")
	}
	var tShares txShares
	if f.Shares != nil {
		if s.Shares == nil {
			return nil, &PartialError{Step: "订阅分享", Err: fmt.Errorf("订阅分享未接入"), RolledBack: true}
		}
		if tShares, ok = s.Shares.(txShares); !ok {
			return nil, errNoTx("订阅分享")
		}
	}
	var tContentFilter txContentFilter
	if hasContentFilter {
		if s.ContentFilter == nil {
			return nil, &PartialError{Step: "内容过滤", Err: fmt.Errorf("内容过滤未接入"), RolledBack: true}
		}
		if tContentFilter, ok = s.ContentFilter.(txContentFilter); !ok {
			return nil, errNoTx("内容过滤")
		}
	}
	var reserved []string
	if rn, ok := s.Profiles.(reservedNames); ok {
		reserved = rn.ReservedNames(ctx)
	}

	tx, err := s.Store.BeginTx()
	if err != nil {
		return nil, fmt.Errorf("开启导入事务失败: %w", err)
	}
	fail := func(step string, err error) error {
		_ = tx.Rollback()
		return &PartialError{Step: step, Err: err, RolledBack: true}
	}

	res := &ImportResult{OK: true}

	// ---- 档案 ----
	profNext, err := tProfiles.ReplaceTx(ctx, tx, f.Profile, reserved)
	if err != nil {
		return nil, fail("档案", fmt.Errorf("写入配置档案失败: %w", err))
	}
	res.Imported.Profile = true

	// ---- 订阅和节点(事务内写,后面的节点组校验读到的是恢复后的节点)----
	if subIn != nil {
		r, err := tSubs.RestoreTx(ctx, tx, *subIn)
		if err != nil {
			return nil, fail("订阅和节点", fmt.Errorf("写入订阅失败: %w", err))
		}
		m := string(mode)
		res.Imported.SubscriptionsMode = &m
		res.Imported.Subscriptions, res.Imported.Nodes, res.Imported.RenamedNodes = r.Subscriptions, r.Nodes, r.Renamed
		if r.Renamed > 0 {
			res.Warnings = append(res.Warnings, fmt.Sprintf("追加订阅时有 %d 个节点与现有节点重名,已在名字后面加了序号;节点组里引用旧名字的成员需要自己重新选", r.Renamed))
		}
	}

	// ---- 订阅分享 ----
	if f.Shares != nil {
		valid := make([]subshare.Share, 0, len(*f.Shares))
		for _, sh := range *f.Shares {
			if strings.TrimSpace(sh.ID) != "" && strings.TrimSpace(sh.Token) != "" && strings.TrimSpace(sh.Name) != "" {
				valid = append(valid, sh)
			}
		}
		if err := tShares.ReplaceTx(ctx, tx, valid); err != nil {
			return nil, fail("订阅分享", fmt.Errorf("写入订阅分享失败: %w", err))
		}
		n := len(valid)
		res.Imported.SubscriptionShares = &n
	}

	// ---- 节点组:节点清单与站点集信息都按本事务里恢复后的档案 / 订阅节点算 ----
	_, catNodes, err := tSubs.CatalogTx(ctx, tx)
	if err != nil {
		return nil, fail("节点组", fmt.Errorf("读取恢复后的节点失败: %w", err))
	}
	nodes := availableNodesForGroups(catNodes, profNext)
	tagSet := make(map[string]bool, len(nodes))
	for _, n := range nodes {
		tagSet[n.Name] = true
	}
	info := nodegroups.NameInfoFromProfileMap(profNext)
	g, err := tGroups.RestoreTx(ctx, tx, f.Groups, nodes, tagSet, info)
	if err != nil {
		return nil, fail("节点组", fmt.Errorf("写入节点分组失败: %w", err))
	}
	res.Imported.Groups = len(g.Groups)
	res.Warnings = append(res.Warnings, groupWarnings(g)...)

	// ---- 面板设置 ----
	if settings != nil {
		if err := tPanel.ReplaceSettingsTx(ctx, tx, settings); err != nil {
			return nil, fail("面板设置", fmt.Errorf("写入面板设置失败: %w", err))
		}
		n := len(settings)
		res.Imported.PanelSettings = &n
	}

	// ---- 内容过滤 ----
	if hasContentFilter {
		if err := tContentFilter.RestoreBackupTx(ctx, tx, f.ContentFilter); err != nil {
			return nil, fail("内容过滤", fmt.Errorf("写入内容过滤规则失败: %w", err))
		}
		var list []json.RawMessage
		_ = json.Unmarshal(f.ContentFilter, &list)
		n := len(list)
		res.Imported.ContentFilter = &n
	}

	// ---- 背景图 ----
	if image != "" {
		if err := tPanel.SetBackgroundImageTx(ctx, tx, image); err != nil {
			return nil, fail("背景图", fmt.Errorf("写入背景图失败: %w", err))
		}
		t := true
		res.Imported.BackgroundImage = &t
	}

	if err := tx.Commit(); err != nil {
		return nil, fail("提交", fmt.Errorf("提交导入事务失败: %w", err))
	}
	if subIn != nil {
		tSubs.RestoreCommitted()
	}
	return res, nil
}

// availableNodesForGroups 按「恢复后的档案 + 订阅节点」拼出节点组服务要的节点清单,
// 与 nodegroups.Service.nodes(档案的链式代理 + 启用订阅的节点)保持一致。
func availableNodesForGroups(cat []subs.CatalogNode, prof map[string]any) []nodegroups.AvailableNode {
	out := make([]nodegroups.AvailableNode, 0, len(cat))
	for _, cn := range cat {
		out = append(out, nodegroups.AvailableNode{
			Name:           cn.Node.Tag,
			Subscription:   cn.SubscriptionName,
			SubscriptionID: cn.SubscriptionID,
			Region:         cn.Node.RegionName,
		})
	}
	list, _ := prof["chainProxies"].([]any)
	for _, e := range list {
		m, ok := e.(map[string]any)
		if !ok {
			continue
		}
		name, _ := m["name"].(string)
		if en, has := m["enabled"].(bool); has && !en {
			continue
		}
		if strings.TrimSpace(name) == "" {
			continue
		}
		up, _ := m["upstream"].(string)
		out = append(out, nodegroups.AvailableNode{
			Name:           name,
			SubscriptionID: nodegroups.ChainProxyScope,
			Chain:          true,
			Upstream:       up,
		})
	}
	return out
}

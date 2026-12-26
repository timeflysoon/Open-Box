package system

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"

	"github.com/timeflysoon/Open-Box/backend/internal/store"
)

// OpenWrt 的内核服务脚本(openwrt/initd/openbox,与上游同步)在拉起内核时按几个文件决定怎么处理 dnsmasq:
//
//   - <配置目录>/config.meta.json 的 dnsMode(sing-box)、<配置目录>/mihomo-dnsmasq(mihomo,部署时写):
//     是 dnsmasq 模式就照 <数据目录> 里的状态文件把 dnsmasq 的上游换成内核,stop 时按备份还原;
//     状态文件不在(部署失败回滚时会被删掉)而元数据写着 `"dnsForward": "none"` 时什么都不动;
//   - <数据目录>/dnsmasq-backup.txt、dnsmasq-takeover.txt、dnsmasq-forward.conf:接管写了什么、用户基线是什么。
//
// 这三个文件由 DNSTakeover 自己维护(对齐上游 system/dns-takeover.mjs:接管在重启内核**之前**做完,
// 开机时服务脚本照抄状态文件重新接管,否则 dnsmasq 走运营商上游又被 nft 劫回内核,打环到全 LAN 无解析)。
// 这里只负责写 config.meta.json —— 部署第 4 步「落盘」里服务脚本要的那份,加上 firstLayer 的 DNS 转发判定
// (上游 system/deploy.mjs 的 dnsForwardMeta,见 dnsmeta.go)。
const initdMetaFile = "config.meta.json"

// InitdDNSState 维护服务脚本读的 DNS 状态文件。
type InitdDNSState struct {
	ConfigDir, DataDir string
}

func (s *InitdDNSState) metaPath() string { return filepath.Join(s.ConfigDir, initdMetaFile) }

// update 读改写 config.meta.json:已有的键原样留着,只改 mut 动过的那几个。
// 以前这里是整份覆盖成 {"dnsMode": …},于是先写的 firstLayer 会被后写的 Prepare 抹掉。
func (s *InitdDNSState) update(mut func(meta map[string]any)) error {
	meta := map[string]any{}
	if raw, err := os.ReadFile(s.metaPath()); err == nil {
		// 读不懂(老版本写的 / 被人手改坏了)就当空的:下面会整份重写,服务脚本要的 dnsMode 不会丢
		_ = json.Unmarshal(raw, &meta)
	}
	if meta == nil {
		meta = map[string]any{}
	}
	mut(meta)
	text, err := json.MarshalIndent(meta, "", "  ")
	if err != nil {
		return err
	}
	if err := store.WriteFileAtomic(s.metaPath(), append(text, '\n'), 0o600); err != nil {
		return fmt.Errorf("写 %s 失败: %w", initdMetaFile, err)
	}
	return nil
}

// Prepare 在动内核之前按此刻的 dns.mode 写 config.meta.json。dnsmasq 的接管 / 还原由 DNSTakeover 做,
// 这里一个字都不碰那三个文件(以前在这里删过,会把刚写好的接管状态删掉,开机就重放不出来)。
// 顶层 dnsMode、firstLayer.dnsMode 与 restartSnapshot.dnsMode 必须一起改:服务脚本用
// grep "dnsMode": "dnsmasq" 判断接管模式,留下任意一处旧值都会让从 dnsmasq 切到 hijack/off 时
// 内核重启被误判回 dnsmasq 并重新接管(真机 2026-12-24 复现)。
func (s *InitdDNSState) Prepare(_ context.Context, mode string) error {
	return s.update(func(meta map[string]any) {
		meta["dnsMode"] = mode
		if fl, ok := meta["firstLayer"].(map[string]any); ok && fl != nil {
			fl["dnsMode"] = mode
		}
		if rs, ok := meta["restartSnapshot"].(map[string]any); ok && rs != nil {
			rs["dnsMode"] = mode
		}
	})
}

// RecordForward 把这次部署的 DNS 转发判定写进元数据的 firstLayer(上游 writeConfigAndMeta 里的
// firstLayer.dnsMode + dnsForwardMeta)。在接管应用**之后**写:应用阶段可能把计划降级(名单写不进 dnsmasq、
// 路由器自己没有可用上游),元数据必须记实际执行的那份(上游 deploy.mjs 第 5 步之后那次重写)。
func (s *InitdDNSState) RecordForward(_ context.Context, mode string, planned, applied TakeoverPlan) error {
	return s.update(func(meta map[string]any) {
		fl, _ := meta["firstLayer"].(map[string]any)
		if fl == nil {
			fl = map[string]any{}
		}
		fl["dnsMode"] = mode
		for k, v := range DNSForwardMeta(mode, applied, planned) {
			fl[k] = v
		}
		meta["firstLayer"] = fl
	})
}

// RecordDeploymentMeta 合并写入部署元数据的顶层字段（generatedAt/kernel/autoRedirect/dnsFilter/
// dnsmasqQueryLog/failover 等），保留已有键；对齐 511 的 config.meta.json 顶层形状。
func (s *InitdDNSState) RecordDeploymentMeta(meta map[string]any) error {
	if len(meta) == 0 {
		return nil
	}
	return s.update(func(cur map[string]any) {
		for k, v := range meta {
			if v == nil {
				delete(cur, k)
				continue
			}
			cur[k] = v
		}
	})
}

// ReplaceDeploymentMeta 整份替换部署元数据(sing-box 的 config.meta.json 是 sing-box 专用 schema,
// 与 mihomo 的键集不同:上游切到 sing-box 后文件里只剩 sing-box 那组键,不带 mihomo 的
// kernel/monitoring/nodeDirectResolution)。
func (s *InitdDNSState) ReplaceDeploymentMeta(meta map[string]any) error {
	text, err := json.MarshalIndent(meta, "", "  ")
	if err != nil {
		return err
	}
	if err := store.WriteFileAtomic(s.metaPath(), append(text, '\n'), 0o600); err != nil {
		return fmt.Errorf("写 %s 失败: %w", initdMetaFile, err)
	}
	return nil
}

// RecordRoutingHash 把「这份配置是按哪份分流设置生成的」记进元数据的 routingHash(上游 system/deploy.mjs
// 第 329 行的 `routingHash: routingFingerprint(profile.routing)`)。
//
// 部署成功 / 内核启动时写。热切换(FlipeSyncer)写开关文件之前拿它和此刻的档案比:分流改过而内核还在跑
// 旧配置时,按新设置算开关会写错文件(上游 api/deploy-runner.mjs 的 applyHotFlip 第 262 行那道闸)。
// 用同一份 config.meta.json,不另建存储;hash 为空串时等于「没有记录」,调用方不拦。
func (s *InitdDNSState) RecordRoutingHash(_ context.Context, hash string) error {
	return s.update(func(meta map[string]any) { meta["routingHash"] = hash })
}

// ReadRoutingHash 读 <configDir>/config.meta.json 里记下的分流指纹。
// 没有元数据、读不懂、或者里面没有这个键 / 是空串,都返回 ok=false —— 调用方按「没有记录」处理,
// 不猜「分流改过」(与 pending.go「没有记录 = 不判断」同一个口径)。
func ReadRoutingHash(configDir string) (string, bool) {
	raw, err := os.ReadFile(filepath.Join(configDir, initdMetaFile))
	if err != nil {
		return "", false
	}
	var doc struct {
		RoutingHash string `json:"routingHash"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil || doc.RoutingHash == "" {
		return "", false
	}
	return doc.RoutingHash, true
}

// RecordNodeDirectResolution 把这次 mihomo 部署时「节点域名 → 直连 IP 段」的解析结果写进
// config.meta.json(上游 511 的部署元数据;mihomo.inputs 只存 64 位输入指纹,不存 nodeDirectResolution)。
// 规则路由按当前设置推算时要用它把 obnode-direct-ip 内联成 ip_cidr:sing-box 那份规则集文件还是
// 切内核之前的解析结果,只读它会把已经变了的节点 IP 漏掉(2026-12-11 真机复现)。
// 传 nil 表示这次没解析(没有节点域名),把旧记录删掉,免得拿上一次的地址继续内联。
func (s *InitdDNSState) RecordNodeDirectResolution(_ context.Context, resolution any) error {
	return s.update(func(meta map[string]any) {
		if resolution == nil {
			delete(meta, "nodeDirectResolution")
			return
		}
		meta["nodeDirectResolution"] = resolution
	})
}

// ReadNodeDirectResolution 读 config.meta.json 里记的节点直连解析结果({key, cidrs})。
// 没有这份记录、读不懂、或者 cidrs 不是字符串列表,都返回 ok=false(调用方退回读规则集文件)。
func ReadNodeDirectResolution(configDir string) (map[string]any, bool) {
	raw, err := os.ReadFile(filepath.Join(configDir, initdMetaFile))
	if err != nil {
		return nil, false
	}
	var doc struct {
		Resolution *struct {
			Key   string   `json:"key"`
			CIDRs []string `json:"cidrs"`
		} `json:"nodeDirectResolution"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil || doc.Resolution == nil {
		return nil, false
	}
	return map[string]any{"key": doc.Resolution.Key, "cidrs": doc.Resolution.CIDRs}, true
}

// ReadUnlockMeta 读 config.meta.json 里的解锁派生元数据(unlockDerived / policyUnlockBindings),
// 给策略穿透与真实路由展示前清理 __uf: 内部 tag 用。没有记录或读不懂返回 nil。
func ReadUnlockMeta(configDir string) map[string]any {
	raw, err := os.ReadFile(filepath.Join(configDir, initdMetaFile))
	if err != nil {
		return nil
	}
	var doc map[string]any
	if err := json.Unmarshal(raw, &doc); err != nil {
		return nil
	}
	out := map[string]any{}
	for _, k := range []string{"unlockDerived", "policyUnlockBindings", "unlockEffectiveHash"} {
		if v, ok := doc[k]; ok && v != nil {
			out[k] = v
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// dnsForwardKeys 是 firstLayer 里由 DNS 接管流程(RecordForward)写的键:接管应用之后才知道实际形态,
// 写第一层判定时要保留它们。
var dnsForwardKeys = []string{
	"dnsMode", "dnsForward", "dnsForwardReason", "dnsForwardPlanned",
	"dnsForwardDomains", "dnsForwardExpanded", "dnsForwardSuperset",
}

// RecordFirstLayer 把这次部署的第一层判定写进 config.meta.json 的 firstLayer(上游 deploy.mjs 里
// writeConfigAndMeta 的 firstLayer)。DNS 转发那几个键由 RecordForward 写(接管应用之后才知道实际形态),
// 保留;其余整份换成这次给的 —— mihomo 部署写 16 键、sing-box 部署写 22 键,键集不同,
// 切内核之后不能把另一个内核的键留在里面。老部署的元数据没有这些键时照样写,不报错。
func (s *InitdDNSState) RecordFirstLayer(_ context.Context, firstLayer map[string]any) error {
	if len(firstLayer) == 0 {
		return nil
	}
	return s.update(func(meta map[string]any) {
		next := map[string]any{}
		if old, ok := meta["firstLayer"].(map[string]any); ok {
			for _, k := range dnsForwardKeys {
				if v, ok := old[k]; ok {
					next[k] = v
				}
			}
		}
		for k, v := range firstLayer {
			next[k] = v
		}
		meta["firstLayer"] = next
	})
}

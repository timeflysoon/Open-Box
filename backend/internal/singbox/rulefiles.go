package singbox

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/timeflysoon/Open-Box/backend/internal/entrybypass"
	"github.com/timeflysoon/Open-Box/backend/internal/geodata"
	"github.com/timeflysoon/Open-Box/backend/internal/rulelist"
	"github.com/timeflysoon/Open-Box/backend/internal/store"
)

// 配置里的 route.rule_set 会引用一批本地文件(type=local)。sing-box 启动和 `sing-box check` 都要求它们存在,
// 所以部署之前要先把能生成的文件落盘。这里按 tag 把它们分成几类:
//
//	node-direct  obnode-direct / obnode-direct-ip:订阅节点的服务器域名 / 地址,走直连(源码 JSON,内容来自 Built.DirectHosts)
//	flip-flag    obflip-<id> / obflip-fallback:站点集「此刻走直连还是走代理」的开关(源码 JSON,内容取决于路由状态)
//	flip-dynamic obflip-byp-* / obflip-need-*:入口放行 / 旁路用的动态集(二进制 .srs)。
//	              obflip-need-all 恒写「全部」;obflip-byp-<geoip> 按这次部署的入口旁路结论写
//	              「整份拷贝 / 裁剪过的一份 / 占位」三种之一(它是 tun 的 route_exclude_address_set,
//	              空占位等于「直连照样进内核」,写满则等于「这些地址不进内核」,都会直接改变流量走向);
//	              其余 need-<tag> 恒写占位(只有白名单入口才需要它们的内容,main 只有黑名单)。
//	ruleset      其余(geoip-* / geosite-* / 用户规则集链接编成的 .srs):内容来自规则库或用户的名单
//
// 本文件负责内容完全确定的部分:node-direct、flip-dynamic 的占位,从随包规则库拷贝的 geoip-* / geosite-*,
// 以及 flip-flag(开关状态由 core 随配置给出,见 Built.FlipFlags)。用户规则集链接编成的 .srs 在 Missing 里如实报告。
const (
	KindNodeDirect  Kind = "node-direct"
	KindFlipFlag    Kind = "flip-flag"
	KindFlipDynamic Kind = "flip-dynamic"
	KindRuleset     Kind = "ruleset"

	nodeDirectDomainTag = "obnode-direct"
	nodeDirectIPTag     = "obnode-direct-ip"
	flipPrefix          = "obflip-"
	flipBypassPrefix    = "obflip-byp-"
	flipNeedPrefix      = "obflip-need-"

	// 空名单的占位(文档保留的域名 / 地址,真实流量碰不到):规则集不能真空,内核不建集合,之后再填就报错。
	placeholderDomain = "obnode-direct.invalid"
	placeholderCIDR4  = "192.0.2.255/32"
	placeholderCIDR6  = "2001:db8:ffff::ffff/128"

	// flipNeedAllTag 是「入口默认进内核」那一份动态集(tag 与 core 的 routing.FlipNeedAll 一致)。
	flipNeedAllTag = "obflip-need-all"
	// needAllSource 是 obflip-need-all 的正确内容:黑名单模式下默认进内核就是「全部」。
	//
	// 这份文件以前和其它动态集一样只写空占位(192.0.2.255/32),而没有别处会去填它
	// ——上游填它的是 Node 端的 system/flip-files.mjs,自研版没搬过来。后果是硬伤:
	// sing-box 的 auto_redirect 用 tun 入站的 route_address_set 生成 nft 集合,prematch 里的判据是
	// `ip daddr != @inet4_route_address_set return`。集合里只剩内核自己加的 FakeIP 段,
	// 于是**真实 IP 的目标(绝大多数)在 prerouting 就被放走**,根本进不了内核:
	// 面板的「真实路由」测试、终端按真实 IP 的连接全都变成系统直连,被墙的站点就是 RST / 超时。
	// 真机证据:`inet4_route_address_set = { 192.0.2.255, 198.18.0.0/15 }`(192.0.2.255 正是
	// placeholderCIDR4),prematch 那条 return 计数 14、queue 只有 1。
	//
	// 白名单模式下入口要的是「只剩 ::/0」,那需要热切换在翻面时改写;自研版没有热切换,这里恒为「全部」,
	// 多进内核的流量照样按规则走直连,行为不变。
	//
	// 注意:正因为这里恒写「全部」,sing-box 内核下的**入口白名单实际不可达** —— prematch 的
	// `ip daddr != @inet4_route_address_set return` 永远不成立,没有目标会被放走。上游用来做
	// 「默认放行、只让代理目标进内核」的那套优化需要 entryPlan 的完整装配(need-cidr / need-<tag>
	// 的内容由它决定),自研版没有搬,明确下线。所以这两个集合只剩配置里的形状:不填内容,
	// 也不影响任何流量。要恢复得先把那一整套搬过来,并在真机上验证,不能只补文件内容。
	needAllSource = `{"version":3,"rules":[{"ip_cidr":["0.0.0.0/0","::/0"]}]}`

	compileTimeout = 30 * time.Second
	// 规则集源码里的 version:和内核 1.13 / 1.14 都认的 3 一致。
	ruleSetSourceVersion = 3

	// 从规则库拷贝的 .srs 的体积上限(与 geodata 解码上限一致)。
	maxGeoCopy = 32 << 20
	// 二进制规则集(.srs)的文件头:"SRS" 加一个版本字节。
	srsMagic = "SRS"
)

// Kind 是本地规则集文件的类别。
type Kind string

// LocalSet 是配置里一条本地规则集。
type LocalSet struct {
	Tag    string
	Format string // source / binary
	Path   string
}

// LocalSets 按出现顺序列出 cfg.route.rule_set 里的本地条目(同 tag 只留第一条)。
func LocalSets(cfg map[string]any) []LocalSet {
	route, _ := cfg["route"].(map[string]any)
	list, _ := route["rule_set"].([]any)
	seen := map[string]bool{}
	out := []LocalSet{}
	for _, o := range list {
		m, _ := o.(map[string]any)
		if m == nil || m["type"] != "local" {
			continue
		}
		tag, _ := m["tag"].(string)
		path, _ := m["path"].(string)
		format, _ := m["format"].(string)
		if tag == "" || path == "" || seen[tag] {
			continue
		}
		seen[tag] = true
		out = append(out, LocalSet{Tag: tag, Format: format, Path: path})
	}
	return out
}

// Classify 按 tag 判断类别。
func Classify(s LocalSet) Kind {
	switch {
	case s.Tag == nodeDirectDomainTag || s.Tag == nodeDirectIPTag:
		return KindNodeDirect
	case strings.HasPrefix(s.Tag, flipBypassPrefix) || strings.HasPrefix(s.Tag, flipNeedPrefix):
		return KindFlipDynamic
	case strings.HasPrefix(s.Tag, flipPrefix):
		return KindFlipFlag
	}
	return KindRuleset
}

// Missing 是没能落盘的本地规则集,以及原因。
type Missing struct {
	Tag    string `json:"tag"`
	Kind   Kind   `json:"kind"`
	Path   string `json:"path"`
	Reason string `json:"reason"`
}

// FilesReport 是一次落盘的结果。
type FilesReport struct {
	Written []string  `json:"written"` // 本次新写或改写的文件
	Kept    []string  `json:"kept"`    // 已存在、按约定保留不动的文件(热切换的动态集)
	Missing []Missing `json:"missing"` // 没能处理的:后面的部署步骤据此决定能不能继续
}

// OK 表示配置引用的本地规则集都已就位。
func (r *FilesReport) OK() bool { return len(r.Missing) == 0 }

// Files 把配置引用的本地规则集落盘。
type Files struct {
	SingBox string         // sing-box 可执行文件,编译占位 .srs 用;空 = "sing-box"
	Geo     *geodata.Store // 随包规则库(geodata.tar.gz + manifest.json,按需解到 <data>/geo-cache);nil = 没有规则库,geoip-* / geosite-* 如实报缺
	// Bypass 是这次部署的入口旁路结论(Files.ResolveBypass 算出来)。nil = 没有结论,obflip-byp-* 一律写占位。
	Bypass *entrybypass.EntryBypass
}

// 热切换开关文件的内容(source 格式)。和 core 的 FlipFlagOn / FlipFlagOff 逐字节一致:
// 开 = 此刻不是直连(走代理或拒绝),network 对 tcp / udp 都命中,等于「匹配一切」;关 = 一条永远不会命中的域名。
const (
	flipFlagOnSource  = `{"version":3,"rules":[{"network":["tcp","udp"]}]}`
	flipFlagOffSource = `{"version":3,"rules":[{"domain":["obflip-off.invalid"]}]}`
)

// ResolveBypass 用随包规则库把 core 给的入口旁路计划解码成「哪些集合能在入口放行、放行哪些网段」。
//
// 这就是上游 system/native-bypass.mjs 干的事:FakeIP 占位池、前面带 IP 条件的规则重叠的段、地址空间末尾的最后一个
// 地址都要扣掉(扣过的集合由 writeBypassSet 另编一份 .srs)。plan 为 nil(旧版 core)时返回 nil,所有
// obflip-byp-* 按占位处理——比「一律写满」安全:多进内核的流量照样按规则走直连。
func (f Files) ResolveBypass(ctx context.Context, plan any, pools []string) (*entrybypass.EntryBypass, error) {
	if plan == nil {
		return nil, nil
	}
	b, err := json.Marshal(plan)
	if err != nil {
		return nil, fmt.Errorf("入口旁路计划读不出来: %w", err)
	}
	var p entrybypass.BypassPlan
	if err := json.Unmarshal(b, &p); err != nil {
		return nil, fmt.Errorf("入口旁路计划读不出来: %w", err)
	}
	if f.Geo == nil || f.Geo.Manifest() == nil {
		// 没有规则库就没法解码集合:不给结论(全部写占位),不因此卡住部署。这时旁路不生效,
		// 直连目标照样进内核、按规则走直连——方向是安全的。
		return nil, nil
	}
	res := entrybypass.Build(ctx, &p, entrybypass.Deps{
		Shape:       geoShape(newGeoLib(f)),
		FakeIPPools: entrybypass.EnsureDefaultFakeIPv6(pools),
	})
	return &res, nil
}

// newGeoLib 建一个规则库读取器(每次部署一个,内部自带解码缓存)。
func newGeoLib(f Files) *geodata.Library {
	return geodata.NewStore(f.Geo, f.SingBox, os.TempDir())
}

// geoShape 用随包规则库给出规则集形状。规则库解码时只认得名单里的条目:
//   - ip_cidr → CIDRs;
//   - 域名类条目 → DomainKeys(入口只按 IP 放行会放大它的范围,调用方据此挡掉);
//   - 有认不得的条目(Skipped:逻辑 / 端口 / 进程条件)或条目被截断 → 报错(「说不清」),调用方按兼容路径进内核。
func geoShape(lib *geodata.Library) entrybypass.ShapeFunc {
	return func(ctx context.Context, tag string) (entrybypass.RuleShape, error) {
		res, err := lib.Entries(ctx, tag)
		if err != nil {
			return entrybypass.RuleShape{}, err
		}
		if res.Truncated {
			return entrybypass.RuleShape{}, errors.New("条目太多,规则库解码时被截断,范围说不清")
		}
		if res.Skipped > 0 {
			return entrybypass.RuleShape{}, fmt.Errorf("有 %d 条规则带逻辑 / 端口 / 进程等条件,范围说不清", res.Skipped)
		}
		sh := entrybypass.RuleShape{CIDRs: []string{}, DomainKeys: []string{}, OtherKeys: []string{}}
		domains := map[string]bool{}
		for _, e := range res.Entries {
			if e.Type == rulelist.TypeIPCIDR {
				sh.CIDRs = append(sh.CIDRs, e.Value)
				continue
			}
			domains[e.Type] = true
		}
		for k := range domains {
			sh.DomainKeys = append(sh.DomainKeys, k)
		}
		sort.Strings(sh.DomainKeys)
		return sh, nil
	}
}

// WriteLocalSets 不带开关状态:flip-flag 一律报缺。部署用 WriteLocalSetsFlip。
func (f Files) WriteLocalSets(ctx context.Context, cfg map[string]any, direct any) (*FilesReport, error) {
	return f.WriteLocalSetsFlip(ctx, cfg, direct, nil)
}

// WriteNodeDirectSets 只重写「订阅和节点站点直连」的两份规则集(obnode-direct / obnode-direct-ip),
// 内容变了才写。返回改写过的 tag。
//
// 给在线换出站之后用(backend/internal/hotapply):节点的服务器域名 / 订阅地址变了,内核换完出站
// 还要按新名单走直连。这两份是 source 格式的本地规则集,内核带 fswatch 自己重新加载,不用重启;
// 内容没变就不动文件,免得白让内核重载一次(上游 system/node-direct-files.mjs 的 writeNodeDirectSets)。
//
// 与 WriteLocalSetsFlip 的区别:不碰 flip 动态集、不碰 flip 开关、不碰规则库里的 .srs —— 那些只随
// 部署变,在线换出站不该顺手改它们(改错了没有回滚)。
func (f Files) WriteNodeDirectSets(ctx context.Context, cfg map[string]any, direct any) ([]string, error) {
	domains, cidrs := directHostLists(direct)
	written := []string{}
	for _, s := range LocalSets(cfg) {
		if err := ctx.Err(); err != nil {
			return written, err
		}
		if Classify(s) != KindNodeDirect || s.Format != "source" {
			continue
		}
		data, err := nodeDirectSource(s.Tag, domains, cidrs)
		if err != nil {
			continue
		}
		if old, err := os.ReadFile(s.Path); err == nil && bytes.Equal(old, data) {
			continue
		}
		if err := writeFile(s.Path, data); err != nil {
			return written, err
		}
		written = append(written, s.Tag)
	}
	return written, nil
}

// WriteLocalSetsFlip 处理 cfg 引用的本地规则集:
//   - node-direct:每次按 direct(Built.DirectHosts)改写,没有地址时写占位;
//   - flip-dynamic:obflip-need-all 每次按「全部」重写(见 needAllSource,留占位会让真实 IP 进不了内核);
//     obflip-byp-<geoip> 按 Files.Bypass 的结论写整份 / 裁剪 / 占位(见 writeBypassSet);
//     其余 need-<tag> 恒写占位;
//   - ruleset 里的 geoip-* / geosite-*:从规则库目录拷到配置指定的路径(内容相同则不动),规则库里没有就报缺;
//   - flip-flag:按 flips(Built.FlipFlags)写开 / 关两种内容之一,每次部署都按最新状态改写(内容相同则不动);
//     flips 为 nil(core 没给)或没有这个 tag 就报缺;
//   - 其余 ruleset(用户规则集链接):这里生成不了,报在 Missing 里(原因写明白)。
//
// 单个文件失败不会中断其它文件,都记在 Missing 里;只有 ctx 取消这类整体性错误才返回 error。
func (f Files) WriteLocalSetsFlip(ctx context.Context, cfg map[string]any, direct any, flips map[string]bool) (*FilesReport, error) {
	rep := &FilesReport{Written: []string{}, Kept: []string{}, Missing: []Missing{}}
	domains, cidrs := directHostLists(direct)
	// 规则库只建一次:同一份 .srs 里可能有多个 geoip 候选,重复建库会反复启动 sing-box 导出。
	var lib *geodata.Library
	if f.Geo != nil && f.Geo.Manifest() != nil {
		lib = geodata.NewStore(f.Geo, f.SingBox, os.TempDir())
	}
	for _, s := range LocalSets(cfg) {
		if err := ctx.Err(); err != nil {
			return rep, err
		}
		kind := Classify(s)
		miss := func(reason string) {
			rep.Missing = append(rep.Missing, Missing{Tag: s.Tag, Kind: kind, Path: s.Path, Reason: reason})
		}
		switch kind {
		case KindNodeDirect:
			if s.Format != "source" {
				miss("格式应为 source,配置里是 " + s.Format)
				continue
			}
			data, err := nodeDirectSource(s.Tag, domains, cidrs)
			if err != nil {
				miss(err.Error())
				continue
			}
			if err := writeFile(s.Path, data); err != nil {
				miss(err.Error())
				continue
			}
			rep.Written = append(rep.Written, s.Path)
		case KindFlipDynamic:
			if s.Format != "binary" {
				miss("格式应为 binary,配置里是 " + s.Format)
				continue
			}
			// obflip-need-all 不能留空占位(否则真实 IP 的目标进不了内核,见 needAllSource)。
			// 它只随入口模式变化,而模式变了必然重新生成配置,所以每次部署按当前语义重写:
			// 内容没变时 compileSRS 返回 changed=false,不会白改文件。
			if s.Tag == flipNeedAllTag {
				// 与 462/511 一致:whitelist 模式 need-all 只有 ::/0;blacklist 才是 0/0 + ::/0
				whitelist := f.Bypass != nil && f.Bypass.Enabled && f.Bypass.FakeIP
				src, serr := needAllSourceFor(whitelist)
				if serr != nil {
					miss("生成 obflip-need-all 失败:" + serr.Error())
					continue
				}
				changed, err := compileSRS(ctx, f.SingBox, s.Path, src, flipNeedAllTag+".json")
				switch {
				case err != nil:
					miss(err.Error())
				case changed:
					rep.Written = append(rep.Written, s.Path)
				default:
					rep.Kept = append(rep.Kept, s.Path)
				}
				continue
			}
			// obflip-byp-<geoip>:tun 的 route_exclude_address_set。内容只有三种,按这次部署的旁路结论定
			// (上游 system/flip-files.mjs 的 flipTargetState,结论来自 system/native-bypass.mjs):
			//   计划点头、没扣过 → 原集合的拷贝;
			//   计划点头、扣过   → 按剩下的网段另编一份(GitHub #224:整份不旁路会让默认分流一个都不旁路);
			//   计划没点头      → 占位(不旁路)。
			// 「没点头也每次重写占位」是必须的:上一次部署在这里写满了网段,站点集后来改成走代理,
			// 文件留着不动就会继续把这些地址在入口放走——比让它们进内核糟得多。
			if tag, ok := strings.CutPrefix(s.Tag, flipBypassPrefix); ok && geodata.ValidTag(tag) {
				changed, err := f.writeBypassSet(ctx, lib, tag, s.Path)
				switch {
				case err != nil:
					miss(err.Error())
				case changed:
					rep.Written = append(rep.Written, s.Path)
				default:
					rep.Kept = append(rep.Kept, s.Path)
				}
				continue
			}
			// need-fakeip:与 462/511 的 flip-files.mjs 第 100 行一致——whitelist 且 FakeIP 开着时
			// 写占位池(198.18.0.0/15 + 2001:2::/49),否则占位。
			if s.Tag == flipNeedPrefix+"fakeip" {
				whitelist := f.Bypass != nil && f.Bypass.Enabled && f.Bypass.FakeIP
				if whitelist {
					src, serr := json.Marshal(map[string]any{
						"version": ruleSetSourceVersion,
						"rules":   []any{map[string]any{"ip_cidr": []string{"198.18.0.0/15", "2001:2::/49"}}},
					})
					if serr != nil {
						miss(serr.Error())
						continue
					}
					changed, err := compileSRS(ctx, f.SingBox, s.Path, src, "obflip-need-fakeip.json")
					switch {
					case err != nil:
						miss(err.Error())
					case changed:
						rep.Written = append(rep.Written, s.Path)
					default:
						rep.Kept = append(rep.Kept, s.Path)
					}
					continue
				}
			}
			// need-<geoip>:该候选此刻走代理 / 拒绝 → full(原 geoip 集合的拷贝,必须进内核);
			// 走直连(入口旁路已放行)→ 占位。与 462/511 的 flip-files.mjs 第 107 行同一条规则。
			if geo, ok := strings.CutPrefix(s.Tag, flipNeedPrefix); ok && geodata.ValidTag(geo) {
				bypassed := false
				if f.Bypass != nil {
					bypassed, _ = f.Bypass.Approved(geo)
				}
				if !bypassed && lib != nil {
					changed, err := f.copyGeo(geo, s.Path)
					switch {
					case err != nil:
						miss(err.Error())
					case changed:
						rep.Written = append(rep.Written, s.Path)
					default:
						rep.Kept = append(rep.Kept, s.Path)
					}
					continue
				}
			}
			changed, err := f.writePlaceholderSRS(ctx, s.Path)
			switch {
			case err != nil:
				miss(err.Error())
			case changed:
				rep.Written = append(rep.Written, s.Path)
			default:
				rep.Kept = append(rep.Kept, s.Path)
			}
		case KindFlipFlag:
			if s.Format != "source" {
				miss("格式应为 source,配置里是 " + s.Format)
				continue
			}
			on, known := flips[s.Tag]
			if !known {
				miss("core 没有给出这个开关此刻的状态(flipFlags 里没有它)")
				continue
			}
			data := []byte(flipFlagOffSource)
			if on {
				data = []byte(flipFlagOnSource)
			}
			if old, err := os.ReadFile(s.Path); err == nil && string(old) == string(data) {
				rep.Kept = append(rep.Kept, s.Path)
				continue
			}
			if err := writeFile(s.Path, data); err != nil {
				miss(err.Error())
				continue
			}
			rep.Written = append(rep.Written, s.Path)
		default:
			if !geodata.ValidTag(s.Tag) {
				// 用户规则集链接编成的 list-*:由 ListFiles.Sync 在生成配置前落盘,这里只确认文件在
				if hasSRS(s.Path) {
					rep.Kept = append(rep.Kept, s.Path)
				} else {
					miss("用户规则集链接的 .srs 还没有生成(拉取失败或没有走部署流程的规则集准备)")
				}
				continue
			}
			if s.Format != "binary" {
				miss("格式应为 binary,配置里是 " + s.Format)
				continue
			}
			changed, err := f.copyGeo(s.Tag, s.Path)
			switch {
			case err != nil:
				miss(err.Error())
			case changed:
				rep.Written = append(rep.Written, s.Path)
			default:
				rep.Kept = append(rep.Kept, s.Path)
			}
		}
	}
	return rep, nil
}

// WriteFlipFlags 只重写 cfg 里的热切换开关文件(obflip-<id> / obflip-fallback),内容按 flips 取开 / 关,
// 内容没变不动。运行时用户改了节点选择,开关要跟着翻面,不用重新部署也不重启内核
// (sing-box 对本地规则集文件的改动会自己重新加载,已在 1.14.4 上实测:原子改名和原地覆写都生效)。
// 返回实际改写了的文件路径。flips 里没有的 tag 不动(不知道状态就不猜)。
// FlipFlagFiles 返回 cfg 里所有热切换开关文件的路径(用于翻面失败时整份恢复)。
func FlipFlagFiles(cfg map[string]any) []string {
	var out []string
	for _, s := range LocalSets(cfg) {
		if Classify(s) == KindFlipFlag && s.Format == "source" && s.Path != "" {
			out = append(out, s.Path)
		}
	}
	return out
}

func (f Files) WriteFlipFlags(cfg map[string]any, flips map[string]bool) ([]string, error) {
	changed := []string{}
	type pendingWrite struct {
		path string
		data []byte
	}
	var pending []pendingWrite
	for _, s := range LocalSets(cfg) {
		if Classify(s) != KindFlipFlag || s.Format != "source" {
			continue
		}
		on, known := flips[s.Tag]
		if !known {
			continue
		}
		data := []byte(flipFlagOffSource)
		if on {
			data = []byte(flipFlagOnSource)
		}
		if old, err := os.ReadFile(s.Path); err == nil && string(old) == string(data) {
			continue
		}
		pending = append(pending, pendingWrite{path: s.Path, data: data})
	}
	if len(pending) == 0 {
		return changed, nil
	}
	paths := make([]string, 0, len(pending))
	for _, p := range pending {
		paths = append(paths, p.path)
	}
	snaps := store.CaptureFiles(paths...)
	for _, p := range pending {
		if err := writeFile(p.path, p.data); err != nil {
			_ = store.RestoreFiles(snaps)
			return []string{}, fmt.Errorf("%s: %w", filepath.Base(p.path), err)
		}
		changed = append(changed, p.path)
	}
	return changed, nil
}

// directHostLists 从 core 返回的 directHosts({domains, cidrs} 或 null)取出两份名单。
func directHostLists(v any) (domains, cidrs []string) {
	m, _ := v.(map[string]any)
	pick := func(key string) []string {
		list, _ := m[key].([]any)
		out := []string{}
		for _, x := range list {
			if s, ok := x.(string); ok && s != "" {
				out = append(out, s)
			}
		}
		return out
	}
	return pick("domains"), pick("cidrs")
}

type ruleSetSource struct {
	Version int              `json:"version"`
	Rules   []map[string]any `json:"rules"`
}

func marshalSource(rule map[string]any) ([]byte, error) {
	return json.Marshal(ruleSetSource{Version: ruleSetSourceVersion, Rules: []map[string]any{rule}})
}

// nodeDirectSource 生成 obnode-direct / obnode-direct-ip 的源码 JSON;名单为空时用占位。
func nodeDirectSource(tag string, domains, cidrs []string) ([]byte, error) {
	switch tag {
	case nodeDirectDomainTag:
		if len(domains) == 0 {
			domains = []string{placeholderDomain}
		}
		return marshalSource(map[string]any{"domain": domains})
	case nodeDirectIPTag:
		if len(cidrs) == 0 {
			cidrs = []string{placeholderCIDR4}
		}
		return marshalSource(map[string]any{"ip_cidr": cidrs})
	}
	return nil, fmt.Errorf("不认识的 node-direct 规则集 %q", tag)
}

func writeFile(path string, data []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return fmt.Errorf("创建目录失败: %w", err)
	}
	if err := store.WriteFileAtomic(path, data, 0o600); err != nil {
		return fmt.Errorf("写文件失败: %w", err)
	}
	return nil
}

// writeBypassSet 写一份 obflip-byp-<tag>(tun 的 route_exclude_address_set):
//   - 旁路结论点头、没扣过地址 → 原 geoip 集合的拷贝(内容就是规则库里的那份 .srs);
//   - 点头、扣过 → 按剩下的网段编一份新的(扣掉的是 FakeIP 池 / 前面规则重叠的段 / 地址空间最后一个地址);
//   - 没点头(或这次部署没有结论)→ 占位。
//
// 占位是用已安装的内核编的(二进制格式版本与它一致),内容没变时不动文件。
func (f Files) writeBypassSet(ctx context.Context, lib *geodata.Library, tag, path string) (bool, error) {
	full, trimmed := false, []string(nil)
	if f.Bypass != nil {
		full, trimmed = f.Bypass.Approved(tag)
	}
	if !full {
		return f.writePlaceholderSRS(ctx, path)
	}
	if len(trimmed) > 0 {
		src, err := marshalSource(map[string]any{"ip_cidr": trimmed})
		if err != nil {
			return false, err
		}
		return compileSRS(ctx, f.SingBox, path, src, tag+".json")
	}
	if lib == nil {
		return false, fmt.Errorf("没有配置规则库目录(-geo-dir),没法放入 %s", tag)
	}
	return f.copyGeo(tag, path)
}

// writePlaceholderSRS 写一份空集合的占位:规则集不能真空,内核不建集合,之后再填就报错。
// 内容没变时返回 changed=false(不白改文件、也不白让内核重载)。
func (f Files) writePlaceholderSRS(ctx context.Context, path string) (bool, error) {
	src, err := marshalSource(map[string]any{"ip_cidr": []string{placeholderCIDR4, placeholderCIDR6}})
	if err != nil {
		return false, err
	}
	return compileSRS(ctx, f.SingBox, path, src, "placeholder.json")
}

// compileSRS 把规则集源码 JSON 编成 .srs,原子放到 path。已有的文件内容完全相同则不改写(changed=false)。
// label 用来替换错误信息里的临时文件路径。
func compileSRS(ctx context.Context, singBox, path string, src []byte, label string) (changed bool, err error) {
	bin := singBox
	if bin == "" {
		bin = "sing-box"
	}
	exe, err := exec.LookPath(bin)
	if err != nil {
		return false, ErrNoSingBox
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return false, fmt.Errorf("创建目录失败: %w", err)
	}
	in, err := os.CreateTemp(dir, ".compile-*.json")
	if err != nil {
		return false, fmt.Errorf("创建临时文件失败: %w", err)
	}
	inName := in.Name()
	defer os.Remove(inName)
	if _, err := in.Write(src); err != nil {
		in.Close()
		return false, fmt.Errorf("写临时文件失败: %w", err)
	}
	if err := in.Close(); err != nil {
		return false, err
	}
	outName := inName + ".srs"
	defer os.Remove(outName)

	cctx, cancel := context.WithTimeout(ctx, compileTimeout)
	defer cancel()
	cmd := exec.CommandContext(cctx, exe, "rule-set", "compile", "--output", outName, inName)
	lw := &limitedWriter{max: maxCheckOut}
	cmd.Stdout, cmd.Stderr = lw, lw
	if err := cmd.Run(); err != nil {
		if ctx.Err() != nil {
			return false, ctx.Err()
		}
		if cctx.Err() != nil {
			return false, fmt.Errorf("sing-box rule-set compile 超时(%s)", compileTimeout)
		}
		var ee *exec.ExitError
		if errors.As(err, &ee) {
			msg := strings.TrimSpace(lw.buf.String())
			if msg == "" {
				msg = ee.Error()
			}
			return false, fmt.Errorf("sing-box rule-set compile 失败: %s", strings.ReplaceAll(msg, inName, label))
		}
		return false, fmt.Errorf("运行 sing-box 失败: %w", err)
	}
	data, err := os.ReadFile(outName)
	if err != nil {
		return false, fmt.Errorf("读编译结果失败: %w", err)
	}
	if len(data) == 0 {
		return false, errors.New("sing-box rule-set compile 没有产出文件")
	}
	if old, err := os.ReadFile(path); err == nil && string(old) == string(data) {
		return false, nil
	}
	if err := writeFile(path, data); err != nil {
		return false, err
	}
	return true, nil
}

// copyGeo 把规则库里的 <tag>.srs 拷到 dst(拷贝而不是软链:规则库目录可能在别的分区、随升级替换,
// 软链断了内核会起不来)。dst 已存在且内容完全相同则不动,返回 changed=false。
// 只做文件头检查("SRS"),不解码:解码是 sing-box check 的事,出错会在校验阶段暴露。
func (f Files) copyGeo(tag, dst string) (changed bool, err error) {
	if f.Geo == nil {
		return false, errors.New("没有配置规则库目录(-geo-dir),没法放入 " + tag)
	}
	// 按需从 geodata.tar.gz 解到 <data>/geo-cache/<tag>.srs(校验 sha256);配置里的规则集路径就是它。
	src, perr := f.Geo.Path(tag)
	if perr != nil {
		return false, errors.New("规则库里没有分类 " + tag)
	}
	fi, err := os.Stat(src)
	if err != nil || !fi.Mode().IsRegular() {
		return false, errors.New("规则库里没有分类 " + tag)
	}
	if fi.Size() > maxGeoCopy {
		return false, fmt.Errorf("规则库里的 %s 太大(超过 %d MiB)", tag, maxGeoCopy>>20)
	}
	if same, _ := sameFile(src, dst); same {
		return false, nil // 目标就是规则库里的那个文件(规则集目录直接指向规则库)
	}
	data, err := os.ReadFile(src)
	if err != nil {
		return false, fmt.Errorf("读规则库里的 %s 失败: %w", tag, err)
	}
	if len(data) < len(srsMagic)+1 || string(data[:len(srsMagic)]) != srsMagic {
		return false, fmt.Errorf("规则库里的 %s 不是有效的 .srs 文件", tag)
	}
	if old, err := os.ReadFile(dst); err == nil && string(old) == string(data) {
		return false, nil
	}
	if err := writeFile(dst, data); err != nil {
		return false, err
	}
	return true, nil
}

func sameFile(a, b string) (bool, error) {
	fa, err := os.Stat(a)
	if err != nil {
		return false, err
	}
	fb, err := os.Stat(b)
	if err != nil {
		return false, err
	}
	return os.SameFile(fa, fb), nil
}

// hasSRS 报告 path 是不是一个文件头合格的 .srs。
func hasSRS(path string) bool {
	f, err := os.Open(path)
	if err != nil {
		return false
	}
	defer f.Close()
	head := make([]byte, len(srsMagic)+1)
	n, _ := f.Read(head)
	return n == len(head) && string(head[:len(srsMagic)]) == srsMagic
}

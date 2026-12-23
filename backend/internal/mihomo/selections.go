package mihomo

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/timeflysoon/Open-Box/backend/internal/kernelhttp"
)

// 面板里「各节点组此刻选中哪个节点」的来源与存法(双内核 3e-5 的 selections 入参)。
//
// 上游 v0.1.462 的 Node 服务端是这么取的(`St` / `Pr` / `io`,见 panel/server/index.mjs):
//  1. 优先问正在运行的 Mihomo 要(`GET /proxies` 里每个组件的 `now`),这是用户在面板 / 客户端里改过的实时选择;
//  2. 实时读不到(内核没在跑、不是 Mihomo、鉴权失败)就用上次切换成功后留下的快照;
//  3. 两者都没有就是空——装配时按组里的默认第一项走。
//
// 这里只做读与存;把选中项套到组上由 ApplySelections 做,写快照由切换流程成功后调 SelectionsStore.Set。

// SelectionsKey 是选中项快照在存储里的名字(与其它面板数据一样落成一个 JSON 文件)。
const SelectionsKey = "selections"

// MihomoControllerAddr 是装配时写进 mihomo.yaml 的控制接口地址(3e-5 的 `external-controller`)。
const MihomoControllerAddr = "127.0.0.1:9095"

// SelectionsStorage 是快照的存储(backend 的 *store.Store 满足)。
type SelectionsStorage interface {
	Load(name string, v any) (bool, error)
	Save(name string, v any) error
}

// SelectionsStore 存取选中项快照({组名: 节点名})。
type SelectionsStore struct{ Store SelectionsStorage }

// Get 读快照。没有、读不出来、内容不是对象都返回空 map(不报错:选中项坏了不该挡住装配)。
func (s SelectionsStore) Get() map[string]any {
	out := map[string]any{}
	if s.Store == nil {
		return out
	}
	var raw map[string]any
	ok, err := s.Store.Load(SelectionsKey, &raw)
	if err != nil || !ok {
		return out
	}
	for k, v := range raw {
		if strings.HasPrefix(k, "__uf:") {
			continue
		}
		if name, ok := v.(string); ok && k != "" && name != "" {
			out[k] = name
		}
	}
	return out
}

// Set 写快照。只留字符串值(与 Get 一致);空的选择也照样写,表示「现在没有选中项」。
func (s SelectionsStore) Set(sel map[string]any) error {
	if s.Store == nil {
		return errors.New("没有选中项存储")
	}
	out := make(map[string]any, len(sel))
	for k, v := range sel {
		if strings.HasPrefix(k, "__uf:") {
			continue
		}
		if name, ok := v.(string); ok && k != "" && name != "" {
			out[k] = name
		}
	}
	return s.Store.Save(SelectionsKey, out)
}

// ControllerSelections 问正在运行的 Mihomo 要各组此刻的选择(GET /proxies,取每个组件的 now)。
// 控制接口连不上、返回格式不对都返回 error,由调用方决定退到快照。
func ControllerSelections(ctx context.Context, addr, secret string) (map[string]string, error) {
	if strings.TrimSpace(addr) == "" {
		return nil, errors.New("没有控制接口地址")
	}
	cctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	u := url.URL{Scheme: "http", Host: addr, Path: "/proxies"}
	req, err := http.NewRequestWithContext(cctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return nil, err
	}
	if secret != "" {
		req.Header.Set("Authorization", "Bearer "+secret)
	}
	resp, err := kernelhttp.Do(req)
	if err != nil {
		return nil, errors.New("控制接口连不上(内核没在运行?)")
	}
	body, rerr := kernelhttp.ReadBody(resp, 32<<20)
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("控制接口返回 %d", resp.StatusCode)
	}
	if rerr != nil {
		return nil, errors.New("控制接口的返回格式不对")
	}
	return ParseControllerSelections(bytes.NewReader(body))
}

// ParseControllerSelections 从 `GET /proxies` 的返回里取出「组名 → now」(只留 now 非空的)。
func ParseControllerSelections(r io.Reader) (map[string]string, error) {
	var doc struct {
		Proxies map[string]struct {
			Type string `json:"type"`
			Now  string `json:"now"`
		} `json:"proxies"`
	}
	if err := json.NewDecoder(r).Decode(&doc); err != nil {
		return nil, errors.New("控制接口的返回格式不对")
	}
	out := map[string]string{}
	for name, p := range doc.Proxies {
		if name != "" && p.Now != "" {
			out[name] = p.Now
		}
	}
	return out, nil
}

// SelectionsToTags 对应上游 `Pr`:Mihomo 的实时选择里,内置出站写的是 DIRECT / REJECT,
// 换成我们自己配置里的内置组名字(ApplySelections 与路由计划认的是后者)。
func SelectionsToTags(now map[string]string, b BuiltinNames) map[string]any {
	b = b.withDefaults()
	out := make(map[string]any, len(now))
	for group, pick := range now {
		if strings.HasPrefix(group, "__uf:") {
			continue
		}
		switch pick {
		case "DIRECT":
			pick = b.Direct
		case "REJECT":
			pick = b.Block
		}
		if group != "" && pick != "" {
			out[group] = pick
		}
	}
	return out
}

// RenameSelections 把快照里的旧组名迁到新组名(节点组改名后用)。
//
// 为什么需要:快照是 {组名: 节点名}。组改名之后,旧名字那条记录就再也没人读得到——
// 新组名第一次出现时按组里的默认第一项走,用户之前选的节点白丢了,还会在快照里留一条
// 永远匹配不上的垃圾。v0.1.499 把「节点组改名后节点选择仍保留」列进持久化要求。
//
// 规则:
//   - from → to 直接迁移,保留原来的节点名;
//   - 如果 to 已经有值(用户改名后又在新名字下选过),**以已有值为准**,不覆盖;
//   - 链式改名(a→b、b→c)按顺序处理,前一迁的结果会被后一迁继续带走;
//   - 返回实际改了哪些(给日志用),没有变化返回 nil。
//
// 不做的事:不校验节点名在新组里是否还存在——那是装配时 ApplySelections 的职责
// (它会在组里找不到该节点时退回默认),这里只负责「名字跟着组走」。
func RenameSelections(sel map[string]any, pairs [][2]string) map[string]any {
	if len(sel) == 0 || len(pairs) == 0 {
		return nil
	}
	out := make(map[string]any, len(sel))
	for k, v := range sel {
		out[k] = v
	}
	changed := false
	for _, p := range pairs {
		from, to := p[0], p[1]
		if from == "" || to == "" || from == to {
			continue
		}
		v, ok := out[from]
		if !ok {
			continue
		}
		delete(out, from)
		// 新名字已经有选择时保留它(用户明确选过的不被迁移覆盖)
		if _, exists := out[to]; !exists {
			out[to] = v
		}
		changed = true
	}
	if !changed {
		return nil
	}
	return out
}

// SelectionsAnyToTags 同 SelectionsToTags,输入是保存的选择快照(map[string]any)。
// 部署时内核没在跑(刚升级 / 部署一开始就停着)会退回这份快照:里面可能是 mihomo 时代的内置名
// DIRECT / REJECT,要换成当前配置里的内置组名(直连 / 拒绝),否则按「不是直连」算成走代理。
func SelectionsAnyToTags(sel map[string]any, b BuiltinNames) map[string]any {
	in := make(map[string]string, len(sel))
	for k, v := range sel {
		if s, ok := v.(string); ok {
			in[k] = s
		}
	}
	return SelectionsToTags(in, b)
}

// Package openbox 是 Open-Box 打进内核的两处小功能(open-box-patch/README.md 的 tcp10):
//
//   - 直连应答放行:内核 DNS 直连侧(dns-direct)的应答,在回给客户端之前同步写进 Open-Box 的入口放行集合
//     (inet openbox 表的 direct_answered4 / 6)。以前是面板盯内核日志、事后再写,客户端拿到地址立刻去连,
//     第一条连接总抢在写入之前,被入口按 IP(geoip-cloudflare 之类的「进内核」名单)拉进内核——按域名访问的
//     连接也就被 IP 名单判了。现在写完才放应答出去。只写「本来会被入口送进内核」的地址:tun 的
//     route_address_set 里有、route_exclude_address_set 里没有的;别的地址入口本来就放行,不用打标记(打了
//     反而让双 WAN 的 mwan3 选不了线)。开关是一个文件(环境变量 OPENBOX_DIRECT_ANSWER_FLAG 指向它):面板在
//     入口白名单模式时建、别的模式删,内核每次写之前看一眼。
//   - 连接跟踪清理:内核启动(auto_redirect 装规则之前)删掉系统连接跟踪表里带 tun 标记的记录——上一个内核
//     送进 tun 的连接,重启后照旧按旧标记进 tun、不看新名单,UDP 保活流量永远不过期;Clash API 关一条连接时
//     删掉它那条记录,关全部连接时删掉所有带 tun 标记的记录,下一个包按此刻的入口规则重新判。
package openbox

import (
	"encoding/json"
	"errors"
	"net/netip"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"go4.org/netipx"
)

const (
	// DirectAnswerFlagEnv 指向开关文件;没设这个环境变量时整个功能不启用,内核行为和上游一样
	DirectAnswerFlagEnv = "OPENBOX_DIRECT_ANSWER_FLAG"
	DirectAnswerTable   = "openbox"
	DirectAnswerSet4    = "direct_answered4"
	DirectAnswerSet6    = "direct_answered6"
	// 面板生成的直连侧解析器:dns-direct,配了备用上游时竞速用 dns-direct__alt1 ……
	DirectTransportTag = "dns-direct"
	// 集合元素的超时:按应答的 TTL,至少 15 分钟(短 TTL 也别频繁掉出集合),最多 24 小时——终端按 TTL 缓存解析结果
	// (Windows 默认最多缓存一天),元素要和缓存活得一样久,不然缓存还在、元素先到期,连接又被拉进内核(tcp11 之前
	// 上限是 2 小时,正式路由器上 a.nel.cloudflare.com 的 TTL 是 13 小时)。和面板 system/direct-answer-bypass.mjs 的
	// elementTimeoutSec 一致
	DirectAnswerMinTimeout = 15 * time.Minute
	DirectAnswerMaxTimeout = 24 * time.Hour
	// 存档:内核退出时把还没到期的元素写进开关文件同目录的这个文件,下次启动装好入口规则后按剩余时间写回去、读完就删
	// (入口规则每次起内核都重建,集合是空的;终端手里的缓存地址却还能用很久,不存档的话重启后这些连接全进内核)
	DirectAnswerStateName = "direct-answer.state"
	// sing-tun 的 auto_redirect 输入标记(送进 tun 的连接在连接跟踪上记这个值)
	DefaultTunInputMark uint32 = 0x2023
)

// IsDirectTransport:这台解析器是不是面板生成的直连侧解析器
func IsDirectTransport(tag string) bool {
	return tag == DirectTransportTag || strings.HasPrefix(tag, DirectTransportTag+"__")
}

// DirectAnswerTimeout:按应答的 TTL 算集合元素的超时
func DirectAnswerTimeout(ttl uint32) time.Duration {
	timeout := time.Duration(ttl) * time.Second
	if timeout < DirectAnswerMinTimeout {
		return DirectAnswerMinTimeout
	}
	if timeout > DirectAnswerMaxTimeout {
		return DirectAnswerMaxTimeout
	}
	return timeout
}

// directAnswerLeaseWindow 计算本次写入集合的实际超时与免刷新最小剩余有效期:
//   - 短 TTL (<= 7.5m):保持 writeTimeout = 15m, minRemaining = 7.5m;
//   - 中长 TTL (> 7.5m):在原始 TTL 之上增加有界缓冲余量 slack = clamp(rawTTL/8, 1m, 15m),
//     且要求现有剩余时间 >= minRemaining 才跳过刷新,保证终端按新应答 TTL 缓存期间放行元素绝不提前过期,
//     同时避免权威上游返回恒定长 TTL 时逐包触发 netlink 重写。
func directAnswerLeaseWindow(ttl uint32) (writeTimeout, minRemaining time.Duration) {
	base := DirectAnswerTimeout(ttl)
	rawTTL := time.Duration(ttl) * time.Second
	if rawTTL > DirectAnswerMaxTimeout {
		rawTTL = DirectAnswerMaxTimeout
	}
	if rawTTL <= DirectAnswerMinTimeout/2 {
		return base, base / 2
	}
	slack := rawTTL / 8
	if slack < time.Minute {
		slack = time.Minute
	} else if slack > 15*time.Minute {
		slack = 15 * time.Minute
	}
	writeTimeout = rawTTL + slack
	if writeTimeout < base {
		writeTimeout = base
	}
	if writeTimeout > DirectAnswerMaxTimeout {
		writeTimeout = DirectAnswerMaxTimeout
	}
	// A lease capped at 24h has no spare slack. Do not skip a renewal
	// when the remaining kernel timeout cannot cover the new DNS answer.
	minRemaining = max(base/2, rawTTL)
	return writeTimeout, minRemaining
}

// 私网 / 回环 / 组播 / 运营商内网 / 基准测试段(FakeIP 在这里):不是「直连站的公网地址」,入口本来就不送进内核
var skipPrefixes = []netip.Prefix{
	netip.MustParsePrefix("0.0.0.0/8"),
	netip.MustParsePrefix("100.64.0.0/10"),
	netip.MustParsePrefix("198.18.0.0/15"),
	netip.MustParsePrefix("255.255.255.255/32"),
}

// IsBypassableAddress:可以写进放行集合的地址
func IsBypassableAddress(addr netip.Addr) bool {
	addr = addr.Unmap()
	if !addr.IsValid() || addr.IsUnspecified() || addr.IsLoopback() || addr.IsMulticast() ||
		addr.IsLinkLocalUnicast() || addr.IsLinkLocalMulticast() || addr.IsPrivate() {
		return false
	}
	for _, prefix := range skipPrefixes {
		if prefix.Contains(addr) {
			return false
		}
	}
	return true
}

type routeSets struct {
	include []*netipx.IPSet
	exclude []*netipx.IPSet
}

var currentRouteSets atomic.Pointer[routeSets]

// SetRouteAddressSets 由 tun 入站在装好 / 更新 auto_redirect 的名单时登记。include 为空 = tun 没设 route_address_set,
// 全部地址都进内核;exclude 为空 = 没有旁路名单。tcp12 起两个都空也照样登记(以前当成「没有 auto_redirect」);
// tun 关了用 ClearRouteAddressSets
func SetRouteAddressSets(include []*netipx.IPSet, exclude []*netipx.IPSet) {
	currentRouteSets.Store(&routeSets{
		include: append([]*netipx.IPSet(nil), include...),
		exclude: append([]*netipx.IPSet(nil), exclude...),
	})
}

// ClearRouteAddressSets:tun 关了 / 没有 auto_redirect 了,之后谁也不算进内核
func ClearRouteAddressSets() { currentRouteSets.Store(nil) }

func containsAddr(sets []*netipx.IPSet, addr netip.Addr) bool {
	for _, set := range sets {
		if set != nil && set.Contains(addr) {
			return true
		}
	}
	return false
}

// WouldEnterKernel:入口此刻会不会把发往这个地址的连接送进内核。和 sing-tun 的 nft 规则同一个判法:
// 设了 route_address_set 时不在里面的直接放行,在 route_exclude_address_set 里的也放行。没设 route_address_set
// = 全部进内核,只看旁路名单(tcp11 把空的 include 当成「都不进」,tcp12 改成和 sing-tun 一致)。面板生成的配置
// 开 auto_redirect 时总带 route_address_set,黑名单入口里那份 obflip-need-all 是 0.0.0.0/0 + ::/0,碰不到这个差别;
// 这里是防别的配置写法。没登记过就当不会
func WouldEnterKernel(addr netip.Addr) bool {
	sets := currentRouteSets.Load()
	if sets == nil {
		return false
	}
	addr = addr.Unmap()
	if len(sets.include) > 0 && !containsAddr(sets.include, addr) {
		return false
	}
	return !containsAddr(sets.exclude, addr)
}

var tunInputMark atomic.Uint32

// SetTunInputMark 由 tun 入站登记它实际用的输入标记
func SetTunInputMark(mark uint32) { tunInputMark.Store(mark) }

// TunInputMark:送进 tun 的连接在连接跟踪上的标记
func TunInputMark() uint32 {
	if mark := tunInputMark.Load(); mark != 0 {
		return mark
	}
	return DefaultTunInputMark
}

// DirectAnswer:一条应答记录里的地址和它的 TTL
type DirectAnswer struct {
	Addr netip.Addr
	TTL  uint32
}

// DirectAnswerStatePath:存档文件的路径(和开关文件同目录)
func DirectAnswerStatePath(flagPath string) string {
	return filepath.Join(filepath.Dir(flagPath), DirectAnswerStateName)
}

type directAnswerState struct {
	// 写存档时开关文件的内容。面板在分流设置改过、站点集从直连切到代理 / 拒绝时会换一把钥匙(同时清空集合),
	// 钥匙对不上的存档不恢复
	Key     string              `json:"key"`
	SavedAt int64               `json:"savedAt"`
	Entries []directAnswerEntry `json:"entries"`
}

type directAnswerEntry struct {
	Addr    string `json:"addr"`
	Expires int64  `json:"expires"`
}

func encodeDirectAnswerState(key string, now time.Time, added map[netip.Addr]time.Time) ([]byte, error) {
	state := directAnswerState{Key: key, SavedAt: now.Unix()}
	for addr, expiry := range added {
		if expiry.Sub(now) >= time.Minute {
			state.Entries = append(state.Entries, directAnswerEntry{Addr: addr.String(), Expires: expiry.Unix()})
		}
	}
	return json.Marshal(state)
}

// restorableEntries:存档里此刻还能恢复的地址和到期时间。钥匙对不上、存档时间比现在还晚(刚开机、时钟还没对上)、
// 剩不到一分钟的都不要;剩余时间超过上限的按上限算
func restorableEntries(data []byte, key string, now time.Time) map[netip.Addr]time.Time {
	var state directAnswerState
	if json.Unmarshal(data, &state) != nil || state.Key != key || state.SavedAt > now.Unix()+60 {
		return nil
	}
	out := make(map[netip.Addr]time.Time, len(state.Entries))
	for _, entry := range state.Entries {
		addr, err := netip.ParseAddr(entry.Addr)
		if err != nil || !IsBypassableAddress(addr) {
			continue
		}
		expiry := time.Unix(entry.Expires, 0)
		remaining := expiry.Sub(now)
		if remaining < time.Minute {
			continue
		}
		if remaining > DirectAnswerMaxTimeout {
			expiry = now.Add(DirectAnswerMaxTimeout)
		}
		out[addr.Unmap()] = expiry
	}
	return out
}

// directAnswersToPrune:放行记录里此刻入口已经不会送进内核的地址(站点集从代理 / 拒绝切回直连,它的 geoip 离开了
// 进内核名单)。已经到期的顺手从记录里删掉、不算在内;要删的由调用方删完集合元素再从记录里删
func directAnswersToPrune(added map[netip.Addr]time.Time, now time.Time, entersKernel func(netip.Addr) bool) []netip.Addr {
	var prune []netip.Addr
	for addr, expiry := range added {
		if !expiry.After(now) {
			delete(added, addr)
			continue
		}
		if !entersKernel(addr) {
			prune = append(prune, addr)
		}
	}
	return prune
}

const (
	directAnswerFlagCacheTTL        = time.Second
	directAnswerNFTBackoff          = 5 * time.Second
	directAnswerMaxEntries          = 50000
	directAnswerHeapCompactLimit    = 2 * directAnswerMaxEntries
	directAnswerUntrackedProbeSteps = 16
	directAnswerMaxDeleteLookups    = 256
)

type directAnswerItem struct {
	evict   netip.Addr // delete in the same nftables transaction as the new element
	addr    netip.Addr
	timeout time.Duration
}

// Flush can wrap several ACK errors in errors.Join. A missing element in one
// family must never hide a permission, buffer or other failure in the other.
func directAnswerMissingOnly(err error) bool {
	switch e := err.(type) {
	case interface{ Unwrap() []error }:
		causes := e.Unwrap()
		for _, cause := range causes {
			if !directAnswerMissingOnly(cause) {
				return false
			}
		}
		return len(causes) > 0
	case interface{ Unwrap() error }:
		return directAnswerMissingOnly(e.Unwrap())
	default:
		return errors.Is(err, syscall.ENOENT)
	}
}

// A delete may race expiry or an external flush. Only drop keys confirmed
// absent. Keep all surviving evictions and renewals in the same transaction
// as the original additions. The caller reopens both sets before retrying.
func retryDirectAnswerDeletes[T any](cause error, del4, del6 []T, lookup func(bool, T) error, retry func([]T, []T) error) error {
	n := len(del4) + len(del6)
	if n == 0 || n > directAnswerMaxDeleteLookups || !directAnswerMissingOnly(cause) {
		return cause
	}
	keys := [2][]T{del4, del6}
	for i, family := range keys {
		kept := family[:0]
		for _, key := range family {
			if err := lookup(i == 1, key); err == nil {
				kept = append(kept, key)
			} else if !directAnswerMissingOnly(err) {
				return err
			}
		}
		keys[i] = kept
	}
	if len(keys[0])+len(keys[1]) == n {
		return cause
	}
	return retry(keys[0], keys[1])
}

type directAnswerHeapItem struct {
	addr        netip.Addr
	expiresNano int64
}

type directAnswerMinHeap []directAnswerHeapItem

func (h *directAnswerMinHeap) push(item directAnswerHeapItem) {
	*h = append(*h, item)
	s := *h
	i := len(s) - 1
	for i > 0 {
		parent := (i - 1) / 2
		if s[parent].expiresNano <= s[i].expiresNano {
			break
		}
		s[parent], s[i] = s[i], s[parent]
		i = parent
	}
}

func (h *directAnswerMinHeap) pop() directAnswerHeapItem {
	s := *h
	last := len(s) - 1
	top := s[0]
	s[0] = s[last]
	s[last] = directAnswerHeapItem{}
	s = s[:last]
	*h = s
	if len(s) > 1 {
		s.siftDown(0)
	}
	return top
}

func (h directAnswerMinHeap) siftDown(i int) {
	n := len(h)
	for {
		left := 2*i + 1
		if left >= n {
			break
		}
		smallest := left
		if right := left + 1; right < n && h[right].expiresNano < h[left].expiresNano {
			smallest = right
		}
		if h[i].expiresNano <= h[smallest].expiresNano {
			break
		}
		h[i], h[smallest] = h[smallest], h[i]
		i = smallest
	}
}

func (h *directAnswerMinHeap) rebuildFrom(added map[netip.Addr]time.Time) {
	s := (*h)[:0]
	if cap(s) < len(added) {
		s = make(directAnswerMinHeap, 0, len(added))
	}
	for addr, exp := range added {
		s = append(s, directAnswerHeapItem{addr: addr, expiresNano: exp.UnixNano()})
	}
	for i := len(s)/2 - 1; i >= 0; i-- {
		s.siftDown(i)
	}
	*h = s
}

// directAnswerCore holds platform-independent flag caching, deduplication,
// NFT failure backoff, and reset-epoch TOCTOU validation shared by the Linux
// nftables writer and cross-platform unit tests.
type directAnswerCore struct {
	access    sync.Mutex
	flagPath  string
	statePath string
	// 开关文件的内容:面板换钥匙(清空过集合)时这里对不上,写过的记录作废
	flagKey         string
	flagCheckedAt   time.Time
	flagEnabled     bool
	nftBackoffUntil time.Time
	lastNFTErr      error
	resetEpoch      atomic.Uint64
	// 写过的地址 → 集合里那个元素的到期时间。同一地址在剩余有效期足以覆盖新应答 TTL 时不重写;不够时删了重加
	// (nft 对已存在的元素再加一次不会刷新超时)
	added    map[netip.Addr]time.Time
	expiries directAnswerMinHeap
}

func newDirectAnswerCore(flagPath string) *directAnswerCore {
	c := &directAnswerCore{}
	c.init(flagPath)
	return c
}

func (c *directAnswerCore) init(flagPath string) {
	c.flagPath = flagPath
	if flagPath != "" {
		c.statePath = DirectAnswerStatePath(flagPath)
	}
}

func (c *directAnswerCore) epoch() uint64 {
	return c.resetEpoch.Load()
}

// syncFlagLocked 读开关文件:不在 → 关着(记录作废);内容变了 → 面板换过钥匙(期间清空过集合),记录作废。
// 热路径(force=false)带 1s TTL 缓存,避免每条 DNS 应答都同步读盘;控制面(force=true)强制读最新状态。
func (c *directAnswerCore) syncFlagLocked(now time.Time, force bool, readFile func(string) ([]byte, error)) bool {
	if !force && !c.flagCheckedAt.IsZero() && !now.Before(c.flagCheckedAt) && now.Sub(c.flagCheckedAt) < directAnswerFlagCacheTTL {
		return c.flagEnabled
	}
	data, err := readFile(c.flagPath)
	c.flagCheckedAt = now
	if err != nil {
		c.flagEnabled = false
		c.added = nil
		c.expiries = nil
		c.flagKey = ""
		c.nftBackoffUntil = time.Time{}
		c.lastNFTErr = nil
		return false
	}
	key := string(data)
	if c.added == nil || key != c.flagKey {
		c.flagKey = key
		c.added = make(map[netip.Addr]time.Time)
		c.expiries = c.expiries[:0]
		c.nftBackoffUntil = time.Time{}
		c.lastNFTErr = nil
	}
	c.flagEnabled = true
	return true
}

func (c *directAnswerCore) pendingItemsLocked(items []directAnswerItem, candidates []DirectAnswer, now time.Time) []directAnswerItem {
	var dedupBuf [8]DirectAnswer
	dedup := dedupBuf[:0]
	if len(candidates) <= len(dedupBuf) {
		for _, answer := range candidates {
			found := false
			for i := range dedup {
				if dedup[i].Addr == answer.Addr {
					if answer.TTL > dedup[i].TTL {
						dedup[i].TTL = answer.TTL
					}
					found = true
					break
				}
			}
			if !found {
				dedup = append(dedup, answer)
			}
		}
	} else {
		idxByAddr := make(map[netip.Addr]int, len(candidates))
		dedup = make([]DirectAnswer, 0, len(candidates))
		for _, answer := range candidates {
			if idx, ok := idxByAddr[answer.Addr]; ok {
				if answer.TTL > dedup[idx].TTL {
					dedup[idx].TTL = answer.TTL
				}
			} else {
				idxByAddr[answer.Addr] = len(dedup)
				dedup = append(dedup, answer)
			}
		}
	}

	halfMin := DirectAnswerMinTimeout / 2
	for _, answer := range dedup {
		writeTimeout, minRemaining := directAnswerLeaseWindow(answer.TTL)
		if expiry, loaded := c.added[answer.Addr]; loaded {
			rem := expiry.Sub(now)
			rawTTL := time.Duration(answer.TTL) * time.Second
			if rawTTL <= halfMin {
				if rem > minRemaining {
					continue
				}
			} else if rem >= minRemaining {
				continue
			}
		}
		items = append(items, directAnswerItem{addr: answer.Addr, timeout: writeTimeout})
	}
	return items
}

func itemsContainAddr(items []directAnswerItem, addr netip.Addr) bool {
	for i := range items {
		if items[i].addr == addr {
			return true
		}
	}
	return false
}

// Plan capacity evictions before touching nftables. Popping an active heap
// entry must never silently drop tracking for a still-installed address.
func (c *directAnswerCore) writeBatchLocked(items []directAnswerItem, now time.Time, flush func([]directAnswerItem, time.Time) error) (int, error) {
	if len(items) > directAnswerMaxEntries {
		items = items[:directAnswerMaxEntries]
	}
	c.expireLocked(now)
	if len(c.added)+len(items) <= directAnswerMaxEntries {
		return c.commitWriteLocked(items, now, flush(items, now))
	}
	free := max(0, directAnswerMaxEntries-len(c.added))
	var popped []directAnswerHeapItem
	var protected map[netip.Addr]bool
	if len(items) > 16 {
		protected = make(map[netip.Addr]bool, len(items))
		for _, item := range items {
			protected[item.addr] = true
		}
	}
	inBatch := func(addr netip.Addr) bool {
		if protected != nil {
			return protected[addr]
		}
		return itemsContainAddr(items, addr)
	}
	restore := func() {
		for _, v := range popped {
			c.expiries.push(v)
		}
	}
	for i := range items {
		if _, ok := c.added[items[i].addr]; ok {
			continue
		}
		if free > 0 {
			free--
			continue
		}
		for len(c.expiries) > 0 {
			top := c.expiries.pop()
			if cur, ok := c.added[top.addr]; !ok || cur.UnixNano() != top.expiresNano {
				continue
			}
			popped = append(popped, top)
			if !inBatch(top.addr) {
				items[i].evict = top.addr
				break
			}
		}
		// Imported state can predate the expiry heap. Bound the fallback scan.
		if !items[i].evict.IsValid() {
			steps := 0
			for addr := range c.added {
				steps++
				if !inBatch(addr) {
					taken := false
					for _, prev := range items[:i] {
						if prev.evict == addr {
							taken = true
							break
						}
					}
					if !taken {
						items[i].evict = addr
						break
					}
				}
				if steps >= directAnswerUntrackedProbeSteps {
					break
				}
			}
		}
		if !items[i].evict.IsValid() {
			restore()
			return 0, errors.New("no available direct answer slot")
		}
	}
	err := flush(items, now)
	if err != nil {
		restore()
	}
	return c.commitWriteLocked(items, now, err)
}

func (c *directAnswerCore) expireLocked(now time.Time) {
	if len(c.added) == 0 && len(c.expiries) > 0 {
		c.expiries = c.expiries[:0]
	}

	nowNano := now.UnixNano()
	// 1. 弹出最小堆顶所有已到期条目。
	for len(c.expiries) > 0 && c.expiries[0].expiresNano <= nowNano {
		top := c.expiries.pop()
		if cur, ok := c.added[top.addr]; ok && cur.UnixNano() == top.expiresNano {
			delete(c.added, top.addr)
		}
	}

}
func (c *directAnswerCore) commitWriteLocked(items []directAnswerItem, now time.Time, err error) (int, error) {
	if err != nil {
		c.nftBackoffUntil = now.Add(directAnswerNFTBackoff)
		c.lastNFTErr = err
		return 0, err
	}
	c.nftBackoffUntil = time.Time{}
	c.lastNFTErr = nil

	c.expireLocked(now)
	for _, item := range items {
		if item.evict.IsValid() {
			delete(c.added, item.evict)
		}
	}
	// 记录本次写入并压入惰性最小堆。
	for i := range items {
		if _, exists := c.added[items[i].addr]; !exists && len(c.added) >= directAnswerMaxEntries && !items[i].evict.IsValid() {
			return i, errors.New("direct answer capacity not reserved")
		}
		exp := now.Add(items[i].timeout)
		c.added[items[i].addr] = exp
		c.expiries.push(directAnswerHeapItem{addr: items[i].addr, expiresNano: exp.UnixNano()})
	}

	// 当重复续期累积的旧堆节点使堆长超过 2*50000 时原地 O(N) 紧缩一次(均摊 O(1))。
	if len(c.expiries) > directAnswerHeapCompactLimit {
		c.expiries.rebuildFrom(c.added)
	}
	return len(items), nil
}

func (c *directAnswerCore) recordWith(
	answers []DirectAnswer,
	now time.Time,
	epoch uint64,
	checkEpoch bool,
	readFile func(string) ([]byte, error),
	flush func(items []directAnswerItem, now time.Time) error,
) (int, error) {
	if c.flagPath == "" || len(answers) == 0 {
		return 0, nil
	}
	// 先挑出入口会送进内核的地址:大多数应答一个都没有,不用去抢锁或读开关文件
	var candBuf [8]DirectAnswer
	candidates := candBuf[:0]
	for _, answer := range answers {
		addr := answer.Addr.Unmap()
		if IsBypassableAddress(addr) && WouldEnterKernel(addr) {
			candidates = append(candidates, DirectAnswer{Addr: addr, TTL: answer.TTL})
		}
	}
	if len(candidates) == 0 {
		return 0, nil
	}
	c.access.Lock()
	defer c.access.Unlock()
	if checkEpoch && c.resetEpoch.Load() != epoch {
		return 0, nil
	}
	// 1s TTL 缓存保护下绝不每包读盘；超过 1s 最多重读一次以感知面板换钥匙/清空集合
	if !c.syncFlagLocked(now, false, readFile) {
		return 0, nil
	}
	// 优先过滤已在 added 中且剩余有效期足以覆盖新应答 TTL 的地址，全命中时直接返回不做 netlink
	var itemBuf [8]directAnswerItem
	items := c.pendingItemsLocked(itemBuf[:0], candidates, now)
	if len(items) == 0 {
		return 0, nil
	}
	if !c.nftBackoffUntil.IsZero() && now.Before(c.nftBackoffUntil) {
		return 0, c.lastNFTErr
	}
	return c.writeBatchLocked(items, now, flush)
}

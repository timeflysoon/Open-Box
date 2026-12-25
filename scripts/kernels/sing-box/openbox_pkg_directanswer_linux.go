//go:build linux

package openbox

import (
	"net/netip"
	"os"
	"time"

	"github.com/mdlayher/netlink"
	"github.com/sagernet/nftables"
)

type directAnswerWriter struct {
	directAnswerCore
	conn *nftables.Conn
	set4 *nftables.Set
	set6 *nftables.Set
}

func newDirectAnswerWriter(flagPath string) *directAnswerWriter {
	w := &directAnswerWriter{}
	w.init(flagPath)
	return w
}

var directAnswers = newDirectAnswerWriter(os.Getenv(DirectAnswerFlagEnv))

// DirectAnswersEnabled:内核启动时带了开关文件的路径(Open-Box 的服务脚本会带)
func DirectAnswersEnabled() bool { return directAnswers.flagPath != "" }

// DirectAnswerEpoch returns the current reset generation without taking any lock.
func DirectAnswerEpoch() uint64 { return directAnswers.epoch() }

// RecordDirectAnswers 把直连侧应答里、入口本来会送进内核的地址写进放行集合。同步执行,调用方拿到返回值之后
// 再把应答交给客户端。返回写进去的地址个数
func RecordDirectAnswers(answers []DirectAnswer) (int, error) {
	return directAnswers.recordWith(answers, time.Now(), 0, false, os.ReadFile, directAnswers.flushItemsLocked)
}

// RecordDirectAnswersAtEpoch records direct answers only if no ResetDirectAnswers
// occurred since epoch was observed, closing the TOCTOU window after releasing
// dns.Router.rulesAccess.RLock().
func RecordDirectAnswersAtEpoch(answers []DirectAnswer, epoch uint64) (int, error) {
	return directAnswers.recordWith(answers, time.Now(), epoch, true, os.ReadFile, directAnswers.flushItemsLocked)
}

// RestoreDirectAnswers 在内核装好入口规则之后调一次:把上一个内核留下的存档按剩余时间写回集合,读完就删。
// 钥匙对不上(分流设置改过 / 站点集从直连切到代理过)、此刻入口不会送进内核的地址都不恢复
func RestoreDirectAnswers() (int, error) {
	w := directAnswers
	if w.flagPath == "" {
		return 0, nil
	}
	w.access.Lock()
	defer w.access.Unlock()
	data, err := os.ReadFile(w.statePath)
	if err != nil {
		return 0, nil
	}
	_ = os.Remove(w.statePath)
	now := time.Now()
	if !w.syncFlagLocked(now, true, os.ReadFile) {
		return 0, nil
	}
	var items []directAnswerItem
	for addr, expiry := range restorableEntries(data, w.flagKey, now) {
		if WouldEnterKernel(addr) {
			items = append(items, directAnswerItem{addr: addr, timeout: expiry.Sub(now)})
		}
	}
	if len(items) == 0 {
		return 0, nil
	}
	return w.writeBatchLocked(items, now, w.flushItemsLocked)
}

// SaveDirectAnswers 在内核退出时调:把还没到期的元素写进存档(开关关着就删掉存档)
func SaveDirectAnswers() error {
	w := directAnswers
	if w.flagPath == "" {
		return nil
	}
	w.access.Lock()
	defer w.access.Unlock()
	now := time.Now()
	if !w.syncFlagLocked(now, true, os.ReadFile) || len(w.added) == 0 {
		_ = os.Remove(w.statePath)
		return nil
	}
	data, err := encodeDirectAnswerState(w.flagKey, now, w.added)
	if err != nil {
		return err
	}
	tmp := w.statePath + ".tmp"
	if err = os.WriteFile(tmp, data, 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, w.statePath)
}

// ResetDirectAnswers is called with the DNS rule publisher locked. Incrementing
// resetEpoch under w.access ensures late answers from a retired generation that
// released rulesAccess before this reset are discarded rather than refilling the
// cleared nft set.
func ResetDirectAnswers() error {
	w := directAnswers
	if w.flagPath == "" {
		return nil
	}
	w.access.Lock()
	defer w.access.Unlock()
	now := time.Now()
	if !w.syncFlagLocked(now, true, os.ReadFile) {
		w.resetEpoch.Add(1)
		return nil
	}
	if err := w.flushLocked(nil, nil, nil, nil); err != nil {
		w.nftBackoffUntil = now.Add(directAnswerNFTBackoff)
		w.lastNFTErr = err
		return err
	}
	w.conn.FlushSet(w.set4)
	w.conn.FlushSet(w.set6)
	if err := w.conn.Flush(); err != nil {
		w.conn, w.set4, w.set6 = nil, nil, nil
		w.nftBackoffUntil = now.Add(directAnswerNFTBackoff)
		w.lastNFTErr = err
		return err
	}
	w.resetEpoch.Add(1)
	w.nftBackoffUntil = time.Time{}
	w.lastNFTErr = nil
	w.added = make(map[netip.Addr]time.Time)
	w.expiries = w.expiries[:0]
	_ = os.Remove(w.statePath)
	return nil
}

// PruneDirectAnswers 在入口名单(tun 的 route_address_set / route_exclude_address_set)变过之后调:站点集从代理 /
// 拒绝切回直连时,它的 geoip 离开了进内核名单,这些地址入口本来就放行,留在放行集合里只会多打 0x2024——多 WAN 的
// mwan3 就选不了线,而元素最长要活一天。删掉此刻不会进内核的,返回删了几个。
// 面板翻面时先写要进内核的、最后才把离开的那几份换成占位(panel/server/system/flip-files.mjs 的 applyFlipDiff),
// 中途不会把还该放行的删掉;从直连切到代理 / 拒绝的方向由面板换钥匙、整个清空
func PruneDirectAnswers() (int, error) {
	w := directAnswers
	if w.flagPath == "" {
		return 0, nil
	}
	w.access.Lock()
	defer w.access.Unlock()
	now := time.Now()
	if len(w.added) == 0 || !w.syncFlagLocked(now, true, os.ReadFile) {
		return 0, nil
	}
	prune := directAnswersToPrune(w.added, now, WouldEnterKernel)
	if len(prune) == 0 {
		return 0, nil
	}
	var del4, del6 []nftables.SetElement
	for _, addr := range prune {
		element := nftables.SetElement{Key: addrKey(addr)}
		if addr.Is4() {
			del4 = append(del4, element)
		} else {
			del6 = append(del6, element)
		}
	}
	if err := w.flushLocked(del4, nil, del6, nil); err != nil {
		// 一批里有已经不在的(刚好到期)整批会被拒:逐个删,不在的跳过
		w.conn, w.set4, w.set6 = nil, nil, nil
		for _, addr := range prune {
			element := []nftables.SetElement{{Key: addrKey(addr)}}
			var one error
			if addr.Is4() {
				one = w.flushLocked(element, nil, nil, nil)
			} else {
				one = w.flushLocked(nil, nil, element, nil)
			}
			if one != nil {
				w.conn, w.set4, w.set6 = nil, nil, nil
			}
		}
	}
	for _, addr := range prune {
		delete(w.added, addr)
	}
	return len(prune), nil
}

// flushItemsLocked 把一批地址写进集合:我们记着还在的先删再加(刷新超时),其余直接加。
func (w *directAnswerWriter) flushItemsLocked(items []directAnswerItem, now time.Time) error {
	if len(items) == 0 {
		return nil
	}
	var add4, add6, del4, del6 []nftables.SetElement
	for _, item := range items {
		if item.evict.IsValid() {
			del := nftables.SetElement{Key: addrKey(item.evict)}
			if item.evict.Is4() {
				del4 = append(del4, del)
			} else {
				del6 = append(del6, del)
			}
		}
		key := addrKey(item.addr)
		element := nftables.SetElement{Key: key, Timeout: item.timeout}
		refresh := false
		if expiry, loaded := w.added[item.addr]; loaded && expiry.After(now) {
			refresh = true
		}
		if item.addr.Is4() {
			if refresh {
				del4 = append(del4, nftables.SetElement{Key: key})
			}
			add4 = append(add4, element)
		} else {
			if refresh {
				del6 = append(del6, nftables.SetElement{Key: key})
			}
			add6 = append(add6, element)
		}
	}
	err := w.flushLocked(del4, add4, del6, add6)
	if err == nil || w.conn == nil {
		return err
	}
	conn, set4, set6 := w.conn, w.set4, w.set6
	w.conn, w.set4, w.set6 = nil, nil, nil
	// Only the error path probes individual keys. Never dump 50,000 elements
	// under the DNS writer lock. Treat missing sets as a failed write, too:
	// flushLocked must successfully reopen both sets before the retry.
	deadline := time.Now().Add(250 * time.Millisecond)
	err = retryDirectAnswerDeletes(err, del4, del6, func(v6 bool, elem nftables.SetElement) error {
		if time.Now().After(deadline) {
			return os.ErrDeadlineExceeded
		}
		set := set4
		if v6 {
			set = set6
		}
		return conn.OpenBoxLookupSetElement(set, elem.Key, deadline)
	}, func(kept4, kept6 []nftables.SetElement) error {
		return w.flushLocked(kept4, add4, kept6, add6)
	})
	if err != nil {
		w.conn, w.set4, w.set6 = nil, nil, nil
	}
	return err
}

func addrKey(addr netip.Addr) []byte {
	if addr.Is4() {
		key := addr.As4()
		return key[:]
	}
	key := addr.As16()
	return key[:]
}

func (w *directAnswerWriter) flushLocked(del4, add4, del6, add6 []nftables.SetElement) error {
	if w.conn == nil {
		// A lost ACK must not leave the writer locked indefinitely. The
		// library opens a fresh transient socket for each request or batch.
		conn, err := nftables.New(nftables.WithSockOptions(func(c *netlink.Conn) error {
			if err := c.SetDeadline(time.Now().Add(2 * time.Second)); err != nil {
				_ = c.Close()
				return err
			}
			return nil
		}))
		if err != nil {
			return err
		}
		table := &nftables.Table{Name: DirectAnswerTable, Family: nftables.TableFamilyINet}
		set4, err := conn.GetSetByName(table, DirectAnswerSet4)
		if err != nil {
			return err
		}
		set6, err := conn.GetSetByName(table, DirectAnswerSet6)
		if err != nil {
			return err
		}
		w.conn, w.set4, w.set6 = conn, set4, set6
	}
	if len(del4) > 0 {
		if err := w.conn.SetDeleteElements(w.set4, del4); err != nil {
			return err
		}
	}
	if len(add4) > 0 {
		if err := w.conn.SetAddElements(w.set4, add4); err != nil {
			return err
		}
	}
	if len(del6) > 0 {
		if err := w.conn.SetDeleteElements(w.set6, del6); err != nil {
			return err
		}
	}
	if len(add6) > 0 {
		if err := w.conn.SetAddElements(w.set6, add6); err != nil {
			return err
		}
	}
	return w.conn.Flush()
}

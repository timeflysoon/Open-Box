package dnsfilter

import (
	"context"
	"os"
	"reflect"

	"github.com/timeflysoon/Open-Box/backend/internal/sysctx"
)

func (sv *Service) core() string {
	if sv.Core != nil {
		if c := sv.Core(); c != "" {
			return c
		}
	}
	return "sing-box"
}

// needsMemoryPreflight 对齐上游 needsDNSFilterMemoryPreflight：启用过滤、从启用改为关闭、
// 或名单集合/启用状态有变化时才检查。只是保存关闭状态且没有动名单时不拦截。
func needsMemoryPreflight(old, nw Settings) bool {
	if old.Enabled || nw.Enabled {
		return true
	}
	return !reflect.DeepEqual(old.Lists, nw.Lists)
}

func (sv *Service) listMetrics(s Settings, fresh map[string]listState) (total, maxItem, count int64) {
	prev := map[string]listState{}
	if st, err := sv.load(); err == nil {
		prev = st.Lists
	}
	for _, l := range s.Lists {
		if !l.Enabled {
			continue
		}
		ls := prev[l.ID]
		if fresh != nil {
			if v, ok := fresh[l.ID]; ok {
				ls = v
			}
		}
		if ls.URL != l.URL {
			continue
		}
		count += int64(ls.Count)
		var size int64
		if ls.Path != "" {
			if fi, err := os.Stat(ls.Path); err == nil {
				size = fi.Size()
			}
		}
		total += size
		if size > maxItem {
			maxItem = size
		}
	}
	return
}

func (sv *Service) checkMemory(s Settings, fresh map[string]listState, subject, verb string) error {
	total, maxItem, count := sv.listMetrics(s, fresh)
	if err := sysctx.CheckDNSFilterMemory(sv.Mem, sv.core(), total, maxItem, count, subject, verb); err != nil {
		return &InputError{Msg: err.Error()}
	}
	return nil
}

// PreflightSave 在 PUT /dns-filter 保存前做内存检查（对应上游 preflightDNSFilterSave）。
func (sv *Service) PreflightSave(_ context.Context, old, nw Settings) error {
	if !needsMemoryPreflight(old, nw) {
		return nil
	}
	if err := sysctx.CheckSaveBudget(sv.Mem); err != nil {
		return &InputError{Msg: err.Error()}
	}
	return sv.checkMemory(nw, nil, "保存当前过滤配置", "保存")
}

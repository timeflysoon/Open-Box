// Package autorestart 实现 v0.1.519 的「定时自动重启（内核 + 面板）」计划、调度与状态落盘。
//
// 计划在档案的 profile.autoRestart：enabled / hour(0..23) / days(1..30，默认 1)。
// 状态在 data/schedule-state.json：autoRestartDay / autoRestartLastAt / autoRestartLastTryAt /
// autoRestartResult（与上游同一个文件，写入时保留 subscriptions 与 openbox* 等其它字段）。
package autorestart

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"time"
)

// Plan 是档案里的自动重启计划（缺省：关闭、04:00、每天）。
type Plan struct {
	Enabled bool
	Hour    int
	Days    int
}

// ParsePlan 从完整档案里取计划。只有 JSON 数值 / int 会被当成整数；越界值回落默认值。
func ParsePlan(profile map[string]any) Plan {
	p := Plan{Hour: 4, Days: 1}
	ar, ok := profile["autoRestart"].(map[string]any)
	if !ok {
		return p
	}
	if v, ok := ar["enabled"].(bool); ok {
		p.Enabled = v
	}
	if v, ok := exactInt(ar["hour"]); ok && v >= 0 && v <= 23 {
		p.Hour = v
	}
	if v, ok := exactInt(ar["days"]); ok && v > 0 {
		p.Days = v
	}
	return p
}

// Changed 报告两份计划是否不同（与上游比较 enabled/hour/days 三个值一致）。
func (p Plan) Changed(other Plan) bool {
	return p.Enabled != other.Enabled || p.Hour != other.Hour || p.Days != other.Days
}

func exactInt(v any) (int, bool) {
	switch n := v.(type) {
	case float64:
		if float64(int(n)) != n {
			return 0, false
		}
		return int(n), true
	case float32:
		if float32(int(n)) != n {
			return 0, false
		}
		return int(n), true
	case int:
		return n, true
	case int64:
		return int(n), true
	case json.Number:
		i, err := n.Int64()
		if err != nil {
			return 0, false
		}
		return int(i), true
	}
	return 0, false
}

// State 是 data/schedule-state.json 的自动重启相关字段与其它顶层字段的集合。
type State struct {
	Subscriptions        map[string]any
	AutoRestartDay       string
	AutoRestartLastAt    string
	AutoRestartLastTryAt string
	AutoRestartResult    string
	Extra                map[string]json.RawMessage
}

// LoadState 读取状态文件；不存在或损坏时返回空状态（当作从没跑过）。
func LoadState(path string) State {
	st := State{Extra: map[string]json.RawMessage{}}
	b, err := os.ReadFile(path)
	if err != nil || len(b) == 0 {
		return st
	}
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(b, &raw); err != nil {
		return st
	}
	for k, v := range raw {
		switch k {
		case "subscriptions":
			_ = json.Unmarshal(v, &st.Subscriptions)
		case "autoRestartDay":
			_ = json.Unmarshal(v, &st.AutoRestartDay)
		case "autoRestartLastAt":
			_ = json.Unmarshal(v, &st.AutoRestartLastAt)
		case "autoRestartLastTryAt":
			_ = json.Unmarshal(v, &st.AutoRestartLastTryAt)
		case "autoRestartResult":
			_ = json.Unmarshal(v, &st.AutoRestartResult)
		default:
			st.Extra[k] = v
		}
	}
	return st
}

// MarshalState 把状态序列化；保留文件里其它顶层字段（subscriptions/openbox* 等）。
func MarshalState(st State) ([]byte, error) {
	out := map[string]any{}
	for k, v := range st.Extra {
		out[k] = v
	}
	if st.Subscriptions != nil {
		out["subscriptions"] = st.Subscriptions
	}
	if st.AutoRestartDay != "" {
		out["autoRestartDay"] = st.AutoRestartDay
	}
	if st.AutoRestartLastAt != "" {
		out["autoRestartLastAt"] = st.AutoRestartLastAt
	}
	if st.AutoRestartLastTryAt != "" {
		out["autoRestartLastTryAt"] = st.AutoRestartLastTryAt
	}
	if st.AutoRestartResult != "" {
		out["autoRestartResult"] = st.AutoRestartResult
	}
	return json.Marshal(out)
}

// SaveState 原子写状态文件（同目录临时文件 + rename，权限 0600）。
func SaveState(path string, st State) error {
	if path == "" {
		return errors.New("autorestart: state path is empty")
	}
	b, err := MarshalState(st)
	if err != nil {
		return err
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".schedule-state-*.tmp")
	if err != nil {
		return err
	}
	name := tmp.Name()
	defer os.Remove(name)
	if err := tmp.Chmod(0o600); err != nil {
		tmp.Close()
		return err
	}
	if _, err := tmp.Write(b); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(name, path); err != nil {
		return err
	}
	return os.Chmod(path, 0o600)
}

// ClearAutoRestart 清空状态里的自动重启四字段，返回是否有改动。
func ClearAutoRestart(st *State) bool {
	if st.AutoRestartDay == "" && st.AutoRestartLastAt == "" && st.AutoRestartLastTryAt == "" && st.AutoRestartResult == "" {
		return false
	}
	st.AutoRestartDay = ""
	st.AutoRestartLastAt = ""
	st.AutoRestartLastTryAt = ""
	st.AutoRestartResult = ""
	return true
}

func parseFlexTime(s string, loc *time.Location) time.Time {
	if s == "" {
		return time.Time{}
	}
	if loc == nil {
		loc = time.Local
	}
	layouts := []string{
		time.RFC3339Nano,
		time.RFC3339,
		"2006-01-02T15:04:05.999999999Z07:00",
		"2006-01-02 15:04:05",
		"2006-01-02",
	}
	for _, layout := range layouts {
		if t, err := time.ParseInLocation(layout, s, loc); err == nil {
			return t
		}
	}
	return time.Time{}
}

// localCalendarDaysSince 返回两个时间在 loc 时区下「本地日历日」之差。
// 用 UTC 的同一日期零点相减，不受夏令时 23/25 小时日影响。
func localCalendarDaysSince(from, to time.Time, loc *time.Location) int {
	if loc == nil {
		loc = time.Local
	}
	f := from.In(loc)
	t := to.In(loc)
	a := time.Date(f.Year(), f.Month(), f.Day(), 0, 0, 0, 0, time.UTC)
	b := time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, time.UTC)
	return int(b.Sub(a) / (24 * time.Hour))
}

func formatRFC3339(t time.Time) string { return t.UTC().Format(time.RFC3339) }
func formatDay(t time.Time) string     { return t.Format("2006-01-02") }

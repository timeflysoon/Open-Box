package mihomo

import (
	"encoding/json"
	"fmt"
	"reflect"
	"sort"
	"strconv"
	"strings"
)

// 把配置写成 mihomo.yaml（双内核 3e-5）。
//
// 511 上游实际落盘的是单行紧凑 JSON（递归键按字典序、无结尾换行，Go encoding/json 风格）；
// 这里保持 MarshalYAML 函数名兼容既有调用点，但输出改为 511 形态。OrderedMap 只用于装配期
// 保持内部顺序，写出时统一转成普通 map 交给 encoding/json 排序。
//
// MarshalYAML 把配置写成 511 的紧凑 JSON 文本。顶层必须是对象。
func MarshalYAML(v any) ([]byte, error) {
	switch v.(type) {
	case *OrderedMap, map[string]any, map[string]string:
	default:
		return nil, fmt.Errorf("mihomo: 配置顶层必须是对象,拿到 %T", v)
	}
	return json.Marshal(plainJSONValue(v))
}

// plainJSONValue 把 OrderedMap / 嵌套 map / 切片转成 encoding/json 可排序编码的普通值。
func plainJSONValue(v any) any {
	switch t := v.(type) {
	case *OrderedMap:
		if t == nil {
			return nil
		}
		m := make(map[string]any, t.Len())
		for _, k := range t.keys {
			m[k] = plainJSONValue(t.vals[k])
		}
		return m
	case map[string]any:
		m := make(map[string]any, len(t))
		for k, val := range t {
			m[k] = plainJSONValue(val)
		}
		return m
	case map[string]string:
		m := make(map[string]any, len(t))
		for k, val := range t {
			m[k] = val
		}
		return m
	case []any:
		out := make([]any, len(t))
		for i, val := range t {
			out[i] = plainJSONValue(val)
		}
		return out
	case []string:
		out := make([]any, len(t))
		for i, val := range t {
			out[i] = val
		}
		return out
	default:
		return v
	}
}

// asOrdered 把各种「键值对」都归一成有序对象;普通 map 的键按字典序。
func asOrdered(v any) (*OrderedMap, bool) {
	switch t := v.(type) {
	case *OrderedMap:
		return t, true
	case map[string]any:
		return sortedOrdered(t), true
	case map[string]string:
		m := map[string]any{}
		for k, s := range t {
			m[k] = s
		}
		return sortedOrdered(m), true
	}
	return nil, false
}

func sortedOrdered(m map[string]any) *OrderedMap {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	out := NewOrdered()
	for _, k := range keys {
		// 来自 core / JSON 解码的普通 map 可能显式带 null(例如 511 的
		// node_score_weights:null):普通 map 的键都来自字面量对象,原样保留;
		// OrderedMap.Set 的「nil 删键」语义只用于程序化构造时省略条件键。
		out.keys = append(out.keys, k)
		out.vals[k] = m[k]
	}
	return out
}

func writeYAMLMap(b *strings.Builder, m *OrderedMap, indent int) {
	for _, k := range m.Keys() {
		writeYAMLEntry(b, k, m.vals[k], indent)
	}
}

func writeYAMLEntry(b *strings.Builder, key string, v any, indent int) {
	pad := strings.Repeat(" ", indent)
	name := yamlScalar(key)
	switch t := v.(type) {
	case *OrderedMap:
		if t.Len() == 0 {
			b.WriteString(pad + name + ": {}\n")
			return
		}
		b.WriteString(pad + name + ":\n")
		writeYAMLMap(b, t, indent+2)
	case map[string]any:
		writeYAMLEntry(b, key, sortedOrdered(t), indent)
	case map[string]string:
		o := map[string]any{}
		for kk, vv := range t {
			o[kk] = vv
		}
		writeYAMLEntry(b, key, sortedOrdered(o), indent)
	case []any:
		if len(t) == 0 {
			b.WriteString(pad + name + ": []\n")
			return
		}
		b.WriteString(pad + name + ":\n")
		writeYAMLList(b, t, indent+2)
	case []string:
		list := make([]any, len(t))
		for i, s := range t {
			list[i] = s
		}
		writeYAMLEntry(b, key, list, indent)
	case nil:
		b.WriteString(pad + name + ": null\n")
	default:
		b.WriteString(pad + name + ": " + yamlScalarValue(v) + "\n")
	}
}

func writeYAMLList(b *strings.Builder, list []any, indent int) {
	pad := strings.Repeat(" ", indent)
	for _, item := range list {
		switch t := item.(type) {
		case *OrderedMap:
			writeYAMLListItem(b, t, indent)
		case map[string]any:
			writeYAMLListItem(b, sortedOrdered(t), indent)
		case nil:
			b.WriteString(pad + "- null\n")
		default:
			b.WriteString(pad + "- " + yamlScalarValue(item) + "\n")
		}
	}
}

// writeYAMLListItem 写列表里的一个对象:第一个键跟在 `- ` 后面,其余按普通缩进(读起来最接近上游的写法)。
func writeYAMLListItem(b *strings.Builder, m *OrderedMap, indent int) {
	pad := strings.Repeat(" ", indent)
	keys := m.Keys()
	if len(keys) == 0 {
		b.WriteString(pad + "- {}\n")
		return
	}
	first := keys[0]
	// 第一个值本身是对象或非空数组时没法跟在 `- ` 后面,单独一行写 `-`。
	if !isYAMLScalar(m.vals[first]) {
		b.WriteString(pad + "-\n")
		writeYAMLMap(b, m, indent+2)
		return
	}
	b.WriteString(pad + "- " + yamlScalar(first) + ": " + yamlScalarValue(m.vals[first]) + "\n")
	rest := NewOrdered()
	for _, k := range keys[1:] {
		rest.Set(k, m.vals[k])
	}
	writeYAMLMap(b, rest, indent+2)
}

func isYAMLScalar(v any) bool {
	switch t := v.(type) {
	case nil:
		return true
	case *OrderedMap, map[string]any, map[string]string:
		return false
	case []any:
		return len(t) == 0
	case []string:
		return len(t) == 0
	}
	return true
}

func yamlScalarValue(v any) string {
	switch t := v.(type) {
	case nil:
		return "null"
	case string:
		return yamlScalar(t)
	case bool:
		if t {
			return "true"
		}
		return "false"
	case json.Number:
		return t.String()
	case *OrderedMap:
		return "{}"
	case []any:
		return "[]"
	case []string:
		return "[]"
	}
	rv := reflect.ValueOf(v)
	switch rv.Kind() {
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		return strconv.FormatInt(rv.Int(), 10)
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		return strconv.FormatUint(rv.Uint(), 10)
	case reflect.Float32, reflect.Float64:
		return strconv.FormatFloat(rv.Float(), 'f', -1, 64)
	case reflect.String:
		return yamlScalar(rv.String())
	}
	return yamlScalar(fmt.Sprint(v))
}

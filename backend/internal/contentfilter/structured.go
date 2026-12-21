package contentfilter

// 结构化结果与脚本抓取(第五步 b 的一部分)。
// 每份集合的原文和结构化结果都存在 openbox/content-filter 那一行里(与官方同一格式)。

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"strings"
)

// MaxScriptBytes 是一份集合里所有脚本正文合计上限(2 MiB)。
const MaxScriptBytes = 2 << 20

// storedSet 是行里的结构化结果(rules / hostnames / scripts)。
type storedSet struct {
	ID        string            `json:"id"`
	Name      string            `json:"name"`
	Dialect   Dialect           `json:"dialect"`
	Hostnames []string          `json:"hostnames"`
	Rules     []Rule            `json:"rules"`
	Scripts   map[string]string `json:"scripts"`
	Declared  []Argument        `json:"declared,omitempty"`
	Skipped   int               `json:"skipped"`
	// Incomplete:脚本有 sourceUrl 但抓不到,列表里可提示「立即更新」。
	Incomplete bool `json:"incomplete,omitempty"`
}

// buildStored 分析文本、抓脚本,得到可落盘的结构。text 是原文(未代入);values 是用户参数。
func (s *Service) buildStored(ctx context.Context, id, name string, d Dialect, text, sourceURL string, values map[string]string) (storedSet, *Analysis, error) {
	a, err := Analyze(d, text, values, sourceURL)
	if err != nil {
		return storedSet{}, nil, err
	}
	if len(a.Rules) == 0 || len(a.Hostnames) == 0 {
		return storedSet{}, a, &InputError{Msg: "没有可运行的规则或 MITM 域名，请检查格式与规则内容"}
	}
	scripts := map[string]string{}
	total := 0
	for i := range a.Rules {
		r := &a.Rules[i]
		if r.Action != "script" || r.Params == nil {
			continue
		}
		src, _ := r.Params["sourceUrl"].(string)
		src = strings.TrimSpace(src)
		if src == "" {
			continue
		}
		body, err := s.fetchSource(ctx, src)
		if err != nil {
			reason := "source_fetch_failed"
			var se *SourceError
			if errors.As(err, &se) && se.Reason != "" {
				reason = se.Reason
			}
			return storedSet{}, a, &InputError{Msg: "filter parse failed at line 0: " + reason}
		}
		sum := sha256.Sum256(body)
		h := hex.EncodeToString(sum[:])
		if _, ok := scripts[h]; !ok {
			total += len(body)
			if total > MaxScriptBytes {
				return storedSet{}, a, &InputError{Msg: "脚本正文合计超过 2 MiB,请减少脚本或拆分规则集"}
			}
			scripts[h] = string(body)
		}
		r.Params["sha256"] = h
	}
	st := storedSet{
		ID: id, Name: name, Dialect: d,
		Hostnames: a.Hostnames, Rules: a.Rules, Scripts: scripts,
		Declared: a.Declared, Skipped: a.Skipped(),
	}
	return st, a, nil
}

func (s *Service) fetchSource(ctx context.Context, u string) ([]byte, error) {
	if s.Fetch != nil {
		return s.Fetch(ctx, u)
	}
	text, err := FetchSource(ctx, u, nil)
	if err != nil {
		return nil, err
	}
	return []byte(text), nil
}

// toSetData 把落盘结构转成合并文档用的 SetData。
func (st storedSet) toSetData() SetData {
	sc := st.Scripts
	if sc == nil {
		sc = map[string]string{}
	}
	return SetData{
		ID: st.ID, Name: st.Name, Dialect: st.Dialect,
		Hostnames: st.Hostnames, Rules: st.Rules, Scripts: sc,
	}
}

// sourceErrMsg 把 source_* 原因码翻成给前端的中文。
func sourceErrMsg(err error) string {
	var se *SourceError
	if !asSource(err, &se) {
		return "抓取规则失败: " + err.Error()
	}
	switch {
	case se.Reason == "source_url_invalid":
		return "规则链接无效"
	case se.Reason == "source_url_not_https":
		return "规则链接只支持 https"
	case se.Reason == "source_url_private":
		return "规则链接不能指向本机或内网地址"
	case se.Reason == "source_too_many_redirects":
		return "规则链接重定向次数过多"
	case se.Reason == "source_too_large":
		return "规则内容超过 512 KiB"
	case se.Reason == "source_fetch_timeout":
		return "抓取规则超时"
	case strings.HasPrefix(se.Reason, "source_content_type_unsupported"):
		return "规则链接返回的类型不受支持"
	case strings.HasPrefix(se.Reason, "source_fetch_failed"):
		return "抓取规则失败"
	case strings.HasPrefix(se.Reason, "source_redirect"):
		return "规则链接重定向无效"
	default:
		return "抓取规则失败"
	}
}

func asSource(err error, target **SourceError) bool {
	return errors.As(err, target)
}

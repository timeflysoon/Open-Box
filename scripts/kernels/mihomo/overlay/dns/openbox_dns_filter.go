package dns

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/metacubex/mihomo/component/resolver"
	"github.com/metacubex/mihomo/component/trie"
	C "github.com/metacubex/mihomo/constant"
	icontext "github.com/metacubex/mihomo/context"
	"github.com/metacubex/mihomo/log"
	D "github.com/miekg/dns"
)

// Open-Box exports the same validated SRS snapshot used by sing-box. Domain
// alternatives are OR'ed, query types and logical conditions are AND'ed.
type filterRule struct {
	Type    string            `json:"type"`
	Mode    string            `json:"mode"`
	Rules   []filterRule      `json:"rules"`
	Domain  []string          `json:"domain"`
	Suffix  []string          `json:"domain_suffix"`
	Keyword []string          `json:"domain_keyword"`
	Regex   []string          `json:"domain_regex"`
	Query   []json.RawMessage `json:"query_type"`
	Sets    []string          `json:"rule_set"`
	Invert  bool              `json:"invert"`
	Action  string            `json:"action"`
	Rcode   string            `json:"rcode"`
}
type filterMatch func(string, uint16) bool
type filterSnapshot struct {
	rules []filterMatch
	names []string
}
type filterDocument struct {
	Rules []filterRule            `json:"rules"`
	Sets  map[string][]filterRule `json:"sets"`
	Names map[string]string       `json:"names"`
}

func compileFilterRule(r filterRule, sets map[string]filterMatch) (filterMatch, error) {
	parts := []filterMatch{}
	if r.Type == "logical" {
		if (r.Mode != "and" && r.Mode != "or") || len(r.Rules) == 0 {
			return nil, fmt.Errorf("invalid DNS filter logical rule")
		}
		for _, child := range r.Rules {
			m, err := compileFilterRule(child, sets)
			if err != nil {
				return nil, err
			}
			parts = append(parts, m)
		}
	} else {
		if r.Type != "" && r.Type != "default" {
			return nil, fmt.Errorf("invalid DNS filter type %q", r.Type)
		}
		if len(r.Domain)+len(r.Suffix)+len(r.Keyword)+len(r.Regex) > 0 {
			builder := trie.NewOpenBoxDomainSetBuilder(len(r.Domain) + 2*len(r.Suffix))
			var exact, suffix, sub map[string]bool
			for _, v := range r.Domain {
				if v != "" && !strings.ContainsAny(v, "*+") && builder.InsertOpenBoxDNS(v, false) == nil {
					continue
				}
				if exact == nil {
					exact = map[string]bool{}
				}
				exact[strings.Clone(v)] = true
			}
			for _, v := range r.Suffix {
				if strings.HasPrefix(v, ".") {
					if len(v) > 1 && !strings.ContainsAny(v[1:], "*+") && builder.InsertOpenBoxDNS(v, false) == nil {
						continue
					}
					if sub == nil {
						sub = map[string]bool{}
					}
					sub[strings.Clone(v[1:])] = true
				} else {
					if v != "" && !strings.ContainsAny(v, "*+") && builder.InsertOpenBoxDNS(v, true) == nil {
						continue
					}
					if suffix == nil {
						suffix = map[string]bool{}
					}
					suffix[strings.Clone(v)] = true
				}
			}
			domainSet := builder.Build()
			var keywords []string
			if len(r.Keyword) > 0 {
				keywords = make([]string, len(r.Keyword))
				for i, v := range r.Keyword {
					keywords[i] = strings.Clone(v)
				}
			}
			var regex []*regexp.Regexp
			if len(r.Regex) > 0 {
				regex = make([]*regexp.Regexp, 0, len(r.Regex))
				for _, v := range r.Regex {
					re, err := regexp.Compile(v)
					if err != nil {
						return nil, err
					}
					regex = append(regex, re)
				}
			}
			parts = append(parts, func(host string, _ uint16) bool {
				if domainSet != nil && domainSet.Has(host) {
					return true
				}
				if exact != nil && exact[host] {
					return true
				}
				if suffix != nil && suffix[host] {
					return true
				}
				if suffix != nil || sub != nil {
					for tail := host; strings.Contains(tail, "."); {
						tail = tail[strings.IndexByte(tail, '.')+1:]
						if (suffix != nil && suffix[tail]) || (sub != nil && sub[tail]) {
							return true
						}
					}
				}
				for _, v := range keywords {
					if strings.Contains(host, v) {
						return true
					}
				}
				for _, re := range regex {
					if re.MatchString(host) {
						return true
					}
				}
				return false
			})
		}
		if len(r.Query) > 0 {
			types := map[uint16]bool{}
			for _, v := range r.Query {
				var n uint16
				if json.Unmarshal(v, &n) != nil {
					var s string
					if json.Unmarshal(v, &s) != nil {
						return nil, fmt.Errorf("invalid DNS query type")
					}
					var ok bool
					n, ok = D.StringToType[s]
					if !ok {
						return nil, fmt.Errorf("invalid DNS query type %q", s)
					}
				}
				types[n] = true
			}
			parts = append(parts, func(_ string, q uint16) bool { return types[q] })
		}
		if len(r.Sets) > 0 {
			matches := []filterMatch{}
			for _, tag := range r.Sets {
				m, ok := sets[tag]
				if !ok {
					return nil, fmt.Errorf("unknown DNS filter set %q", tag)
				}
				matches = append(matches, m)
			}
			parts = append(parts, func(h string, q uint16) bool {
				for _, m := range matches {
					if m(h, q) {
						return true
					}
				}
				return false
			})
		}
	}
	if len(parts) == 0 {
		return nil, fmt.Errorf("empty DNS filter rule")
	}
	invert := r.Invert
	isOr := r.Type == "logical" && r.Mode == "or"
	return func(host string, q uint16) bool {
		match := !isOr
		for _, p := range parts {
			if isOr {
				match = match || p(host, q)
			} else {
				match = match && p(host, q)
			}
		}
		return match != invert
	}, nil
}

func loadFilter(file string) (*filterSnapshot, error) {
	snap, _, err := loadFilterWithStat(file)
	return snap, err
}

func loadFilterWithStat(file string) (*filterSnapshot, os.FileInfo, error) {
	f, err := os.Open(file)
	if err != nil {
		return nil, nil, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return nil, nil, err
	}
	var doc *filterDocument
	dec := json.NewDecoder(f)
	dec.DisallowUnknownFields()
	if err = dec.Decode(&doc); err != nil {
		return nil, nil, err
	}
	if doc == nil || dec.Decode(&struct{}{}) != io.EOF {
		return nil, nil, fmt.Errorf("expected a single DNS filter document")
	}
	sets := map[string]filterMatch{}
	for tag, rs := range doc.Sets {
		ms := make([]filterMatch, 0, len(rs))
		for _, r := range rs {
			m, e := compileFilterRule(r, nil)
			if e != nil {
				return nil, nil, e
			}
			ms = append(ms, m)
		}
		sets[tag] = func(h string, q uint16) bool {
			for _, m := range ms {
				if m(h, q) {
					return true
				}
			}
			return false
		}
		// Release decoded domain lists before compiling subsequent large sets.
		delete(doc.Sets, tag)
	}
	out := &filterSnapshot{}
	var nameOf func(filterRule) string
	nameOf = func(r filterRule) string {
		for _, tag := range r.Sets {
			if name := doc.Names[tag]; name != "" {
				return name
			}
		}
		for _, child := range r.Rules {
			if name := nameOf(child); name != "" {
				return name
			}
		}
		return ""
	}
	for _, r := range doc.Rules {
		if r.Action != "predefined" || r.Rcode != "NXDOMAIN" {
			return nil, nil, fmt.Errorf("invalid DNS filter action")
		}
		m, e := compileFilterRule(r, sets)
		if e != nil {
			return nil, nil, e
		}
		out.rules = append(out.rules, m)
		out.names = append(out.names, strings.Clone(nameOf(r)))
	}
	return out, info, nil
}

type OpenBoxDNSPolicyOptions struct {
	Filter        string   `yaml:"filter" json:"filter"`
	Rewrite       []string `yaml:"rewrite" json:"rewrite"`
	LocalDomains  []string `yaml:"local-domains" json:"local-domains"`
	Local         bool     `yaml:"local" json:"local"`
	SuppressHTTPS bool     `yaml:"suppress-https" json:"suppress-https"`
}
type policySuffix struct {
	exact  string
	dotted string
}

type compiledPolicyMatcher struct {
	exact    map[string]bool
	suffixes []policySuffix
	regexes  []*regexp.Regexp
}

func compilePolicyLines(lines []string) *compiledPolicyMatcher {
	if len(lines) == 0 {
		return nil
	}
	m := &compiledPolicyMatcher{}
	for _, line := range lines {
		kind, value, ok := strings.Cut(line, ",")
		if !ok || value == "" {
			continue
		}
		switch kind {
		case "DOMAIN":
			if m.exact == nil {
				m.exact = map[string]bool{}
			}
			m.exact[strings.ToLower(value)] = true
		case "DOMAIN-SUFFIX":
			v := strings.ToLower(value)
			m.suffixes = append(m.suffixes, policySuffix{exact: v, dotted: "." + v})
		case "DOMAIN-REGEX":
			if re, err := regexp.Compile(value); err == nil {
				m.regexes = append(m.regexes, re)
			}
		}
	}
	return m
}

func (m *compiledPolicyMatcher) match(host string) bool {
	if m == nil {
		return false
	}
	if m.exact != nil && m.exact[host] {
		return true
	}
	for _, s := range m.suffixes {
		if host == s.exact || strings.HasSuffix(host, s.dotted) {
			return true
		}
	}
	for _, re := range m.regexes {
		if re.MatchString(host) {
			return true
		}
	}
	return false
}

func matchesPolicyLines(lines []string, host string) bool {
	for _, line := range lines {
		kind, value, ok := strings.Cut(line, ",")
		if !ok || value == "" {
			continue
		}
		switch kind {
		case "DOMAIN":
			if host == strings.ToLower(value) {
				return true
			}
		case "DOMAIN-SUFFIX":
			v := strings.ToLower(value)
			if host == v || (len(host) > len(v) && host[len(host)-len(v)-1] == '.' && strings.HasSuffix(host, v)) {
				return true
			}
		case "DOMAIN-REGEX":
			if yes, _ := regexp.MatchString(value, host); yes {
				return true
			}
		}
	}
	return false
}

type openBoxDNSFilterLog struct {
	At      int64   `json:"at"`
	Domain  string  `json:"domain"`
	QType   string  `json:"qtype"`
	Source  string  `json:"source"`
	Result  string  `json:"result"`
	List    string  `json:"list"`
	Elapsed float64 `json:"elapsed"`
}

type OpenBoxDNSPolicy struct {
	options         OpenBoxDNSPolicyOptions
	rewriteMatcher  *compiledPolicyMatcher
	localDomMatcher *compiledPolicyMatcher
	snapshot        atomic.Pointer[filterSnapshot]
	nextCheck       atomic.Int64
	reloadMu        sync.Mutex
	activeFile      os.FileInfo
	failedFile      os.FileInfo
	retryAfter      time.Time
}

func NewOpenBoxDNSPolicy(o OpenBoxDNSPolicyOptions) (*OpenBoxDNSPolicy, error) {
	if o.Filter == "" && !o.Local && !o.SuppressHTTPS && len(o.Rewrite) == 0 && len(o.LocalDomains) == 0 {
		return nil, nil
	}
	c := &OpenBoxDNSPolicy{
		options:         o,
		rewriteMatcher:  compilePolicyLines(o.Rewrite),
		localDomMatcher: compilePolicyLines(o.LocalDomains),
	}
	if o.Filter != "" {
		if !C.Path.IsSafePath(o.Filter) {
			return nil, C.Path.ErrNotSafePath(o.Filter)
		}
		c.options.Filter = C.Path.Resolve(o.Filter)
		snapshot, info, err := loadFilterWithStat(c.options.Filter)
		if err != nil {
			return nil, fmt.Errorf("Open-Box DNS filter: %w", err)
		}
		c.snapshot.Store(snapshot)
		c.activeFile = info
		c.nextCheck.Store(time.Now().Add(time.Second).UnixNano())
	}
	return c, nil
}
func (c *OpenBoxDNSPolicy) current() *filterSnapshot {
	if c.options.Filter != "" {
		now := time.Now().UnixNano()
		next := c.nextCheck.Load()
		// No ticker or permanent watcher. Keep both stat and compilation off
		// the request path, with at most one outstanding check per policy.
		if now >= next && c.nextCheck.CompareAndSwap(next, now+int64(time.Second)) {
			c.startReload(loadFilterWithStat)
		}
	}
	return c.snapshot.Load()
}

func (c *OpenBoxDNSPolicy) startReload(load func(string) (*filterSnapshot, os.FileInfo, error)) {
	if !c.reloadMu.TryLock() {
		return
	}
	go func() {
		defer c.reloadMu.Unlock()
		c.reload(load)
	}()
}

func sameFilterFile(a, b os.FileInfo) bool {
	return a != nil && b != nil && a.Size() == b.Size() && a.ModTime().Equal(b.ModTime()) && os.SameFile(a, b)
}

// reload runs under reloadMu. A replacement with the same size and timestamp
// is still a new version, and must not inherit an invalid predecessor's delay.
func (c *OpenBoxDNSPolicy) reload(load func(string) (*filterSnapshot, os.FileInfo, error)) {
	info, err := os.Stat(c.options.Filter)
	if err != nil || !info.Mode().IsRegular() {
		c.activeFile = nil
		return
	}
	if sameFilterFile(info, c.activeFile) {
		return
	}
	// The known-good snapshot stays live. Retire its old file identity as
	// soon as it changes, since a later replacement may reuse that inode.
	c.activeFile = nil
	if sameFilterFile(info, c.failedFile) && time.Now().Before(c.retryAfter) {
		return
	}
	loaded, opened, err := load(c.options.Filter)
	// Files can be replaced or rewritten while a large list is compiling.
	// Never publish a stale build or penalize a newer version for its failure.
	latest, statErr := os.Stat(c.options.Filter)
	if statErr != nil || !sameFilterFile(info, latest) {
		return
	}
	if err != nil {
		c.failedFile = info
		c.retryAfter = time.Now().Add(time.Minute)
		log.Warnln("[OpenBox DNS] keeping previous valid filter: %s", err)
		return
	}
	if !sameFilterFile(opened, latest) {
		return
	}
	c.activeFile, c.failedFile, c.retryAfter = latest, nil, time.Time{}
	c.snapshot.Store(loaded)
}
func (c *OpenBoxDNSPolicy) exempt(host string) bool {
	return (c.options.Local && terminalLocalName(host)) || c.matchesRewrite(host) || c.matchesLocalDomain(host)
}

func (c *OpenBoxDNSPolicy) matchesRewrite(host string) bool {
	if c.rewriteMatcher != nil {
		return c.rewriteMatcher.match(host)
	}
	return matchesPolicyLines(c.options.Rewrite, host)
}

func (c *OpenBoxDNSPolicy) matchesLocalDomain(host string) bool {
	if c.localDomMatcher != nil {
		return c.localDomMatcher.match(host)
	}
	return matchesPolicyLines(c.options.LocalDomains, host)
}
func (c *OpenBoxDNSPolicy) wrap(next handler) handler {
	return func(ctx *icontext.DNSContext, msg *D.Msg) (reply *D.Msg, err error) {
		q := msg.Question[0]
		host := strings.ToLower(strings.TrimSuffix(q.Name, "."))
		result, list := "allowed", ""
		if c.options.Filter != "" && log.DebugEnabled() {
			started := time.Now()
			defer func() {
				if !log.DebugEnabled() {
					return
				}
				if err != nil {
					result = "error"
				}
				source := resolver.DNSSource(ctx)
				ip := ""
				if source.IsValid() {
					ip = source.String()
				}
				body, _ := json.Marshal(openBoxDNSFilterLog{
					At:      started.UnixMilli(),
					Domain:  host,
					QType:   D.TypeToString[q.Qtype],
					Source:  ip,
					Result:  result,
					List:    list,
					Elapsed: float64(time.Since(started).Microseconds()) / 1000,
				})
				log.Debugln("[OpenBox DNS] %s", body)
			}()
		}
		if c.exempt(host) {
			return next(ctx, msg)
		}
		if c.options.SuppressHTTPS && (q.Qtype == D.TypeHTTPS || q.Qtype == D.TypeSVCB) {
			if t := openBoxDNSTraceFromContext(ctx); t != nil {
				t.setStage("filter")
				t.setAction("predefined")
			}
			return new(D.Msg).SetReply(msg), nil
		}
		if snapshot := c.current(); snapshot != nil {
			for i, match := range snapshot.rules {
				if match(host, q.Qtype) {
					result, list = "blocked", snapshot.names[i]
					if t := openBoxDNSTraceFromContext(ctx); t != nil {
						t.setStage("filter")
						t.setRule(list)
						t.setAction("reject")
					}
					return new(D.Msg).SetRcode(msg, D.RcodeNameError), nil
				}
			}
		}
		return next(ctx, msg)
	}
}

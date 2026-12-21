package dnsfilter

import (
	"reflect"
	"strings"
	"testing"
)

// 462 engine/dns-filter.test.mjs:按条目数切分;同一条规则里的 domain/domain_suffix/domain_regex
// 按字段顺序切段并保留附加条件;大规则先把当前份填满。
func TestChunkRules511Vector(t *testing.T) {
	if ChunkEntries != 25000 {
		t.Fatalf("ChunkEntries=%d", ChunkEntries)
	}
	if got := chunkRules(nil, 25000); len(got) != 0 {
		t.Fatalf("空规则应无 chunk: %v", got)
	}
	lines := []string{}
	for i := 0; i < 7; i++ {
		lines = append(lines, "||s"+string(rune('0'+i))+".test^")
	}
	lines = append(lines, `/^r[0-9]\.test$/`, `||a.test^$dnstype=A`, `||b.test^$dnstype=A`, `|exact.test^`)
	p, err := ParseList([]byte(strings.Join(lines, "\n")))
	if err != nil {
		t.Fatal(err)
	}
	chunks := chunkRules(p.Rules.Block, 3)
	counts := [][]int{}
	for _, c := range chunks {
		row := []int{}
		for _, r := range c {
			m, _, _ := ruleShape(r)
			row = append(row, matchEntries(m))
		}
		counts = append(counts, row)
	}
	if !reflect.DeepEqual(counts, [][]int{{3}, {3}, {3}, {2}}) {
		t.Fatalf("chunk 大小 = %v", counts)
	}
	first := chunks[0][0]
	wantFirst := map[string]any{
		TypeDomain:       []string{"exact.test"},
		TypeDomainSuffix: []string{"s0.test", "s1.test"},
	}
	if !reflect.DeepEqual(first, wantFirst) {
		t.Fatalf("first = %#v", first)
	}
	last := chunks[2][0]
	wantLast := map[string]any{
		TypeDomainSuffix: []string{"s5.test", "s6.test"},
		TypeDomainRegex:  []string{`^r[0-9]\.test$`},
	}
	if !reflect.DeepEqual(last, wantLast) {
		t.Fatalf("last = %#v", last)
	}
	typed := chunks[3][0]
	if typed["type"] != "logical" {
		t.Fatalf("typed = %#v", typed)
	}
	parts := typed["rules"].([]any)
	if !reflect.DeepEqual(parts[1], map[string]any{"query_type": []string{"A"}}) {
		t.Fatalf("extra = %#v", parts[1])
	}
	if got := chunkRules(p.Rules.Block, 100); !reflect.DeepEqual(got, [][]map[string]any{p.Rules.Block}) {
		t.Fatalf("上限 100 应不分块")
	}
	// 小规则在前、大规则在后:大规则先把当前份填满,不留下只装几条的集合
	bigChunks := chunkRules([]map[string]any{
		{TypeDomain: []string{"a.test"}},
		{TypeDomainSuffix: []string{"b1", "b2", "b3", "b4", "b5"}},
	}, 3)
	wantBig := [][]map[string]any{
		{{TypeDomain: []string{"a.test"}}, {TypeDomainSuffix: []string{"b1", "b2"}}},
		{{TypeDomainSuffix: []string{"b3", "b4", "b5"}}},
	}
	if !reflect.DeepEqual(bigChunks, wantBig) {
		t.Fatalf("bigChunks = %#v", bigChunks)
	}
	if RuleHasRegex(first) || !RuleHasRegex(last) {
		t.Fatalf("ruleHasRegex 判断不对")
	}
	if !RuleHasRegex(map[string]any{"type": "logical", "mode": "and", "rules": []any{
		map[string]any{TypeDomainRegex: []string{"x"}},
		map[string]any{"query_type": []string{"A"}},
	}}) {
		t.Fatal("logical 里的正则应能识别")
	}
}

func TestCompileChunksLargeSingleFieldGroup(t *testing.T) {
	var b strings.Builder
	for i := 0; i < ChunkEntries+1; i++ {
		b.WriteString("||d")
		b.WriteString(itoa(i))
		b.WriteString(".example.com^\n")
	}
	p, err := ParseList([]byte(b.String()))
	if err != nil {
		t.Fatal(err)
	}
	s := Settings{Enabled: true, Lists: []List{{ID: "big", Name: "big", URL: "https://x.example/list", Enabled: true}}}
	art := Compile(s, map[string]*Parsed{"big": p})
	if len(art.Groups) != 2 {
		t.Fatalf("应切成 2 份,得到 %d", len(art.Groups))
	}
	if art.Groups[0].N != ChunkEntries || art.Groups[1].N != 1 || art.Groups[1].Tag != TagPrefix+"big-block-2" {
		t.Fatalf("分块大小/tag %s/%d %s/%d", art.Groups[0].Tag, art.Groups[0].N, art.Groups[1].Tag, art.Groups[1].N)
	}
	if len(art.Blocks) != 2 {
		t.Fatalf("blocks 应跟着分块: %+v", art.Blocks)
	}
}

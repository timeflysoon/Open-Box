package sub

import (
	"encoding/base64"
	"testing"
)

func TestShadowrocketMetaLinesIgnored(t *testing.T) {
	cases := []struct {
		name  string
		body  string
		nodes int
	}{
		{"upper", "STATUS=ok\r\nREMARKS=test\r\nMAX=123\r\ntrojan://p@t.example.com:443#T", 1},
		{"mixed-case", "status=ok\nremarks=hello\nMax=1.5 GB\ntrojan://p@t.example.com:443#T", 1},
		{"interleaved", "trojan://p@t.example.com:443#A\nMAX=10\ntrojan://p@t.example.com:443#B\nREMARKS=x", 2},
		{"leading-space", "  MAX=10  \n  trojan://p@t.example.com:443#T", 1},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			res, err := Parse([]byte(c.body))
			if err != nil {
				t.Fatalf("Parse: %v", err)
			}
			if res.Format != FormatLinks || len(res.Nodes) != c.nodes || len(res.Skipped) != 0 {
				t.Fatalf("res=%+v", res)
			}
		})
	}
}

func TestShadowrocketMetaLinesInBase64(t *testing.T) {
	plain := "STATUS=ok\nMAX=100\ntrojan://p@t.example.com:443#T\nREMARKS=x\n"
	encoded := base64.StdEncoding.EncodeToString([]byte(plain))
	res, err := Parse([]byte(encoded))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if len(res.Nodes) != 1 || len(res.Skipped) != 0 {
		t.Fatalf("res=%+v", res)
	}
}

func TestShadowrocketMetaLineRequiresNoURL(t *testing.T) {
	if isShadowrocketMetaLine("MAX=foo://bar") {
		t.Fatal("含 :// 的行不能按元数据跳过")
	}
	if !isShadowrocketMetaLine("MAX=foo") || !isShadowrocketMetaLine("remarks=foo") || !isShadowrocketMetaLine("Status=foo") {
		t.Fatal("大小写不敏感的 STATUS=/REMARKS=/MAX= 应识别为元数据行")
	}
	res := parseLinks("trojan://p@t.example.com:443#T\nMAX=foo://bar\n", FormatLinks)
	if len(res.Nodes) != 1 || len(res.Skipped) != 1 || res.Skipped[0].Type != "" || res.Skipped[0].Reason != ReasonInvalid || res.Skipped[0].Name != "MAX=foo://bar" {
		t.Fatalf("res=%+v", res)
	}
	if _, err := Parse([]byte("MAX=foo://bar")); err != ErrUnrecognized {
		t.Fatalf("err=%v", err)
	}
	if _, err := Parse([]byte("STATUS=ok\nREMARKS=x\nMAX=1\n")); err != ErrUnrecognized {
		t.Fatalf("仅元数据行应为无法识别,得到 %v", err)
	}
}

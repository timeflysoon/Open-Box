package profile

import (
	"context"
	"fmt"
	"reflect"
	"strings"
	"testing"
)

// 511 的 routing 校验增量(实测 .5):名字禁 "."/".."/含 "/",站点集 ports 逐项校验,前置自定义分流 tabs 整套,
// routing.targetOverrides 形状校验。

func pol511(name string) string {
	return fmt.Sprintf(`{"id":"x1","name":%q,"default":"direct","domain":[],"domainKeyword":[],"domainSuffix":[],"ipCidr":[],"rulesets":[]}`, name)
}

func patchRouting(t *testing.T, svc *Service, body string) (map[string]any, error) {
	t.Helper()
	return svc.Patch(context.Background(), j(t, body))
}

func TestRoutingValidate511NameChecks(t *testing.T) {
	bad := []struct{ body, want string }{
		{`{"routing":{"fallbackName":"a/b"}}`, `routing.fallbackName must not be ".", ".." or contain "/"`},
		{`{"routing":{"fallbackName":".."}}`, `routing.fallbackName must not be ".", ".." or contain "/"`},
		{`{"routing":{"policies":[` + pol511("a/b") + `]}}`, `routing.policies[].name "a/b" must not be ".", ".." or contain "/"`},
		{`{"routing":{"policies":[` + pol511("..") + `]}}`, `routing.policies[].name ".." must not be ".", ".." or contain "/"`},
		// 末端重名也先撞「must not be」:511 实测重名的 a/b 报的是这条,不是 duplicated
		{`{"routing":{"policies":[` + pol511("a/b") + `,{"id":"x2","name":"a/b","default":"direct","domain":[],"domainKeyword":[],"domainSuffix":[],"ipCidr":[],"rulesets":[]}]}}`,
			`routing.policies[].name "a/b" must not be ".", ".." or contain "/"`},
	}
	for _, c := range bad {
		svc, _ := newSvc(t, nil)
		if _, err := patchRouting(t, svc, c.body); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s\n应是 %q,得到 %v", c.body, c.want, err)
		}
	}
	// 合法名字照常保存(带空格会被 trim,名字里的 - . 没问题)
	svc, _ := newSvc(t, nil)
	if _, err := patchRouting(t, svc, `{"routing":{"fallbackName":"其他名","policies":[`+pol511("A-b.c")+`]}}`); err != nil {
		t.Fatalf("合法名字应能存: %v", err)
	}
}

func TestRoutingValidate511PolicyPorts(t *testing.T) {
	bad := []string{
		`{"routing":{"policies":[{"id":"x1","name":"AAA","default":"direct","domain":[],"domainKeyword":[],"domainSuffix":[],"ipCidr":[],"rulesets":[],"ports":["70000"]}]}}`,
		`{"routing":{"policies":[{"id":"x1","name":"AAA","default":"direct","domain":[],"domainKeyword":[],"domainSuffix":[],"ipCidr":[],"rulesets":[],"ports":["1000-2000,70000"]}]}}`,
		`{"routing":{"policies":[{"id":"x1","name":"AAA","default":"direct","domain":[],"domainKeyword":[],"domainSuffix":[],"ipCidr":[],"rulesets":[],"ports":["abc"]}]}}`,
	}
	for _, body := range bad {
		svc, _ := newSvc(t, nil)
		if _, err := patchRouting(t, svc, body); err == nil || !strings.Contains(err.Error(), "routing.policies[].ports must contain ports like 51820 or 1000-2000") {
			t.Errorf("%s\n应报 ports 校验,得到 %v", body, err)
		}
	}
	svc, _ := newSvc(t, nil)
	if _, err := patchRouting(t, svc, `{"routing":{"policies":[{"id":"x1","name":"AAA","default":"direct","domain":[],"domainKeyword":[],"domainSuffix":[],"ipCidr":[],"rulesets":[],"ports":["443","1000-2000"]}]}}`); err != nil {
		t.Fatalf("合法 ports 应能存: %v", err)
	}
	got, _ := svc.Get(context.Background())
	p := got["routing"].(map[string]any)["policies"].([]any)[0].(map[string]any)
	if !reflect.DeepEqual(p["ports"], []any{"443", "1000-2000"}) {
		t.Fatalf("ports 没存上: %v", p["ports"])
	}
}

func TestRoutingValidate511CustomTabs(t *testing.T) {
	bad := []struct{ body, want string }{
		{`{"routing":{"custom":{"tabs":"x"}}}`, "routing.custom.tabs must be an array"},
		{`{"routing":{"custom":{"tabs":[{"id":"t1","outbound":"G1"}]}}}`, "routing.custom.tabs requires rules"},
		{`{"routing":{"custom":{"tabs":[{"id":"","outbound":"G1"}],"rules":[]}}}`, "routing.custom.tabs[].id must be a non-empty string of at most 128 characters"},
		{`{"routing":{"custom":{"tabs":[{"id":"` + strings.Repeat("x", 129) + `","outbound":"G1"}],"rules":[]}}}`, "routing.custom.tabs[].id must be a non-empty string of at most 128 characters"},
		{`{"routing":{"custom":{"tabs":[{"id":"t1","outbound":"G1"},{"id":"t1","outbound":"G2"}],"rules":[]}}}`, "routing.custom.tabs[].id must be unique"},
		{`{"routing":{"custom":{"tabs":[{"id":"t1","outbound":5}],"rules":[]}}}`, "routing.custom.tabs[].outbound must be a string"},
		{`{"routing":{"custom":{"tabs":[{"id":"t1","outbound":"G1"}],"rules":[{"type":"domain","value":"a.com","outbound":"G1"}]}}}`, "routing.custom.rules[].tabId must reference a tab"},
		{`{"routing":{"custom":{"tabs":[{"id":"t1","outbound":"G1"}],"rules":[{"type":"domain","value":"a.com","outbound":"G1","tabId":""}]}}}`, "routing.custom.rules[].tabId must be a non-empty string"},
		{`{"routing":{"custom":{"tabs":[{"id":"t1","outbound":"G1"}],"rules":[{"type":"domain","value":"a.com","outbound":"G1","tabId":"missing"}]}}}`, "routing.custom.rules[].tabId must reference a tab"},
		{`{"routing":{"custom":{"tabs":[{"id":"t1","outbound":"G1"}],"rules":[{"type":"domain","value":"a.com","outbound":"G2","tabId":"t1"}]}}}`, "routing.custom.rules[].outbound must match its tab"},
		{`{"routing":{"custom":{"tabs":[{"id":"t1","outbound":"G1"},{"id":"t2","outbound":"G2"}],"rules":[{"type":"domain","value":"b.com","outbound":"G2","tabId":"t2"},{"type":"domain","value":"a.com","outbound":"G1","tabId":"t1"}]}}}`, "routing.custom.rules must follow tab order"},
	}
	for _, c := range bad {
		svc, _ := newSvc(t, nil)
		if _, err := patchRouting(t, svc, c.body); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s\n应是 %q,得到 %v", c.body, c.want, err)
		}
	}
	// 合法的 tabs + rules 照常保存
	svc, _ := newSvc(t, nil)
	ok := `{"routing":{"custom":{"tabs":[{"id":"t1","outbound":"G1"},{"id":"t2","outbound":"G2"}],"rules":[{"type":"domain","value":"a.com","outbound":"G1","tabId":"t1"},{"type":"domain","value":"b.com","outbound":"G2","tabId":"t2"}]}}}`
	if _, err := patchRouting(t, svc, ok); err != nil {
		t.Fatalf("合法 tabs/rules 应能存: %v", err)
	}
	got, _ := svc.Get(context.Background())
	c := got["routing"].(map[string]any)["custom"].(map[string]any)
	if tabs, _ := c["tabs"].([]any); len(tabs) != 2 {
		t.Fatalf("tabs 没存上: %v", c["tabs"])
	}
}

func TestRoutingValidate511TargetOverrides(t *testing.T) {
	bad := []string{
		`{"routing":{"targetOverrides":"x"}}`,
		`{"routing":{"targetOverrides":[{"target":"10.0.0.0/8","policyId":"p1"}]}}`,
		`{"routing":{"targetOverrides":[{"target":"*.example.com","policyId":"p1"}]}}`,
		`{"routing":{"targetOverrides":[{"target":"","policyId":"p1"}]}}`,
		`{"routing":{"targetOverrides":[{"target":"example.com"}]}}`,
		`{"routing":{"targetOverrides":[{"target":"example.com","policyId":5}]}}`,
		`{"routing":{"targetOverrides":[{"target":"a_b.example.com","policyId":"p1"}]}}`,
		`{"routing":{"targetOverrides":[{"target":"-a.com","policyId":"p1"}]}}`,
	}
	for _, body := range bad {
		svc, _ := newSvc(t, nil)
		if _, err := patchRouting(t, svc, body); err == nil || !strings.Contains(err.Error(), "routing.targetOverrides must contain valid destinations and policy IDs") {
			t.Errorf("%s\n应报 targetOverrides 校验,得到 %v", body, err)
		}
	}
	// 合法:域名 / IP(v4/v6)/结尾点/单标签/全数字都行;policyId 空串也放行;多余字段保留(511 实测)
	svc, _ := newSvc(t, nil)
	ok := `{"routing":{"targetOverrides":[{"target":"example.com","policyId":"p1"},{"target":"1.2.3.4","policyId":""},{"target":"::1","policyId":"p1"},{"target":"Example.COM.","policyId":"p1","x":1}]}}`
	if _, err := patchRouting(t, svc, ok); err != nil {
		t.Fatalf("合法 targetOverrides 应能存: %v", err)
	}
	got, _ := svc.Get(context.Background())
	to := got["routing"].(map[string]any)["targetOverrides"].([]any)
	if len(to) != 4 {
		t.Fatalf("targetOverrides 没存上: %v", to)
	}
}

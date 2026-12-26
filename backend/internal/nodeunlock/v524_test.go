package nodeunlock

import (
	"testing"
	"time"

	"github.com/timeflysoon/Open-Box/backend/internal/probe"
)

func TestChatGPT524Detection(t *testing.T) {
	// 正常首页带 VPN 字样也不误判(524 正常页面误判修复)。
	if it := query(t, defaults())["chatgpt"]; it.Status != StatusYes || it.Region != "TW" {
		t.Fatalf("normal page: %+v", it)
	}
	// cf-mitigated: challenge 响应头 → failed/challenge
	r := defaults()
	w := withBody(200, "<html>ok</html>")
	w.CfMitigated = true
	r[atChatGPTWeb] = w
	if it := query(t, r)["chatgpt"]; it.Status != StatusFailed || it.Detail != DetailChallenge {
		t.Fatalf("cf-mitigated challenge: %+v", it)
	}
	// 挑战正文(just a moment / 403 challenge-platform)同样判 challenge
	for _, body := range []string{`<title>Just a moment...</title>`, `challenge-platform`, `window._cf_chl_opt`} {
		r = defaults()
		r[atChatGPTWeb] = withBody(403, body)
		if it := query(t, r)["chatgpt"]; it.Status != StatusFailed || it.Detail != DetailChallenge {
			t.Fatalf("challenge body %q: %+v", body, it)
		}
	}
	// 429 → failed/rate_limit
	r = defaults()
	r[atChatGPTWeb] = withBody(429, "slow down")
	if it := query(t, r)["chatgpt"]; it.Status != StatusFailed || it.Detail != DetailRateLimit {
		t.Fatalf("429: %+v", it)
	}
	// VPN/代理出口页 → banned/vpn
	for _, body := range []string{"unavailable in your country VPN", "<html>disable your vpn</html>", "using a vpn"} {
		r = defaults()
		r[atChatGPTWeb] = withBody(403, body)
		if it := query(t, r)["chatgpt"]; it.Status != StatusBanned || it.Detail != DetailVPN {
			t.Fatalf("vpn body %q: %+v", body, it)
		}
	}
	// 地区不支持 → no
	r = defaults()
	r[atChatGPTWeb] = withBody(200, "not available in your country")
	if it := query(t, r)["chatgpt"]; it.Status != StatusNo {
		t.Fatalf("country unavailable: %+v", it)
	}
	// Tor 出口 T1 → yes + TOR
	r = defaults()
	r[atChatGPT] = withBody(200, "loc=T1\n")
	if it := query(t, r)["chatgpt"]; it.Status != StatusYes || it.Region != "TOR" {
		t.Fatalf("tor: %+v", it)
	}
	// 坏页标题 → failed/bad_response;异常跳转 → failed/<reason>
	r = defaults()
	r[atChatGPTWeb] = withBody(200, "<title>503</title>")
	if it := query(t, r)["chatgpt"]; it.Status != StatusFailed || it.Detail != "bad_response" {
		t.Fatalf("bad page: %+v", it)
	}
	r = defaults()
	r[atChatGPTWeb] = probe.Result{Status: 302, Location: "https://example.com/"}
	if it := query(t, r)["chatgpt"]; it.Status != StatusFailed || it.Detail != "unexpected_redirect" {
		t.Fatalf("unexpected redirect: %+v", it)
	}
	r = defaults()
	r[atChatGPTWeb] = probe.Result{Status: 302, Location: "https://auth.openai.com/log-in"}
	if it := query(t, r)["chatgpt"]; it.Status != StatusYes {
		t.Fatalf("auth redirect healthy: %+v", it)
	}
}

func TestChatGPTChallengeRetainsRecentSameRegionQualification(t *testing.T) {
	l := NewLedger(nil)
	now := time.Unix(1800000000, 0)
	l.SetNow(func() time.Time { return now })
	l.RecordNodeItems("n1", "fp1", []Item{{ID: "chatgpt", Status: StatusYes, Region: "TW"}}, "", "manual", now)
	ch := []Item{{ID: "chatgpt", Status: StatusFailed, Detail: DetailChallenge, Region: "TW"}}
	preserved := l.RecordNodeItems("n1", "fp1", ch, "", "periodic", now.Add(time.Hour))
	if preserved {
		t.Fatalf("challenge with retained qualification should still record display result")
	}
	items, _ := l.NodeItems("n1")
	if items["chatgpt"].Status != StatusFailed || items["chatgpt"].Detail != DetailChallenge {
		t.Fatalf("display should be challenge: %+v", items["chatgpt"])
	}
	if !l.HasPriorPass("n1", "chatgpt") {
		t.Fatalf("same-region recent pass should retain qualification")
	}
	if toks := l.PassedTokens("n1"); len(toks) != 1 || toks[0] != "chatgpt" {
		t.Fatalf("passed tokens should retain chatgpt: %v", toks)
	}
	if ok, _ := l.InspectNodeForPolicy("n1", []string{"chatgpt"}, "and"); !ok {
		t.Fatalf("policy should still match during challenge retention")
	}
	if !l.ChatGPTPlatformHeld("n1", now.Add(time.Hour+time.Minute)) {
		t.Fatalf("first challenge hold should be active 15m")
	}
	if l.ChatGPTPlatformHeld("n1", now.Add(time.Hour+20*time.Minute)) {
		t.Fatalf("first challenge hold should expire after 15m")
	}
	// 不同地区的人机验证不保留旧地区资格
	l2 := NewLedger(nil)
	l2.SetNow(func() time.Time { return now })
	l2.RecordNodeItems("n2", "fp2", []Item{{ID: "chatgpt", Status: StatusYes, Region: "TW"}}, "", "manual", now)
	l2.RecordNodeItems("n2", "fp2", []Item{{ID: "chatgpt", Status: StatusFailed, Detail: DetailChallenge, Region: "JP"}}, "", "periodic", now.Add(time.Hour))
	if l2.HasPriorPass("n2", "chatgpt") {
		t.Fatalf("different region must not retain qualification")
	}
	// 超过 24h 的旧通过不再保留
	l3 := NewLedger(nil)
	l3.SetNow(func() time.Time { return now })
	l3.RecordNodeItems("n3", "fp3", []Item{{ID: "chatgpt", Status: StatusYes, Region: "TW"}}, "", "manual", now)
	l3.RecordNodeItems("n3", "fp3", ch, "", "periodic", now.Add(25*time.Hour))
	if l3.HasPriorPass("n3", "chatgpt") {
		t.Fatalf("stale pass must not retain qualification")
	}
	// 之后恢复正常结果会清掉 hold 并更新结论
	l.RecordNodeItems("n1", "fp1", []Item{{ID: "chatgpt", Status: StatusNo, Region: "TW"}}, "", "manual", now.Add(2*time.Hour))
	if l.ChatGPTPlatformHeld("n1", now.Add(2*time.Hour+time.Minute)) || l.HasPriorPass("n1", "chatgpt") {
		t.Fatalf("normal result should clear challenge state")
	}
}

func TestPruneRemovedNodeByTagOrFingerprint(t *testing.T) {
	l := NewLedger(nil)
	now := time.Unix(1800000000, 0)
	l.RecordNodeItems("keep-tag", "fp1", []Item{{ID: "chatgpt", Status: StatusYes}}, "", "", now)
	l.RecordNodeItems("renamed", "fp-keep", []Item{{ID: "chatgpt", Status: StatusYes}}, "", "", now)
	l.RecordNodeItems("removed", "fp-gone", []Item{{ID: "chatgpt", Status: StatusYes}}, "", "", now)
	n := l.PruneNodes(map[string]bool{"keep-tag": true, "fp-keep": true})
	if n != 1 {
		t.Fatalf("prune count = %d, want 1", n)
	}
	if _, ok := l.NodeItems("removed"); ok {
		t.Fatalf("removed node entry should be dropped")
	}
	if _, ok := l.NodeItems("renamed"); !ok {
		t.Fatalf("fingerprint-matched renamed entry should stay")
	}
}

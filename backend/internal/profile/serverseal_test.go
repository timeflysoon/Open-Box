package profile

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestServerSealMaskReveal(t *testing.T) {
	svc, st := newSvc(t, nil)
	ctx := context.Background()
	servers := `[
		{"id":"ss1","name":"SS","protocol":"shadowsocks","address":"1.2.3.4","port":7081,"method":"aes-256-gcm","password":"sspass"},
		{"id":"vl1","name":"VL","protocol":"vless","address":"v.example.com","port":7082,"uuid":"11111111-2222-3333-4444-555555555555","tls":true},
		{"id":"tu1","name":"TU","protocol":"tuic","address":"t.example.com","port":7083,"uuid":"11111111-2222-3333-4444-555555555555","password":"tupass"},
		{"id":"hy1","name":"HY","protocol":"hysteria2","address":"h.example.com","port":7084,"password":"hypass","obfs":"obfspass"},
		{"id":"mx1","name":"MX","protocol":"mixed","address":"192.168.1.5","port":7085,"username":"u","password":"mpass"},
		{"id":"mx2","name":"MX2","protocol":"mixed","address":"192.168.1.6","port":7086}
	]`
	if _, err := svc.Patch(ctx, j(t, `{"servers":`+servers+`}`)); err != nil {
		t.Fatal(err)
	}
	// 原始存储里不能有明文密码/混淆密码,只有本机封存字段
	raw := map[string]any{}
	if _, err := st.Load(storeName, &raw); err != nil {
		t.Fatal(err)
	}
	rawList := raw["servers"].([]any)
	for _, e := range rawList {
		m := e.(map[string]any)
		if _, has := m["password"]; has {
			t.Fatalf("原始档案不该有明文 password: %v", m)
		}
		if _, has := m["obfs"]; has {
			t.Fatalf("原始档案不该有明文 obfs: %v", m)
		}
	}
	ss := rawList[0].(map[string]any)
	if ss["passwordSealed"] == "" || ss["passwordSealed"] == nil {
		t.Fatalf("ss 缺少 passwordSealed: %v", ss)
	}
	hy := rawList[3].(map[string]any)
	if hy["passwordSealed"] == nil || hy["obfsSealed"] == nil {
		t.Fatalf("hy 缺少封存字段: %v", hy)
	}
	if b, err := os.ReadFile(filepath.Join(st.Dir(), ".server-secret-seal")); err != nil || len(b) != 32 {
		t.Fatalf("server seal file: %v %d", err, len(b))
	}

	// 内部 Get 解封成明文
	got, err := svc.Get(ctx)
	if err != nil {
		t.Fatal(err)
	}
	list := got["servers"].([]any)
	if list[0].(map[string]any)["password"] != "sspass" || list[3].(map[string]any)["obfs"] != "obfspass" {
		t.Fatalf("Get 应解封明文: %v", list)
	}

	// HTTP 响应形状:脱敏 + 掩码规则(<=4 全 ****,>4 首尾保留)
	masked := MaskedProfile(got)
	ml := masked["servers"].([]any)
	if _, has := ml[0].(map[string]any)["password"]; has {
		t.Fatalf("MaskedProfile 不该带明文: %v", ml[0])
	}
	checkMask := func(idx int, pwMask, obMask string, hasPw, hasOb bool) {
		t.Helper()
		m := ml[idx].(map[string]any)
		if (m["hasPassword"] == true) != hasPw || (m["hasObfs"] == true) != hasOb {
			t.Fatalf("idx %d hasPassword/hasObfs 不符: %v", idx, m)
		}
		if pwMask != "" && m["passwordMask"] != pwMask {
			t.Fatalf("idx %d passwordMask=%v want %s", idx, m["passwordMask"], pwMask)
		}
		if obMask != "" && m["obfsMask"] != obMask {
			t.Fatalf("idx %d obfsMask=%v want %s", idx, m["obfsMask"], obMask)
		}
	}
	checkMask(0, "s****s", "", true, false)
	checkMask(1, "", "", false, false)
	checkMask(2, "t****s", "", true, false)
	checkMask(3, "h****s", "o****s", true, true)
	checkMask(4, "m****s", "", true, false)
	checkMask(5, "", "", false, false)

	// RevealServer
	srv, err := svc.RevealServer(ctx, "hy1")
	if err != nil || srv.Password != "hypass" || srv.Obfs != "obfspass" || srv.ShareLink == "" || srv.Name != "HY" {
		t.Fatalf("reveal hy1=%+v err=%v", srv, err)
	}
	if _, err := svc.RevealServer(ctx, "nope"); !errors.Is(err, ErrServerNotFound) {
		t.Fatalf("不存在应 ErrServerNotFound: %v", err)
	}

	// 面板把脱敏后的列表整份写回(改个名字):密码/混淆必须原样保留
	mlCopy := Clone(ml).([]any)
	mlCopy[0].(map[string]any)["name"] = "SS-renamed"
	mlCopy[3].(map[string]any)["name"] = "HY-renamed"
	if _, err := svc.Patch(ctx, map[string]any{"servers": mlCopy}); err != nil {
		t.Fatalf("脱敏占位写回失败: %v", err)
	}
	srv, err = svc.RevealServer(ctx, "ss1")
	if err != nil || srv.Password != "sspass" || srv.Name != "SS-renamed" {
		t.Fatalf("占位写回后密码丢了: %+v %v", srv, err)
	}
	srv, _ = svc.RevealServer(ctx, "hy1")
	if srv.Password != "hypass" || srv.Obfs != "obfspass" {
		t.Fatalf("占位写回后 hy 凭据丢了: %+v", srv)
	}

	// clearPassword / clearObfs
	clearList := Clone(mlCopy).([]any)
	mx := clearList[4].(map[string]any)
	delete(mx, "username")
	delete(mx, "hasPassword")
	delete(mx, "passwordMask")
	mx["clearPassword"] = true
	hy2 := clearList[3].(map[string]any)
	delete(hy2, "hasObfs")
	delete(hy2, "obfsMask")
	hy2["clearObfs"] = true
	if _, err := svc.Patch(ctx, map[string]any{"servers": clearList}); err != nil {
		t.Fatalf("clear 标记写回失败: %v", err)
	}
	srv, _ = svc.RevealServer(ctx, "mx1")
	if srv.Password != "" || srv.Obfs != "" || srv.ShareLink != "socks5://192.168.1.5:7085#MX" {
		t.Fatalf("clearPassword 后: %+v", srv)
	}
	srv, _ = svc.RevealServer(ctx, "hy1")
	if srv.Password != "hypass" || srv.Obfs != "" {
		t.Fatalf("clearObfs 后应保留密码清掉混淆: %+v", srv)
	}

	// 封存文件缺失/不匹配:ServerSealErrorCode 对应上游错误码与文案
	sealPath := filepath.Join(st.Dir(), ".server-secret-seal")
	if err := os.Remove(sealPath); err != nil {
		t.Fatal(err)
	}
	svc2 := New(st, nil, svc.log)
	_, err = svc2.RevealServer(ctx, "ss1")
	if code, msg, ok := ServerSealErrorCode(err); !ok || code != "SEAL_KEY_MISSING" || msg != "本机凭据封存密钥缺失，无法解密查看原密码，请重新设置服务器密码" {
		t.Fatalf("missing server seal: %v code=%s msg=%s ok=%v", err, code, msg, ok)
	}
	if err := os.WriteFile(sealPath, []byte("0123456789abcdef0123456789abcdef"), 0o600); err != nil {
		t.Fatal(err)
	}
	svc3 := New(st, nil, svc.log)
	_, err = svc3.RevealServer(ctx, "ss1")
	if code, msg, ok := ServerSealErrorCode(err); !ok || code != "SEAL_KEY_MISMATCH" || msg != "本机凭据封存密钥不匹配，无法解密查看原密码，请重新设置服务器密码" {
		t.Fatalf("mismatch server seal: %v code=%s msg=%s ok=%v", err, code, msg, ok)
	}
}

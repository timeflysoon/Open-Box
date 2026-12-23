package servers

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/timeflysoon/Open-Box/backend/internal/apikeys"
	"github.com/timeflysoon/Open-Box/backend/internal/profile"
	"github.com/timeflysoon/Open-Box/backend/internal/secretseal"
)

func TestRevealEndpointAuditAndCSRF(t *testing.T) {
	var audits []apikeys.AuditEntry
	var gotID string
	d := Deps{
		Reveal: func(ctx context.Context, id string) (profile.ServerSecret, error) {
			gotID = id
			return profile.ServerSecret{ID: "srv1", Name: "客厅", Password: "pw", Obfs: "", ShareLink: "socks5://u:pw@1.2.3.4:7080#%E5%AE%A2%E5%8E%85"}, nil
		},
		Audit: func(e apikeys.AuditEntry) { audits = append(audits, e) },
	}
	mux := http.NewServeMux()
	Register(mux, d)
	do := func(hdr map[string]string) *httptest.ResponseRecorder {
		req := httptest.NewRequest("POST", "/api/openbox/servers/srv1/reveal", strings.NewReader("{}"))
		req.Host = "example.com:3036"
		req.RemoteAddr = "192.168.2.50:12345"
		for k, v := range hdr {
			req.Header.Set(k, v)
		}
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		return rec
	}
	rec := do(nil)
	if rec.Code != 403 || !strings.Contains(rec.Body.String(), "INVALID_REQUEST") {
		t.Fatalf("无 Origin 应 CSRF 拒绝: %d %s", rec.Code, rec.Body)
	}
	rec = do(map[string]string{"Origin": "http://example.com:3036"})
	if rec.Code != 200 {
		t.Fatalf("同源 reveal 应 200: %d %s", rec.Code, rec.Body)
	}
	var out map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	if out["id"] != "srv1" || out["password"] != "pw" || out["obfs"] != "" || out["shareLink"] == "" {
		t.Fatalf("reveal 响应=%v", out)
	}
	if gotID != "srv1" || len(audits) != 1 {
		t.Fatalf("id=%q audits=%+v", gotID, audits)
	}
	a := audits[0]
	if a.Event != "server_secret_revealed" || a.KeyID != "srv1" || a.KeyName != "客厅" || a.Method != "POST" || a.Path != "/api/openbox/servers/srv1/reveal" || a.Status != 200 || a.ClientIP != "192.168.2.50" || a.Detail != "hasObfs=false" {
		t.Fatalf("audit=%+v", a)
	}
}

func TestRevealErrorsAndPasswordDisabled(t *testing.T) {
	mux := http.NewServeMux()
	Register(mux, Deps{
		Reveal: func(ctx context.Context, id string) (profile.ServerSecret, error) {
			switch id {
			case "missing":
				return profile.ServerSecret{}, profile.ErrServerNotFound
			case "seal":
				return profile.ServerSecret{}, secretseal.ErrKeyMissing
			case "bad":
				return profile.ServerSecret{}, secretseal.ErrKeyMismatch
			}
			return profile.ServerSecret{ID: id, Obfs: "ob", Name: "N"}, nil
		},
	})
	do := func(id string, hdr map[string]string) *httptest.ResponseRecorder {
		req := httptest.NewRequest("POST", "/api/openbox/servers/"+id+"/reveal", nil)
		req.Host = "example.com"
		for k, v := range hdr {
			req.Header.Set(k, v)
		}
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		return rec
	}
	same := map[string]string{"Origin": "http://example.com"}
	rec := do("missing", same)
	if rec.Code != 404 || !strings.Contains(rec.Body.String(), `"code":"NOT_FOUND"`) || !strings.Contains(rec.Body.String(), `"message":"共享服务器不存在"`) {
		t.Fatalf("missing: %d %s", rec.Code, rec.Body)
	}
	rec = do("seal", same)
	if rec.Code != 409 || !strings.Contains(rec.Body.String(), `"code":"SEAL_KEY_MISSING"`) || !strings.Contains(rec.Body.String(), "本机凭据封存密钥缺失") {
		t.Fatalf("seal missing: %d %s", rec.Code, rec.Body)
	}
	rec = do("bad", same)
	if rec.Code != 409 || !strings.Contains(rec.Body.String(), `"code":"SEAL_KEY_MISMATCH"`) || !strings.Contains(rec.Body.String(), "本机凭据封存密钥不匹配") {
		t.Fatalf("seal mismatch: %d %s", rec.Code, rec.Body)
	}
	rec = do("ok", same)
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), `"obfs":"ob"`) {
		t.Fatalf("ok: %d %s", rec.Code, rec.Body)
	}

	muxDisabled := http.NewServeMux()
	Register(muxDisabled, Deps{
		Reveal:         func(ctx context.Context, id string) (profile.ServerSecret, error) { return profile.ServerSecret{}, nil },
		SecretsEnabled: func() bool { return false },
	})
	req := httptest.NewRequest("POST", "/api/openbox/servers/srv1/reveal", nil)
	req.Host = "example.com"
	rec = httptest.NewRecorder()
	muxDisabled.ServeHTTP(rec, req)
	if rec.Code != 403 || !strings.Contains(rec.Body.String(), `"code":"ACCESS_PASSWORD_DISABLED"`) || !strings.Contains(rec.Body.String(), "请先开启访问密码后再查看或导出明文凭据") {
		t.Fatalf("password disabled reveal: %d %s", rec.Code, rec.Body)
	}
}

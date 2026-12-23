package clientapp

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/hmac"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"strings"
	"testing"

	"github.com/timeflysoon/Open-Box/backend/internal/store"
)

func pairForTest(t *testing.T) (*Service, Issue, string) {
	t.Helper()
	ctx := context.Background()
	s := fileSvc(t)
	is, err := s.ClientConfig(ctx)
	if err != nil {
		t.Fatal(err)
	}
	key, err := pairDeriveKey(is.PairCode, is.RouterID, is.Nonce)
	if err != nil {
		t.Fatal(err)
	}
	mac := hmac.New(sha256.New, key)
	mac.Write([]byte("openbox-pair-v1:" + is.Nonce))
	proof := base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
	sealed, err := s.PairPost(ctx, is.RouterID, is.Nonce, proof)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := base64.RawURLEncoding.DecodeString(sealed)
	if err != nil {
		t.Fatal(err)
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		t.Fatal(err)
	}
	g, err := cipher.NewGCM(block)
	if err != nil {
		t.Fatal(err)
	}
	plain, err := g.Open(nil, raw[:12], raw[12:], nil)
	if err != nil {
		t.Fatal(err)
	}
	var cred struct {
		Token string `json:"token"`
	}
	if err := json.Unmarshal(plain, &cred); err != nil || cred.Token == "" {
		t.Fatalf("解不开配对凭据: %s %v", plain, err)
	}
	return s, is, cred.Token
}

func TestConfigByTokenReportsStateWriteError(t *testing.T) {
	s, is, token := pairForTest(t)
	if err := store.WithDB(s.Store.Dir(), func(db *sql.DB) error {
		_, err := db.Exec(`CREATE TRIGGER fail_clientapp BEFORE UPDATE ON app_storage
			WHEN NEW.key = 'openbox/client-app'
			BEGIN SELECT RAISE(ABORT, 'boom'); END;`)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	_, err := s.ConfigByToken(context.Background(), is.RouterID, token, "1.2.3.4")
	if err == nil || !strings.Contains(err.Error(), "记录设备同步状态失败") {
		t.Fatalf("写库失败应返回错误,得到 %v", err)
	}
}

func TestRotateReportsClearDevicesWriteError(t *testing.T) {
	s, _, _ := pairForTest(t)
	if err := store.WithDB(s.Store.Dir(), func(db *sql.DB) error {
		_, err := db.Exec(`CREATE TRIGGER fail_clear_devices BEFORE UPDATE ON app_storage
			WHEN NEW.key = 'openbox/client-app' AND NEW.value NOT LIKE '%"clientDevices"%'
			BEGIN SELECT RAISE(ABORT, 'boom'); END;`)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	_, err := s.RotateClientConfig(context.Background())
	if err == nil || !strings.Contains(err.Error(), "读写客户端配置状态失败") {
		t.Fatalf("写库失败应返回错误,得到 %v", err)
	}
}

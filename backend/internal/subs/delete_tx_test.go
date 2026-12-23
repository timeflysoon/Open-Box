package subs

import (
	"context"
	"database/sql"
	"strings"
	"testing"

	"github.com/timeflysoon/Open-Box/backend/internal/store"
	"github.com/timeflysoon/Open-Box/backend/internal/sub"
)

// 删除订阅时连同登录凭据一起在一个事务里删;凭据删除失败要回滚订阅和节点,不能只删一半。
func TestDeleteRollsBackWhenCredentialDeleteFails(t *testing.T) {
	dir := t.TempDir()
	st, err := store.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	recs := []Record{{ID: "s1", Name: "A", Enabled: true, Account: map[string]any{"id": "11111111-2222-4333-8444-555555555555"}}}
	nodes := []sub.Node{{Tag: "n1", Type: "ss", Server: "s", ServerPort: 1, SubscriptionID: "s1"}}
	if err := st.SaveMany(map[string]any{"subscriptions": recs, "nodes": nodes}); err != nil {
		t.Fatal(err)
	}
	if err := st.PutSettingRaw(loginKeyPrefix+"11111111-2222-4333-8444-555555555555", `{"id":"11111111-2222-4333-8444-555555555555"}`); err != nil {
		t.Fatal(err)
	}
	if err := store.WithDB(dir, func(db *sql.DB) error {
		_, err := db.Exec(`CREATE TRIGGER fail_login_delete BEFORE DELETE ON app_storage
			WHEN OLD.key = 'openbox/subscription-login/11111111-2222-4333-8444-555555555555'
			BEGIN SELECT RAISE(ABORT, 'boom'); END;`)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	s := New(st, nil)
	_, err = s.Delete(context.Background(), "s1")
	if err == nil || !strings.Contains(err.Error(), "删除登录凭据失败") {
		t.Fatalf("应返回删除登录凭据失败,得到 %v", err)
	}
	recsAfter, nodesAfter, err := s.Dump(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(recsAfter) != 1 || recsAfter[0].ID != "s1" || len(nodesAfter["s1"]) != 1 {
		t.Fatalf("失败后订阅和节点应整体回滚: recs=%+v nodes=%+v", recsAfter, nodesAfter)
	}
	if raw, ok, err := st.SettingRaw(loginKeyPrefix + "11111111-2222-4333-8444-555555555555"); err != nil || !ok || raw == "" {
		t.Fatalf("登录凭据应保持原样: %q %v %v", raw, ok, err)
	}

	// 去掉触发器后删除成功,凭据也一起删掉
	if err := store.WithDB(dir, func(db *sql.DB) error {
		_, err := db.Exec(`DROP TRIGGER fail_login_delete`)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Delete(context.Background(), "s1"); err != nil {
		t.Fatal(err)
	}
	if recsAfter, _, _ := s.Dump(context.Background()); len(recsAfter) != 0 {
		t.Fatalf("删除后不该还有订阅: %+v", recsAfter)
	}
	if _, ok, err := st.SettingRaw(loginKeyPrefix + "11111111-2222-4333-8444-555555555555"); err != nil || ok {
		t.Fatalf("登录凭据应一起删除: ok=%v err=%v", ok, err)
	}
}

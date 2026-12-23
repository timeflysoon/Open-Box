package dnsfilter

import (
	"database/sql"
	"strings"
	"testing"

	"github.com/timeflysoon/Open-Box/backend/internal/store"
)

func TestMarkAppliedReturnsWriteError(t *testing.T) {
	dir := t.TempDir()
	st, err := store.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	if err := st.Save(StateFile, map[string]any{"lists": map[string]any{}}); err != nil {
		t.Fatal(err)
	}
	if err := store.WithDB(dir, func(db *sql.DB) error {
		_, err := db.Exec(`CREATE TRIGGER fail_dnsfilter BEFORE UPDATE ON app_storage
			WHEN NEW.key = 'openbox/dns-filter'
			BEGIN SELECT RAISE(ABORT, 'boom'); END;`)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	sv := &Service{Store: st}
	if err := sv.MarkApplied(true, "k"); err == nil || !strings.Contains(err.Error(), "保存名单应用状态失败") {
		t.Fatalf("写库失败应返回错误,得到 %v", err)
	}
}

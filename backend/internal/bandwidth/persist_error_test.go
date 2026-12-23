package bandwidth

import (
	"database/sql"
	"strings"
	"testing"

	"github.com/timeflysoon/Open-Box/backend/internal/store"
)

func TestSaveHistoryReportsWriteError(t *testing.T) {
	dir := t.TempDir()
	st, err := store.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.WithDB(dir, func(db *sql.DB) error {
		_, err := db.Exec(`CREATE TRIGGER fail_bw BEFORE INSERT ON app_storage
			WHEN NEW.key = 'openbox/bandwidth-history'
			BEGIN SELECT RAISE(ABORT, 'boom'); END;`)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	s := &Service{Store: st}
	if err := s.saveHistoryLocked(); err == nil || !strings.Contains(err.Error(), "保存测速历史失败") {
		t.Fatalf("写库失败应返回错误,得到 %v", err)
	}
}

package subs

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"sync"
	"testing"

	"github.com/timeflysoon/Open-Box/backend/internal/store"
	"github.com/timeflysoon/Open-Box/backend/internal/sub"
)

func guardRec(id string) Record {
	return Record{ID: id, Name: "A", Enabled: true, URL: "http://example.test/sub", Format: "sharelink", NodeCount: 1, Rename: map[string]any{"enabled": false}}
}

func fetchedLink(tag string) *sub.Fetched {
	return &sub.Fetched{Body: []byte("trojan://password@192.0.2.10:443#" + tag + "\n")}
}

func storedTags(t *testing.T, s *Service, id string) []string {
	t.Helper()
	_, nodes, err := s.loadAll()
	if err != nil {
		t.Fatal(err)
	}
	out := []string{}
	for _, n := range nodes[id] {
		out = append(out, n.Tag)
	}
	return out
}

// 526: 两条刷新并发时旧请求的响应不能覆盖新请求;旧请求返回 409 对应的 ErrRefreshSuperseded。
func TestRefreshStaleResponseDiscarded(t *testing.T) {
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	started := make(chan string, 2)
	release := map[string]chan struct{}{"A": make(chan struct{}), "B": make(chan struct{})}
	var mu sync.Mutex
	calls := 0
	s := New(st, func(_ context.Context, _ string, _ string) (*sub.Fetched, error) {
		mu.Lock()
		calls++
		n := calls
		mu.Unlock()
		tag := "A"
		if n == 2 {
			tag = "B"
		}
		started <- tag
		<-release[tag]
		return fetchedLink(tag), nil
	})
	if err := s.persist([]Record{guardRec("a")}, map[string][]sub.Node{"a": mk("OLD")}); err != nil {
		t.Fatal(err)
	}
	errA := make(chan error, 1)
	go func() { _, err := s.Refresh(context.Background(), "a", nil); errA <- err }()
	if got := <-started; got != "A" {
		t.Fatalf("第一次拉取应是 A: %s", got)
	}
	errB := make(chan error, 1)
	go func() { _, err := s.Refresh(context.Background(), "a", nil); errB <- err }()
	if got := <-started; got != "B" {
		t.Fatalf("第二次拉取应是 B: %s", got)
	}
	close(release["B"])
	if err := <-errB; err != nil {
		t.Fatalf("B 应成功: %v", err)
	}
	close(release["A"])
	if err := <-errA; !errors.Is(err, ErrRefreshSuperseded) {
		t.Fatalf("A 应被判过期, err=%v", err)
	}
	if got := storedTags(t, s, "a"); len(got) != 1 || !strings.HasPrefix(got[0], "B") {
		t.Fatalf("最终节点应保留 B 的结果: %v", got)
	}
}

// 526: 刷新进行中被改名等非刷新修改撞上时,刷新不覆盖新记录,返回 ErrModifiedWhileRefreshing。
func TestRefreshModifiedWhileRefreshing(t *testing.T) {
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	started := make(chan struct{})
	release := make(chan struct{})
	s := New(st, func(context.Context, string, string) (*sub.Fetched, error) {
		close(started)
		<-release
		return fetchedLink("REFRESHED"), nil
	})
	if err := s.persist([]Record{guardRec("a")}, map[string][]sub.Node{"a": mk("OLD")}); err != nil {
		t.Fatal(err)
	}
	errCh := make(chan error, 1)
	go func() { _, err := s.Refresh(context.Background(), "a", nil); errCh <- err }()
	<-started
	newName := "RENAMED"
	if _, err := s.Update(context.Background(), "a", Input{Name: &newName}); err != nil {
		t.Fatalf("改名应成功: %v", err)
	}
	close(release)
	if err := <-errCh; !errors.Is(err, ErrModifiedWhileRefreshing) {
		t.Fatalf("刷新应报记录已修改, err=%v", err)
	}
	recs, err := s.List(context.Background())
	if err != nil || len(recs) != 1 || recs[0].Name != "RENAMED" {
		t.Fatalf("应保留新名字: %v %v", recs, err)
	}
	if got := storedTags(t, s, "a"); len(got) != 1 || got[0] != "OLD" {
		t.Fatalf("刷新结果不该写回: %v", got)
	}
}

// 526: 两条需要联网的更新/刷新并发时,旧请求被更新的请求抢先返回 ErrRefreshSuperseded;
// 慢的来源更新遇到并发改名则提交时合并,不丢改名。
func TestUpdateRebuildGuardAndMerge(t *testing.T) {
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	started := make(chan struct{})
	release := make(chan struct{})
	s := New(st, func(ctx context.Context, u, _ string) (*sub.Fetched, error) {
		if strings.Contains(u, "slow") {
			close(started)
			select {
			case <-release:
			case <-ctx.Done():
				return nil, ctx.Err()
			}
			return fetchedLink("SLOW"), nil
		}
		return fetchedLink("FAST"), nil
	})
	if err := s.persist([]Record{guardRec("a")}, map[string][]sub.Node{"a": mk("OLD")}); err != nil {
		t.Fatal(err)
	}
	slowSrc := Source{URL: "http://example.test/slow"}
	errSlow := make(chan error, 1)
	go func() { _, err := s.Update(context.Background(), "a", Input{Source: &slowSrc}); errSlow <- err }()
	<-started
	newName := "NEW-NAME"
	if _, err := s.Update(context.Background(), "a", Input{Name: &newName}); err != nil {
		t.Fatalf("并发改名失败: %v", err)
	}
	close(release)
	if err := <-errSlow; err != nil {
		// 慢更新在改名之后才提交,按合并路径应成功
		t.Fatalf("慢更新应成功: %v", err)
	}
	// 慢更新遇到非刷新改名应合并成功并保留新名字。
	res, err := s.List(context.Background())
	if err != nil || len(res) != 1 || res[0].Name != "NEW-NAME" || res[0].URL != slowSrc.URL {
		t.Fatalf("慢更新应与并发改名合并: %+v err=%v", res, err)
	}
	if got := storedTags(t, s, "a"); len(got) != 1 || got[0] != "SLOW" {
		t.Fatalf("慢更新节点应写入: %v", got)
	}

	// 两条联网更新竞争:先发的被后发的取代。
	st2, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st2.Close() })
	s2started := make(chan struct{})
	s2release := make(chan struct{})
	s2 := New(st2, func(ctx context.Context, u, _ string) (*sub.Fetched, error) {
		if strings.Contains(u, "slow") {
			close(s2started)
			<-s2release
			return fetchedLink("SLOW"), nil
		}
		return fetchedLink("FAST"), nil
	})
	if err := s2.persist([]Record{guardRec("a")}, map[string][]sub.Node{"a": mk("OLD")}); err != nil {
		t.Fatal(err)
	}
	slow := Source{URL: "http://example.test/slow"}
	fast := Source{URL: "http://example.test/fast"}
	errSlow2 := make(chan error, 1)
	go func() { _, err := s2.Update(context.Background(), "a", Input{Source: &slow}); errSlow2 <- err }()
	<-s2started
	if _, err := s2.Update(context.Background(), "a", Input{Source: &fast}); err != nil {
		t.Fatalf("快更新失败: %v", err)
	}
	close(s2release)
	if err := <-errSlow2; !errors.Is(err, ErrRefreshSuperseded) {
		t.Fatalf("慢更新应被取代, err=%v", err)
	}
	if got := storedTags(t, s2, "a"); len(got) != 1 || got[0] != "FAST" {
		t.Fatalf("最终应保留快更新的节点: %v", got)
	}
}

// 512: 订阅与节点在同一个事务里保存;第二个 key 写失败时两行都要回滚,接口/服务返回错误。
func TestSubsPersistTransactionalRollback(t *testing.T) {
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	s := New(st, nil)
	if err := s.persist([]Record{guardRec("a")}, map[string][]sub.Node{"a": mk("OLD")}); err != nil {
		t.Fatal(err)
	}
	if err := store.WithDB(st.Dir(), func(db *sql.DB) error {
		_, err := db.Exec(`CREATE TRIGGER fail_subs BEFORE INSERT ON app_storage
			WHEN NEW.key = 'openbox/subscriptions'
			BEGIN SELECT RAISE(ABORT, 'boom'); END;`)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	newName := "SHOULD-NOT-SAVE"
	if _, err := s.Update(context.Background(), "a", Input{Name: &newName}); err == nil {
		t.Fatal("写 subscriptions 失败时 Update 应返回错误")
	}
	recs, err := s.List(context.Background())
	if err != nil || len(recs) != 1 || recs[0].Name != "A" {
		t.Fatalf("subscriptions 应回滚: %+v err=%v", recs, err)
	}
	if got := storedTags(t, s, "a"); len(got) != 1 || got[0] != "OLD" {
		t.Fatalf("nodes 也应回滚: %v", got)
	}
	if _, err := s.Delete(context.Background(), "a"); err == nil {
		t.Fatal("写 subscriptions 失败时 Delete 应返回错误")
	}
	if recs, _ := s.List(context.Background()); len(recs) != 1 {
		t.Fatalf("删除失败不应删掉订阅: %v", recs)
	}
	if got := storedTags(t, s, "a"); len(got) != 1 || got[0] != "OLD" {
		t.Fatalf("删除失败不应删掉节点: %v", got)
	}
}

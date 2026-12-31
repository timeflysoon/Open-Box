package cachefile

import (
	"context"
	"errors"
	"net/netip"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/sagernet/bbolt"
	"github.com/sagernet/sing-box/adapter"
	"github.com/sagernet/sing-box/dns/transport/fakeip"
	"github.com/sagernet/sing/common/logger"
	"github.com/sagernet/sing/service"
)

func openboxPersistenceCache(t *testing.T, path string) (*CacheFile, func()) {
	t.Helper()
	db, err := bbolt.Open(path, 0600, nil)
	if err != nil {
		t.Fatal(err)
	}
	db.MaxBatchDelay = time.Millisecond
	c := &CacheFile{DB: db, storeFakeIP: true}
	closed := false
	closeDB := func() {
		if closed {
			return
		}
		closed = true
		if err := db.Close(); err != nil {
			t.Error(err)
		}
	}
	t.Cleanup(closeDB)
	return c, closeDB
}

func openboxPersistenceStore(t *testing.T, c *CacheFile) *fakeip.Store {
	t.Helper()
	ctx := service.ContextWith[adapter.CacheFile](context.Background(), c)
	s, err := fakeip.NewStore(ctx, logger.NOP(), netip.MustParsePrefix("198.19.0.0/16"), netip.MustParsePrefix("fc00::/18"))
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Start(); err != nil {
		t.Fatal(err)
	}
	return s
}

func TestOpenBoxFakeIPMetadataReadIsNotDestructive(t *testing.T) {
	c, _ := openboxPersistenceCache(t, filepath.Join(t.TempDir(), "cache.db"))
	want := adapter.FakeIPMetadata{Inet4Range: netip.MustParsePrefix("198.19.0.0/16"), Inet4Current: netip.MustParseAddr("198.19.0.12")}
	if err := c.FakeIPSaveMetadata(&want); err != nil {
		t.Fatal(err)
	}
	for n := 0; n < 3; n++ {
		got := c.FakeIPMetadata()
		if got == nil || *got != want {
			t.Fatalf("read %d discarded durable cursor: %#v", n, got)
		}
	}
}

func TestOpenBoxFakeIPAnsweredAllocationHasDurableCursor(t *testing.T) {
	c, _ := openboxPersistenceCache(t, filepath.Join(t.TempDir(), "cache.db"))
	s := openboxPersistenceStore(t, c)
	for _, v6 := range []bool{false, true, false, true} {
		domain := "a.test"
		if v6 {
			domain = "b.test"
		}
		address, err := s.Create(domain, v6)
		if err != nil {
			t.Fatal(err)
		}
		metadata := c.FakeIPMetadata()
		if metadata == nil {
			t.Fatal("answer became visible before a durable cursor existed")
		}
		cursor := metadata.Inet4Current
		if v6 {
			cursor = metadata.Inet6Current
		}
		if cursor != address {
			t.Fatalf("cursor %v is behind answered address %v", cursor, address)
		}
		if got, ok := c.FakeIPLoad(address); !ok || got != domain {
			t.Fatal("cursor committed without its address mapping")
		}
	}
}

func TestOpenBoxFakeIPCrashReopenKeepsMappingsAndDoesNotReuseCursor(t *testing.T) {
	path := filepath.Join(t.TempDir(), "cache.db")
	c, closeDB := openboxPersistenceCache(t, path)
	s := openboxPersistenceStore(t, c)
	first, err := s.Create("first.test", false)
	if err != nil {
		t.Fatal(err)
	}
	first6, err := s.Create("first.test", true)
	if err != nil {
		t.Fatal(err)
	}
	// Close only the DB, never Store.Close: model loss of the process after its
	// answers have reached clients. Repeated startup itself must not erase data.
	for n := 0; n < 3; n++ {
		closeDB()
		c, closeDB = openboxPersistenceCache(t, path)
		s = openboxPersistenceStore(t, c)
		for _, address := range []netip.Addr{first, first6} {
			if got, ok := s.Lookup(address); !ok || got != "first.test" {
				t.Fatalf("restart %d lost %v -> first.test", n, address)
			}
		}
	}
	next, err := s.Create("next.test", false)
	if err != nil || next == first {
		t.Fatalf("reused answered address: %v, %v", next, err)
	}
	next6, err := s.Create("next.test", true)
	if err != nil || next6 == first6 {
		t.Fatalf("reused answered IPv6: %v, %v", next6, err)
	}
	for address, domain := range map[netip.Addr]string{first: "first.test", first6: "first.test", next: "next.test", next6: "next.test"} {
		if got, ok := s.Lookup(address); !ok || got != domain {
			t.Fatalf("mapping changed: %v -> %s", address, got)
		}
	}
}

func TestOpenBoxFakeIPOneFamilyRangeChangeKeepsOtherMappings(t *testing.T) {
	for _, change := range []string{"disable-v6", "change-v6", "change-v4"} {
		t.Run(change, func(t *testing.T) {
			c, _ := openboxPersistenceCache(t, filepath.Join(t.TempDir(), "cache.db"))
			s := openboxPersistenceStore(t, c)
			first4, err := s.Create("first.test", false)
			if err != nil {
				t.Fatal(err)
			}
			first6, err := s.Create("first.test", true)
			if err != nil {
				t.Fatal(err)
			}
			range4, range6 := netip.MustParsePrefix("198.19.0.0/16"), netip.MustParsePrefix("fc00::/18")
			if change == "disable-v6" {
				range6 = netip.Prefix{}
			}
			if change == "change-v6" {
				range6 = netip.MustParsePrefix("fd00::/18")
			}
			if change == "change-v4" {
				range4 = netip.MustParsePrefix("198.18.0.0/16")
			}
			ctx := service.ContextWith[adapter.CacheFile](context.Background(), c)
			next, err := fakeip.NewStore(ctx, logger.NOP(), range4, range6)
			if err != nil {
				t.Fatal(err)
			}
			if err := next.Start(); err != nil {
				t.Fatal(err)
			}
			preserve, removed := first4, first6
			if change == "change-v4" {
				preserve, removed = first6, first4
			}
			if got, ok := next.Lookup(preserve); !ok || got != "first.test" {
				t.Fatal("unchanged family lost its mapping")
			}
			if _, ok := next.Lookup(removed); ok {
				t.Fatal("changed range retained an obsolete mapping")
			}
			address, err := next.Create("next.test", change == "change-v4")
			if err != nil || address == preserve {
				t.Fatalf("unchanged cursor was reused: %v, %v", address, err)
			}
		})
	}
}

func TestOpenBoxFakeIPFirstAnswerDoesNotWaitForBatch(t *testing.T) {
	c, _ := openboxPersistenceCache(t, filepath.Join(t.TempDir(), "cache.db"))
	s := openboxPersistenceStore(t, c)
	// No second writer can join an allocation while Store.Create owns its lock.
	// Make accidental batching distinguishable from the cost of syncing disk.
	c.DB.MaxBatchDelay = 4 * time.Second
	start := time.Now()
	ip, err := s.Create("cold.test", false)
	if err != nil {
		t.Fatal(err)
	}
	if elapsed := time.Since(start); elapsed >= c.DB.MaxBatchDelay {
		t.Fatalf("first answer waited for the batch window: %v", elapsed)
	}
	if cursor := c.FakeIPMetadata(); cursor == nil || cursor.Inet4Current != ip {
		t.Fatalf("cursor was not committed for %v", ip)
	}
	if name, ok := s.Lookup(ip); !ok || name != "cold.test" {
		t.Fatalf("reverse mapping was not committed for %v", ip)
	}
}

// Pause an allocation between the optimistic domain lookup and the cursor
// lock. Close must fence that miss even if its final metadata write is slow.
type openboxClosingFakeIPCache struct {
	*CacheFile
	miss, resume, saving, finish chan struct{}
	once                         sync.Once
}

func (c *openboxClosingFakeIPCache) FakeIPLoadDomain(host string, v6 bool) (netip.Addr, bool) {
	ip, ok := c.CacheFile.FakeIPLoadDomain(host, v6)
	if host == "late.test" {
		c.once.Do(func() { close(c.miss); <-c.resume })
	}
	return ip, ok
}
func (c *openboxClosingFakeIPCache) FakeIPSaveMetadata(m *adapter.FakeIPMetadata) error {
	close(c.saving)
	<-c.finish
	return c.CacheFile.FakeIPSaveMetadata(m)
}

func TestOpenBoxFakeIPCloseFencesInflightMiss(t *testing.T) {
	for _, v6 := range []bool{false, true} {
		path := filepath.Join(t.TempDir(), "cache.db")
		backend, closeDB := openboxPersistenceCache(t, path)
		cache := &openboxClosingFakeIPCache{CacheFile: backend, miss: make(chan struct{}), resume: make(chan struct{}), saving: make(chan struct{}), finish: make(chan struct{})}
		ctx := service.ContextWith[adapter.CacheFile](context.Background(), cache)
		s, err := fakeip.NewStore(ctx, logger.NOP(), netip.MustParsePrefix("198.19.0.0/16"), netip.MustParsePrefix("fc00::/18"))
		if err != nil {
			t.Fatal(err)
		}
		if err := s.Start(); err != nil {
			t.Fatal(err)
		}
		first, err := s.Create("first.test", v6)
		if err != nil {
			t.Fatal(err)
		}
		created := make(chan error, 1)
		go func() { _, err := s.Create("late.test", v6); created <- err }()
		<-cache.miss
		closed := make(chan error, 1)
		go func() { closed <- s.Close() }()
		<-cache.saving
		close(cache.resume)
		close(cache.finish)
		if err = <-closed; err != nil {
			t.Fatal(err)
		}
		if err = <-created; !errors.Is(err, os.ErrClosed) {
			t.Fatalf("in-flight cache miss committed after close began: %v", err)
		}
		if err = s.Close(); err != nil {
			t.Fatal(err)
		}
		if _, err = s.Create("first.test", v6); !errors.Is(err, os.ErrClosed) {
			t.Fatalf("answered from closed store: %v", err)
		}
		if err = s.Reset(); !errors.Is(err, os.ErrClosed) {
			t.Fatalf("reset on closed store: %v", err)
		}
		closeDB()
		after, _ := openboxPersistenceCache(t, path)
		next := openboxPersistenceStore(t, after)
		if ip, ok := after.FakeIPLoadDomain("late.test", v6); ok {
			t.Fatalf("late mutation survived reopen: %v", ip)
		}
		newIP, err := next.Create("new.test", v6)
		if err != nil || newIP != first.Next() {
			t.Fatalf("unexpected cursor after reopening %v: %v, %v", first, newIP, err)
		}
		if domain, ok := next.Lookup(first); !ok || domain != "first.test" {
			t.Fatalf("lost mapping for %v: %q", first, domain)
		}
		if ip, ok := after.FakeIPLoadDomain("first.test", v6); !ok || ip != first {
			t.Fatalf("lost reverse mapping for first.test: %v", ip)
		}
	}
}

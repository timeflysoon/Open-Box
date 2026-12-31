package fakeip

import (
	"errors"
	"net/netip"
	"testing"

	"github.com/sagernet/sing-box/adapter"
	"github.com/sagernet/sing/common/logger"
)

type openboxFailingFakeIPStorage struct{ *MemoryStorage }

func (*openboxFailingFakeIPStorage) FakeIPStoreWithMetadata(netip.Addr, string, *adapter.FakeIPMetadata) error {
	return errors.New("fixture: persistent storage unavailable")
}

func TestOpenBoxFakeIPFailedCommitDoesNotIssueUnmappedAddress(t *testing.T) {
	pool := newAddressPool(netip.MustParsePrefix("198.19.0.0/16"))
	pool.current = netip.MustParseAddr("198.19.0.1")
	s := &Store{logger: logger.NOP(), storage: &openboxFailingFakeIPStorage{NewMemoryStorage()}, inet4: pool}
	address, err := s.Create("failed.test", false)
	if err == nil || address.IsValid() {
		t.Fatalf("issued an uncommitted address: %v, %v", address, err)
	}
}

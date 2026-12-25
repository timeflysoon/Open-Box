//go:build linux

package nftables

import (
	"bytes"
	"errors"
	"net/netip"
	"testing"
	"time"

	"github.com/mdlayher/netlink"
	"github.com/mdlayher/netlink/nltest"
	"golang.org/x/sys/unix"
)

func TestOpenBoxDirectAnswerLookup(t *testing.T) {
	for _, ip := range []string{"104.16.0.1", "2606:4700::1"} {
		key := netip.MustParseAddr(ip).AsSlice()
		set := &Set{Table: &Table{Name: "openbox", Family: TableFamilyINet}, Name: "test"}
		for _, errno := range []unix.Errno{0, unix.ENOENT, unix.EPERM, unix.EOPNOTSUPP} {
			t.Run(ip+"/"+errno.Error(), func(t *testing.T) {
				calls := 0
				c, err := New(WithTestDial(func(req []netlink.Message) ([]netlink.Message, error) {
					calls++
					if len(req) != 1 || req[0].Header.Flags != netlink.Request ||
						int(req[0].Header.Type) != (unix.NFNL_SUBSYS_NFTABLES<<8)|unix.NFT_MSG_GETSETELEM ||
						!bytes.Contains(req[0].Data, key) || !bytes.Contains(req[0].Data, []byte(set.Name+"\x00")) {
						t.Fatalf("expected one keyed GET without Dump or extra ACK: %+v", req)
					}
					if errno != 0 {
						return nltest.Error(int(errno), req)
					}
					req[0].Header.Type = newElemHeaderType
					return req, nil
				}))
				if err != nil {
					t.Fatal(err)
				}
				err = c.OpenBoxLookupSetElement(set, key, time.Time{})
				if calls != 1 || errno == 0 && err != nil || errno != 0 && !errors.Is(err, errno) {
					t.Fatalf("calls=%d result=%v, want %v", calls, err, errno)
				}
			})
		}
	}
}

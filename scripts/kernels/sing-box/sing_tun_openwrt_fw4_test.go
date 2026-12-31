//go:build linux

package tun

import (
	"encoding/binary"
	"testing"

	"github.com/mdlayher/netlink"
	"github.com/mdlayher/netlink/nltest"
	"github.com/sagernet/nftables"
	"github.com/sagernet/nftables/userdata"
	"golang.org/x/sys/unix"
)

func openBoxTestRuleMsg(tableName, chainName string, handle uint64, udata []byte) netlink.Message {
	var h [8]byte
	binary.BigEndian.PutUint64(h[:], handle)
	attrs, err := netlink.MarshalAttributes([]netlink.Attribute{
		{Type: unix.NFTA_RULE_TABLE, Data: []byte(tableName + "\x00")},
		{Type: unix.NFTA_RULE_CHAIN, Data: []byte(chainName + "\x00")},
		{Type: unix.NFTA_RULE_HANDLE, Data: h[:]},
		{Type: unix.NFTA_RULE_USERDATA, Data: udata},
	})
	if err != nil {
		panic(err)
	}
	return netlink.Message{
		Header: netlink.Header{
			Type: netlink.HeaderType((unix.NFNL_SUBSYS_NFTABLES << 8) | unix.NFT_MSG_NEWRULE),
		},
		Data: append([]byte{byte(nftables.TableFamilyINet), 0, 0, 0}, attrs...),
	}
}

func openBoxTestChainMsg(tableName, chainName string) netlink.Message {
	attrs, err := netlink.MarshalAttributes([]netlink.Attribute{
		{Type: unix.NFTA_TABLE_NAME, Data: []byte(tableName + "\x00")},
		{Type: unix.NFTA_CHAIN_NAME, Data: []byte(chainName + "\x00")},
	})
	if err != nil {
		panic(err)
	}
	return netlink.Message{
		Header: netlink.Header{
			Type: netlink.HeaderType((unix.NFNL_SUBSYS_NFTABLES << 8) | unix.NFT_MSG_NEWCHAIN),
		},
		Data: append([]byte{byte(nftables.TableFamilyINet), 0, 0, 0}, attrs...),
	}
}

func TestOpenBoxOpenWRTFW4IgnoresNonTLVUserData(t *testing.T) {
	r := &autoRedirect{
		tunOptions: &Options{Name: "openbox-tun"},
		tableName:  "sing-box",
	}
	comment := r.openWRTFirewall4Comment()

	for _, cleanup := range []bool{true, false} {
		mode := "apply"
		if cleanup {
			mode = "cleanup"
		}
		t.Run(mode, func(t *testing.T) {
			var deletedHandles []uint64
			var insertedCount int

			conn, err := nftables.New(nftables.WithTestDial(func(req []netlink.Message) ([]netlink.Message, error) {
				if len(req) == 0 {
					return nil, nil
				}
				// Single-message queries: ListChain / GetRules
				if len(req) == 1 && int(req[0].Header.Type)>>8 == unix.NFNL_SUBSYS_NFTABLES {
					sub := int(req[0].Header.Type) & 0xff
					attrs, err := netlink.UnmarshalAttributes(req[0].Data[4:])
					if err != nil {
						return nil, err
					}
					var tbl, chn string
					switch sub {
					case unix.NFT_MSG_GETCHAIN:
						for _, a := range attrs {
							switch a.Type {
							case unix.NFTA_TABLE_NAME:
								tbl = string(a.Data[:len(a.Data)-1])
							case unix.NFTA_CHAIN_NAME:
								chn = string(a.Data[:len(a.Data)-1])
							}
						}
						return []netlink.Message{openBoxTestChainMsg(tbl, chn)}, nil
					case unix.NFT_MSG_GETRULE:
						for _, a := range attrs {
							switch a.Type {
							case unix.NFTA_RULE_TABLE:
								tbl = string(a.Data[:len(a.Data)-1])
							case unix.NFTA_RULE_CHAIN:
								chn = string(a.Data[:len(a.Data)-1])
							}
						}
						if chn == "input" {
							return []netlink.Message{
								// Non-TLV 11-byte UserData reproducing [:112] with cap 11 panic.
								openBoxTestRuleMsg(tbl, chn, 10, []byte("in_openwrt!")),
								// Raw "openbox-tun" non-TLV UserData.
								openBoxTestRuleMsg(tbl, chn, 11, []byte("openbox-tun")),
								// Normal fw4 rule that must remain untouched.
								openBoxTestRuleMsg(tbl, chn, 12, userdata.AppendString(nil, userdata.TypeComment, "!fw4: Open-Box panel")),
								// Stale sing-box rule that must be deleted.
								openBoxTestRuleMsg(tbl, chn, 42, userdata.AppendString(nil, userdata.TypeComment, comment)),
							}, nil
						}
						return []netlink.Message{
							openBoxTestRuleMsg(tbl, chn, 20, []byte("in_openwrt!")),
							openBoxTestRuleMsg(tbl, chn, 43, userdata.AppendString(nil, userdata.TypeComment, comment)),
						}, nil
					}
				}

				// Batch Flush: inspect DELRULE and NEWRULE messages and ACK all.
				var replies []netlink.Message
				for _, m := range req {
					if int(m.Header.Type)>>8 == unix.NFNL_SUBSYS_NFTABLES {
						sub := int(m.Header.Type) & 0xff
						if sub == unix.NFT_MSG_DELRULE {
							attrs, err := netlink.UnmarshalAttributes(m.Data[4:])
							if err != nil {
								return nil, err
							}
							for _, a := range attrs {
								if a.Type == unix.NFTA_RULE_HANDLE && len(a.Data) == 8 {
									deletedHandles = append(deletedHandles, binary.BigEndian.Uint64(a.Data))
								}
							}
						} else if sub == unix.NFT_MSG_NEWRULE {
							insertedCount++
						}
					}
					if m.Header.Flags&netlink.Acknowledge != 0 {
						ack, _ := nltest.Error(0, []netlink.Message{m})
						replies = append(replies, ack...)
					}
				}
				return replies, nil
			}))
			if err != nil {
				t.Fatal(err)
			}

			table := &nftables.Table{Name: "fw4", Family: nftables.TableFamilyINet}
			if err := r.applyOpenWRTFirewall4Rules(conn, table, comment, cleanup); err != nil {
				t.Fatalf("applyOpenWRTFirewall4Rules(%s) failed: %v", mode, err)
			}

			if len(deletedHandles) != 2 || deletedHandles[0] != 42 || deletedHandles[1] != 43 {
				t.Fatalf("deleted handles = %v, want [42 43] (non-TLV and unrelated rules must be preserved)", deletedHandles)
			}
			// input chain gets iifname only (matching upstream 1.14.11); forward gets iifname + oifname.
			wantInserted := 3
			if cleanup {
				wantInserted = 0
			}
			if insertedCount != wantInserted {
				t.Fatalf("inserted rules = %d, want %d", insertedCount, wantInserted)
			}
		})
	}
}

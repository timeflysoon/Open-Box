//go:build linux

package nftables

import (
	"bytes"
	"errors"
	"time"

	"github.com/mdlayher/netlink"
	"golang.org/x/sys/unix"
)

// OpenBoxLookupSetElement queries one address without dumping the set. A
// single-key GET returns either the element or a netlink error. Request no
// extra ACK so Execute never waits for a second message on older kernels.
func (cc *Conn) OpenBoxLookupSetElement(set *Set, key []byte, deadline time.Time) error {
	attrs, err := set.makeElemList([]SetElement{{Key: key}}, set.ID)
	if err != nil {
		return err
	}
	data, err := netlink.MarshalAttributes(attrs)
	if err != nil {
		return err
	}
	conn, closer, err := cc.netlinkConn()
	if err != nil {
		return err
	}
	defer closer()
	if !deadline.IsZero() {
		if err := conn.SetDeadline(deadline); err != nil {
			return err
		}
	}
	family := uint8(set.Table.Family)
	replies, err := conn.Execute(netlink.Message{
		Header: netlink.Header{
			Type:  netlink.HeaderType((unix.NFNL_SUBSYS_NFTABLES << 8) | unix.NFT_MSG_GETSETELEM),
			Flags: netlink.Request,
		},
		Data: append(extraHeader(family, 0), data...),
	})
	if err != nil {
		return err
	}
	if len(replies) != 1 || len(replies[0].Data) < 4 || replies[0].Header.Type != newElemHeaderType {
		return errors.New("unexpected nft element lookup response")
	}
	elements, err := elementsFromMsg(family, replies[0])
	if err != nil {
		return err
	}
	if len(elements) != 1 || !bytes.Equal(elements[0].Key, key) {
		return errors.New("unexpected nft element lookup key")
	}
	return nil
}

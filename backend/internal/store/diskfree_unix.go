//go:build !windows

package store

import "golang.org/x/sys/unix"

// defaultAvailableDiskBytes 返回 path 所在分区对当前进程可用的字节数。
func defaultAvailableDiskBytes(path string) (int64, bool) {
	var st unix.Statfs_t
	if err := unix.Statfs(path, &st); err != nil {
		return 0, false
	}
	bsize := int64(st.Bsize)
	avail := st.Bavail
	if bsize <= 0 || avail == 0 {
		return 0, false
	}
	if uint64(avail) > uint64(^uint64(0)>>1)/uint64(bsize) {
		return int64(^uint64(0) >> 1), true
	}
	return int64(uint64(avail) * uint64(bsize)), true
}

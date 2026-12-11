//go:build unix

package backup

import (
	"os"
	"syscall"
)

// chown(2) lets only root change the uid, and lets the owner change the gid
// only to a group it belongs to. Otherwise the file keeps the current user.
func keepOwner(tmp *os.File, target string) {
	info, err := os.Stat(target)
	if err != nil {
		return
	}
	want, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return
	}
	have, err := tmp.Stat()
	if err != nil {
		return
	}
	got, ok := have.Sys().(*syscall.Stat_t)
	if !ok || (got.Uid == want.Uid && got.Gid == want.Gid) {
		return
	}
	_ = tmp.Chown(int(want.Uid), int(want.Gid))
}

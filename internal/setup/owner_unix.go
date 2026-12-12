//go:build unix

package setup

import (
	"os"
	"syscall"
)

// hardLinks is the link count of path's target, 0 when it does not exist.
func hardLinks(path string) uint64 {
	info, err := os.Stat(path)
	if err != nil {
		return 0
	}
	if st, ok := info.Sys().(*syscall.Stat_t); ok {
		return uint64(st.Nlink)
	}
	return 0
}

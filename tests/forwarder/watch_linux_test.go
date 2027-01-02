package forwarder

import (
	"testing"

	"golang.org/x/sys/unix"
)

// watchOpens reports whether a file in dir was read since the call.
func watchOpens(t *testing.T, dir string) func() bool {
	t.Helper()
	fd, err := unix.InotifyInit1(unix.IN_NONBLOCK | unix.IN_CLOEXEC)
	must(t, err)
	t.Cleanup(func() { unix.Close(fd) })
	_, err = unix.InotifyAddWatch(fd, dir, unix.IN_ACCESS)
	must(t, err)
	return func() bool {
		b := make([]byte, 4096)
		n, _ := unix.Read(fd, b)
		return n > 0
	}
}

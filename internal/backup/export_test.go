package backup

import (
	"os"
	"testing"
	"time"
)

func UseClock(t *testing.T, at time.Time) {
	now = func() time.Time { return at }
	t.Cleanup(func() { now = time.Now })
}

func SkipSync(t *testing.T) {
	syncFile = func(*os.File) error { return nil }
	t.Cleanup(func() { syncFile = (*os.File).Sync })
}

package backup

import (
	"testing"
	"time"
)

func UseClock(t *testing.T, at time.Time) {
	now = func() time.Time { return at }
	t.Cleanup(func() { now = time.Now })
}

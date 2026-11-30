package otlp

import (
	"math"
	"testing"
)

func TestNanoDropsTimestampsPastInt64(t *testing.T) {
	if nano(0) != nil {
		t.Fatal("zero is a missing timestamp")
	}
	got := nano(uint64(math.MaxInt64))
	if got == nil || *got != math.MaxInt64 {
		t.Fatalf("max int64 %+v", got)
	}
	if nano(uint64(math.MaxInt64)+1) != nil {
		t.Fatal("overflow wrapped instead of missing")
	}
	if nano(^uint64(0)) != nil {
		t.Fatal("max uint64 wrapped instead of missing")
	}
}

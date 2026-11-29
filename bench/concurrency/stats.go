package main

import (
	"math"
	"sort"
	"strings"
	"sync"
	"time"
)

// kind is one finished attempt. Latency percentiles use every finished
// attempt. ok/s counts kindOK only.
type kind int

const (
	kindOK kind = iota
	kindLocked
	kindTimeout
	kindHTTP429
	kindHTTP503
	kindHTTP5xx
	kindUnavailable
	kindOther
)

// samples records one operation's attempts. It is safe for concurrent use.
type samples struct {
	mu          sync.Mutex
	all         []time.Duration
	ok          []time.Duration
	locked      int
	timeout     int
	http429     int
	http503     int
	http5xx     int
	unavailable int
	other       int
	example     string
}

func (s *samples) add(k kind, d time.Duration, example string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.all = append(s.all, d)
	switch k {
	case kindOK:
		s.ok = append(s.ok, d)
	case kindLocked:
		s.locked++
	case kindTimeout:
		s.timeout++
	case kindHTTP429:
		s.http429++
	case kindHTTP503:
		s.http503++
	case kindHTTP5xx:
		s.http5xx++
	case kindUnavailable:
		s.unavailable++
	default:
		s.other++
		if s.example == "" {
			s.example = oneLine(example, 160)
		}
	}
}

func (s *samples) op(wall time.Duration) Op {
	s.mu.Lock()
	all := append([]time.Duration(nil), s.all...)
	okd := append([]time.Duration(nil), s.ok...)
	op := Op{
		Attempts:    len(all),
		OK:          len(okd),
		Locked:      s.locked,
		Timeout:     s.timeout,
		HTTP429:     s.http429,
		HTTP503:     s.http503,
		HTTP5xx:     s.http5xx,
		Unavailable: s.unavailable,
		Other:       s.other,
		Example:     s.example,
	}
	s.mu.Unlock()
	if wall > 0 && len(okd) > 0 {
		op.OKPerSec = float64(len(okd)) / wall.Seconds()
	}
	if p, ok := percentile(all, 0.50); ok {
		op.P50ms = ms(p)
	}
	if p, ok := percentile(all, 0.95); ok {
		op.P95ms = ms(p)
	}
	if p, ok := percentile(all, 0.99); ok {
		op.P99ms = ms(p)
	}
	if p, ok := percentile(okd, 0.50); ok {
		op.OKP50ms = ms(p)
	}
	if p, ok := percentile(okd, 0.99); ok {
		op.OKP99ms = ms(p)
	}
	return op
}

func ms(d time.Duration) float64 {
	return float64(d) / float64(time.Millisecond)
}

// percentile is the nearest-rank percentile of xs. p is in [0, 1].
func percentile(xs []time.Duration, p float64) (time.Duration, bool) {
	if len(xs) == 0 {
		return 0, false
	}
	cp := append([]time.Duration(nil), xs...)
	sort.Slice(cp, func(i, j int) bool { return cp[i] < cp[j] })
	if p <= 0 {
		return cp[0], true
	}
	if p >= 1 {
		return cp[len(cp)-1], true
	}
	idx := int(math.Ceil(p*float64(len(cp)))) - 1
	if idx < 0 {
		idx = 0
	}
	if idx >= len(cp) {
		idx = len(cp) - 1
	}
	return cp[idx], true
}

func classifyText(msg string) kind {
	l := strings.ToLower(msg)
	switch {
	case strings.Contains(l, "database is locked"),
		strings.Contains(l, "sqlite_busy"),
		strings.Contains(l, "database table is locked"):
		return kindLocked
	case strings.Contains(l, "deadline exceeded"),
		strings.Contains(l, "timed out"),
		strings.Contains(l, "i/o timeout"),
		strings.Contains(l, "client.timeout"):
		return kindTimeout
	default:
		return kindOther
	}
}

func oneLine(s string, n int) string {
	s = strings.TrimSpace(strings.ReplaceAll(s, "\n", " "))
	if strings.Contains(strings.ToLower(s), "bearer") || strings.Contains(s, "SDF_OTLP_TOKEN") {
		return "redacted"
	}
	if len(s) > n {
		return s[:n]
	}
	return s
}

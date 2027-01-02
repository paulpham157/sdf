//go:build !windows

package forwarder

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	logspb "go.opentelemetry.io/proto/otlp/logs/v1"

	"github.com/paulpham157/sdf/internal/otlp"
)

func TestForwardSpoolsBeforeAnswering(t *testing.T) {
	t.Parallel()
	s := newStub(t)
	s.on(func(int, got) answer { return answer{stall: true} })
	h := newClient(t, s.url, "")
	f := h.forward()
	for i := range 3 {
		m := word("stall")
		start := time.Now()
		post(t, f.base, "logs", batch("logs", m))
		if d := time.Since(start); d > 5*time.Second {
			t.Errorf("answer %d took %s with a stalled server", i, d)
		}
		h.spoolHolds(t, m)
	}
	must(t, filepath.WalkDir(h.spool(), func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return nil
		}
		want := os.FileMode(0o600)
		if d.IsDir() {
			want = 0o700
		}
		if info.Mode().Perm() != want {
			t.Errorf("%s mode %o, want %o", p, info.Mode().Perm(), want)
		}
		return nil
	}))
}

func TestForwardSpoolWriteFailure(t *testing.T) {
	t.Parallel()
	s := newStub(t)
	h := newClient(t, s.url, "")
	f := h.forward()
	delivers(t, s, f.base)
	must(t, os.RemoveAll(h.spool()))
	writeFile(t, h.spool(), "in the way", 0o600)
	m := word("nospool")
	if r := send(t, f.base+"/v1/logs", protoType, marshal(t, batch("logs", m))); r.code != 503 {
		t.Errorf("unwritable spool = %d, want 503", r.code)
	}
	quiet()
	if s.seen(m) {
		t.Error("a batch that was not spooled was sent")
	}
}

func TestForwardOrderAndSingleSender(t *testing.T) {
	t.Parallel()
	s := newStub(t)
	s.mu.Lock()
	s.delay = 30 * time.Millisecond
	s.mu.Unlock()
	s.on(func(n int, g got) answer {
		if n == 0 {
			return answer{code: 503}
		}
		return answer{code: 200}
	})
	f := newClient(t, s.url, "").forward()
	var want []string
	for i := range 6 {
		m := fmt.Sprintf("order%d%s", i, word("x"))
		want = append(want, m)
		post(t, f.base, "logs", batch("logs", m))
	}
	got := s.wait(t, len(want))
	for i, m := range want {
		if !got[i].has(m) {
			t.Errorf("delivery %d is out of order", i)
		}
	}
	s.mu.Lock()
	peak := s.peak
	s.mu.Unlock()
	if peak > 1 {
		t.Errorf("%d deliveries in flight at once, want one sender", peak)
	}
}

func TestForwardRetries(t *testing.T) {
	t.Parallel()
	for _, code := range []int{0, 408, 429, 500, 503} {
		t.Run(strconv.Itoa(code), func(t *testing.T) {
			t.Parallel()
			s := newStub(t)
			s.on(func(n int, g got) answer {
				if n < 2 {
					return answer{code: code}
				}
				return answer{code: 200}
			})
			f := newClient(t, s.url, "").forward()
			m := word("retry")
			post(t, f.base, "logs", batch("logs", m))
			eventually(t, 45*time.Second, "recovery without new traffic", func() bool { return len(s.delivered()) > 0 })
			all := s.posts()
			if len(all) < 3 || !s.delivered()[0].has(m) {
				t.Fatalf("got %d attempts", len(all))
			}
			if gap := all[2].at.Sub(all[0].at); gap < 50*time.Millisecond {
				t.Errorf("three attempts within %s: no backoff", gap)
			}
		})
	}
}

func TestForwardHonorsRetryAfter(t *testing.T) {
	t.Parallel()
	s := newStub(t)
	s.on(func(n int, g got) answer {
		if n == 0 {
			return answer{code: 429, header: map[string]string{"Retry-After": "4"}}
		}
		return answer{code: 200}
	})
	f := newClient(t, s.url, "").forward()
	m := word("after")
	post(t, f.base, "logs", batch("logs", m))
	done := s.waitFor(t, m)
	if gap := done.at.Sub(s.posts()[0].at); gap < 3500*time.Millisecond {
		t.Errorf("retried after %s, Retry-After asked for 4s", gap)
	}
}

func TestForwardSurvivesKill(t *testing.T) {
	t.Parallel()
	s := paused(t)
	h := newClient(t, s.url, "")
	f := h.forward()
	marks := map[string]string{}
	for _, sig := range signals {
		marks[sig] = word("kill")
		post(t, f.base, sig, batch(sig, marks[sig]))
	}
	eventually(t, patience, "a first attempt", func() bool { return len(s.posts()) > 0 })
	quiet()
	f.kill()
	s.always(200)
	h.forward()
	for sig, m := range marks {
		if g := s.waitFor(t, m); g.path != "/v1/"+sig {
			t.Errorf("%s batch reached %s after restart", sig, g.path)
		}
	}
}

func TestForwardLargeBatchSurvivesSpool(t *testing.T) {
	t.Parallel()
	s := paused(t)
	h := newClient(t, s.url, "")
	f := h.forward()
	m := word("large")
	filler := strings.Repeat("lorem ipsum ", 1000)
	var recs []*logspb.LogRecord
	n := (otlp.MaxBodyBytes - 20000) / (len(filler) + 200)
	for i := range n {
		recs = append(recs, logRec("claude_code.user_prompt", kv("session.id", m), kv("prompt", filler), kvi("n", int64(i))))
	}
	post(t, f.base, "logs", logsOf(resource(), nil, recs...))
	f.stop()
	s.always(200)
	h.forward()
	total := 0
	eventually(t, 60*time.Second, "the large batch", func() bool {
		total = 0
		for _, g := range s.delivered() {
			total += len(records(t, g))
		}
		return total >= n
	})
}

func hookQueue(t *testing.T, h *host, target string) string {
	sum := sha256.Sum256([]byte("git-commit\n" + target + "/v1/logs"))
	q := filepath.Join(h.spool(), "git-commit-"+hex.EncodeToString(sum[:8]))
	must(t, os.MkdirAll(q, 0o700))
	return q
}

func hookFile(q string, at time.Time) string {
	return filepath.Join(q, fmt.Sprintf("payload-%020d-%s", at.UnixNano(), randHex(4)))
}

func hookBody(marker string) string {
	return fmt.Sprintf(`{"resourceLogs":[{"resource":{"attributes":[{"key":"service.name","value":{"stringValue":"sdf-git-hook"}}]},"scopeLogs":[{"logRecords":[{"timeUnixNano":"%d","body":{"stringValue":"sdf.git.commit"},"attributes":[{"key":"event.name","value":{"stringValue":"sdf.git.commit"}},{"key":"session.id","value":{"stringValue":%q}}]}]}]}]}`, now(), marker)
}

func exists(p string) bool { _, err := os.Stat(p); return err == nil }

// bulky is a batch of about 14 KiB per record that compresses poorly.
func bulky(marker string, n int) *logspb.LogsData {
	var recs []*logspb.LogRecord
	for range n {
		recs = append(recs, logRec("claude_code.user_prompt", kv("session.id", marker), kv("prompt", randHex(7000))))
	}
	return logsOf(resource(), nil, recs...)
}

func TestForwardSharesSpoolCap(t *testing.T) {
	t.Parallel()
	s := paused(t)
	h := newClient(t, s.url, "")
	f := h.forward()
	oldest := word("oldest")
	post(t, f.base, "logs", bulky(oldest, 16))
	eventually(t, patience, "a first attempt", func() bool { return len(s.posts()) > 0 })
	quiet()
	f.stop()

	// A sparse file in another server's hook queue fills the shared cap.
	q := hookQueue(t, h, "http://127.0.0.1:9")
	time.Sleep(20 * time.Millisecond)
	var size int64
	for _, name := range files(h.spool()) {
		if info, err := os.Stat(name); err == nil {
			size += info.Size()
		}
	}
	fill := hookFile(q, time.Now())
	must(t, os.WriteFile(fill, nil, 0o600))
	must(t, os.Truncate(fill, 256<<20-size-10000))
	time.Sleep(20 * time.Millisecond)

	f = h.forward()
	newest := word("newest")
	post(t, f.base, "logs", bulky(newest, 4))
	eventually(t, 10*time.Second, "the oldest batch to be dropped", func() bool { return !strings.Contains(h.spooled(), oldest) })
	h.spoolHolds(t, newest)
	if !exists(fill) {
		t.Error("a newer spool file was dropped")
	}
}

var digitRun = regexp.MustCompile(`\d{10,20}`)

// age moves a spool file's mtime and any timestamp in its name back.
func age(t *testing.T, path string, d time.Duration) string {
	t.Helper()
	name := digitRun.ReplaceAllStringFunc(filepath.Base(path), func(s string) string {
		n, err := strconv.ParseInt(s, 10, 64)
		if err != nil {
			return s
		}
		for _, unit := range []time.Duration{time.Nanosecond, time.Microsecond, time.Millisecond, time.Second} {
			cur := time.Now().UnixNano() / int64(unit)
			if diff := cur - n; diff > -int64(time.Hour/unit) && diff < int64(time.Hour/unit) {
				return fmt.Sprintf("%0*d", len(s), n-int64(d/unit))
			}
		}
		return s
	})
	next := filepath.Join(filepath.Dir(path), name)
	must(t, os.Rename(path, next))
	at := time.Now().Add(-d)
	must(t, os.Chtimes(next, at, at))
	return next
}

func TestForwardSpoolExpiry(t *testing.T) {
	t.Parallel()
	s := paused(t)
	h := newClient(t, s.url, "")
	f := h.forward()
	old, fresh := word("old"), word("fresh")
	post(t, f.base, "logs", batch("logs", old))
	post(t, f.base, "logs", batch("logs", fresh))
	eventually(t, patience, "a first attempt", func() bool { return len(s.posts()) > 0 })
	quiet()
	f.stop()
	gone := age(t, h.spoolFile(t, old), 7*24*time.Hour+time.Hour)
	age(t, h.spoolFile(t, fresh), 6*24*time.Hour)
	s.always(200)
	h.forward()
	s.waitFor(t, fresh)
	if len(s.delivered()) != 1 {
		t.Error("a batch older than 7 days was delivered")
	}
	eventually(t, 5*time.Second, "removal of the expired batch", func() bool { return !exists(gone) })
}

func TestForwardQueueIsBoundToItsServer(t *testing.T) {
	t.Parallel()
	a, b := paused(t), newStub(t)
	h := newClient(t, a.url, "")
	f := h.forward()
	m := word("bound")
	post(t, f.base, "logs", batch("logs", m))
	eventually(t, patience, "a first attempt", func() bool { return len(a.posts()) > 0 })
	quiet()
	f.stop()
	a.always(200)
	h.target(b.url)
	f = h.forward()
	delivers(t, b, f.base)
	quiet()
	if b.seen(m) {
		t.Fatal("a batch queued for one server went to another")
	}
	f.stop()
	h.target(a.url)
	h.forward()
	a.waitFor(t, m)
}

func TestForwardLeavesHookQueuesDraining(t *testing.T) {
	t.Parallel()
	s := newStub(t)
	h := newClient(t, s.url, "")
	queued, next := word("queued"), word("next")
	q := hookQueue(t, h, s.url)
	writeFile(t, hookFile(q, time.Now().Add(-time.Minute)), hookBody(queued), 0o600)
	f := h.forward()
	delivers(t, s, f.base)
	r := h.runIn(hookBody(next), "hook", "emit", "git-commit", "--url", s.url+"/v1/logs")
	if r.code != 0 {
		t.Fatalf("hook emit exited %d: %s", r.code, r.all())
	}
	s.waitFor(t, queued)
	s.waitFor(t, next)
}

func newLines(before, after string) []string {
	var out []string
	for _, l := range strings.Split(strings.TrimPrefix(after, before), "\n") {
		if strings.TrimSpace(l) != "" {
			out = append(out, l)
		}
	}
	return out
}

func matching(lines []string, re *regexp.Regexp) []string {
	var out []string
	for _, l := range lines {
		if re.MatchString(l) {
			out = append(out, l)
		}
	}
	return out
}

var credentialLine = regexp.MustCompile(`(?i)credential|token`)

func TestForwardPausesOnAuthFailure(t *testing.T) {
	t.Parallel()
	for _, code := range []int{401, 403} {
		t.Run(strconv.Itoa(code), func(t *testing.T) {
			t.Parallel()
			s := newStub(t)
			h := newClient(t, s.url, "")
			good := fakeToken(t, "a")
			s.on(func(_ int, g got) answer {
				if g.header.Get("Authorization") == "Bearer "+good {
					return answer{code: 200}
				}
				return answer{code: code}
			})
			f := h.forward()
			time.Sleep(200 * time.Millisecond)
			before := f.log.String()
			first, second := word("first"), word("second")
			post(t, f.base, "logs", batch("logs", first))
			eventually(t, patience, "a refused delivery", func() bool { return len(s.posts()) > 0 })
			post(t, f.base, "logs", batch("logs", second))
			time.Sleep(3 * time.Second)
			if n := len(s.posts()); n != 1 {
				t.Errorf("%d attempts after %d, want delivery paused", n, code)
			}
			h.spoolHolds(t, first)
			lines := newLines(before, f.log.String())
			if hit := matching(lines, credentialLine); len(hit) != 1 {
				t.Errorf("want one log line about replacing the credential, got %q", lines)
			}
			if code == 401 {
				writeFile(t, h.cred, good+"\n", 0o600)
				eventually(t, 70*time.Second, "delivery to resume after a credential change", func() bool { return len(s.delivered()) >= 2 })
			} else {
				f.stop()
				writeFile(t, h.cred, good+"\n", 0o600)
				h.forward()
				s.wait(t, 2)
			}
			if d := s.delivered(); !d[0].has(first) || !d[1].has(second) {
				t.Error("queued batches were not delivered in order")
			}
		})
	}
}

func TestForwardDropsRejectedBatches(t *testing.T) {
	t.Parallel()
	for _, code := range []int{302, 307, 400, 404, 413, 422} {
		t.Run(strconv.Itoa(code), func(t *testing.T) {
			t.Parallel()
			s, elsewhere := newStub(t), newStub(t)
			bad := word("rejected")
			s.on(func(_ int, g got) answer {
				if g.has(bad) {
					return answer{code: code, header: map[string]string{"Location": elsewhere.url + "/v1/logs"}}
				}
				return answer{code: 200}
			})
			h := newClient(t, s.url, "")
			f := h.forward()
			time.Sleep(200 * time.Millisecond)
			before := f.log.String()
			post(t, f.base, "logs", batch("logs", bad))
			eventually(t, patience, "the rejected batch to leave the spool", func() bool {
				return s.seen(bad) && !strings.Contains(h.spooled(), bad)
			})
			quiet()
			lines := newLines(before, f.log.String())
			var own []string
			for _, l := range lines {
				if !strings.HasPrefix(l, `"POST" "/v1/logs" 200`) {
					own = append(own, l)
				}
			}
			if len(own) != 1 {
				t.Errorf("want one log line for a dropped batch, got %q", lines)
			}
			if strings.Contains(f.log.String(), bad) {
				t.Error("the log holds payload")
			}
			delivers(t, s, f.base)
			n := 0
			for _, g := range s.posts() {
				if g.has(bad) {
					n++
				}
			}
			if n != 1 {
				t.Errorf("rejected batch was sent %d times", n)
			}
			if len(elsewhere.all()) != 0 {
				t.Error("a redirect was followed")
			}
		})
	}
}

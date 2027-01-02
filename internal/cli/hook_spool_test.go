package cli

import (
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// spoolPost is one request the spool test receiver saw.
type spoolPost struct {
	path     string
	body     string
	accepted bool
}

// spoolTestReceiver answers like sdf-server: /v1/logs and /v1/sessions
// accept a JSON body with 200 and refuse a body that is not JSON with 400.
// While down it answers 503. delay holds each answer, and a client that
// gives up first is not recorded as accepted.
type spoolTestReceiver struct {
	port  string
	down  atomic.Bool
	delay atomic.Int64
	mu    sync.Mutex
	posts []spoolPost
}

func startSpoolTestReceiver(t *testing.T, delay time.Duration) *spoolTestReceiver {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	rcv := &spoolTestReceiver{}
	rcv.delay.Store(int64(delay))
	srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(io.LimitReader(r.Body, 4<<20))
		if d := time.Duration(rcv.delay.Load()); d > 0 {
			select {
			case <-time.After(d):
			case <-r.Context().Done():
				return
			}
		}
		status := http.StatusOK
		switch {
		case rcv.down.Load():
			status = http.StatusServiceUnavailable
		case r.URL.Path != "/v1/logs" && r.URL.Path != "/v1/sessions":
			status = http.StatusNotFound
		case !json.Valid(body):
			status = http.StatusBadRequest
		}
		rcv.mu.Lock()
		rcv.posts = append(rcv.posts, spoolPost{path: r.URL.Path, body: string(body), accepted: status == http.StatusOK})
		rcv.mu.Unlock()
		w.WriteHeader(status)
	})}
	go func() { _ = srv.Serve(ln) }()
	t.Cleanup(func() { _ = srv.Close() })
	_, rcv.port, err = net.SplitHostPort(ln.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	return rcv
}

func (r *spoolTestReceiver) url(kind string) string {
	if kind == "session" {
		return "http://127.0.0.1:" + r.port + "/v1/sessions"
	}
	return "http://127.0.0.1:" + r.port + "/v1/logs"
}

// accepted returns the bodies accepted on path, in arrival order.
func (r *spoolTestReceiver) accepted(path string) []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []string
	for _, p := range r.posts {
		if p.accepted && p.path == path {
			out = append(out, p.body)
		}
	}
	return out
}

// sent counts every request whose body contains marker, accepted or not.
func (r *spoolTestReceiver) sent(marker string) int {
	r.mu.Lock()
	defer r.mu.Unlock()
	n := 0
	for _, p := range r.posts {
		if strings.Contains(p.body, marker) {
			n++
		}
	}
	return n
}

func spoolNote(note string) string { return `{"sample":true,"note":"` + note + `"}` }

func emitSpoolTest(t *testing.T, kind, rawURL, body string) {
	t.Helper()
	withEmitStdin(t, body)
	if code := cmdHookEmit([]string{kind, "--url", rawURL}, io.Discard, io.Discard); code != 0 {
		t.Fatalf("emit %s exited %d", kind, code)
	}
}

func mustURL(t *testing.T, raw string) *url.URL {
	t.Helper()
	u, err := url.Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	return u
}

func equalStrings(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// spoolSession is a valid session hook body whose session id is id.
func spoolSession(id string) string {
	return `{"tool":"pi","session_id":"` + id + `","edge":"open"}`
}

// TestHookSpoolDrainsEachFileToItsOwnEndpoint mixes a spooled session
// event and a spooled git payload. A git emit to another port drains
// nothing. A git emit drains only the git file to /v1/logs. The session
// file waits for a session emit and then reaches /v1/logs as an OTLP log.
func TestHookSpoolDrainsEachFileToItsOwnEndpoint(t *testing.T) {
	home := t.TempDir()
	pinHookEmitHome(t, home)
	rcv := startSpoolTestReceiver(t, 0)
	rcv.down.Store(true)
	emitSpoolTest(t, "session", rcv.url("session"), spoolSession("sess-one"))
	emitSpoolTest(t, "git-commit", rcv.url("git-commit"), spoolNote("g1"))
	if n := len(spoolFiles(t, home)); n != 2 {
		t.Fatalf("spool holds %d files, want 2", n)
	}
	rcv.down.Store(false)
	s1Before := rcv.sent(`"sess-one"`)

	other := startSpoolTestReceiver(t, 0)
	emitSpoolTest(t, "git-commit", other.url("git-commit"), spoolNote("other"))
	if got := other.accepted("/v1/logs"); !equalStrings(got, []string{spoolNote("other")}) {
		t.Fatalf("a receiver on another port got %q; want only its own payload", got)
	}
	if got := other.accepted("/v1/sessions"); len(got) != 0 {
		t.Fatalf("another port got session posts %q", got)
	}

	emitSpoolTest(t, "git-commit", rcv.url("git-commit"), spoolNote("g2"))
	if got := rcv.accepted("/v1/logs"); !equalStrings(got, []string{spoolNote("g1"), spoolNote("g2")}) {
		t.Fatalf("/v1/logs got %q; want g1 then g2", got)
	}
	if got := rcv.accepted("/v1/sessions"); len(got) != 0 {
		t.Fatalf("a git emit sent %q to /v1/sessions", got)
	}
	if rcv.sent(`"sess-one"`) != s1Before {
		t.Fatal("the session file was posted by a git emit")
	}
	files := spoolFiles(t, home)
	if len(files) != 1 || !strings.Contains(string(readSpool(t, files[0])), `"sess-one"`) {
		t.Fatalf("spool after the git emit: %v; want only the session file", files)
	}

	emitSpoolTest(t, "session", rcv.url("session"), spoolSession("sess-two"))
	got := rcv.accepted("/v1/logs")
	if len(got) != 4 {
		t.Fatalf("/v1/logs got %q; want g1, g2, then the two session logs", got)
	}
	assertSessionLog(t, got[2], "sdf.session.open", "pi", "sess-one")
	assertSessionLog(t, got[3], "sdf.session.open", "pi", "sess-two")
	if got := rcv.accepted("/v1/sessions"); len(got) != 0 {
		t.Fatalf("/v1/sessions got %q; session emits go to /v1/logs", got)
	}
	if files := spoolFiles(t, home); len(files) != 0 {
		t.Fatalf("spool still holds %v", files)
	}
}

// TestHookSpoolDrainsFIFO spools three files and checks they are sent
// oldest first, before the new payload.
func TestHookSpoolDrainsFIFO(t *testing.T) {
	home := t.TempDir()
	pinHookEmitHome(t, home)
	rcv := startSpoolTestReceiver(t, 0)
	rcv.down.Store(true)
	notes := []string{"one", "two", "three"}
	for _, n := range notes {
		emitSpoolTest(t, "git-commit", rcv.url("git-commit"), spoolNote(n))
	}
	rcv.down.Store(false)
	emitSpoolTest(t, "git-commit", rcv.url("git-commit"), spoolNote("four"))
	want := []string{spoolNote("one"), spoolNote("two"), spoolNote("three"), spoolNote("four")}
	if got := rcv.accepted("/v1/logs"); !equalStrings(got, want) {
		t.Fatalf("receiver got %q; want %q", got, want)
	}
	if files := spoolFiles(t, home); len(files) != 0 {
		t.Fatalf("spool still holds %v", files)
	}
}

// TestHookSpoolParallelEmitsSendEachFileOnce spools 40 files, then runs
// 6 emits at once. Every spooled and new payload is accepted exactly once.
func TestHookSpoolParallelEmitsSendEachFileOnce(t *testing.T) {
	home := t.TempDir()
	pinHookEmitHome(t, home)
	rcv := startSpoolTestReceiver(t, 0)
	target := mustURL(t, rcv.url("git-commit"))
	rcv.down.Store(true)
	var want []string
	for i := 0; i < 40; i++ {
		body := spoolNote("spooled-" + strings.Repeat("x", i%3) + string(rune('A'+i%26)) + "-" + itoa(i))
		want = append(want, body)
		hookEmitSend("git-commit", target, []byte(body), "")
	}
	if n := len(spoolFiles(t, home)); n != 40 {
		t.Fatalf("spooled %d files, want 40", n)
	}
	rcv.down.Store(false)
	var wg sync.WaitGroup
	for i := 0; i < 6; i++ {
		body := spoolNote("parallel-" + itoa(i))
		want = append(want, body)
		wg.Add(1)
		go func() {
			defer wg.Done()
			hookEmitSend("git-commit", target, []byte(body), "")
		}()
	}
	wg.Wait()
	for i := 0; i < 20 && len(spoolFiles(t, home)) > 0; i++ {
		body := spoolNote("drain-" + itoa(i))
		want = append(want, body)
		hookEmitSend("git-commit", target, []byte(body), "")
	}
	if files := spoolFiles(t, home); len(files) != 0 {
		t.Fatalf("spool still holds %d files", len(files))
	}
	counts := map[string]int{}
	for _, b := range rcv.accepted("/v1/logs") {
		counts[b]++
	}
	for _, b := range want {
		if counts[b] != 1 {
			t.Errorf("%s was accepted %d times, want 1", b, counts[b])
		}
	}
	if got := len(rcv.accepted("/v1/logs")); got != len(want) {
		t.Fatalf("receiver accepted %d posts, want %d", got, len(want))
	}
}

func itoa(i int) string { return strconv.Itoa(i) }

// TestHookSpoolReadsOnlyRegularPayloadFiles puts a stray notes file, a
// symlink named like a payload, and a 2 MiB payload next to a good one.
// Only the good file and the new payload are posted, and the stray file
// and the symlink target are left alone.
func TestHookSpoolReadsOnlyRegularPayloadFiles(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlinks need privileges on Windows")
	}
	home := t.TempDir()
	pinHookEmitHome(t, home)
	rcv := startSpoolTestReceiver(t, 0)
	rcv.down.Store(true)
	emitSpoolTest(t, "git-commit", rcv.url("git-commit"), spoolNote("good"))
	files := spoolFiles(t, home)
	if len(files) != 1 {
		t.Fatalf("spool files %v, want one", files)
	}
	queue := filepath.Dir(files[0])
	stray := filepath.Join(queue, "notes.txt")
	if err := os.WriteFile(stray, []byte(spoolNote("stray")), 0o600); err != nil {
		t.Fatal(err)
	}
	private := filepath.Join(t.TempDir(), "private.json")
	if err := os.WriteFile(private, []byte(spoolNote("private")), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(private, filepath.Join(queue, "payload-00000000000000000001-link")); err != nil {
		t.Fatal(err)
	}
	big := `{"note":"big","pad":"` + strings.Repeat("a", 2<<20) + `"}`
	if err := os.WriteFile(filepath.Join(queue, "payload-00000000000000000002-big"), []byte(big), 0o600); err != nil {
		t.Fatal(err)
	}
	old := time.Now().Add(-time.Hour)
	for _, name := range []string{"notes.txt", "payload-00000000000000000002-big"} {
		_ = os.Chtimes(filepath.Join(queue, name), old, old)
	}
	rcv.down.Store(false)
	emitSpoolTest(t, "git-commit", rcv.url("git-commit"), spoolNote("new"))
	for _, marker := range []string{`"note":"stray"`, `"note":"private"`, `"note":"big"`} {
		if n := rcv.sent(marker); n != 0 {
			t.Errorf("%s was posted %d times", marker, n)
		}
	}
	if got := rcv.accepted("/v1/logs"); !equalStrings(got, []string{spoolNote("good"), spoolNote("new")}) {
		t.Fatalf("receiver got %q; want good then new", got)
	}
	for _, path := range []string{stray, private} {
		if _, err := os.Stat(path); err != nil {
			t.Errorf("%s was removed: %v", path, err)
		}
	}
}

// TestHookSpoolRefusesSymlinkedSpoolDir: when ~/.sdf/spool is a symlink,
// nothing is written through it and nothing in it is posted.
func TestHookSpoolRefusesSymlinkedSpoolDir(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlinks need privileges on Windows")
	}
	home := t.TempDir()
	pinHookEmitHome(t, home)
	elsewhere := t.TempDir()
	if err := os.MkdirAll(filepath.Join(home, ".sdf"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(elsewhere, filepath.Join(home, ".sdf", "spool")); err != nil {
		t.Fatal(err)
	}
	rcv := startSpoolTestReceiver(t, 0)
	rcv.down.Store(true)
	emitSpoolTest(t, "git-commit", rcv.url("git-commit"), spoolNote("down"))
	entries, err := os.ReadDir(elsewhere)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Fatalf("emit wrote through the spool symlink: %v", entries)
	}
	if err := os.WriteFile(filepath.Join(elsewhere, "payload-00000000000000000001-planted"), []byte(spoolNote("planted")), 0o600); err != nil {
		t.Fatal(err)
	}
	rcv.down.Store(false)
	emitSpoolTest(t, "git-commit", rcv.url("git-commit"), spoolNote("new"))
	if got := rcv.accepted("/v1/logs"); !equalStrings(got, []string{spoolNote("new")}) {
		t.Fatalf("receiver got %q; want only the new payload", got)
	}
}

// TestHookSpoolCorruptHeadDoesNotBlockQueue: a truncated oldest file gets
// 400, is removed, and the good file behind it is still sent. The next
// emit does not send the corrupt file again.
func TestHookSpoolCorruptHeadDoesNotBlockQueue(t *testing.T) {
	home := t.TempDir()
	pinHookEmitHome(t, home)
	rcv := startSpoolTestReceiver(t, 0)
	rcv.down.Store(true)
	emitSpoolTest(t, "git-commit", rcv.url("git-commit"), spoolNote("head"))
	files := spoolFiles(t, home)
	if len(files) != 1 {
		t.Fatalf("spool files %v, want one", files)
	}
	if err := os.WriteFile(files[0], []byte(`{"sample":true,"note":"tru`), 0o600); err != nil {
		t.Fatal(err)
	}
	old := time.Now().Add(-time.Hour)
	if err := os.Chtimes(files[0], old, old); err != nil {
		t.Fatal(err)
	}
	emitSpoolTest(t, "git-commit", rcv.url("git-commit"), spoolNote("good"))
	rcv.down.Store(false)
	corruptBefore := rcv.sent(`"note":"tru`)
	emitSpoolTest(t, "git-commit", rcv.url("git-commit"), spoolNote("new"))
	if got := rcv.accepted("/v1/logs"); !equalStrings(got, []string{spoolNote("good"), spoolNote("new")}) {
		t.Fatalf("receiver got %q; want good then new", got)
	}
	emitSpoolTest(t, "git-commit", rcv.url("git-commit"), spoolNote("later"))
	if n := rcv.sent(`"note":"tru`) - corruptBefore; n != 1 {
		t.Fatalf("a live receiver got the corrupt file %d times, want 1", n)
	}
	if files := spoolFiles(t, home); len(files) != 0 {
		t.Fatalf("spool still holds %v", files)
	}
}

// TestHookSpoolFailedDeleteDoesNotResend: with the queue directory read
// only, a spooled file is never posted more than once across emits.
func TestHookSpoolFailedDeleteDoesNotResend(t *testing.T) {
	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		t.Skip("needs a non-root unix user so a 0500 directory refuses deletes")
	}
	home := t.TempDir()
	pinHookEmitHome(t, home)
	rcv := startSpoolTestReceiver(t, 0)
	rcv.down.Store(true)
	emitSpoolTest(t, "git-commit", rcv.url("git-commit"), spoolNote("stuck"))
	files := spoolFiles(t, home)
	if len(files) != 1 {
		t.Fatalf("spool files %v, want one", files)
	}
	queue := filepath.Dir(files[0])
	if err := os.Chmod(queue, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(queue, 0o700) })
	rcv.down.Store(false)
	for _, n := range []string{"a", "b", "c"} {
		emitSpoolTest(t, "git-commit", rcv.url("git-commit"), spoolNote(n))
	}
	if n := rcv.sent(`"note":"stuck"`); n > 1 {
		t.Fatalf("a file that could not be deleted was posted %d times", n)
	}
}

// lateReplyReceiver stores each body as soon as it has read it, then
// waits delay before it answers 200, like a receiver that is slow to
// reply. It keeps storing even when the client gave up, as sdf-server
// does. While down it answers 503 and stores nothing.
type lateReplyReceiver struct {
	port   string
	down   atomic.Bool
	mu     sync.Mutex
	bodies []string
}

func startLateReplyReceiver(t *testing.T, delay time.Duration) *lateReplyReceiver {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	rcv := &lateReplyReceiver{}
	srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(io.LimitReader(r.Body, 4<<20))
		if rcv.down.Load() {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		rcv.mu.Lock()
		rcv.bodies = append(rcv.bodies, string(body))
		rcv.mu.Unlock()
		time.Sleep(delay)
		w.WriteHeader(http.StatusOK)
	})}
	go func() { _ = srv.Serve(ln) }()
	t.Cleanup(func() { _ = srv.Close() })
	_, rcv.port, err = net.SplitHostPort(ln.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	return rcv
}

func (r *lateReplyReceiver) delivered() map[string]int {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := map[string]int{}
	for _, b := range r.bodies {
		out[b]++
	}
	return out
}

// TestHookSpoolOneBudgetPerRun: a receiver stores each payload, then
// replies 0.3s to 0.8s later. Every run stays inside the 1s budget plus
// slack, and across runs each spooled and new payload is delivered
// exactly once: a post the receiver may already hold is never queued again.
func TestHookSpoolOneBudgetPerRun(t *testing.T) {
	for _, tc := range []struct {
		delay   time.Duration
		spooled int
	}{
		{300 * time.Millisecond, 3},
		{450 * time.Millisecond, 3},
		{600 * time.Millisecond, 3},
		{800 * time.Millisecond, 4},
	} {
		t.Run(tc.delay.String(), func(t *testing.T) {
			home := t.TempDir()
			pinHookEmitHome(t, home)
			rcv := startLateReplyReceiver(t, tc.delay)
			target := mustURL(t, "http://127.0.0.1:"+rcv.port+"/v1/logs")
			rcv.down.Store(true)
			var want []string
			for i := 0; i < tc.spooled; i++ {
				body := spoolNote("spooled-" + itoa(i))
				want = append(want, body)
				hookEmitSend("git-commit", target, []byte(body), "")
			}
			if n := len(spoolFiles(t, home)); n != tc.spooled {
				t.Fatalf("spooled %d files, want %d", n, tc.spooled)
			}
			rcv.down.Store(false)
			for run := 0; run < 12; run++ {
				body := spoolNote("live-" + itoa(run))
				want = append(want, body)
				start := time.Now()
				hookEmitSend("git-commit", target, []byte(body), "")
				if elapsed := time.Since(start); elapsed > 1500*time.Millisecond {
					t.Fatalf("run %d took %v; want one ~1s budget", run, elapsed)
				}
				if len(spoolFiles(t, home)) == 0 {
					break
				}
			}
			if files := spoolFiles(t, home); len(files) != 0 {
				t.Fatalf("spool still holds %d files after 12 runs", len(files))
			}
			time.Sleep(tc.delay + 100*time.Millisecond)
			got := rcv.delivered()
			for _, b := range want {
				if got[b] != 1 {
					t.Errorf("%s was delivered %d times, want 1", b, got[b])
				}
			}
			if len(got) != len(want) {
				t.Errorf("receiver stored %d distinct payloads, want %d", len(got), len(want))
			}
		})
	}
}

// TestHookSpoolRecoversStaleClaim: a claim-* file left by an emit that
// died more than hookSpoolClaimStale ago goes back to the queue and is
// delivered by the next emit. A fresh claim-* file belongs to a running
// emit and is left alone.
func TestHookSpoolRecoversStaleClaim(t *testing.T) {
	home := t.TempDir()
	pinHookEmitHome(t, home)
	rcv := startSpoolTestReceiver(t, 0)
	rcv.down.Store(true)
	emitSpoolTest(t, "git-commit", rcv.url("git-commit"), spoolNote("stale"))
	emitSpoolTest(t, "git-commit", rcv.url("git-commit"), spoolNote("fresh"))
	files := spoolFiles(t, home)
	if len(files) != 2 {
		t.Fatalf("spool files %v, want 2", files)
	}
	var staleClaim, freshClaim string
	for _, f := range files {
		queue, name := filepath.Dir(f), filepath.Base(f)
		if strings.Contains(string(readSpool(t, f)), `"note":"stale"`) {
			staleClaim = filepath.Join(queue, hookSpoolClaimName(name, time.Now().Add(-2*hookSpoolClaimStale)))
			if err := os.Rename(f, staleClaim); err != nil {
				t.Fatal(err)
			}
		} else {
			freshClaim = filepath.Join(queue, hookSpoolClaimName(name, time.Now()))
			if err := os.Rename(f, freshClaim); err != nil {
				t.Fatal(err)
			}
		}
	}
	rcv.down.Store(false)
	staleBefore, freshBefore := rcv.sent(`"note":"stale"`), rcv.sent(`"note":"fresh"`)
	emitSpoolTest(t, "git-commit", rcv.url("git-commit"), spoolNote("new"))
	if got := rcv.accepted("/v1/logs"); !equalStrings(got, []string{spoolNote("stale"), spoolNote("new")}) {
		t.Fatalf("receiver got %q; want the stale claim, then new", got)
	}
	if n := rcv.sent(`"note":"stale"`) - staleBefore; n != 1 {
		t.Fatalf("stale claim was sent %d times, want 1", n)
	}
	if n := rcv.sent(`"note":"fresh"`) - freshBefore; n != 0 {
		t.Fatalf("fresh claim was sent %d times, want 0", n)
	}
	if _, err := os.Stat(staleClaim); err == nil {
		t.Fatal("stale claim file is still there")
	}
	if _, err := os.Stat(freshClaim); err != nil {
		t.Fatalf("fresh claim file was touched: %v", err)
	}
}

// TestHookSpoolFileCapPerRun: one emit drains at most hookSpoolDrainFiles
// files, and the rest wait for the next emit.
func TestHookSpoolFileCapPerRun(t *testing.T) {
	home := t.TempDir()
	pinHookEmitHome(t, home)
	rcv := startSpoolTestReceiver(t, 0)
	target := mustURL(t, rcv.url("git-commit"))
	rcv.down.Store(true)
	for i := 0; i < 40; i++ {
		hookEmitSend("git-commit", target, []byte(spoolNote("capped-"+itoa(i))), "")
	}
	rcv.down.Store(false)
	hookEmitSend("git-commit", target, []byte(spoolNote("new")), "")
	if got := len(rcv.accepted("/v1/logs")); got != hookSpoolDrainFiles+1 {
		t.Fatalf("one emit sent %d posts, want %d", got, hookSpoolDrainFiles+1)
	}
	if n := len(spoolFiles(t, home)); n != 40-hookSpoolDrainFiles {
		t.Fatalf("spool holds %d files, want %d", n, 40-hookSpoolDrainFiles)
	}
}

// TestHookEmitStatusOnly2xxIsAccepted: only 2xx counts as sent. 408, 429
// and 5xx are kept. Every other code, 3xx and the rest of 4xx, is dropped.
func TestHookEmitStatusOnly2xxIsAccepted(t *testing.T) {
	cases := map[int]hookEmitResult{
		200: hookEmitPosted, 201: hookEmitPosted, 202: hookEmitPosted, 204: hookEmitPosted,
		408: hookEmitKeep, 429: hookEmitKeep, 500: hookEmitKeep, 502: hookEmitKeep, 503: hookEmitKeep,
		301: hookEmitDrop, 302: hookEmitDrop, 304: hookEmitDrop, 307: hookEmitDrop,
		400: hookEmitDrop, 401: hookEmitDrop, 403: hookEmitDrop, 404: hookEmitDrop,
		413: hookEmitDrop, 415: hookEmitDrop, 422: hookEmitDrop,
	}
	for code, want := range cases {
		if got := hookEmitStatus(code); got != want {
			t.Errorf("status %d = %v, want %v", code, got, want)
		}
	}
	for code, spooled := range map[int]bool{408: true, 302: false, 404: false, 422: false} {
		home := t.TempDir()
		pinHookEmitHome(t, home)
		rcv := startHookEmitStatusReceiver(t, code)
		withEmitStdin(t, spoolNote("status"))
		if c := cmdHookEmit([]string{"git-commit", "--url", "http://127.0.0.1:" + rcv.port + "/v1/logs"}, io.Discard, io.Discard); c != 0 {
			t.Fatalf("status %d exited %d", code, c)
		}
		if got := len(spoolFiles(t, home)) == 1; got != spooled {
			t.Errorf("status %d spooled=%v, want %v", code, got, spooled)
		}
	}
}

// TestHookSpoolSkipsRelativeHome: a relative HOME writes nothing under the
// working directory, which is the repo during a git hook.
func TestHookSpoolSkipsRelativeHome(t *testing.T) {
	cwd := t.TempDir()
	t.Chdir(cwd)
	pinHookEmitHome(t, "relhome")
	addr := closedLoopbackAddr(t)
	emitSpoolTest(t, "git-commit", "http://"+addr+"/v1/logs", spoolNote("relative"))
	assertNothingUnderHome(t, cwd)
}

// TestHookSpoolIgnoresMaxBytesVariable: SDF_HOOK_SPOOL_MAX_BYTES is not
// read. A cap of one byte in it does not drop the spooled payload.
func TestHookSpoolIgnoresMaxBytesVariable(t *testing.T) {
	home := t.TempDir()
	pinHookEmitHome(t, home)
	t.Setenv("SDF_HOOK_SPOOL_MAX_BYTES", "1")
	addr := closedLoopbackAddr(t)
	emitSpoolTest(t, "git-commit", "http://"+addr+"/v1/logs", spoolNote("kept"))
	if n := len(spoolFiles(t, home)); n != 1 {
		t.Fatalf("spool holds %d files, want 1", n)
	}
}

// TestHookSpoolTrimDropsOldestWhenMtimesTie: three files share one mtime.
// The cap keeps two, and the one written first is the one dropped.
func TestHookSpoolTrimDropsOldestWhenMtimesTie(t *testing.T) {
	home := t.TempDir()
	pinHookEmitHome(t, home)
	rcv := startSpoolTestReceiver(t, 0)
	rcv.down.Store(true)
	for _, n := range []string{"oldest", "middle", "newest"} {
		emitSpoolTest(t, "git-commit", rcv.url("git-commit"), spoolNote(n))
	}
	files := spoolFiles(t, home)
	if len(files) != 3 {
		t.Fatalf("spool files %v, want 3", files)
	}
	tie := time.Now().Add(-time.Minute).Truncate(time.Second)
	var total int64
	for _, f := range files {
		if err := os.Chtimes(f, tie, tie); err != nil {
			t.Fatal(err)
		}
		total += int64(len(readSpool(t, f)))
	}
	root := hookEmitSpoolDir(t, home)
	if err := hookSpoolTrim(root, total-1, time.Now()); err != nil {
		t.Fatal(err)
	}
	var joined string
	for _, f := range spoolFiles(t, home) {
		joined += string(readSpool(t, f))
	}
	if strings.Contains(joined, `"note":"oldest"`) || !strings.Contains(joined, `"note":"middle"`) || !strings.Contains(joined, `"note":"newest"`) {
		t.Fatalf("trim kept %q; want middle and newest", joined)
	}
}

// TestHookSpoolDisabledKeepsNothing: with hookSpoolEnabled off, a down
// receiver writes nothing under HOME.
func TestHookSpoolDisabledKeepsNothing(t *testing.T) {
	old := hookSpoolEnabled
	hookSpoolEnabled = false
	t.Cleanup(func() { hookSpoolEnabled = old })
	home := t.TempDir()
	pinHookEmitHome(t, home)
	addr := closedLoopbackAddr(t)
	emitSpoolTest(t, "git-commit", "http://"+addr+"/v1/logs", spoolNote("off"))
	assertNothingUnderHome(t, home)
}

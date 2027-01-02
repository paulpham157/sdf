package cli

import (
	"bytes"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"os"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"
)

// hookEmitFixtureSecret is a JWT-shaped fixture (alg none, signature
// "fixture"). It is not a credential. It is joined from parts, as
// hookProviderKeyPattern is, so no source line reads as a key to gitleaks.
// The value scanner must remove it before any byte leaves the process.
var hookEmitFixtureSecret = strings.Join([]string{
	"eyJ" + "hbGciOiJub25lIn0",
	"eyJ" + "zdWIiOiJob29rLWVtaXQtZml4dHVyZSJ9",
	"fixture",
}, ".")

// hookEmitFixtureBody is a JSON object that carries that fixture next to
// keys the envelope must keep.
func hookEmitFixtureBody(note string) string {
	return `{"sample":true,"note":"` + note + `","access_token":"` + hookEmitFixtureSecret + `"}`
}

// hookEmitStdin is the body the command reads. Tests replace it and restore
// it so a refused host never consumes a later test's input.
func withEmitStdin(t *testing.T, body string) {
	t.Helper()
	if err := setEmitStdin(t, body); err != nil {
		t.Fatal(err)
	}
}

// setEmitStdin replaces os.Stdin for one command. A second call in the
// same test restores the pipe the previous call installed, so each call
// reads its own body. The first call's cleanup restores the process stdin.
func setEmitStdin(t *testing.T, body string) error {
	t.Helper()
	old := os.Stdin
	r, w, err := os.Pipe()
	if err != nil {
		return err
	}
	os.Stdin = r
	go func() {
		_, _ = io.WriteString(w, body)
		_ = w.Close()
	}()
	t.Cleanup(func() {
		if os.Stdin == r {
			os.Stdin = old
		}
		_ = r.Close()
	})
	return nil
}

func TestHookEmitPostsOnlyToLiteralLoopback(t *testing.T) {
	var mu sync.Mutex
	var gotBody string
	var gotAuth string
	var gotHost string
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(io.LimitReader(r.Body, 1<<16))
		mu.Lock()
		gotBody = string(body)
		gotAuth = r.Header.Get("Authorization")
		gotHost = r.Host
		mu.Unlock()
		w.WriteHeader(http.StatusNoContent)
	})}
	go func() { _ = srv.Serve(ln) }()
	t.Cleanup(func() { _ = srv.Close() })
	_, port, err := net.SplitHostPort(ln.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	good := "http://127.0.0.1:" + port + "/v1/logs"
	t.Setenv("SDF_OTLP_TOKEN", "sample-token")
	t.Setenv("SDF_OTLP_TOKEN_FILE", "")
	withEmitStdin(t, hookEmitFixtureBody("loopback"))
	code := cmdHookEmit([]string{"git-commit", "--url", good}, io.Discard, io.Discard)
	if code != 0 {
		t.Fatalf("literal 127.0.0.1 exited %d", code)
	}
	mu.Lock()
	body, auth := gotBody, gotAuth
	mu.Unlock()
	if body == `{"sample":true}` || auth != "Bearer sample-token" {
		t.Fatalf("127.0.0.1 body %q auth %q", body, auth)
	}
	assertHookEmitRedactedEnvelope(t, body, map[string]any{"sample": true, "note": "loopback"})

	// The token is an environment value, not an argument.
	for _, arg := range []string{"git-commit", "--url", good} {
		if strings.Contains(arg, "sample-token") {
			t.Fatal("token is an argument")
		}
	}

	refused := []string{
		"http://localhost:" + port + "/v1/logs",
		"http://127.0.0.2:" + port + "/v1/logs",
		"http://example.com:" + port + "/v1/logs",
		"https://127.0.0.1:" + port + "/v1/logs",
	}
	for _, raw := range refused {
		before := body
		code := cmdHookEmit([]string{"session", "--url", raw}, io.Discard, io.Discard)
		mu.Lock()
		after := gotBody
		mu.Unlock()
		if code != 0 || after != before {
			t.Fatalf("%s exited %d and body changed from %q to %q", raw, code, before, after)
		}
	}
	_ = gotHost
}

func TestHookEmitPostsToIPv6Loopback(t *testing.T) {
	ln, err := net.Listen("tcp", "[::1]:0")
	if err != nil {
		t.Skipf("no [::1] listener: %v", err)
	}
	var mu sync.Mutex
	got := ""
	srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		mu.Lock()
		got = string(body)
		mu.Unlock()
		w.WriteHeader(http.StatusNoContent)
	})}
	go func() { _ = srv.Serve(ln) }()
	t.Cleanup(func() { _ = srv.Close() })
	_, port, err := net.SplitHostPort(ln.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("SDF_OTLP_TOKEN", "")
	t.Setenv("SDF_OTLP_TOKEN_FILE", "")
	withEmitStdin(t, `{"tool":"pi","session_id":"v6","edge":"open","access_token":"`+hookEmitFixtureSecret+`"}`)
	raw := "http://[::1]:" + port + "/v1/sessions"
	if code := cmdHookEmit([]string{"session", "--url", raw}, io.Discard, io.Discard); code != 0 {
		t.Fatalf("[::1] exited %d", code)
	}
	mu.Lock()
	defer mu.Unlock()
	if got == `{"edge":"open"}` {
		t.Fatalf("[::1] body %q", got)
	}
	assertSessionLog(t, got, "sdf.session.open", "pi", "v6")
}

// assertHookEmitRedactedEnvelope checks the bytes that left the process.
// The original object stays, the redactor envelope is present, and the
// fixture secret is gone. ruleset_sha256 is 64 hex characters, not a
// digest this test invents.
func assertHookEmitRedactedEnvelope(t *testing.T, posted string, kept map[string]any) {
	t.Helper()
	if strings.Contains(posted, hookEmitFixtureSecret) {
		t.Fatal("posted body still contains the fixture secret")
	}
	var doc map[string]any
	if err := json.Unmarshal([]byte(posted), &doc); err != nil {
		t.Fatalf("posted body is not JSON: %v", err)
	}
	for key, want := range kept {
		if doc[key] != want {
			t.Fatalf("original key %q = %#v, want %#v", key, doc[key], want)
		}
	}
	version, sum, policy, counts, ok := hookEmitRedactorFields(doc)
	if !ok {
		t.Fatal("sdf.redactor.{version,ruleset_sha256,policy,counts} missing")
	}
	if version == nil || policy == nil {
		t.Fatal("sdf.redactor.version or sdf.redactor.policy is empty")
	}
	hexSum, _ := sum.(string)
	if !regexp.MustCompile(`^[0-9a-fA-F]{64}$`).MatchString(hexSum) {
		t.Fatalf("ruleset_sha256 %q is not 64 hex characters", hexSum)
	}
	if !hookEmitCountsPresent(counts) {
		t.Fatalf("sdf.redactor.counts %#v", counts)
	}
}

// hookEmitRedactorFields reads sdf.redactor.version, ruleset_sha256,
// policy, and counts. The locked SPEC writes those four names. They may
// be dotted keys on the posted object or fields of one sdf.redactor object.
func hookEmitRedactorFields(doc map[string]any) (version, sum, policy, counts any, ok bool) {
	if _, dotted := doc["sdf.redactor.version"]; dotted {
		version = doc["sdf.redactor.version"]
		sum = doc["sdf.redactor.ruleset_sha256"]
		policy = doc["sdf.redactor.policy"]
		counts = doc["sdf.redactor.counts"]
		_, ok = doc["sdf.redactor.ruleset_sha256"]
		if _, has := doc["sdf.redactor.policy"]; !has {
			ok = false
		}
		if _, has := doc["sdf.redactor.counts"]; !has {
			ok = false
		}
		return version, sum, policy, counts, ok
	}
	red, _ := doc["sdf.redactor"].(map[string]any)
	if red == nil {
		return nil, nil, nil, nil, false
	}
	version, hasV := red["version"]
	sum, hasS := red["ruleset_sha256"]
	policy, hasP := red["policy"]
	counts, hasC := red["counts"]
	return version, sum, policy, counts, hasV && hasS && hasP && hasC
}

func hookEmitCountsPresent(counts any) bool {
	switch c := counts.(type) {
	case nil:
		return false
	case map[string]any:
		return len(c) > 0
	case []any:
		return len(c) > 0
	case string:
		return c != "" && c != "0" && c != "{}"
	default:
		return true
	}
}

// TestHookEmitStalledPeerExitsZero: a peer that accepts and never answers
// holds the command for at most the budget.
func TestHookEmitStalledPeerExitsZero(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	accepted := make(chan struct{})
	done := make(chan struct{})
	go func() {
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		close(accepted)
		// Never read. The command's 1 second budget has to win.
		<-done
		if conn != nil {
			_ = conn.Close()
		}
	}()
	t.Cleanup(func() {
		_ = ln.Close()
		close(done)
	})
	_, port, err := net.SplitHostPort(ln.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("SDF_OTLP_TOKEN", "")
	t.Setenv("SDF_OTLP_TOKEN_FILE", "")
	const stalled = `{"n":1}`
	withEmitStdin(t, stalled)
	start := time.Now()
	code := cmdHookEmit([]string{"git-commit", "--url", "http://127.0.0.1:" + port + "/v1/logs"}, io.Discard, io.Discard)
	elapsed := time.Since(start)
	select {
	case <-accepted:
	default:
		t.Fatal("peer never accepted")
	}
	if code != 0 {
		t.Fatalf("stalled peer exited %d", code)
	}
	if elapsed > 1200*time.Millisecond {
		t.Fatalf("stalled peer held the command for %s", elapsed)
	}
	// The whole request was written before the budget ran out, so the peer
	// may hold it. It is not kept, or a slow receiver would get it twice.
	if files := spoolFiles(t, home); len(files) != 0 {
		t.Fatalf("a fully sent post with no answer was spooled: %v", files)
	}
}

func TestHookEmitRefusedConnectionExitsZero(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().String()
	if err := ln.Close(); err != nil {
		t.Fatal(err)
	}
	_, port, err := net.SplitHostPort(addr)
	if err != nil {
		t.Fatal(err)
	}
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("SDF_OTLP_TOKEN", "")
	t.Setenv("SDF_OTLP_TOKEN_FILE", "")
	const refused = `{"n":1}`
	withEmitStdin(t, refused)
	code := cmdHookEmit([]string{"git-commit", "--url", "http://127.0.0.1:" + port + "/v1/logs"}, io.Discard, io.Discard)
	if code != 0 {
		t.Fatalf("refused connection exited %d", code)
	}
	assertHookEmitSpoolHolds(t, home, refused)
}

// assertHookEmitSpoolHolds fails when ~/.sdf/spool under home does not
// contain one file whose bytes are the payload that would have been posted.
func assertHookEmitSpoolHolds(t *testing.T, home, stdin string) {
	t.Helper()
	scanned, err := hookRedactBody([]byte(stdin))
	if err != nil {
		t.Fatal(err)
	}
	want := string(scanned.body)
	files := spoolFiles(t, home)
	for _, path := range files {
		if string(readSpool(t, path)) == want {
			return
		}
	}
	t.Fatalf("spool has %d files and none hold the payload that would have been posted", len(files))
}

func TestHookEmitTokenStaysOffTheArguments(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	auth := ""
	hits := 0
	srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		auth = r.Header.Get("Authorization")
		hits++
		mu.Unlock()
		w.WriteHeader(http.StatusNoContent)
	})}
	go func() { _ = srv.Serve(ln) }()
	t.Cleanup(func() { _ = srv.Close() })
	_, port, err := net.SplitHostPort(ln.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	raw := "http://127.0.0.1:" + port + "/v1/logs"
	file := t.TempDir() + "/tok"
	if err := os.WriteFile(file, []byte("file-token\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	var stderr bytes.Buffer
	t.Setenv("SDF_OTLP_TOKEN", "env-token")
	t.Setenv("SDF_OTLP_TOKEN_FILE", "")
	withEmitStdin(t, `{"a":1}`)
	args := []string{"git-commit", "--url", raw}
	if code := cmdHookEmit(args, io.Discard, &stderr); code != 0 {
		t.Fatal(code)
	}
	for _, arg := range args {
		if strings.Contains(arg, "env-token") || strings.Contains(arg, "file-token") {
			t.Fatalf("token on the argument list: %q", args)
		}
	}
	mu.Lock()
	got, n := auth, hits
	mu.Unlock()
	if n != 1 || got != "Bearer env-token" {
		t.Fatalf("header %q after %d posts", got, n)
	}
	if stderr.Len() != 0 {
		t.Fatalf("stderr %q", stderr.String())
	}

	stderr.Reset()
	t.Setenv("SDF_OTLP_TOKEN", "env-token")
	t.Setenv("SDF_OTLP_TOKEN_FILE", file)
	withEmitStdin(t, `{"a":2}`)
	if code := cmdHookEmit(args, io.Discard, &stderr); code != 0 {
		t.Fatal(code)
	}
	mu.Lock()
	got, n = auth, hits
	mu.Unlock()
	if n != 2 || got != "" {
		t.Fatalf("both set still sent %q after %d posts", got, n)
	}
	const both = "sdf: SDF_OTLP_TOKEN and SDF_OTLP_TOKEN_FILE are both set (sdf serve refuses that too); not sending a token\n"
	if stderr.String() != both {
		t.Fatalf("both-set stderr %q", stderr.String())
	}
}

func TestHookEmitUsageExitsTwo(t *testing.T) {
	var stderr bytes.Buffer
	if code := cmdHookEmit(nil, io.Discard, &stderr); code != 2 || !strings.Contains(stderr.String(), hookEmitUsage) {
		t.Fatalf("no args: %d %q", code, stderr.String())
	}
	stderr.Reset()
	if code := cmdHookEmit([]string{"git-commit"}, io.Discard, &stderr); code != 2 {
		t.Fatalf("missing url: %d %q", code, stderr.String())
	}
	stderr.Reset()
	if code := cmdHookEmit([]string{"nope", "--url", "http://127.0.0.1:1/v1/logs"}, io.Discard, &stderr); code != 2 {
		t.Fatalf("unknown kind: %d %q", code, stderr.String())
	}
}

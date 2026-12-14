package cli

import (
	"bytes"
	"io"
	"net"
	"net/http"
	"os"
	"strings"
	"sync"
	"testing"
	"time"
)

// hookEmitStdin is the body the command reads. Tests replace it and restore
// it so a refused host never consumes a later test's input.
func withEmitStdin(t *testing.T, body string) {
	t.Helper()
	old := os.Stdin
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	os.Stdin = r
	go func() {
		_, _ = io.WriteString(w, body)
		_ = w.Close()
	}()
	t.Cleanup(func() {
		os.Stdin = old
		_ = r.Close()
	})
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
	withEmitStdin(t, `{"sample":true}`)
	code := cmdHookEmit([]string{"git-commit", "--url", good}, io.Discard, io.Discard)
	if code != 0 {
		t.Fatalf("literal 127.0.0.1 exited %d", code)
	}
	mu.Lock()
	body, auth := gotBody, gotAuth
	mu.Unlock()
	if body != `{"sample":true}` || auth != "Bearer sample-token" {
		t.Fatalf("127.0.0.1 body %q auth %q", body, auth)
	}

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
	withEmitStdin(t, `{"edge":"open"}`)
	raw := "http://[::1]:" + port + "/v1/sessions"
	if code := cmdHookEmit([]string{"session", "--url", raw}, io.Discard, io.Discard); code != 0 {
		t.Fatalf("[::1] exited %d", code)
	}
	mu.Lock()
	defer mu.Unlock()
	if got != `{"edge":"open"}` {
		t.Fatalf("[::1] body %q", got)
	}
}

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
	t.Setenv("SDF_OTLP_TOKEN", "")
	t.Setenv("SDF_OTLP_TOKEN_FILE", "")
	withEmitStdin(t, `{"n":1}`)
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
	t.Setenv("SDF_OTLP_TOKEN", "")
	t.Setenv("SDF_OTLP_TOKEN_FILE", "")
	withEmitStdin(t, `{"n":1}`)
	code := cmdHookEmit([]string{"session", "--url", "http://127.0.0.1:" + port + "/v1/sessions"}, io.Discard, io.Discard)
	if code != 0 {
		t.Fatalf("refused connection exited %d", code)
	}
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
	raw := "http://127.0.0.1:" + port + "/v1/sessions"
	file := t.TempDir() + "/tok"
	if err := os.WriteFile(file, []byte("file-token\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	var stderr bytes.Buffer
	t.Setenv("SDF_OTLP_TOKEN", "env-token")
	t.Setenv("SDF_OTLP_TOKEN_FILE", "")
	withEmitStdin(t, `{"a":1}`)
	args := []string{"session", "--url", raw}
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

package cli_test

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/paulpham157/sdf/internal/check"
	"github.com/paulpham157/sdf/internal/cli"
	"github.com/paulpham157/sdf/internal/otlp"
	"github.com/paulpham157/sdf/internal/pricing"
	"github.com/paulpham157/sdf/internal/samplepath"
	"github.com/paulpham157/sdf/internal/sdfserver"
	"github.com/paulpham157/sdf/internal/store"
	"github.com/paulpham157/sdf/internal/ui"
)

func TestSummaryOfANewDatabase(t *testing.T) {
	path := filepath.Join(t.TempDir(), "empty.sqlite")
	st, err := store.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	_ = st.Close()
	out := run(t, "summary", "--db", path)
	if out.code != 0 || out.stdout != "No telemetry sessions in the store.\n" {
		t.Fatalf("%d %q %q", out.code, out.stdout, out.stderr)
	}
}

func TestPricesRefreshWritesACatalogWithoutCallingOpenRouter(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "" {
			t.Fatal("authorization header")
		}
		_, _ = w.Write([]byte(`{"data":[{"id":"vendor/priced","pricing":{"prompt":"0.000001","completion":"0.000002"}}]}`))
	}))
	defer server.Close()
	outPath := filepath.Join(t.TempDir(), "prices.json")
	out := run(t, "prices", "refresh", "--url", server.URL, "--out", outPath)
	if out.code != 0 {
		t.Fatal(out.stderr)
	}
	if !strings.Contains(out.stdout, "wrote 1 models") || !strings.Contains(out.stdout, pricing.SourceURL) {
		t.Fatal(out.stdout)
	}
	body, err := os.ReadFile(outPath)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(body), "0.000001") || !strings.Contains(string(body), pricing.SourceURL) {
		t.Fatal(string(body))
	}
	missing := run(t, "summary", "--db", filepath.Join(t.TempDir(), "empty.sqlite"), "--prices", filepath.Join(t.TempDir(), "nope.json"))
	if missing.code != 1 || !strings.Contains(missing.stderr, "price catalog") {
		t.Fatalf("%d %s", missing.code, missing.stderr)
	}
}

func TestInitPrintsWithoutWriting(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("CODEX_HOME", filepath.Join(home, "codex"))
	out := run(t, "init", "claude-code")
	if out.code != 0 || !strings.Contains(out.stdout, "CLAUDE_CODE_ENABLE_TELEMETRY=1") || !strings.Contains(out.stdout, "not written") {
		t.Fatalf("%d %s %s", out.code, out.stdout, out.stderr)
	}
	if _, err := os.Stat(filepath.Join(home, ".claude")); !os.IsNotExist(err) {
		t.Fatal("claude settings were written")
	}
}

func TestInitGlobalAndGitTemplateFlags(t *testing.T) {
	home := t.TempDir()
	cfg := filepath.Join(t.TempDir(), "gitconfig")
	if err := os.WriteFile(cfg, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", home)
	t.Setenv("GIT_CONFIG_GLOBAL", cfg)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	flags := run(t, "init", "--set-template-dir")
	if flags.code != 2 || !strings.Contains(flags.stderr, "--set-template-dir requires --git-template") {
		t.Fatalf("%d %s", flags.code, flags.stderr)
	}
	other := run(t, "init", "claude-code", "--global")
	if other.code != 2 || !strings.Contains(other.stderr, "--global applies to pi") {
		t.Fatalf("%d %s", other.code, other.stderr)
	}
	held := run(t, "init", "--git-template")
	if held.code != 1 || !strings.Contains(held.stdout, "--set-template-dir") || !strings.Contains(held.stdout, "did not change git config") {
		t.Fatalf("%d %s %s", held.code, held.stdout, held.stderr)
	}
	if strings.Contains(string(mustRead(t, cfg)), "templateDir") {
		t.Fatal(mustRead(t, cfg))
	}
	printed := run(t, "init", "pi", "--global")
	if printed.code != 0 || !strings.Contains(printed.stdout, filepath.Join(home, ".pi", "agent", "settings.json")) || !strings.Contains(printed.stdout, "not written") {
		t.Fatalf("%d %s %s", printed.code, printed.stdout, printed.stderr)
	}
	if _, err := os.Stat(filepath.Join(home, ".pi")); !os.IsNotExist(err) {
		t.Fatal("global pi settings were written")
	}
}

func mustRead(t *testing.T, path string) string {
	t.Helper()
	body, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(body)
}

func TestInitCheckReachesTheHTTPReceiver(t *testing.T) {
	// Answers as sdf serve does: /health is ok, and the empty token-check
	// POST to /v1/logs (no Content-Type) gets 415. init --check fails on
	// any other answer to that POST.
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/logs" {
			w.WriteHeader(http.StatusUnsupportedMediaType)
			return
		}
		_, _ = w.Write([]byte(`{"status":"ok"}`))
	}))
	defer server.Close()
	parsed, err := url.Parse(server.URL)
	if err != nil {
		t.Fatal(err)
	}
	host, port, err := net.SplitHostPort(parsed.Host)
	if err != nil {
		t.Fatal(err)
	}
	out := run(t, "init", "--check", "--host", host, "--port", port, "--grpc-port", "1")
	if out.code != 0 || !strings.Contains(out.stdout, "reachable") || !strings.Contains(out.stdout, "not reachable") {
		t.Fatalf("%d %s %s", out.code, out.stdout, out.stderr)
	}
	closed := run(t, "init", "--check", "--host", "127.0.0.1", "--port", "1", "--grpc-port", "1")
	if closed.code != 1 || !strings.Contains(closed.stdout, "not reachable") {
		t.Fatalf("%d %s", closed.code, closed.stdout)
	}
}

func TestInitCheckWritePrintsTheReceiverLineAgain(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("GROK_HOME", "")
	t.Setenv("SDF_OTLP_TOKEN", "")
	t.Setenv("SDF_OTLP_TOKEN_FILE", "")
	var mu sync.Mutex
	var healthHits int
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/health" {
			mu.Lock()
			healthHits++
			mu.Unlock()
			_, _ = w.Write([]byte(`{"status":"ok"}`))
			return
		}
		if r.URL.Path == "/v1/logs" {
			w.WriteHeader(http.StatusUnsupportedMediaType)
			return
		}
		http.NotFound(w, r)
	}))
	defer server.Close()
	parsed, err := url.Parse(server.URL)
	if err != nil {
		t.Fatal(err)
	}
	host, port, err := net.SplitHostPort(parsed.Host)
	if err != nil {
		t.Fatal(err)
	}
	out := run(t, "init", "grok", "--check", "--write", "--host", host, "--port", port, "--grpc-port", "1")
	want := "http://" + net.JoinHostPort(host, port)
	falseLine := "has [telemetry] pointing at " + want + ": false"
	trueLine := "has [telemetry] pointing at " + want + ": true"
	mu.Lock()
	hits := healthHits
	mu.Unlock()
	if out.code != 0 || strings.Count(out.stdout, falseLine) != 1 || strings.Count(out.stdout, trueLine) != 1 || hits != 1 {
		t.Fatalf("code %d health hits %d\n%s%s", out.code, hits, out.stdout, out.stderr)
	}
	if _, err := os.Stat(filepath.Join(home, ".grok", "config.toml")); err != nil {
		t.Fatal(err)
	}
}

func TestServeResourceLimits(t *testing.T) {
	help := run(t, "serve", "--help")
	for _, s := range []string{
		"--max-conns", "--max-conns-per-ip", "--max-conns-per-token",
		"--max-body-bytes", "--max-inflight-bytes",
		"--read-header-timeout", "--read-timeout", "--idle-timeout",
		"SDF_MAX_CONNS", "SDF_MAX_INFLIGHT_BYTES", "SDF_READ_HEADER_TIMEOUT", "SDF_IDLE_TIMEOUT",
		"90s",
	} {
		if help.code != 0 || !strings.Contains(help.stdout, s) {
			t.Fatalf("help missing %s\n%d %s", s, help.code, help.stdout)
		}
	}
	clearLimitEnv(t)
	t.Setenv("SDF_MAX_CONNS", "4")
	cases := [][]string{
		{"serve", "--max-conns", "0", "--no-ui"},
		{"serve", "--max-conns=-1", "--no-ui"},
		{"serve", "--max-conns=08", "--no-ui"},
		{"serve", "--read-timeout=0s", "--no-ui"},
		{"serve", "--max-body-bytes", "1000", "--max-inflight-bytes", "10", "--no-ui"},
		{"serve", "--max-conns"},
	}
	for _, args := range cases {
		out := run(t, args...)
		if out.code != 2 || !strings.Contains(out.stderr, "sdf serve:") {
			t.Fatalf("%v -> %d %s", args, out.code, out.stderr)
		}
	}
}

func TestServeInvalidLimitEnvRefusesToStart(t *testing.T) {
	clearLimitEnv(t)
	for _, v := range []string{"0", "-1"} {
		t.Setenv("SDF_MAX_CONNS", v)
		out := run(t, "serve", "--no-ui")
		if out.code != 2 || !strings.Contains(out.stderr, "SDF_MAX_CONNS") {
			t.Fatalf("SDF_MAX_CONNS=%s -> %d %s", v, out.code, out.stderr)
		}
	}
}

func TestServeMaxConnsFromEnv(t *testing.T) {
	clearLimitEnv(t)
	t.Setenv("SDF_MAX_CONNS", "1")
	base, done := startServeArgs(t)
	defer stopServe(t, done)
	if got, body := readRejected(t, strings.TrimPrefix(base, "http://")); got != http.StatusServiceUnavailable || body != "too many connections" {
		t.Fatalf("second connection %d %q", got, body)
	}
}

func TestServeLoopbackDefaultAdmitsPastThePerAddressCap(t *testing.T) {
	clearLimitEnv(t)
	base, done := startServeArgs(t)
	defer stopServe(t, done)
	admitted, rejected429, rejected503 := classifyDials(t, strings.TrimPrefix(base, "http://"), 70)
	if admitted != 70 || rejected429 != 0 || rejected503 != 0 {
		t.Fatalf("admitted %d 429 %d 503 %d", admitted, rejected429, rejected503)
	}
}

func TestServeLoopbackHonorsExplicitPerIPFlagAndEnv(t *testing.T) {
	clearLimitEnv(t)
	t.Run("flag", func(t *testing.T) {
		base, done := startServeArgs(t, "--max-conns", "8", "--max-conns-per-ip", "2")
		defer stopServe(t, done)
		assertPerIPHeld(t, strings.TrimPrefix(base, "http://"), 2, 4)
	})
	t.Run("env", func(t *testing.T) {
		t.Setenv("SDF_MAX_CONNS", "8")
		t.Setenv("SDF_MAX_CONNS_PER_IP", "2")
		base, done := startServeArgs(t)
		defer stopServe(t, done)
		assertPerIPHeld(t, strings.TrimPrefix(base, "http://"), 2, 4)
	})
	t.Run("flag overrides env", func(t *testing.T) {
		t.Setenv("SDF_MAX_CONNS_PER_IP", "1")
		base, done := startServeArgs(t, "--max-conns", "8", "--max-conns-per-ip", "4")
		defer stopServe(t, done)
		assertPerIPHeld(t, strings.TrimPrefix(base, "http://"), 4, 6)
	})
}

func TestServeWhitespacePerIPEnvStaysExempt(t *testing.T) {
	clearLimitEnv(t)
	t.Setenv("SDF_MAX_CONNS_PER_IP", " \t ")
	base, done := startServeArgs(t)
	defer stopServe(t, done)
	admitted, rejected429, rejected503 := classifyDials(t, strings.TrimPrefix(base, "http://"), 70)
	if admitted != 70 || rejected429 != 0 || rejected503 != 0 {
		t.Fatalf("admitted %d 429 %d 503 %d", admitted, rejected429, rejected503)
	}
}

func TestServeUIKeepsThePerAddressCap(t *testing.T) {
	// Pins the UI listener in cmdServe: MaxConnsPerIP is lim.MaxConnsPerIP.
	// Default flags, loopback. The UI still caps one address at 64, so
	// dial 70 is a 429 past 64. Passing the total cap (128) or a larger
	// per-address value admits all 70 and this test fails.
	clearLimitEnv(t)
	uiAddr := freeLoopback(t)
	_, done := startServeWithUI(t, uiAddr)
	defer stopServe(t, done)
	// /health is the OTLP listener. The UI starts after it, so wait on
	// the UI before counting. The probe reuses that keep-alive and closes
	// it, so it does not hold one of the 64 slots.
	uiURL := "http://" + uiAddr + "/"
	waitForListener(t, uiURL)
	req, err := http.NewRequest(http.MethodGet, uiURL, nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Close = true
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = io.Copy(io.Discard, resp.Body)
	resp.Body.Close()
	admitted, rejected429, rejected503 := classifyDials(t, uiAddr, 70)
	if admitted != 64 || rejected429 != 6 || rejected503 != 0 {
		t.Fatalf("admitted %d 429 %d 503 %d", admitted, rejected429, rejected503)
	}
}

func TestServeExplicitPerIP64KeepsTheCap(t *testing.T) {
	clearLimitEnv(t)
	base, done := startServeArgs(t, "--max-conns", "128", "--max-conns-per-ip", "64")
	defer stopServe(t, done)
	assertPerIPHeld(t, strings.TrimPrefix(base, "http://"), 64, 70)
}

func TestServeWildcardKeepsPerAddressCapForLoopbackPeer(t *testing.T) {
	clearLimitEnv(t)
	base, done := startServeArgs(t, "--host", "0.0.0.0")
	defer stopServe(t, done)
	admitted, rejected429, rejected503 := classifyDials(t, strings.TrimPrefix(base, "http://"), 70)
	if rejected429 == 0 || rejected503 != 0 || admitted > 64 {
		t.Fatalf("admitted %d 429 %d 503 %d", admitted, rejected429, rejected503)
	}
}

// assertPerIPHeld dials n connections at a loopback listener whose
// per-address cap is cap and whose total cap is higher. The idle health
// connection from startup may already hold one slot. Every rejection is
// 429, not the total cap's 503.
func assertPerIPHeld(t *testing.T, addr string, cap, n int) {
	t.Helper()
	admitted, rejected429, rejected503 := classifyDials(t, addr, n)
	if rejected503 != 0 || rejected429 == 0 || admitted > cap {
		t.Fatalf("cap %d dials %d: admitted %d 429 %d 503 %d", cap, n, admitted, rejected429, rejected503)
	}
}

func classifyDials(t *testing.T, addr string, n int) (admitted, rejected429, rejected503 int) {
	t.Helper()
	conns := make([]net.Conn, n)
	for i := range conns {
		c, err := net.DialTimeout("tcp", addr, time.Second)
		if err != nil {
			t.Fatal(err)
		}
		conns[i] = c
	}
	t.Cleanup(func() {
		for _, c := range conns {
			_ = c.Close()
		}
	})
	var mu sync.Mutex
	var wg sync.WaitGroup
	for _, c := range conns {
		wg.Add(1)
		go func(c net.Conn) {
			defer wg.Done()
			_ = c.SetReadDeadline(time.Now().Add(time.Second))
			resp, err := http.ReadResponse(bufio.NewReader(c), nil)
			mu.Lock()
			defer mu.Unlock()
			if err != nil {
				admitted++
				return
			}
			body, _ := io.ReadAll(resp.Body)
			_ = resp.Body.Close()
			switch resp.StatusCode {
			case http.StatusTooManyRequests:
				rejected429++
				if string(body) != "too many connections from this address" || resp.Header.Get("Retry-After") != "1" {
					t.Errorf("429 body %q retry %q", body, resp.Header.Get("Retry-After"))
				}
			case http.StatusServiceUnavailable:
				rejected503++
			default:
				t.Errorf("status %d", resp.StatusCode)
			}
		}(c)
	}
	wg.Wait()
	return admitted, rejected429, rejected503
}

func TestServeMaxConnsFlagOverridesEnv(t *testing.T) {
	clearLimitEnv(t)
	t.Setenv("SDF_MAX_CONNS", "1")
	base, done := startServeArgs(t, "--max-conns", "4")
	defer stopServe(t, done)
	if got := getFresh(t, base+"/health"); got != http.StatusOK {
		t.Fatalf("flag override %d, want 200", got)
	}
}

func clearLimitEnv(t *testing.T) {
	t.Helper()
	for _, key := range []string{
		"SDF_MAX_CONNS", "SDF_MAX_CONNS_PER_IP", "SDF_MAX_CONNS_PER_TOKEN",
		"SDF_MAX_BODY_BYTES", "SDF_MAX_INFLIGHT_BYTES",
		"SDF_READ_HEADER_TIMEOUT", "SDF_READ_TIMEOUT", "SDF_IDLE_TIMEOUT",
	} {
		t.Setenv(key, "")
	}
}

func startServeWithUI(t *testing.T, uiAddr string) (string, <-chan int) {
	t.Helper()
	return startServerArgs(t, "--ui-addr", uiAddr)
}

func startServerArgs(t *testing.T, extra ...string) (string, <-chan int) {
	t.Helper()
	httpAddr := freeLoopback(t)
	_, httpPort, err := net.SplitHostPort(httpAddr)
	if err != nil {
		t.Fatal(err)
	}
	_, dbPath := serverAuth(t)
	args := []string{"--db", dbPath, "--port", httpPort, "--grpc-port", "0"}
	args = append(args, extra...)
	done := make(chan int, 1)
	go func() {
		var stdout, stderr syncBuffer
		done <- sdfserver.Run(args, &stdout, &stderr)
	}()
	registerServeStop(done)
	t.Cleanup(func() { stopServe(t, done) })
	base := "http://" + httpAddr
	if err := waitForServe(base+"/health", done); err != nil {
		t.Fatal(err)
	}
	return base, done
}

func startServeArgs(t *testing.T, extra ...string) (string, <-chan int) {
	t.Helper()
	httpAddr := freeLoopback(t)
	_, httpPort, err := net.SplitHostPort(httpAddr)
	if err != nil {
		t.Fatal(err)
	}
	dbPath := filepath.Join(t.TempDir(), "telemetry.sqlite")
	args := []string{"serve", "--db", dbPath, "--port", httpPort}
	args = append(args, extra...)
	done := make(chan int, 1)
	go func() {
		done <- cli.Main(args)
	}()
	registerServeStop(done)
	t.Cleanup(func() { stopServe(t, done) })
	base := "http://" + httpAddr
	if err := waitForServe(base+"/health", done); err != nil {
		t.Fatal(err)
	}
	return base, done
}

func readRejected(t *testing.T, addr string) (int, string) {
	t.Helper()
	c, err := net.DialTimeout("tcp", addr, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	_ = c.SetDeadline(time.Now().Add(3 * time.Second))
	resp, err := http.ReadResponse(bufio.NewReader(c), nil)
	if err != nil {
		t.Fatal(err)
	}
	body, err := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if err != nil {
		t.Fatal(err)
	}
	return resp.StatusCode, string(body)
}

func getFresh(t *testing.T, url string) int {
	t.Helper()
	client := &http.Client{Transport: &http.Transport{DisableKeepAlives: true}, Timeout: 3 * time.Second}
	resp, err := client.Get(url)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, resp.Body)
	return resp.StatusCode
}

func TestServeHelpMentionsTheLocalUI(t *testing.T) {
	out := run(t, "serve", "--help")
	if out.code != 0 || !strings.Contains(out.stdout, "sdf-server") || !strings.Contains(out.stdout, "--otlp-token") || !strings.Contains(out.stdout, "--otlp-token-file") || !strings.Contains(out.stdout, "SDF_OTLP_TOKEN") || !strings.Contains(out.stdout, "SDF_OTLP_TOKEN_FILE") {
		t.Fatalf("%d %s", out.code, out.stdout)
	}
	if strings.Contains(out.stdout, "--no-ui") || strings.Contains(out.stdout, "--grpc-port") || strings.Contains(out.stdout, "127.0.0.1:4320") {
		t.Fatalf("sdf serve --help still documents the UI: %s", out.stdout)
	}
	bad := run(t, "serve", "--ui-addr")
	if bad.code != 2 || !strings.Contains(bad.stderr, "sdf-server") {
		t.Fatalf("%d %s", bad.code, bad.stderr)
	}
	worse := run(t, "serve", "--ui-addr", "not-an-address")
	if worse.code != 2 || !strings.Contains(worse.stderr, "sdf-server") {
		t.Fatalf("%d %s", worse.code, worse.stderr)
	}
	grpc := run(t, "serve", "--grpc-port", "4317")
	if grpc.code != 2 || !strings.Contains(grpc.stderr, "sdf-server") {
		t.Fatalf("%d %s", grpc.code, grpc.stderr)
	}
	missing := run(t, "serve", "--otlp-token")
	if missing.code != 2 || !strings.Contains(missing.stderr, "--otlp-token") {
		t.Fatalf("%d %s", missing.code, missing.stderr)
	}
	missingFile := run(t, "serve", "--otlp-token-file")
	if missingFile.code != 2 || !strings.Contains(missingFile.stderr, "--otlp-token-file") {
		t.Fatalf("%d %s", missingFile.code, missingFile.stderr)
	}
	both := run(t, "serve", "--otlp-token", "test-otlp-token", "--otlp-token-file", "token.txt")
	if both.code != 2 || !strings.Contains(both.stderr, "mutually exclusive") || strings.Contains(both.stderr, "test-otlp-token") {
		t.Fatalf("%d %s", both.code, both.stderr)
	}
	emptyPath := filepath.Join(t.TempDir(), "empty-otlp-token")
	if err := os.WriteFile(emptyPath, []byte("\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	empty := run(t, "serve", "--otlp-token-file", emptyPath, "--db", filepath.Join(t.TempDir(), "telemetry.sqlite"), "--port", "0")
	if empty.code != 1 || !strings.Contains(empty.stderr, "empty") || !strings.Contains(empty.stderr, emptyPath) {
		t.Fatalf("%d %s", empty.code, empty.stderr)
	}
	missingPath := filepath.Join(t.TempDir(), "missing-otlp-token")
	absent := run(t, "serve", "--otlp-token-file", missingPath, "--db", filepath.Join(t.TempDir(), "telemetry.sqlite"), "--port", "0")
	if absent.code != 1 || !strings.Contains(absent.stderr, "could not read") || !strings.Contains(absent.stderr, missingPath) {
		t.Fatalf("%d %s", absent.code, absent.stderr)
	}
}

func TestServeOTLPTokenFromFlagAndEnv(t *testing.T) {
	token := "test-otlp-token"
	payload := []byte(`{"resourceSpans":[]}`)

	t.Run("flag", func(t *testing.T) {
		t.Setenv("SDF_OTLP_TOKEN", "")
		t.Setenv("SDF_OTLP_TOKEN_FILE", "")
		base, done := startServeOTLP(t, token, "")
		defer stopServe(t, done)
		assertOTLPAuth(t, base, token)
	})
	t.Run("env", func(t *testing.T) {
		t.Setenv("SDF_OTLP_TOKEN", token)
		t.Setenv("SDF_OTLP_TOKEN_FILE", "")
		base, done := startServeOTLP(t, "", "")
		defer stopServe(t, done)
		assertOTLPAuth(t, base, token)
	})
	t.Run("flag overrides env", func(t *testing.T) {
		t.Setenv("SDF_OTLP_TOKEN", "env-otlp-token")
		t.Setenv("SDF_OTLP_TOKEN_FILE", "")
		base, done := startServeOTLP(t, token, "")
		defer stopServe(t, done)
		assertOTLPAuth(t, base, token)
		// The env value must not be accepted once the flag is set.
		resp := postOTLP(t, base+"/v1/traces", "Bearer env-otlp-token", payload)
		if resp.statusCode != 401 {
			t.Fatalf("env token after flag: %d %s", resp.statusCode, resp.body)
		}
	})
	t.Run("file flag", func(t *testing.T) {
		t.Setenv("SDF_OTLP_TOKEN", "")
		t.Setenv("SDF_OTLP_TOKEN_FILE", "")
		path := filepath.Join(t.TempDir(), "otlp-token")
		if err := os.WriteFile(path, []byte(token+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		base, done := startServeOTLP(t, "", path)
		defer stopServe(t, done)
		assertOTLPAuth(t, base, token)
	})
	t.Run("env file", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "otlp-token")
		if err := os.WriteFile(path, []byte(token+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		t.Setenv("SDF_OTLP_TOKEN", "")
		t.Setenv("SDF_OTLP_TOKEN_FILE", path)
		base, done := startServeOTLP(t, "", "")
		defer stopServe(t, done)
		assertOTLPAuth(t, base, token)
	})
	t.Run("file flag beats env token", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "otlp-token")
		if err := os.WriteFile(path, []byte(token+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		t.Setenv("SDF_OTLP_TOKEN", "env-otlp-token")
		t.Setenv("SDF_OTLP_TOKEN_FILE", "")
		base, done := startServeOTLP(t, "", path)
		defer stopServe(t, done)
		assertOTLPAuth(t, base, token)
		resp := postOTLP(t, base+"/v1/traces", "Bearer env-otlp-token", payload)
		if resp.statusCode != 401 {
			t.Fatalf("env token after file flag: %d %s", resp.statusCode, resp.body)
		}
	})
}

type otlpResp struct {
	statusCode int
	body       string
}

func startServeOTLP(t *testing.T, flagToken, tokenFile string) (string, <-chan int) {
	t.Helper()
	httpAddr := freeLoopback(t)
	_, httpPort, err := net.SplitHostPort(httpAddr)
	if err != nil {
		t.Fatal(err)
	}
	dbPath := filepath.Join(t.TempDir(), "telemetry.sqlite")
	args := []string{"serve", "--db", dbPath, "--port", httpPort}
	if flagToken != "" {
		args = append(args, "--otlp-token", flagToken)
	}
	if tokenFile != "" {
		args = append(args, "--otlp-token-file", tokenFile)
	}
	done := make(chan int, 1)
	go func() {
		done <- cli.Main(args)
	}()
	// If /health never answers, t.Fatal still runs this and signals the
	// in-process server. stopServe shares the same once, so a later stop
	// does not send a second SIGTERM after the handler is gone.
	registerServeStop(done)
	t.Cleanup(func() { stopServe(t, done) })
	base := "http://" + httpAddr
	// Poll /health until the process is actually accepting, or until it
	// exits. A fixed 5s cap expired on a loaded CI runner while this
	// process was still starting: the listening line was logged after
	// the waiter had already failed with connection refused.
	if err := waitForServe(base+"/health", done); err != nil {
		t.Fatal(err)
	}
	return base, done
}

func waitForServe(url string, done <-chan int) error {
	deadline := time.NewTimer(30 * time.Second)
	defer deadline.Stop()
	ticker := time.NewTicker(10 * time.Millisecond)
	defer ticker.Stop()
	var last error
	for {
		resp, err := http.Get(url)
		if err == nil {
			_, _ = io.Copy(io.Discard, resp.Body)
			resp.Body.Close()
			return nil
		}
		last = err
		select {
		case code := <-done:
			return fmt.Errorf("serve exited %d before %s: %v", code, url, last)
		case <-deadline.C:
			return fmt.Errorf("%s not ready: %v", url, last)
		case <-ticker.C:
		}
	}
}

func assertOTLPAuth(t *testing.T, base, token string) {
	t.Helper()
	payload := []byte(`{"resourceSpans":[]}`)
	missing := postOTLP(t, base+"/v1/traces", "", payload)
	if missing.statusCode != 401 || missing.body != "unauthorized" {
		t.Fatalf("missing %+v", missing)
	}
	ok := postOTLP(t, base+"/v1/traces", "Bearer "+token, payload)
	if ok.statusCode != 200 {
		t.Fatalf("correct %+v", ok)
	}
}

func postOTLP(t *testing.T, url, authorization string, body []byte) otlpResp {
	t.Helper()
	req, err := http.NewRequest(http.MethodPost, url, strings.NewReader(string(body)))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	if authorization != "" {
		req.Header.Set("Authorization", authorization)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	got, _ := io.ReadAll(resp.Body)
	return otlpResp{resp.StatusCode, string(got)}
}

func TestUISummaryMatchesTheSummaryCommandOnSamples(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "samples.sqlite")
	db, err := store.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	loadSamples(t, db)
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	text := run(t, "summary", "--db", dbPath, "--json", "--prices", "bundled")
	if text.code != 0 {
		t.Fatal(text.stderr)
	}
	db, err = store.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	srv, err := ui.Start(ui.Config{Addr: "127.0.0.1:0", Store: db, Prices: "bundled"})
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Shutdown(context.Background())
	summaryBody := httpGet(t, srv.URL()+"api/summary")
	if summaryBody != text.stdout {
		t.Fatalf("api and sdf summary --json differ\napi %s\nsummary %s", summaryBody, text.stdout)
	}
	var report map[string]any
	if err := json.Unmarshal([]byte(text.stdout), &report); err != nil {
		t.Fatal(err)
	}
	var snap map[string]any
	if err := json.Unmarshal([]byte(httpGet(t, srv.URL()+"api/snapshot")), &snap); err != nil {
		t.Fatal(err)
	}
	rawSessions, _ := report["sessions"].([]any)
	rawViews, _ := snap["sessions"].([]any)
	if len(rawSessions) == 0 || len(rawViews) != len(rawSessions) {
		t.Fatalf("sessions report %d snapshot %d", len(rawSessions), len(rawViews))
	}
	byID := map[string]map[string]any{}
	for _, item := range rawSessions {
		session := item.(map[string]any)
		byID[session["session_id"].(string)] = session
	}
	for _, item := range rawViews {
		view := item.(map[string]any)
		summarySession := view["summary"].(map[string]any)
		id := summarySession["session_id"].(string)
		if !reflectDeepEqual(summarySession, byID[id]) {
			t.Fatalf("session %s\napi %#v\nsummary %#v", id, summarySession, byID[id])
		}
		assertCostField(t, id, summarySession["computed_cost_usd"], view["computed_cost_usd"])
		assertAgentField(t, id, summarySession["agent_reported_cost_usd"], view["agent_reported_cost_usd"])
	}
	if !reflectDeepEqual(report["merged_session_cost"], snap["merged_session_cost"]) {
		t.Fatalf("merged session cost\napi %#v\nsummary %#v", snap["merged_session_cost"], report["merged_session_cost"])
	}
}

func assertCostField(t *testing.T, id string, summaryCost, viewCost any) {
	t.Helper()
	view := viewCost.(map[string]any)
	raw, _ := summaryCost.(map[string]any)
	if raw == nil || raw["status"] != "known" || raw["usd"] == nil || raw["usd"] == "" {
		if view["status"] != "unknown" || view["value"] != nil {
			t.Fatalf("%s computed view %#v summary %#v", id, view, raw)
		}
		return
	}
	if view["status"] != "known" || view["value"] != raw["usd"] {
		t.Fatalf("%s computed view %#v summary %#v", id, view, raw)
	}
}

func assertAgentField(t *testing.T, id string, summaryCost, viewCost any) {
	t.Helper()
	view := viewCost.(map[string]any)
	if summaryCost == nil {
		if view["status"] != "unknown" || view["value"] != nil {
			t.Fatalf("%s agent view %#v", id, view)
		}
		return
	}
	if view["status"] != "known" || view["value"] == nil || view["value"] == "" {
		t.Fatalf("%s agent view %#v summary %#v", id, view, summaryCost)
	}
}

func reflectDeepEqual(a, b any) bool {
	ab, _ := json.Marshal(a)
	bb, _ := json.Marshal(b)
	return bytes.Equal(ab, bb)
}

func loadSamples(t *testing.T, db *store.Store) {
	t.Helper()
	dir := samplepath.Dir()
	files := [][2]string{
		{"metrics", "claude_metrics.json"},
		{"logs", "claude_logs.json"},
		{"traces", "claude_traces.json"},
		{"metrics", "codex_metrics.json"},
		{"logs", "codex_logs.json"},
		{"logs", "pi_logs.json"},
		{"metrics", "pi_metrics.json"},
		{"traces", "pi_traces.json"},
	}
	for _, item := range files {
		body, err := os.ReadFile(filepath.Join(dir, item[1]))
		if err != nil {
			t.Fatal(err)
		}
		records, err := otlp.Decode(item[0], body, "application/json")
		if err != nil {
			t.Fatalf("%s: %v", item[1], err)
		}
		if _, err := db.Insert(records); err != nil {
			t.Fatal(err)
		}
	}
}

func httpGet(t *testing.T, url string) string {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	var last error
	for {
		resp, err := http.Get(url)
		if err == nil {
			defer resp.Body.Close()
			body, _ := io.ReadAll(resp.Body)
			if resp.StatusCode != 200 {
				t.Fatalf("%s %d %s", url, resp.StatusCode, body)
			}
			return string(body)
		}
		last = err
		if time.Now().After(deadline) {
			t.Fatal(last)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// pricedSessionUSD is the computed cost of the hand-written log in
// loadPricedSession. It is the same figure internal/check expects.
const pricedSessionUSD = "0.011988"

func TestSummaryBudgetComparesComputedCostWithTheCeiling(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "priced.sqlite")
	loadPricedSession(t, dbPath)
	budgetPath := writeBudget(t, `{"ceiling_usd":"1","window":"store"}`)

	out := run(t, "summary", "--db", dbPath, "--json", "--prices", "bundled", "--budget", budgetPath)
	if out.code != 0 {
		t.Fatalf("code %d\n%s%s", out.code, out.stdout, out.stderr)
	}
	var report map[string]any
	if err := json.Unmarshal([]byte(out.stdout), &report); err != nil {
		t.Fatal(err)
	}
	budget, _ := report["budget"].(map[string]any)
	if budget["status"] != "within" || budget["total_usd"] != pricedSessionUSD || budget["ceiling_usd"] != "1" || budget["window"] != "store" {
		t.Fatalf("%#v", budget)
	}
	sessions, _ := report["sessions"].([]any)
	if len(sessions) != 1 {
		t.Fatalf("sessions %d", len(sessions))
	}

	overPath := writeBudget(t, `{"ceiling_usd":"0.01","window":"store"}`)
	over := run(t, "summary", "--db", dbPath, "--json", "--prices", "bundled", "--budget", overPath)
	if over.code != 0 {
		t.Fatalf("code %d\n%s%s", over.code, over.stdout, over.stderr)
	}
	var overReport map[string]any
	if err := json.Unmarshal([]byte(over.stdout), &overReport); err != nil {
		t.Fatal(err)
	}
	overBudget, _ := overReport["budget"].(map[string]any)
	if overBudget["status"] != "over" || overBudget["total_usd"] != pricedSessionUSD || overBudget["ceiling_usd"] != "0.01" {
		t.Fatalf("%#v", overBudget)
	}

	text := run(t, "summary", "--db", dbPath, "--prices", "bundled", "--budget", budgetPath)
	if text.code != 0 || !strings.Contains(text.stdout, "budget: within (total_usd="+pricedSessionUSD+") ceiling_usd=1 window=store\n") {
		t.Fatalf("%d %s%s", text.code, text.stdout, text.stderr)
	}
}

func TestSummaryWithoutBudgetOmitsTheBudgetField(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "priced.sqlite")
	loadPricedSession(t, dbPath)

	plain := run(t, "summary", "--db", dbPath, "--json", "--prices", "bundled")
	if plain.code != 0 {
		t.Fatal(plain.stderr)
	}
	if bytes.Contains([]byte(plain.stdout), []byte(`"budget"`)) {
		t.Fatalf("budget field without a flag: %s", plain.stdout)
	}
	withFlag := run(t, "summary", "--db", dbPath, "--json", "--prices", "bundled", "--budget", writeBudget(t, `{"ceiling_usd":"1","window":"store"}`))
	if withFlag.code != 0 {
		t.Fatal(withFlag.stderr)
	}
	if plain.stdout == withFlag.stdout {
		t.Fatal("a budget file left the report unchanged")
	}
	var plainReport, flagged map[string]any
	if err := json.Unmarshal([]byte(plain.stdout), &plainReport); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal([]byte(withFlag.stdout), &flagged); err != nil {
		t.Fatal(err)
	}
	delete(flagged, "budget")
	if !reflectDeepEqual(plainReport, flagged) {
		t.Fatalf("budget changed more than the budget field\nplain %s\nflagged %s", plain.stdout, withFlag.stdout)
	}
}

func TestSummaryBadBudgetFileExitsWithoutAReport(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "priced.sqlite")
	loadPricedSession(t, dbPath)
	cases := []string{
		`{"ceiling_usd":"-1","window":"store"}`,
		`{"ceiling_usd":"1","window":"week"}`,
		`{"ceiling_usd":"1","window":"day","day":"not-a-day"}`,
	}
	for _, body := range cases {
		out := run(t, "summary", "--db", dbPath, "--json", "--prices", "bundled", "--budget", writeBudget(t, body))
		if out.code == 0 {
			t.Fatalf("bad budget %s exited 0\n%s", body, out.stdout)
		}
		if strings.Contains(out.stdout, "session ") || strings.Contains(out.stdout, `"sessions"`) {
			t.Fatalf("bad budget %s produced a report: %s", body, out.stdout)
		}
		// The flag has to be recognized. An unrecognized --budget exits before
		// the file is read, which is not this failure.
		if strings.Contains(out.stderr, "unrecognized") || !strings.Contains(strings.ToLower(out.stderr), "budget") {
			t.Fatalf("bad budget %s stderr %q", body, out.stderr)
		}
	}
	missing := run(t, "summary", "--db", dbPath, "--json", "--prices", "bundled", "--budget", filepath.Join(t.TempDir(), "missing.json"))
	if missing.code == 0 || strings.Contains(missing.stderr, "unrecognized") || !strings.Contains(strings.ToLower(missing.stderr), "budget") {
		t.Fatalf("missing file code %d stderr %q", missing.code, missing.stderr)
	}
	if strings.Contains(missing.stdout, `"sessions"`) {
		t.Fatalf("missing budget file produced a report: %s", missing.stdout)
	}
}

func TestServeBudgetReachesTheSummaryAPI(t *testing.T) {
	token, dbPath := serverAuth(t)
	loadPricedSession(t, dbPath)
	budgetPath := writeBudget(t, `{"ceiling_usd":"1","window":"store"}`)
	uiAddr := freeLoopback(t)

	// Leave stdout and stderr alone. "sdf serve" writes its listening lines and
	// then blocks on a signal, so a pipe nobody keeps reading fills and the
	// write never returns. The UI listener starts only after those writes.
	done := make(chan int, 1)
	go func() {
		var stdout, stderr syncBuffer
		done <- sdfserver.Run([]string{"--db", dbPath, "--prices", "bundled", "--budget", budgetPath, "--ui-addr", uiAddr, "--port", "0", "--grpc-port", "0"}, &stdout, &stderr)
	}()
	// An unrecognized --budget returns before the UI listens. Stop there,
	// instead of waiting out a server that was never going to start.
	select {
	case code := <-done:
		t.Fatalf("serve exited %d before GET /api/summary", code)
	case <-time.After(200 * time.Millisecond):
	}
	base := "http://" + uiAddr + "/"
	defer stopServe(t, done)
	waitForListener(t, base)
	code, body := serverUIGet(t, base, token, "api/summary")
	if code != 200 {
		t.Fatalf("GET /api/summary %d %s", code, body)
	}
	var report map[string]any
	if err := json.Unmarshal([]byte(body), &report); err != nil {
		t.Fatal(err)
	}
	budget, _ := report["budget"].(map[string]any)
	if budget["status"] != "within" || budget["total_usd"] != pricedSessionUSD || budget["ceiling_usd"] != "1" || budget["window"] != "store" {
		t.Fatalf("%#v\n%s", budget, body)
	}

}

var serveStops sync.Map

func registerServeStop(done <-chan int) {
	serveStops.LoadOrStore(done, &sync.Once{})
}

func stopServe(t *testing.T, done <-chan int) {
	t.Helper()
	stop := func() {
		select {
		case code := <-done:
			if code != 0 {
				t.Errorf("serve exited %d", code)
			}
			return
		default:
		}
		proc, err := os.FindProcess(os.Getpid())
		if err != nil {
			t.Error(err)
			return
		}
		if err := proc.Signal(syscall.SIGTERM); err != nil {
			t.Error(err)
			return
		}
		select {
		case code := <-done:
			if code != 0 {
				t.Errorf("serve exited %d", code)
			}
		case <-time.After(5 * time.Second):
			t.Error("serve did not stop")
		}
	}
	if v, ok := serveStops.Load(done); ok {
		v.(*sync.Once).Do(stop)
		return
	}
	stop()
}

func loadPricedSession(t *testing.T, dbPath string) {
	t.Helper()
	body, err := os.ReadFile(filepath.Join(check.DefaultDir(), "priced-session.json"))
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		OTLP struct {
			Signal string          `json:"signal"`
			Body   json.RawMessage `json:"body"`
		} `json:"otlp"`
	}
	if err := json.Unmarshal(body, &doc); err != nil {
		t.Fatal(err)
	}
	records, err := otlp.Decode(doc.OTLP.Signal, doc.OTLP.Body, "application/json")
	if err != nil {
		t.Fatal(err)
	}
	db, err := store.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Insert(records); err != nil {
		t.Fatal(err)
	}
}

func writeBudget(t *testing.T, body string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "budget.json")
	if err := os.WriteFile(path, []byte(body+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

func freeLoopback(t *testing.T) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().String()
	if err := ln.Close(); err != nil {
		t.Fatal(err)
	}
	return addr
}

func waitForListener(t *testing.T, url string) {
	t.Helper()
	// 30s, not 5s. Package tests run beside other packages, and opening
	// the store can take longer than 5s before the listener is up.
	deadline := time.Now().Add(30 * time.Second)
	var last error
	for {
		resp, err := http.Get(url)
		if err == nil {
			_, _ = io.Copy(io.Discard, resp.Body)
			resp.Body.Close()
			return
		}
		last = err
		if time.Now().After(deadline) {
			t.Fatal(last)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestCheckReportsAGoodCaseAndABadCase(t *testing.T) {
	dir := t.TempDir()
	committed := check.DefaultDir()
	copyCase(t, committed, dir, "priced-session.json")
	bad := filepath.Join(dir, "priced-wrong.json")
	body, err := os.ReadFile(filepath.Join(committed, "priced-session.json"))
	if err != nil {
		t.Fatal(err)
	}
	rewritten := strings.Replace(string(body), `"expect": "0.011988"`, `"expect": "0"`, 1)
	rewritten = strings.Replace(rewritten, `"id": "priced-session"`, `"id": "priced-wrong"`, 1)
	if rewritten == string(body) {
		t.Fatal("case fixture did not contain the expected cost")
	}
	if err := os.WriteFile(bad, []byte(rewritten), 0o644); err != nil {
		t.Fatal(err)
	}
	out := run(t, "check", "--cases", dir)
	if out.code != 1 {
		t.Fatalf("code %d\n%s%s", out.code, out.stdout, out.stderr)
	}
	if !strings.Contains(out.stdout, "priced-session pass\n") || !strings.Contains(out.stdout, "priced-wrong fail ") {
		t.Fatalf("%s", out.stdout)
	}
	if !strings.Contains(out.stdout, "1 passed, 1 failed, 0 not_checked\n") {
		t.Fatalf("%s", out.stdout)
	}
	unchecked := run(t, "check", "--cases", committed)
	if unchecked.code != 0 || !strings.Contains(unchecked.stdout, "unknown-price not_checked") || !strings.Contains(unchecked.stdout, "unlinked-outcome not_checked") {
		t.Fatalf("code %d\n%s%s", unchecked.code, unchecked.stdout, unchecked.stderr)
	}
	if strings.Contains(unchecked.stdout, " fail ") {
		t.Fatal(unchecked.stdout)
	}
}

func copyCase(t *testing.T, from, to, name string) {
	t.Helper()
	body, err := os.ReadFile(filepath.Join(from, name))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(to, name), body, 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestVersionMatchesTheSnapshotForm(t *testing.T) {
	want := "sdf " + cli.Version() + "\n"
	out := run(t, "version")
	flag := run(t, "--version")
	short := run(t, "-v")
	if out.code != 0 || !strings.HasPrefix(out.stdout, want) || flag.stdout != out.stdout || short.stdout != out.stdout {
		t.Fatalf("want %q\nversion %d %q\nflag %d %q\nshort %d %q", want, out.code, out.stdout, flag.code, flag.stdout, short.code, short.stdout)
	}
	line := strings.TrimSuffix(strings.TrimPrefix(want, "sdf "), "\n")
	if line == "" {
		t.Fatal(want)
	}
	for _, field := range []string{"\ncommit: ", "\nbuilt: ", "\ngo: go1.", "\nplatform: "} {
		if !strings.Contains(out.stdout, field) {
			t.Fatalf("missing %q in %q", field, out.stdout)
		}
	}
	help := run(t, "version", "--help")
	if help.code != 0 || !strings.Contains(help.stdout, "usage: sdf version") || !strings.Contains(help.stdout, "sdf --version") {
		t.Fatalf("%d %s", help.code, help.stdout)
	}
	top := run(t, "--help")
	if top.code != 0 || !strings.Contains(top.stdout, "version") || !strings.Contains(top.stdout, "decision") {
		t.Fatalf("%d %s", top.code, top.stdout)
	}
	bad := run(t, "version", "--db")
	if bad.code != 2 || !strings.Contains(bad.stderr, "unrecognized") {
		t.Fatalf("%d %s", bad.code, bad.stderr)
	}
}

func TestCheckWithNoArgumentsUsesTheCommittedCases(t *testing.T) {
	out := run(t, "check")
	if out.code != 0 || !strings.Contains(out.stdout, "priced-session pass") || strings.Contains(out.stdout, " fail ") {
		t.Fatalf("%d\n%s%s", out.code, out.stdout, out.stderr)
	}
}

func TestInitGrokPrintsTheExternalOTELSwitch(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("GROK_HOME", filepath.Join(home, "grok-home"))
	out := run(t, "init", "grok")
	if out.code != 0 || !strings.Contains(out.stdout, "GROK_EXTERNAL_OTEL=1") || !strings.Contains(out.stdout, "otel_endpoint") || !strings.Contains(out.stdout, "not written") {
		t.Fatalf("%d %s %s", out.code, out.stdout, out.stderr)
	}
	if _, err := os.Stat(filepath.Join(home, "grok-home")); !os.IsNotExist(err) {
		t.Fatal("grok config was written")
	}
	help := run(t, "init", "--help")
	if help.code != 0 || !strings.Contains(help.stdout, "grok") || !strings.Contains(help.stdout, "--rollback") {
		t.Fatalf("%d %s", help.code, help.stdout)
	}
}

func TestInitRollbackRefusesCombinedFlags(t *testing.T) {
	both := run(t, "init", "grok", "--rollback", "--write")
	if both.code != 2 || !strings.Contains(both.stderr, "--rollback and --write cannot be combined") {
		t.Fatalf("%d %s", both.code, both.stderr)
	}
	withCheck := run(t, "init", "grok", "--rollback", "--check")
	if withCheck.code != 2 || !strings.Contains(withCheck.stderr, "--rollback and --check cannot be combined") {
		t.Fatalf("%d %s", withCheck.code, withCheck.stderr)
	}
	hooks := run(t, "init", "grok", "--rollback", "--uninstall-git-hooks")
	if hooks.code != 2 || !strings.Contains(hooks.stderr, "--rollback does not change git hooks") {
		t.Fatalf("%d %s", hooks.code, hooks.stderr)
	}
}

func TestInitRollbackRestoresGrok(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("GROK_HOME", "")
	config := filepath.Join(home, ".grok", "config.toml")
	hook := filepath.Join(home, ".grok", "hooks", "sdf-session.json")
	if err := os.MkdirAll(filepath.Dir(config), 0o755); err != nil {
		t.Fatal(err)
	}
	original := "model = \"keep\"\n"
	if err := os.WriteFile(config, []byte(original), 0o600); err != nil {
		t.Fatal(err)
	}
	wrote := run(t, "init", "grok", "--write")
	if wrote.code != 0 {
		t.Fatalf("%d %s %s", wrote.code, wrote.stdout, wrote.stderr)
	}
	rolled := run(t, "init", "grok", "--rollback")
	if rolled.code != 0 || !strings.Contains(rolled.stdout, "restored "+config) || !strings.Contains(rolled.stdout, "removed "+hook) {
		t.Fatalf("%d %s %s", rolled.code, rolled.stdout, rolled.stderr)
	}
	if body := mustRead(t, config); body != original {
		t.Fatalf("config: %q", body)
	}
	if _, err := os.Stat(hook); !os.IsNotExist(err) {
		t.Fatal("created hook still exists")
	}
}

func TestUnknownCommand(t *testing.T) {
	out := run(t, "nope")
	if out.code != 2 || !strings.Contains(out.stderr, "unrecognized command") {
		t.Fatalf("%d %q", out.code, out.stderr)
	}
}

type result struct {
	code           int
	stdout, stderr string
}

func run(t *testing.T, args ...string) result {
	t.Helper()
	requireIsolatedLedger(t)
	oldOut, oldErr := os.Stdout, os.Stderr
	outR, outW, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	errR, errW, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	os.Stdout, os.Stderr = outW, errW
	// Drain while Main runs. Leftover goroutines from an earlier test may
	// still write to the current os.Stdout, and a large Main write would
	// otherwise fill the pipe and deadlock because this helper used to
	// read only after Main returned.
	var stdout, stderr bytes.Buffer
	var wg sync.WaitGroup
	wg.Add(2)
	go func() { defer wg.Done(); _, _ = io.Copy(&stdout, outR) }()
	go func() { defer wg.Done(); _, _ = io.Copy(&stderr, errR) }()
	code := cli.Main(args)
	_ = outW.Close()
	_ = errW.Close()
	os.Stdout, os.Stderr = oldOut, oldErr
	wg.Wait()
	return result{code, stdout.String(), stderr.String()}
}

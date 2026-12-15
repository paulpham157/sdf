package cli

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"errors"
	"io"
	"math/big"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// hookEmitTestReceiver is a plain HTTP receiver on 127.0.0.1. It keeps
// the last body and Authorization header.
type hookEmitTestReceiver struct {
	port string
	mu   sync.Mutex
	hits int
	body string
	auth string
}

func startHookEmitTestReceiver(t *testing.T) *hookEmitTestReceiver {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	rcv := &hookEmitTestReceiver{}
	srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(io.LimitReader(r.Body, 1<<20))
		rcv.mu.Lock()
		rcv.hits++
		rcv.body = string(body)
		rcv.auth = r.Header.Get("Authorization")
		rcv.mu.Unlock()
		w.WriteHeader(http.StatusNoContent)
	})}
	go func() { _ = srv.Serve(ln) }()
	t.Cleanup(func() { _ = srv.Close() })
	_, rcv.port, err = net.SplitHostPort(ln.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	return rcv
}

func (r *hookEmitTestReceiver) got() (int, string, string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.hits, r.body, r.auth
}

// TestHookEmitStripsSecretBeforeSend posts a fixture secret to a literal
// loopback receiver. The bytes that leave the process must not contain it,
// and the original non-secret keys stay inside the redactor envelope.
func TestHookEmitStripsSecretBeforeSend(t *testing.T) {
	rcv := startHookEmitTestReceiver(t)
	t.Setenv("SDF_OTLP_TOKEN", "")
	t.Setenv("SDF_OTLP_TOKEN_FILE", "")
	withEmitStdin(t, hookEmitFixtureBody("strip"))
	code := cmdHookEmit([]string{"session", "--url", "http://127.0.0.1:" + rcv.port + "/v1/sessions"}, io.Discard, io.Discard)
	if code != 0 {
		t.Fatalf("exited %d", code)
	}
	_, body, _ := rcv.got()
	if body == "" {
		t.Fatal("receiver got no body")
	}
	assertHookEmitRedactedEnvelope(t, body, map[string]any{"sample": true, "note": "strip"})
}

// TestHookEmitRedactorFailSendsNothing swaps the redactor for one that
// fails, and for one that panics. Neither sends a byte, neither writes
// anything under HOME, and the command still exits 0.
func TestHookEmitRedactorFailSendsNothing(t *testing.T) {
	failures := map[string]func([]byte) (hookScanResult, error){
		"error": func([]byte) (hookScanResult, error) { return hookScanResult{}, errors.New("redactor down") },
		"panic": func([]byte) (hookScanResult, error) { panic("redactor panic") },
	}
	for name, fail := range failures {
		t.Run(name, func(t *testing.T) {
			rcv := startHookEmitTestReceiver(t)
			home := t.TempDir()
			t.Setenv("HOME", home)
			t.Setenv("USERPROFILE", home)
			t.Setenv("SDF_OTLP_TOKEN", "")
			t.Setenv("SDF_OTLP_TOKEN_FILE", "")
			old := hookRedact
			hookRedact = fail
			t.Cleanup(func() { hookRedact = old })
			withEmitStdin(t, hookEmitFixtureBody("fail"))
			code := cmdHookEmit([]string{"git-commit", "--url", "http://127.0.0.1:" + rcv.port + "/v1/logs"}, io.Discard, io.Discard)
			if code != 0 {
				t.Fatalf("redactor failure exited %d, want 0", code)
			}
			if hits, body, _ := rcv.got(); hits != 0 || body != "" {
				t.Fatalf("redactor failure posted %d times: %q", hits, body)
			}
			assertNothingUnderHome(t, home)
		})
	}
}

// TestHookEmitIgnoresRetiredTestVariables: SDF_REDACTOR_FAIL and
// SDF_HOOK_EMIT_DIAL stay ignored. The post goes to the URL's own host
// and port, redacted, with the token. SDF_HOOK_SPOOL_MAX_BYTES is a test
// seam for the spool cap, not user config, and it is not documented. A
// live receiver still posts, so a cap of one byte does not change this
// successful send.
func TestHookEmitIgnoresRetiredTestVariables(t *testing.T) {
	rcv := startHookEmitTestReceiver(t)
	decoy := startHookEmitTestReceiver(t)
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("SDF_OTLP_TOKEN", "sample-token")
	t.Setenv("SDF_OTLP_TOKEN_FILE", "")
	t.Setenv("SDF_REDACTOR_FAIL", "1")
	t.Setenv("SDF_HOOK_EMIT_DIAL", "127.0.0.1:"+decoy.port)
	t.Setenv("SDF_HOOK_SPOOL_MAX_BYTES", "1")
	withEmitStdin(t, hookEmitFixtureBody("retired"))
	if code := cmdHookEmit([]string{"session", "--url", "http://127.0.0.1:" + rcv.port + "/v1/sessions"}, io.Discard, io.Discard); code != 0 {
		t.Fatalf("exited %d", code)
	}
	if hits, _, _ := decoy.got(); hits != 0 {
		t.Fatalf("SDF_HOOK_EMIT_DIAL redirected %d posts", hits)
	}
	hits, body, auth := rcv.got()
	if hits != 1 || auth != "Bearer sample-token" {
		t.Fatalf("receiver saw %d posts, auth %q", hits, auth)
	}
	assertHookEmitRedactedEnvelope(t, body, map[string]any{"sample": true, "note": "retired"})
	if files := spoolFiles(t, home); len(files) != 0 {
		t.Fatalf("a successful post left spool files: %v", files)
	}
}

// TestHookEmitDownReceiverSpoolsRedactedBytes: a refused connection exits
// 0. The spool directory is mode 0700, each file is mode 0600, and the
// file holds the redacted envelope for a matching body. A body with no
// scanner match is stored as the original stdin bytes, with no envelope.
func TestHookEmitDownReceiverSpoolsRedactedBytes(t *testing.T) {
	home := t.TempDir()
	pinHookEmitHome(t, home)

	addr := closedLoopbackAddr(t)
	withEmitStdin(t, hookEmitFixtureBody("down"))
	if code := cmdHookEmit([]string{"git-commit", "--url", "http://" + addr + "/v1/logs"}, io.Discard, io.Discard); code != 0 {
		t.Fatalf("down receiver exited %d", code)
	}
	spool := hookEmitSpoolDir(t, home)
	info, err := os.Stat(spool)
	if err != nil {
		t.Fatalf("spool directory: %v", err)
	}
	if info.Mode().Perm() != 0o700 {
		t.Fatalf("spool directory mode %o, want 0700", info.Mode().Perm())
	}
	files := spoolFiles(t, home)
	if len(files) != 1 {
		t.Fatalf("spool files %v, want one", files)
	}
	assertSpoolFileMode(t, files[0])
	posted := string(readSpool(t, files[0]))
	assertHookEmitRedactedEnvelope(t, posted, map[string]any{"sample": true, "note": "down"})

	addr = closedLoopbackAddr(t)
	const plain = `{"sample":true}`
	withEmitStdin(t, plain)
	if code := cmdHookEmit([]string{"session", "--url", "http://" + addr + "/v1/sessions"}, io.Discard, io.Discard); code != 0 {
		t.Fatalf("plain down receiver exited %d", code)
	}
	files = spoolFiles(t, home)
	if len(files) != 2 {
		t.Fatalf("spool files after plain body: %v", files)
	}
	var plainFile string
	for _, path := range files {
		if string(readSpool(t, path)) == plain {
			plainFile = path
		}
	}
	if plainFile == "" {
		t.Fatal("spool has no file whose bytes are the original non-matching body")
	}
	assertSpoolFileMode(t, plainFile)
	if strings.Contains(string(readSpool(t, plainFile)), "sdf.redactor") {
		t.Fatal("non-matching body gained an sdf.redactor envelope")
	}
}

func pinHookEmitHome(t *testing.T, home string) {
	t.Helper()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("SDF_OTLP_TOKEN", "")
	t.Setenv("SDF_OTLP_TOKEN_FILE", "")
}

func closedLoopbackAddr(t *testing.T) string {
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

func hookEmitSpoolDir(t *testing.T, home string) string {
	t.Helper()
	return filepath.Join(home, ".sdf", "spool")
}

func spoolFiles(t *testing.T, home string) []string {
	t.Helper()
	dir := hookEmitSpoolDir(t, home)
	entries, err := os.ReadDir(dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		t.Fatal(err)
	}
	var files []string
	for _, ent := range entries {
		if ent.IsDir() {
			continue
		}
		files = append(files, filepath.Join(dir, ent.Name()))
	}
	return files
}

func readSpool(t *testing.T, path string) []byte {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func assertSpoolFileMode(t *testing.T, path string) {
	t.Helper()
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("%s mode %o, want 0600", path, info.Mode().Perm())
	}
}

// bytesHookEmitWouldPost is the body a live receiver would see: the
// redacted envelope when a rule matches, otherwise the original stdin.
func bytesHookEmitWouldPost(t *testing.T, stdin string) []byte {
	t.Helper()
	scanned, err := hookRedactBody([]byte(stdin))
	if err != nil {
		t.Fatal(err)
	}
	return scanned.body
}

func startHookEmitStatusReceiver(t *testing.T, status int) *hookEmitTestReceiver {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	rcv := &hookEmitTestReceiver{}
	srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(io.LimitReader(r.Body, 1<<20))
		rcv.mu.Lock()
		rcv.hits++
		rcv.body = string(body)
		rcv.auth = r.Header.Get("Authorization")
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

func TestHookEmitHTTPStatusSpoolsRetryable(t *testing.T) {
	for _, status := range []int{http.StatusTooManyRequests, http.StatusServiceUnavailable, http.StatusBadGateway} {
		t.Run(http.StatusText(status), func(t *testing.T) {
			home := t.TempDir()
			pinHookEmitHome(t, home)
			rcv := startHookEmitStatusReceiver(t, status)
			stdin := hookEmitFixtureBody("status")
			want := bytesHookEmitWouldPost(t, stdin)
			withEmitStdin(t, stdin)
			code := cmdHookEmit([]string{"git-commit", "--url", "http://127.0.0.1:" + rcv.port + "/v1/logs"}, io.Discard, io.Discard)
			if code != 0 {
				t.Fatalf("status %d exited %d", status, code)
			}
			if hits, _, _ := rcv.got(); hits != 1 {
				t.Fatalf("status %d was posted %d times", status, hits)
			}
			files := spoolFiles(t, home)
			if len(files) != 1 {
				t.Fatalf("status %d spool files %v", status, files)
			}
			assertSpoolFileMode(t, files[0])
			if string(readSpool(t, files[0])) != string(want) {
				t.Fatalf("status %d spooled bytes differ from the bytes that would have been posted", status)
			}
		})
	}
}

func TestHookEmitClientErrorDoesNotSpool(t *testing.T) {
	home := t.TempDir()
	pinHookEmitHome(t, home)
	rcv := startHookEmitStatusReceiver(t, http.StatusBadRequest)
	withEmitStdin(t, hookEmitFixtureBody("reject"))
	code := cmdHookEmit([]string{"session", "--url", "http://127.0.0.1:" + rcv.port + "/v1/sessions"}, io.Discard, io.Discard)
	if code != 0 {
		t.Fatalf("400 exited %d", code)
	}
	if hits, _, _ := rcv.got(); hits != 1 {
		t.Fatalf("400 was posted %d times, want exactly one", hits)
	}
	if files := spoolFiles(t, home); len(files) != 0 {
		t.Fatalf("400 appended to the spool: %v", files)
	}
}

func TestHookEmitSpoolDrainsFIFOBeforeNewPayload(t *testing.T) {
	home := t.TempDir()
	pinHookEmitHome(t, home)

	addr := closedLoopbackAddr(t)
	first := hookEmitFixtureBody("first")
	withEmitStdin(t, first)
	if code := cmdHookEmit([]string{"git-commit", "--url", "http://" + addr + "/v1/logs"}, io.Discard, io.Discard); code != 0 {
		t.Fatalf("down emit exited %d", code)
	}
	if len(spoolFiles(t, home)) != 1 {
		t.Fatal("down emit left no spool file")
	}

	var mu sync.Mutex
	var bodies []string
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(io.LimitReader(r.Body, 1<<20))
		mu.Lock()
		bodies = append(bodies, string(body))
		mu.Unlock()
		w.WriteHeader(http.StatusNoContent)
	})}
	go func() { _ = srv.Serve(ln) }()
	t.Cleanup(func() { _ = srv.Close() })
	_, port, err := net.SplitHostPort(ln.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	second := hookEmitFixtureBody("second")
	withEmitStdin(t, second)
	if code := cmdHookEmit([]string{"session", "--url", "http://127.0.0.1:" + port + "/v1/sessions"}, io.Discard, io.Discard); code != 0 {
		t.Fatalf("live emit exited %d", code)
	}
	mu.Lock()
	got := append([]string(nil), bodies...)
	mu.Unlock()
	wantFirst := string(bytesHookEmitWouldPost(t, first))
	wantSecond := string(bytesHookEmitWouldPost(t, second))
	if len(got) != 2 || got[0] != wantFirst || got[1] != wantSecond {
		t.Fatalf("receiver saw %d posts; want the spooled payload first, then the new one", len(got))
	}
	if files := spoolFiles(t, home); len(files) != 0 {
		t.Fatalf("drained spool still holds %v", files)
	}
}

func TestHookEmitSpoolDropsOldestUnderTestCap(t *testing.T) {
	home := t.TempDir()
	pinHookEmitHome(t, home)
	t.Setenv("SDF_HOOK_SPOOL_MAX_BYTES", "400")

	for i, note := range []string{"oldest", "middle", "newest"} {
		addr := closedLoopbackAddr(t)
		withEmitStdin(t, hookEmitFixtureBody(note))
		if code := cmdHookEmit([]string{"git-commit", "--url", "http://" + addr + "/v1/logs"}, io.Discard, io.Discard); code != 0 {
			t.Fatalf("emit %d exited %d", i, code)
		}
	}
	files := spoolFiles(t, home)
	var joined string
	for _, path := range files {
		joined += string(readSpool(t, path))
	}
	if strings.Contains(joined, `"note":"oldest"`) {
		t.Fatal("oldest payload is still in the spool")
	}
	if !strings.Contains(joined, `"note":"newest"`) {
		t.Fatal("newest payload is missing from the spool")
	}
}

func TestHookEmitSpoolDropsFileOlderThanTTL(t *testing.T) {
	home := t.TempDir()
	pinHookEmitHome(t, home)
	dir := hookEmitSpoolDir(t, home)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	stale := filepath.Join(dir, "stale-payload")
	if err := os.WriteFile(stale, []byte(`{"sample":true,"note":"stale"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	old := time.Now().Add(-8 * 24 * time.Hour)
	if err := os.Chtimes(stale, old, old); err != nil {
		t.Fatal(err)
	}

	addr := closedLoopbackAddr(t)
	withEmitStdin(t, hookEmitFixtureBody("fresh"))
	if code := cmdHookEmit([]string{"git-commit", "--url", "http://" + addr + "/v1/logs"}, io.Discard, io.Discard); code != 0 {
		t.Fatalf("emit exited %d", code)
	}
	if _, err := os.Stat(stale); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("file older than 7 days remains: %v", err)
	}
	files := spoolFiles(t, home)
	if len(files) != 1 || !strings.Contains(string(readSpool(t, files[0])), `"note":"fresh"`) {
		t.Fatalf("fresh payload missing after TTL sweep: %v", files)
	}
}

// assertNothingUnderHome fails when the command left any file under home.
func assertNothingUnderHome(t *testing.T, home string) {
	t.Helper()
	var found []string
	_ = filepath.Walk(home, func(path string, info os.FileInfo, err error) error {
		if err == nil && path != home {
			found = append(found, path)
		}
		return nil
	})
	if len(found) != 0 {
		t.Fatalf("command wrote under HOME: %v", found)
	}
}

// TestHookEmitRefusesHTTPS: https is not a transport in this slice, to a
// loopback host or any other. A TLS listener on 127.0.0.1 sees no
// connection, so neither the payload nor the token leaves the process.
func TestHookEmitRefusesHTTPS(t *testing.T) {
	cert, err := hookEmitTestCert(t, "receiver.example")
	if err != nil {
		t.Fatal(err)
	}
	ln, err := tls.Listen("tcp", "127.0.0.1:0", &tls.Config{Certificates: []tls.Certificate{cert}})
	if err != nil {
		t.Fatal(err)
	}
	var conns atomic.Int32
	srv := &http.Server{
		Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusNoContent) }),
		ConnState: func(_ net.Conn, s http.ConnState) {
			if s == http.StateNew {
				conns.Add(1)
			}
		},
	}
	go func() { _ = srv.Serve(ln) }()
	t.Cleanup(func() { _ = srv.Close() })
	_, port, err := net.SplitHostPort(ln.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("SDF_OTLP_TOKEN", "sample-token")
	t.Setenv("SDF_OTLP_TOKEN_FILE", "")
	for _, raw := range []string{
		"https://127.0.0.1:" + port + "/v1/sessions",
		"https://[::1]:" + port + "/v1/sessions",
		"https://localhost:" + port + "/v1/sessions",
		"https://receiver.example:" + port + "/v1/sessions",
		"https://receiver.example/v1/sessions",
	} {
		if _, ok := hookEmitURL(raw); ok {
			t.Errorf("hookEmitURL accepted %s", raw)
		}
		if err := setEmitStdin(t, hookEmitFixtureBody("https")); err != nil {
			t.Fatal(err)
		}
		if code := cmdHookEmit([]string{"session", "--url", raw}, io.Discard, io.Discard); code != 0 {
			t.Fatalf("%s exited %d", raw, code)
		}
	}
	time.Sleep(50 * time.Millisecond)
	if n := conns.Load(); n != 0 {
		t.Fatalf("an https URL opened %d connections", n)
	}
	for _, raw := range []string{"http://127.0.0.1:1/v1/logs", "http://[::1]:1/v1/logs"} {
		if _, ok := hookEmitURL(raw); !ok {
			t.Errorf("hookEmitURL refused %s", raw)
		}
	}
}

// hookEmitTestCert is a certificate generated inside the test. It proves
// that a live TLS listener gets no connection, not that one is trusted.
func hookEmitTestCert(t *testing.T, host string) (tls.Certificate, error) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return tls.Certificate{}, err
	}
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(1),
		Subject:      pkix.Name{CommonName: host},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(time.Hour),
		DNSNames:     []string{host, "localhost"},
		IPAddresses:  []net.IP{net.ParseIP("127.0.0.1"), net.ParseIP("::1")},
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		return tls.Certificate{}, err
	}
	certPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
	keyDER, err := x509.MarshalECPrivateKey(key)
	if err != nil {
		return tls.Certificate{}, err
	}
	keyPEM := pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER})
	return tls.X509KeyPair(certPEM, keyPEM)
}

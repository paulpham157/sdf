package cli

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"io"
	"math/big"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// TestHookEmitStripsSecretBeforeSend posts a fixture secret to a literal
// loopback receiver. The bytes that leave the process must not contain it,
// and the original non-secret keys stay inside the redactor envelope.
func TestHookEmitStripsSecretBeforeSend(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	got := ""
	srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(io.LimitReader(r.Body, 1<<20))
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
	t.Setenv("SDF_REDACTOR_FAIL", "")
	withEmitStdin(t, hookEmitFixtureBody("strip"))
	code := cmdHookEmit([]string{"session", "--url", "http://127.0.0.1:" + port + "/v1/sessions"}, io.Discard, io.Discard)
	if code != 0 {
		t.Fatalf("exited %d", code)
	}
	mu.Lock()
	body := got
	mu.Unlock()
	if body == "" {
		t.Fatal("receiver got no body")
	}
	assertHookEmitRedactedEnvelope(t, body, map[string]any{"sample": true, "note": "strip"})
}

// TestHookEmitRedactorFailSendsNothing is the SDF_REDACTOR_FAIL seam.
// A redactor failure sends no raw bytes, does not spool, and still exits 0.
func TestHookEmitRedactorFailSendsNothing(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	got := ""
	srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(io.LimitReader(r.Body, 1<<20))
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
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("SDF_OTLP_TOKEN", "")
	t.Setenv("SDF_OTLP_TOKEN_FILE", "")
	t.Setenv("SDF_REDACTOR_FAIL", "1")
	withEmitStdin(t, hookEmitFixtureBody("fail"))
	code := cmdHookEmit([]string{"git-commit", "--url", "http://127.0.0.1:" + port + "/v1/logs"}, io.Discard, io.Discard)
	if code != 0 {
		t.Fatalf("redactor failure exited %d, want 0", code)
	}
	mu.Lock()
	body := got
	mu.Unlock()
	if strings.Contains(body, hookEmitFixtureSecret) {
		t.Fatal("redactor failure posted the raw fixture")
	}
	if body != "" {
		t.Fatal("redactor failure posted a body")
	}
	spool := filepath.Join(home, ".sdf", "spool")
	entries, err := os.ReadDir(spool)
	if err == nil && len(entries) != 0 {
		t.Fatalf("redactor failure spooled %d files under %s", len(entries), spool)
	}
}

// SDF_HOOK_SPOOL_MAX_BYTES is the test-only cap for ~/.sdf/spool.
// Production stays about 256 MiB. A test sets this to a few small files
// so drop-oldest is visible without allocating 256 MiB. Unset or empty
// keeps the production cap.
const hookSpoolMaxBytesEnv = "SDF_HOOK_SPOOL_MAX_BYTES"

// TestHookEmitSpoolsRedactedPayloadWhenReceiverIsDown uses a temporary
// HOME. The spool directory is mode 0700, each file is mode 0600, and a
// lowered cap drops the oldest payload. One run, not the guest home.
func TestHookEmitSpoolsRedactedPayloadWhenReceiverIsDown(t *testing.T) {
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
	t.Setenv("SDF_REDACTOR_FAIL", "")
	// Three distinct payloads of a few kilobytes. SDF_HOOK_SPOOL_MAX_BYTES
	// holds two and not three, so the oldest is dropped. The redactor's
	// envelope is small next to the pad. Production stays about 256 MiB.
	// This variable is the test seam.
	notes := []string{"spool-a", "spool-b", "spool-c"}
	t.Setenv(hookSpoolMaxBytesEnv, "10000")
	url := "http://127.0.0.1:" + port + "/v1/logs"
	for _, note := range notes {
		body := `{"sample":true,"note":"` + note + `","pad":"` + strings.Repeat("x", 4000) + `","access_token":"` + hookEmitFixtureSecret + `"}`
		// withEmitStdin restores os.Stdin only when the test ends, so a
		// second call in the same test would read the closed pipe.
		if err := setEmitStdin(t, body); err != nil {
			t.Fatal(err)
		}
		if code := cmdHookEmit([]string{"git-commit", "--url", url}, io.Discard, io.Discard); code != 0 {
			t.Fatalf("spool run %s exited %d", note, code)
		}
	}
	spool := filepath.Join(home, ".sdf", "spool")
	info, err := os.Stat(spool)
	if err != nil {
		t.Fatalf("spool dir: %v", err)
	}
	if info.Mode().Perm() != 0o700 {
		t.Fatalf("spool dir mode %o, want 0700", info.Mode().Perm())
	}
	entries, err := os.ReadDir(spool)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) == 0 {
		t.Fatal("receiver down left no spooled payload")
	}
	if len(entries) >= len(notes) {
		t.Fatalf("%s kept %d files; drop-oldest should have removed the oldest", hookSpoolMaxBytesEnv, len(entries))
	}
	keptNotes := map[string]bool{}
	for _, ent := range entries {
		path := filepath.Join(spool, ent.Name())
		st, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		if st.Mode().Perm() != 0o600 {
			t.Fatalf("%s mode %o, want 0600", ent.Name(), st.Mode().Perm())
		}
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		text := string(data)
		if strings.Contains(text, hookEmitFixtureSecret) {
			t.Fatalf("spooled file %s still contains the fixture secret", ent.Name())
		}
		var note string
		for _, candidate := range notes {
			if strings.Contains(text, candidate) {
				note = candidate
			}
		}
		if note == "" {
			t.Fatalf("spooled file %s is not a redacted payload", ent.Name())
		}
		keptNotes[note] = true
		assertHookEmitRedactedEnvelope(t, text, map[string]any{"sample": true, "note": note})
	}
	if len(keptNotes) == len(notes) {
		t.Fatal("drop-oldest kept every payload")
	}
}

// TestHookEmitHTTPSNonLoopbackPostsRedactedAndRefusesHTTP keeps the
// existing refusal of a non-loopback http URL, then posts the redacted
// body to an https URL whose host is not loopback. SDF_HOOK_EMIT_DIAL
// is the dial seam: the test listens on 127.0.0.1 while the URL host is
// not. The certificate is generated here and is trusted only on that
// seam. A 3xx is not followed.
func TestHookEmitHTTPSNonLoopbackPostsRedactedAndRefusesHTTP(t *testing.T) {
	cert, err := hookEmitTestCert(t, "receiver.example")
	if err != nil {
		t.Fatal(err)
	}
	ln, err := tls.Listen("tcp", "127.0.0.1:0", &tls.Config{Certificates: []tls.Certificate{cert}})
	if err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	var gotBody string
	var gotHost string
	var hits int
	followed := false
	mux := http.NewServeMux()
	mux.HandleFunc("/v1/sessions", func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(io.LimitReader(r.Body, 1<<20))
		mu.Lock()
		gotBody = string(body)
		gotHost = r.Host
		hits++
		mu.Unlock()
		w.Header().Set("Location", "https://receiver.example/elsewhere")
		w.WriteHeader(http.StatusFound)
	})
	mux.HandleFunc("/elsewhere", func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		followed = true
		mu.Unlock()
		w.WriteHeader(http.StatusNoContent)
	})
	srv := &http.Server{Handler: mux}
	go func() { _ = srv.Serve(ln) }()
	t.Cleanup(func() { _ = srv.Close() })
	_, port, err := net.SplitHostPort(ln.Addr().String())
	if err != nil {
		t.Fatal(err)
	}

	t.Setenv("SDF_OTLP_TOKEN", "")
	t.Setenv("SDF_OTLP_TOKEN_FILE", "")
	t.Setenv("SDF_REDACTOR_FAIL", "")

	// A non-loopback http URL still sends nothing and exits 0.
	plain, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	var plainMu sync.Mutex
	plainHits := 0
	plainSrv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		plainMu.Lock()
		plainHits++
		plainMu.Unlock()
		w.WriteHeader(http.StatusNoContent)
	})}
	go func() { _ = plainSrv.Serve(plain) }()
	t.Cleanup(func() { _ = plainSrv.Close() })
	_, plainPort, err := net.SplitHostPort(plain.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("SDF_HOOK_EMIT_DIAL", "")
	withEmitStdin(t, hookEmitFixtureBody("http"))
	httpURL := "http://receiver.example:" + plainPort + "/v1/sessions"
	if code := cmdHookEmit([]string{"session", "--url", httpURL}, io.Discard, io.Discard); code != 0 {
		t.Fatalf("non-loopback http exited %d", code)
	}
	plainMu.Lock()
	gotPlain := plainHits
	plainMu.Unlock()
	if gotPlain != 0 {
		t.Fatalf("non-loopback http posted %d times", gotPlain)
	}

	// Dial the test listener. The URL host is not loopback, so the send
	// is the https path that fails on this commit.
	t.Setenv("SDF_HOOK_EMIT_DIAL", "127.0.0.1:"+port)
	withEmitStdin(t, hookEmitFixtureBody("https"))
	httpsURL := "https://receiver.example:" + port + "/v1/sessions"
	if code := cmdHookEmit([]string{"session", "--url", httpsURL}, io.Discard, io.Discard); code != 0 {
		t.Fatalf("https non-loopback exited %d", code)
	}
	mu.Lock()
	body, host, n, didFollow := gotBody, gotHost, hits, followed
	mu.Unlock()
	if n != 1 {
		t.Fatalf("https receiver saw %d posts, body %q", n, body)
	}
	if didFollow {
		t.Fatal("redirect was followed")
	}
	if host == "" || !strings.HasPrefix(host, "receiver.example:") {
		t.Fatalf("Host %q", host)
	}
	assertHookEmitRedactedEnvelope(t, body, map[string]any{"sample": true, "note": "https"})
}

// hookEmitTestCert is a certificate generated inside the test for
// receiver.example. Production must not trust it. The dial seam is the
// only path allowed to accept it.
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
		DNSNames:     []string{host},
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

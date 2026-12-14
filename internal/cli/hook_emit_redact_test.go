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

// TestHookEmitIgnoresRetiredTestVariables: the variables that used to
// steer the command in tests (SDF_REDACTOR_FAIL, SDF_HOOK_EMIT_DIAL,
// SDF_HOOK_SPOOL_MAX_BYTES) change nothing. The post goes to the URL's
// own host and port, redacted, with the token.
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
}

// TestHookEmitDownReceiverWritesNothingToDisk: a refused connection exits
// 0 and leaves nothing on disk. There is no spool in this slice.
func TestHookEmitDownReceiverWritesNothingToDisk(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().String()
	if err := ln.Close(); err != nil {
		t.Fatal(err)
	}
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("SDF_OTLP_TOKEN", "")
	t.Setenv("SDF_OTLP_TOKEN_FILE", "")
	withEmitStdin(t, hookEmitFixtureBody("down"))
	if code := cmdHookEmit([]string{"git-commit", "--url", "http://" + addr + "/v1/logs"}, io.Discard, io.Discard); code != 0 {
		t.Fatalf("down receiver exited %d", code)
	}
	assertNothingUnderHome(t, home)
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

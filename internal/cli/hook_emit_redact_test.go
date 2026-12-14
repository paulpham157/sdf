package cli

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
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

// hookEmitSecret is a provider-key shape the value scanner must remove
// before any byte leaves the process. The tests only look at those bytes.
const hookEmitSecret = "sk-fixturehookemitsecretkeyvalue"

// hookEmitHome points HOME at a temp directory, the way the other hook
// tests isolate a user. One run of cmdHookEmit uses this home.
func hookEmitHome(t *testing.T) string {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("SDF_OTLP_TOKEN", "")
	t.Setenv("SDF_OTLP_TOKEN_FILE", "")
	return home
}

func hookEmitSpoolDir(home string) string {
	return filepath.Join(home, ".sdf", "spool")
}

// hookEmitCapture is the body a test server received. Empty means the
// command posted nothing.
type hookEmitCapture struct {
	mu   sync.Mutex
	body string
	hits int
}

func (c *hookEmitCapture) take(w http.ResponseWriter, r *http.Request) {
	b, _ := io.ReadAll(io.LimitReader(r.Body, 1<<20))
	c.mu.Lock()
	c.body = string(b)
	c.hits++
	c.mu.Unlock()
	w.WriteHeader(http.StatusNoContent)
}

func (c *hookEmitCapture) got() (string, int) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.body, c.hits
}

// TestHookEmitRedactsSecretBeforeSend posts a body that contains a
// provider key. The bytes that reach the receiver must not contain it.
// Today cmdHookEmit posts stdin unchanged, so this fails.
func TestHookEmitRedactsSecretBeforeSend(t *testing.T) {
	hookEmitHome(t)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	var cap hookEmitCapture
	srv := &http.Server{Handler: http.HandlerFunc(cap.take)}
	go func() { _ = srv.Serve(ln) }()
	t.Cleanup(func() { _ = srv.Close() })
	_, port, err := net.SplitHostPort(ln.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	raw := `{"prompt":"deploy with ` + hookEmitSecret + `","note":"keep"}`
	withEmitStdin(t, raw)
	code := cmdHookEmit([]string{"git-commit", "--url", "http://127.0.0.1:" + port + "/v1/logs"}, io.Discard, io.Discard)
	if code != 0 {
		t.Fatalf("redacted send exited %d", code)
	}
	body, hits := cap.got()
	if hits != 1 {
		t.Fatalf("redacted send posted %d times", hits)
	}
	if strings.Contains(body, hookEmitSecret) {
		t.Fatal("posted bytes still contain the secret")
	}
	if !strings.Contains(body, "keep") {
		t.Fatalf("posted bytes dropped the rest of the payload: %q", body)
	}
	var env map[string]any
	if err := json.Unmarshal([]byte(body), &env); err != nil {
		t.Fatalf("posted body is not the envelope JSON: %v\n%s", err, body)
	}
	for _, key := range []string{"sdf.redactor.version", "ruleset_sha256", "policy"} {
		if _, ok := env[key]; !ok {
			t.Fatalf("envelope missing %s: %s", key, body)
		}
	}
	if _, ok := env["rule_counts"]; !ok {
		t.Fatalf("envelope missing rule-id counts: %s", body)
	}
	if strings.Contains(body, hookEmitSecret) {
		t.Fatal("envelope carries the matched secret")
	}
}

// TestHookEmitRedactorFailureSendsNothing exits 0 and posts no raw bytes
// when the redactor fails. Today the body is posted unchanged, so the
// secret leaves the process and this fails.
func TestHookEmitRedactorFailureSendsNothing(t *testing.T) {
	hookEmitHome(t)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	var cap hookEmitCapture
	srv := &http.Server{Handler: http.HandlerFunc(cap.take)}
	go func() { _ = srv.Serve(ln) }()
	t.Cleanup(func() { _ = srv.Close() })
	_, port, err := net.SplitHostPort(ln.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	// SDF_REDACTOR_FAIL is the test seam for a redactor error. A ruleset
	// mismatch, a panic, and a timeout take the same path: no raw bytes
	// leave, and the command still exits 0.
	t.Setenv("SDF_REDACTOR_FAIL", "error")
	withEmitStdin(t, `{"prompt":"`+hookEmitSecret+`"}`)
	code := cmdHookEmit([]string{"session", "--url", "http://127.0.0.1:" + port + "/v1/sessions"}, io.Discard, io.Discard)
	if code != 0 {
		t.Fatalf("redactor failure exited %d", code)
	}
	body, hits := cap.got()
	if hits != 0 || strings.Contains(body, hookEmitSecret) {
		t.Fatalf("redactor failure posted raw bytes (%d hits): %q", hits, body)
	}
	spool := hookEmitSpoolDir(os.Getenv("HOME"))
	entries, err := os.ReadDir(spool)
	if err == nil && len(entries) != 0 {
		for _, ent := range entries {
			b, _ := os.ReadFile(filepath.Join(spool, ent.Name()))
			if strings.Contains(string(b), hookEmitSecret) {
				t.Fatal("redactor failure spooled the raw secret")
			}
		}
	}
}

// TestHookEmitSpoolPermsAndDropOldest checks the spool that holds a
// redacted payload when the receiver is down. The directory is 0700, each
// file is 0600, and a full spool drops the oldest payload. Today nothing
// is spooled, so the directory is missing and this fails.
func TestHookEmitSpoolPermsAndDropOldest(t *testing.T) {
	home := hookEmitHome(t)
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
	// One run, receiver down. The redacted payload is what would be spooled.
	withEmitStdin(t, `{"prompt":"`+hookEmitSecret+`","note":"spool-me"}`)
	code := cmdHookEmit([]string{"git-commit", "--url", "http://127.0.0.1:" + port + "/v1/logs"}, io.Discard, io.Discard)
	if code != 0 {
		t.Fatalf("down receiver exited %d", code)
	}
	spool := hookEmitSpoolDir(home)
	info, err := os.Stat(spool)
	if err != nil {
		t.Fatalf("spool directory: %v", err)
	}
	if info.Mode().Perm() != 0o700 {
		t.Fatalf("spool directory mode %o, want 0700", info.Mode().Perm())
	}
	entries, err := os.ReadDir(spool)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) == 0 {
		t.Fatal("down receiver spooled nothing")
	}
	var newest string
	var newestTime time.Time
	for _, ent := range entries {
		path := filepath.Join(spool, ent.Name())
		st, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		if st.Mode().Perm() != 0o600 {
			t.Fatalf("spool file %s mode %o, want 0600", ent.Name(), st.Mode().Perm())
		}
		b, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(b), hookEmitSecret) {
			t.Fatal("spooled payload still contains the secret")
		}
		if st.ModTime().After(newestTime) {
			newestTime = st.ModTime()
			newest = string(b)
		}
	}
	if !strings.Contains(newest, "spool-me") {
		t.Fatalf("spooled payload is not the redacted body: %q", newest)
	}

	// One sparse file of the cap size (~256 MiB). A second emit must drop
	// the oldest payload and stay at or under the cap. The sparse file
	// reports that size to Stat and uses almost no disk.
	pad := filepath.Join(spool, "pad-oldest")
	f, err := os.OpenFile(pad, os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	const cap = int64(256 << 20)
	if err := f.Truncate(cap); err != nil {
		_ = f.Close()
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	past := time.Now().Add(-time.Hour)
	if err := os.Chtimes(pad, past, past); err != nil {
		t.Fatal(err)
	}
	withEmitStdin(t, `{"prompt":"second","note":"after-cap"}`)
	code = cmdHookEmit([]string{"git-commit", "--url", "http://127.0.0.1:" + port + "/v1/logs"}, io.Discard, io.Discard)
	if code != 0 {
		t.Fatalf("full spool exited %d", code)
	}
	if _, err := os.Stat(pad); !os.IsNotExist(err) {
		t.Fatalf("full spool kept oldest pad (%v)", err)
	}
	var total int64
	foundNew := false
	after, err := os.ReadDir(spool)
	if err != nil {
		t.Fatal(err)
	}
	for _, ent := range after {
		st, err := ent.Info()
		if err != nil {
			t.Fatal(err)
		}
		total += st.Size()
		b, err := os.ReadFile(filepath.Join(spool, ent.Name()))
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(b), "after-cap") {
			foundNew = true
		}
		if strings.Contains(string(b), hookEmitSecret) {
			t.Fatal("spool still holds the secret after the cap drop")
		}
	}
	if total > cap {
		t.Fatalf("spool size %d exceeds the ~256 MiB cap", total)
	}
	if !foundNew {
		t.Fatal("full spool dropped the new payload")
	}
}

// TestHookEmitHTTPSNonLoopbackRedactsAndRefusesRedirect keeps the slice 2
// refusal of a non-loopback http URL, and requires the https send that is
// missing today: the redacted body is posted to the https URL, a 3xx is
// not followed, and an http non-loopback URL still sends nothing.
func TestHookEmitHTTPSNonLoopbackRedactsAndRefusesRedirect(t *testing.T) {
	hookEmitHome(t)
	cert, err := hookEmitTestCert("receiver.example")
	if err != nil {
		t.Fatal(err)
	}
	ln, err := tls.Listen("tcp", "127.0.0.1:0", &tls.Config{Certificates: []tls.Certificate{cert}})
	if err != nil {
		t.Fatal(err)
	}
	var direct hookEmitCapture
	var followed hookEmitCapture
	mux := http.NewServeMux()
	mux.HandleFunc("/v1/logs", direct.take)
	mux.HandleFunc("/followed", followed.take)
	mux.HandleFunc("/redirect", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "/followed", http.StatusFound)
	})
	srv := &http.Server{Handler: mux}
	go func() { _ = srv.Serve(ln) }()
	t.Cleanup(func() { _ = srv.Close() })
	_, port, err := net.SplitHostPort(ln.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	// The listener is on 127.0.0.1 so the sandbox can accept it. The URL
	// host is not loopback, which is what the command decides on.
	t.Setenv("SDF_HOOK_EMIT_DIAL", "127.0.0.1:"+port)

	raw := `{"prompt":"ship ` + hookEmitSecret + `","note":"remote"}`
	withEmitStdin(t, raw)
	httpsURL := "https://receiver.example:" + port + "/v1/logs"
	code := cmdHookEmit([]string{"git-commit", "--url", httpsURL}, io.Discard, io.Discard)
	if code != 0 {
		t.Fatalf("https non-loopback exited %d", code)
	}
	body, hits := direct.got()
	if hits != 1 {
		t.Fatalf("https non-loopback posted %d times; today a non-loopback host sends nothing", hits)
	}
	if strings.Contains(body, hookEmitSecret) {
		t.Fatal("https post still contains the secret")
	}
	if !strings.Contains(body, "remote") {
		t.Fatalf("https post dropped the rest of the payload: %q", body)
	}

	// An http URL whose host is not loopback still sends nothing.
	withEmitStdin(t, raw)
	httpURL := "http://receiver.example:" + port + "/v1/logs"
	before, beforeHits := direct.got()
	code = cmdHookEmit([]string{"git-commit", "--url", httpURL}, io.Discard, io.Discard)
	after, afterHits := direct.got()
	if code != 0 || afterHits != beforeHits || after != before {
		t.Fatalf("http non-loopback exited %d and hits %d -> %d", code, beforeHits, afterHits)
	}

	// A 3xx is not followed. The redirect target must see no request.
	withEmitStdin(t, raw)
	redir := "https://receiver.example:" + port + "/redirect"
	code = cmdHookEmit([]string{"git-commit", "--url", redir}, io.Discard, io.Discard)
	_, followedHits := followed.got()
	if code != 0 {
		t.Fatalf("redirect exited %d", code)
	}
	if followedHits != 0 {
		t.Fatalf("redirect was followed (%d hits on the target)", followedHits)
	}
}

// hookEmitTestCert is a leaf for receiver.example, used only so the https
// listener in this test can accept a connection. It is not a secret.
func hookEmitTestCert(name string) (tls.Certificate, error) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return tls.Certificate{}, err
	}
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(1),
		Subject:      pkix.Name{CommonName: name},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(time.Hour),
		DNSNames:     []string{name},
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		return tls.Certificate{}, err
	}
	keyDER, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		return tls.Certificate{}, err
	}
	certPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
	keyPEM := pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: keyDER})
	return tls.X509KeyPair(certPEM, keyPEM)
}

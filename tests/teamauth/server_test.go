//go:build !windows

package teamauth

import (
	"bytes"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base32"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"hash/crc32"
	"io/fs"
	"math/big"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/status"

	"github.com/paulpham157/sdf/tests/authkit"
)

func wantCreateHint(t *testing.T, out string) {
	t.Helper()
	if !strings.Contains(out, "sdf token create") {
		t.Errorf("refusal does not name `sdf token create`: %s", out)
	}
}

func TestServerRefusesToStartWithoutAuth(t *testing.T) {
	t.Run("no auth", func(t *testing.T) {
		wantCreateHint(t, newHost(t).launch().refused("without auth"))
	})
	t.Run("shared token only", func(t *testing.T) {
		wantCreateHint(t, newHost(t).launch("--otlp-token", randHex(16)).refused("with only --otlp-token"))
	})
	t.Run("no active token", func(t *testing.T) {
		h := newHost(t)
		tok := h.token("u", "alice")
		h.ok("token", "revoke", "--id", tok.id)
		wantCreateHint(t, h.launch().refused("with only a revoked token"))
	})
	t.Run("no pepper", func(t *testing.T) {
		h := newHost(t)
		tok := h.token("u", "alice")
		path, _ := findPepper(t, h, tok)
		if err := os.Remove(path); err != nil {
			t.Fatal(err)
		}
		_ = filepath.WalkDir(h.home, func(p string, d fs.DirEntry, err error) error {
			if err == nil && d.IsDir() && d.Name() == "backups" {
				return os.RemoveAll(p)
			}
			return nil
		})
		wantCreateHint(t, h.launch().refused("without a pepper"))
	})
	t.Run("shared token does not authorize", func(t *testing.T) {
		h := newHost(t)
		tok := h.token("u", "alice")
		shared := randHex(16)
		s := h.launch("--otlp-token", shared)
		for deadline := time.Now().Add(15 * time.Second); time.Now().Before(deadline) && !s.exited(); time.Sleep(20 * time.Millisecond) {
			if c, err := net.Dial("tcp", strings.TrimPrefix(s.ui, "http://")); err == nil {
				c.Close()
				break
			}
		}
		if s.exited() {
			return // Refusing the retired flag also denies the shared token.
		}
		want(t, 401, "POST", s.base+"/v1/logs", shared, emptyLogs)
		want(t, 200, "POST", s.base+"/v1/logs", tok.full, emptyLogs)
	})
}

func base62(v uint32, alphabet string) string {
	out := []byte(strings.Repeat(alphabet[:1], 6))
	n := uint64(v)
	for i := 5; i >= 0; i-- {
		out[i] = alphabet[n%62]
		n /= 62
	}
	return string(out)
}

func crcMatches(tok token) bool {
	prefix := "sdf_" + tok.kind + "_" + tok.id + "_"
	for _, in := range []string{prefix + tok.secret, tok.secret, tok.id + "_" + tok.secret, tok.kind + "_" + tok.id + "_" + tok.secret, tok.id + tok.secret} {
		for _, poly := range []uint32{crc32.IEEE, crc32.Castagnoli, crc32.Koopman} {
			sum := crc32.Checksum([]byte(in), crc32.MakeTable(poly))
			for _, a := range []string{
				"0123456789ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz",
				"0123456789abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ",
				"ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789",
				"abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789",
			} {
				if base62(sum, a) == tok.crc {
					return true
				}
			}
			b := binary.BigEndian.AppendUint32(nil, sum)
			if base64.RawURLEncoding.EncodeToString(b) == tok.crc || base64.RawStdEncoding.EncodeToString(b) == tok.crc {
				return true
			}
		}
	}
	return false
}

func TestTokenFormat(t *testing.T) {
	h := newHost(t)
	ids := map[string]bool{}
	for _, kind := range []string{"u", "q", "r", "a"} {
		tok := h.token(kind, "alice")
		if !regexp.MustCompile(`^([a-z2-7]{16}|[A-Z2-7]{16}|[0-9a-vA-V]{16}|[0-9a-hjkmnp-tv-zA-HJKMNP-TV-Z]{16})$`).MatchString(tok.id) {
			t.Errorf("id %q is not 16 base32 characters", tok.id)
		}
		if !regexp.MustCompile(`^[0-9A-Za-z]{43,}$`).MatchString(tok.secret) {
			t.Errorf("secret has %d characters, want at least 43 base62 characters (256 bits)", len(tok.secret))
		}
		if !crcMatches(tok) {
			t.Errorf("last 6 characters %q are not a base62 CRC32 of the token", tok.crc)
		}
		if ids[tok.id] {
			t.Errorf("id %q repeated", tok.id)
		}
		ids[tok.id] = true
	}
}

func decodings(b []byte) [][]byte {
	out := [][]byte{b}
	s := strings.TrimSpace(string(b))
	if i := strings.LastIndex(s, ":"); i >= 0 && i < 16 {
		out = append(out, decodings([]byte(s[i+1:]))...)
	}
	if d, err := hex.DecodeString(s); err == nil {
		out = append(out, d)
	}
	for _, e := range []*base64.Encoding{base64.StdEncoding, base64.RawStdEncoding, base64.URLEncoding, base64.RawURLEncoding} {
		if d, err := e.DecodeString(s); err == nil {
			out = append(out, d)
		}
	}
	for _, e := range []*base32.Encoding{base32.StdEncoding.WithPadding(base32.NoPadding), base32.HexEncoding.WithPadding(base32.NoPadding)} {
		if d, err := e.DecodeString(strings.ToUpper(strings.TrimRight(s, "="))); err == nil {
			out = append(out, d)
		}
	}
	return out
}

func authCells(t *testing.T, h *host) [][]byte {
	t.Helper()
	found := map[string]bool{}
	var out [][]byte
	for _, f := range sqliteFiles(t, h.home) {
		db := openDB(t, f)
		for _, name := range tables(t, db) {
			if name == "principals" || name == "auth_tokens" {
				found[name] = true
				out = append(out, cells(t, db, name)...)
			}
		}
		db.Close()
	}
	for _, name := range []string{"principals", "auth_tokens"} {
		if !found[name] {
			t.Fatalf("no table %s", name)
		}
	}
	return out
}

func findPepper(t *testing.T, h *host, tok token) (string, []byte) {
	t.Helper()
	stored := map[string]bool{}
	for _, c := range authCells(t, h) {
		for _, d := range decodings(c) {
			if len(d) == 32 {
				stored[string(d)] = true
			}
		}
	}
	var path string
	var pepper []byte
	walk(t, h.home, func(p string, b []byte) {
		if path != "" || len(b) > 4096 || strings.Contains(p, "/backups/") {
			return
		}
		cands := decodings(b)
		var doc map[string]any
		if json.Unmarshal(b, &doc) == nil {
			for _, v := range doc {
				if s, ok := v.(string); ok {
					cands = append(cands, decodings([]byte(s))...)
				}
			}
		}
		for _, c := range cands {
			if len(c) != 32 {
				continue
			}
			for _, msg := range []string{tok.secret, tok.secret + tok.crc, tok.full} {
				m := hmac.New(sha256.New, c)
				m.Write([]byte(msg))
				if stored[string(m.Sum(nil))] {
					path, pepper = p, c
					return
				}
			}
		}
	})
	if path == "" {
		t.Fatal("no 32-byte pepper file under HOME whose HMAC-SHA-256(pepper, secret) is stored in auth_tokens")
	}
	return path, pepper
}

func TestTokenStorage(t *testing.T) {
	h := newHost(t)
	tok := h.token("q", "alice")
	path, pepper := findPepper(t, h, tok)
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Errorf("pepper mode %o, want 600", info.Mode().Perm())
	}
	for _, c := range authCells(t, h) {
		if bytes.Contains(c, []byte(tok.secret)) {
			t.Error("auth tables hold the raw secret")
		}
		for _, d := range decodings(c) {
			if bytes.Equal(d, pepper) {
				t.Error("auth tables hold the pepper")
			}
		}
	}
	walk(t, h.home, func(p string, b []byte) {
		if strings.Contains(p, ".sqlite") || bytes.HasPrefix(b, []byte("SQLite format 3")) {
			if bytes.Contains(b, []byte(tok.secret)) || bytes.Contains(b, pepper) {
				t.Errorf("%s holds the raw secret or pepper", p)
			}
		}
	})
}

func TestVerificationIsConstantTime(t *testing.T) {
	hmacDirs, ctDirs := map[string]bool{}, map[string]bool{}
	for _, root := range []string{"../../internal", "../../cmd"} {
		err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() || !strings.HasSuffix(p, ".go") || strings.HasSuffix(p, "_test.go") {
				return err
			}
			b, err := os.ReadFile(p)
			if err != nil {
				return err
			}
			src, dir := string(b), filepath.Dir(p)
			if strings.Contains(src, `"crypto/hmac"`) {
				hmacDirs[dir] = true
			}
			if strings.Contains(src, "hmac.Equal") || strings.Contains(src, "subtle.ConstantTimeCompare") {
				ctDirs[dir] = true
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	for dir := range hmacDirs {
		if ctDirs[dir] {
			return
		}
	}
	t.Fatal("no package computes an HMAC and compares it in constant time (hmac.Equal or subtle.ConstantTimeCompare)")
}

var (
	ingestPaths = []string{"/v1/traces", "/v1/metrics", "/v1/logs", "/v1/sessions"}
	readPaths   = []string{"/v1/brief", "/v1/summary", "/v1/decisions"}
	writePaths  = []string{"/v1/decisions", "/v1/decisions/edges"}
	uiPaths     = []string{"/api/summary", "/api/snapshot", "/api/session", "/api/recall/review", "/api/decisions", "/api/decisions/graph", "/api/overview-charts"}
)

func TestUnauthenticatedRequestsAreRefused(t *testing.T) {
	h := newHost(t)
	tok := h.token("a", "alice")
	s := h.serve()
	want(t, 200, "GET", s.base+"/health", "", "")
	for _, p := range append(append([]string{}, ingestPaths...), writePaths...) {
		want(t, 401, "POST", s.base+p, "", "{}")
	}
	for _, p := range readPaths {
		want(t, 401, "GET", s.base+p, "", "")
	}
	for _, p := range uiPaths {
		want(t, 401, "GET", s.ui+p, "", "")
	}
	want(t, 401, "POST", s.ui+"/api/recall/review", "", "{}")
	if err := grpcExport(t, s.grpc, "", nil); status.Code(err) != codes.Unauthenticated && status.Code(err) != codes.PermissionDenied {
		t.Errorf("gRPC without a token: %v, want an auth refusal", err)
	}
	if err := grpcExport(t, s.grpc, tok.full, nil); err != nil {
		t.Errorf("gRPC with a token: %v", err)
	}

	flip := func(s string, i int) string {
		c := byte('2')
		if s[i] == c {
			c = '3'
		}
		return s[:i] + string(c) + s[i+1:]
	}
	want(t, 401, "GET", s.base+"/v1/decisions", flip(tok.full, 10), "")
	want(t, 401, "GET", s.base+"/v1/decisions", flip(tok.full, 30), "")
	want(t, 200, "GET", s.base+"/v1/decisions", tok.full, "")
}

func TestScopes(t *testing.T) {
	h := newHost(t)
	toks := map[string]token{}
	for _, k := range []string{"u", "q", "r", "a"} {
		toks[k] = h.token(k, "user-"+k)
	}
	s := h.serve()
	for _, k := range []string{"u", "a"} {
		want(t, 200, "POST", s.base+"/v1/logs", toks[k].full, emptyLogs)
		if err := grpcExport(t, s.grpc, toks[k].full, nil); err != nil {
			t.Errorf("kind %s gRPC ingest: %v", k, err)
		}
	}
	want(t, 403, "POST", s.base+"/v1/logs", toks["q"].full, emptyLogs)
	if err := grpcExport(t, s.grpc, toks["q"].full, nil); err == nil {
		t.Error("kind q gRPC ingest was accepted")
	}
	for _, p := range readPaths {
		want(t, 403, "GET", s.base+p, toks["u"].full, "")
		for _, k := range []string{"q", "r", "a"} {
			want(t, 200, "GET", s.base+p, toks[k].full, "")
		}
	}
	if r := call(t, "GET", s.ui+"/api/summary", toks["u"].full, ""); r.code != 403 {
		sess, err := authkit.Login(s.ui, toks["u"].full)
		switch {
		case r.code != 401:
			t.Errorf("kind u UI read = %d, want 403", r.code)
		case err == nil:
			if r := withSession(t, sess, "GET", "/api/summary", ""); r.code != 403 {
				t.Errorf("kind u UI session read = %d, want 403", r.code)
			}
		}
	}
	for _, k := range []string{"q", "r", "a"} {
		if r := s.uiGet(toks[k], "/api/summary"); r.code != 200 {
			t.Errorf("kind %s UI read = %d, want 200", k, r.code)
		}
	}
	for _, k := range []string{"u", "q"} {
		want(t, 403, "POST", s.base+"/v1/decisions", toks[k].full, toJSON(decisionBody("denied")))
		want(t, 403, "POST", s.base+"/v1/decisions/edges", toks[k].full, toJSON(edgeBody("one", "two")))
	}
	for _, k := range []string{"r", "a"} {
		for _, id := range []string{k + "-one", k + "-two"} {
			if r := s.postDecision(toks[k], id); !r.ok() {
				t.Fatalf("kind %s POST /v1/decisions = %d: %s", k, r.code, r.body)
			}
		}
		if r := s.postEdge(toks[k], k+"-one", k+"-two"); !r.ok() {
			t.Errorf("kind %s POST /v1/decisions/edges = %d: %s", k, r.code, r.body)
		}
		if r := want(t, 200, "GET", s.base+"/v1/decisions", toks["q"].full, ""); !strings.Contains(r.body, k+"-one") {
			t.Errorf("GET /v1/decisions lacks the posted decision: %.300s", r.body)
		}
	}
}

func TestRevokedTokenIsRefusedWithinFiveSeconds(t *testing.T) {
	h := newHost(t)
	keep := h.token("q", "alice")
	gone := h.token("q", "bob")
	s := h.serve()
	want(t, 200, "GET", s.base+"/v1/decisions", gone.full, "")
	h.ok("token", "revoke", "--id", gone.id)
	deadline := time.Now().Add(5 * time.Second)
	for {
		r := call(t, "GET", s.base+"/v1/decisions", gone.full, "")
		if r.code == 401 || r.code == 403 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("revoked token still gets %d after 5 seconds", r.code)
		}
		time.Sleep(100 * time.Millisecond)
	}
	want(t, 200, "GET", s.base+"/v1/decisions", keep.full, "")
}

func TestActorIDComesFromTheToken(t *testing.T) {
	h := newHost(t)
	alice, bob := h.token("a", "alice"), h.token("a", "bob")
	s := h.serve()
	db := openDB(t, h.db())
	want(t, 200, "POST", s.base+"/v1/traces", alice.full, trace("rec-a1"))
	want(t, 200, "POST", s.base+"/v1/traces", bob.full, trace("rec-b1"))
	for _, c := range []struct {
		tok token
		id  string
	}{{alice, "dec-a1"}, {bob, "dec-b1"}} {
		if r := s.postDecision(c.tok, c.id); !r.ok() {
			t.Fatalf("POST /v1/decisions = %d: %s", r.code, r.body)
		}
	}
	for _, table := range []string{"records", "decisions"} {
		if !hasCol(t, db, table, "actor_id") {
			t.Fatalf("table %s has no actor_id column", table)
		}
	}
	actor := func(table, col, id string) string {
		t.Helper()
		got := strs(t, db, `SELECT actor_id FROM `+table+` WHERE `+col+` = ?`, id)
		if len(got) == 0 || got[0] == "" {
			t.Fatalf("%s %s has no actor_id", table, id)
		}
		return got[0]
	}
	ra, rb := actor("records", "session_id", "rec-a1"), actor("records", "session_id", "rec-b1")
	da, dbb := actor("decisions", "id", "dec-a1"), actor("decisions", "id", "dec-b1")
	if ra == rb || da == dbb {
		t.Fatalf("two users share an actor_id: records %q %q, decisions %q %q", ra, rb, da, dbb)
	}

	for i, forged := range []string{rb, "bob"} {
		id := "rec-forged-" + string(rune('a'+i))
		r := call(t, "POST", s.base+"/v1/traces", alice.full, trace(id, "user.id", forged, "team.id", forged, "actor_id", forged))
		if r.ok() {
			if got := actor("records", "session_id", id); got != ra {
				t.Errorf("client attributes changed records.actor_id to %q, want %q", got, ra)
			}
		}
	}
	for i, extra := range []map[string]any{{"decided_by": "bob"}, {"user.id": dbb, "team.id": dbb}, {"user.id": "bob"}, {"team.id": "bob"}} {
		id := "dec-forged-" + string(rune('a'+i))
		body := decisionBody(id)
		for k, v := range extra {
			body[k] = v
		}
		if r := call(t, "POST", s.base+"/v1/decisions", alice.full, toJSON(body)); r.ok() {
			if got := actor("decisions", "id", id); got != da {
				t.Errorf("client fields %v changed decisions.actor_id to %q, want %q", extra, got, da)
			}
		}
	}
	r := client(t, alice).run("--server", s.base, "decision", "add", "--id", "dec-cli", "--statement", "via cli", "--status", "decision", "--decided-by", "bob")
	if r.code == 0 {
		if got := actor("decisions", "id", "dec-cli"); got != da {
			t.Errorf("--decided-by changed decisions.actor_id to %q, want %q", got, da)
		}
	}
}

func TestIngestRefusesOrigin(t *testing.T) {
	h := newHost(t)
	tok := h.token("u", "alice")
	s := h.serve()
	want(t, 200, "POST", s.base+"/v1/logs", tok.full, emptyLogs)
	for _, origin := range []string{"https://evil.example", s.base, s.ui} {
		if r := call(t, "POST", s.base+"/v1/logs", tok.full, emptyLogs, "Origin", origin); r.code < 400 || r.code >= 500 {
			t.Errorf("ingest with Origin %s = %d, want a refusal", origin, r.code)
		}
	}
}

func TestUISessionAndCSRF(t *testing.T) {
	h := newHost(t)
	tok := h.token("a", "alice")
	s := h.serve()
	sess, err := authkit.Login(s.ui, tok.full)
	if err != nil {
		t.Fatal(err)
	}
	if r := withSession(t, sess, "GET", "/api/summary", ""); r.code != 200 {
		t.Fatalf("GET /api/summary with the session cookie = %d: %.200s", r.code, r.body)
	}
	r := withSession(t, sess, "POST", "/api/recall/review", `{"session_id":"s","items":[]}`)
	if r.code != 403 && r.code != 401 && !(r.code == 400 && strings.Contains(strings.ToLower(r.body), "csrf")) {
		t.Errorf("POST /api/recall/review without a CSRF token = %d, want a refusal: %.200s", r.code, r.body)
	}
}

func selfSigned(t *testing.T) (string, string, *x509.CertPool) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "test"},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour),
		IPAddresses: []net.IP{net.ParseIP("127.0.0.1")}, IsCA: true, BasicConstraintsValid: true,
		KeyUsage: x509.KeyUsageDigitalSignature | x509.KeyUsageCertSign, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	kb, _ := x509.MarshalECPrivateKey(key)
	dir := t.TempDir()
	certPath, keyPath := filepath.Join(dir, "cert.pem"), filepath.Join(dir, "key.pem")
	if err := os.WriteFile(certPath, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(keyPath, pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: kb}), 0o600); err != nil {
		t.Fatal(err)
	}
	cert, _ := x509.ParseCertificate(der)
	pool := x509.NewCertPool()
	pool.AddCert(cert)
	return certPath, keyPath, pool
}

func TestTLS(t *testing.T) {
	h := newHost(t)
	tok := h.token("u", "alice")
	h.launch("--host", "0.0.0.0").refused("on 0.0.0.0 without TLS")

	certPath, keyPath, pool := selfSigned(t)
	s := h.serve("--tls-cert", certPath, "--tls-key", keyPath)
	addr := strings.TrimPrefix(s.base, "http://")
	cfg := func(lo, hi uint16) *tls.Config {
		return &tls.Config{RootCAs: pool, MinVersion: lo, MaxVersion: hi}
	}
	for _, a := range []string{addr, s.grpc} {
		c, err := tls.DialWithDialer(&net.Dialer{Timeout: 5 * time.Second}, "tcp", a, cfg(tls.VersionTLS12, tls.VersionTLS13))
		if err != nil {
			t.Fatalf("%s refused TLS 1.2+: %v", a, err)
		}
		c.Close()
		old := cfg(tls.VersionTLS11, tls.VersionTLS11)
		old.CipherSuites = []uint16{tls.TLS_ECDHE_ECDSA_WITH_AES_128_CBC_SHA, tls.TLS_ECDHE_ECDSA_WITH_AES_256_CBC_SHA}
		if c, err := tls.DialWithDialer(&net.Dialer{Timeout: 5 * time.Second}, "tcp", a, old); err == nil {
			c.Close()
			t.Errorf("%s accepted TLS 1.1", a)
		}
	}
	hc := &http.Client{Timeout: 10 * time.Second, Transport: &http.Transport{TLSClientConfig: cfg(tls.VersionTLS12, 0), DisableKeepAlives: true}}
	if r := send(t, hc, "POST", "https://"+addr+"/v1/logs", tok.full, emptyLogs); r.code != 200 {
		t.Errorf("HTTPS ingest = %d: %s", r.code, r.body)
	}
	if err := grpcExport(t, s.grpc, tok.full, credentials.NewTLS(cfg(tls.VersionTLS12, 0))); err != nil {
		t.Errorf("gRPC TLS ingest: %v", err)
	}
}

//go:build !windows

// Package teamauth checks per-user auth and the remote API of sdf-server
// through the built binaries.
package teamauth

import (
	"bytes"
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"net"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	coltracepb "go.opentelemetry.io/proto/otlp/collector/trace/v1"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/metadata"
	_ "modernc.org/sqlite"

	"github.com/paulpham157/sdf/tests/authkit"
)

var binDir string

func TestMain(m *testing.M) {
	dir, err := os.MkdirTemp("", "teamauth-bin-")
	if err != nil {
		panic(err)
	}
	binDir = dir
	cmd := exec.Command("go", "build", "-o", dir+string(os.PathSeparator), "./cmd/sdf", "./cmd/sdf-server")
	cmd.Dir = filepath.Join("..", "..")
	cmd.Env = append(os.Environ(), "CGO_ENABLED=0")
	if out, err := cmd.CombinedOutput(); err != nil {
		fmt.Fprintf(os.Stderr, "build: %v\n%s", err, out)
		os.RemoveAll(dir)
		os.Exit(1)
	}
	code := m.Run()
	os.RemoveAll(dir)
	os.Exit(code)
}

func randHex(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

type host struct {
	t    *testing.T
	home string
	work string
	env  []string
}

func newHost(t *testing.T) *host {
	t.Helper()
	home, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return &host{t: t, home: home, work: t.TempDir()}
}

func (h *host) db() string { return filepath.Join(h.home, ".sdf", "data", "sdf-telemetry.sqlite") }

type result struct {
	code   int
	stdout string
	stderr string
}

func (r result) all() string { return r.stdout + r.stderr }

func (h *host) runIn(stdin string, args ...string) result {
	h.t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, filepath.Join(binDir, "sdf"), args...)
	cmd.Dir = h.work
	cmd.Env = authkit.Env(h.home, h.env...)
	cmd.Stdin = strings.NewReader(stdin)
	var out, errb bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errb
	cmd.WaitDelay = 5 * time.Second
	err := cmd.Run()
	if ctx.Err() != nil {
		h.t.Fatalf("sdf %v timed out: %s%s", args, out.String(), errb.String())
	}
	code := 0
	if err != nil {
		ee, ok := err.(*exec.ExitError)
		if !ok {
			h.t.Fatal(err)
		}
		code = ee.ExitCode()
	}
	return result{code, out.String(), errb.String()}
}

func (h *host) run(args ...string) result { return h.runIn("", args...) }

func (h *host) ok(args ...string) string {
	h.t.Helper()
	r := h.run(args...)
	if r.code != 0 {
		h.t.Fatalf("sdf %s exited %d: %s", strings.Join(args, " "), r.code, r.all())
	}
	return r.stdout
}

func (h *host) add(id string, extra ...string) {
	h.t.Helper()
	h.ok(append([]string{"decision", "add", "--id", id, "--statement", "statement for " + id, "--status", "decision"}, extra...)...)
}

type token struct{ full, kind, id, secret, crc string }

func parseToken(t *testing.T, full string) token {
	t.Helper()
	parts := strings.Split(full, "_")
	if len(parts) != 4 || len(parts[3]) <= 6 {
		t.Fatalf("malformed token")
	}
	tail := parts[3]
	return token{full, parts[1], parts[2], tail[:len(tail)-6], tail[len(tail)-6:]}
}

func (h *host) token(kind, user string) token {
	h.t.Helper()
	r := h.run("token", "create", "--kind", kind, "--user", user)
	if r.code != 0 {
		h.t.Fatalf("sdf token create --kind %s exited %d: %s", kind, r.code, r.stderr)
	}
	full, err := authkit.FindToken(r.stdout)
	if err != nil {
		h.t.Fatalf("sdf token create: %v", err)
	}
	tok := parseToken(h.t, full)
	if tok.kind != kind {
		h.t.Fatalf("token kind %q, want %q", tok.kind, kind)
	}
	return tok
}

func writeCred(t *testing.T, path, tok string, mode os.FileMode) string {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(tok+"\n"), mode); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, mode); err != nil {
		t.Fatal(err)
	}
	return path
}

// client is a separate machine holding tok in SDF_TOKEN_FILE.
func client(t *testing.T, tok token) *host {
	t.Helper()
	h := newHost(t)
	h.env = []string{"SDF_TOKEN_FILE=" + writeCred(t, filepath.Join(t.TempDir(), "cred"), tok.full, 0o600)}
	return h
}

func freePorts(t *testing.T, n int) []string {
	t.Helper()
	var ports []string
	for range n {
		ln, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		defer ln.Close()
		ports = append(ports, strconv.Itoa(ln.Addr().(*net.TCPAddr).Port))
	}
	return ports
}

type buf struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (b *buf) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.b.Write(p)
}

func (b *buf) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.b.String()
}

type server struct {
	*host
	base, grpc, ui string
	cmd            *exec.Cmd
	log            *buf
	done           chan struct{}
	code           int
}

func (h *host) launch(extra ...string) *server {
	h.t.Helper()
	p := freePorts(h.t, 3)
	s := &server{host: h, base: "http://127.0.0.1:" + p[0], grpc: "127.0.0.1:" + p[1], ui: "http://127.0.0.1:" + p[2], log: &buf{}, done: make(chan struct{})}
	args := append([]string{"--port", p[0], "--grpc-port", p[1], "--ui-addr", "127.0.0.1:" + p[2]}, extra...)
	s.start(exec.Command(filepath.Join(binDir, "sdf-server"), args...))
	return s
}

func (s *server) start(cmd *exec.Cmd) {
	s.t.Helper()
	s.cmd = cmd
	cmd.Dir = s.work
	cmd.Env = authkit.Env(s.home, s.env...)
	cmd.Stdout, cmd.Stderr = s.log, s.log
	if err := cmd.Start(); err != nil {
		s.t.Fatal(err)
	}
	go func() {
		_ = cmd.Wait()
		s.code = cmd.ProcessState.ExitCode()
		close(s.done)
	}()
	s.t.Cleanup(s.stop)
}

func (s *server) stop() {
	select {
	case <-s.done:
		return
	default:
	}
	_ = s.cmd.Process.Signal(syscall.SIGTERM)
	select {
	case <-s.done:
	case <-time.After(10 * time.Second):
		_ = s.cmd.Process.Kill()
		<-s.done
	}
}

func (s *server) exited() bool {
	select {
	case <-s.done:
		return true
	default:
		return false
	}
}

func waitTCP(t *testing.T, addr string, s *server) {
	t.Helper()
	addr = strings.TrimPrefix(strings.TrimPrefix(addr, "http://"), "https://")
	deadline := time.Now().Add(20 * time.Second)
	for time.Now().Before(deadline) {
		if s != nil && s.exited() {
			t.Fatalf("server exited %d before listening: %s", s.code, s.log)
		}
		c, err := net.DialTimeout("tcp", addr, time.Second)
		if err == nil {
			c.Close()
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("%s did not listen", addr)
}

func (h *host) serve(extra ...string) *server {
	h.t.Helper()
	s := h.launch(extra...)
	waitTCP(h.t, s.base, s)
	waitTCP(h.t, s.grpc, s)
	waitTCP(h.t, s.ui, s)
	return s
}

// refused waits for sdf-server to exit non-zero and returns its output.
func (s *server) refused(what string) string {
	s.t.Helper()
	deadline := time.After(15 * time.Second)
	for {
		select {
		case <-s.done:
			if s.code == 0 {
				s.t.Fatalf("sdf-server %s exited 0, want non-zero: %s", what, s.log)
			}
			return s.log.String()
		case <-deadline:
			s.t.Fatalf("sdf-server %s did not exit: %s", what, s.log)
		case <-time.After(50 * time.Millisecond):
			if strings.Contains(s.log.String(), "UI listening on") {
				s.t.Fatalf("sdf-server %s started, want a non-zero exit", what)
			}
		}
	}
}

type reply struct {
	code   int
	body   string
	header http.Header
}

func (r reply) ok() bool { return r.code >= 200 && r.code < 300 }

var plain = &http.Client{Timeout: 15 * time.Second, Transport: &http.Transport{DisableKeepAlives: true},
	CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}

func send(t *testing.T, c *http.Client, method, target, tok, body string, hdr ...string) reply {
	t.Helper()
	req, err := http.NewRequest(method, target, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	if method == "POST" {
		req.Header.Set("Content-Type", "application/json")
	}
	if tok != "" {
		req.Header.Set("Authorization", "Bearer "+tok)
	}
	for i := 0; i+1 < len(hdr); i += 2 {
		req.Header.Set(hdr[i], hdr[i+1])
	}
	resp, err := c.Do(req)
	if err != nil {
		t.Fatalf("%s %s: %v", method, target, err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return reply{resp.StatusCode, string(b), resp.Header}
}

func call(t *testing.T, method, target, tok, body string, hdr ...string) reply {
	t.Helper()
	return send(t, plain, method, target, tok, body, hdr...)
}

func want(t *testing.T, code int, method, target, tok, body string) reply {
	t.Helper()
	r := call(t, method, target, tok, body)
	if r.code != code {
		t.Errorf("%s %s = %d, want %d: %.200s", method, target, r.code, code, r.body)
	}
	return r
}

func grpcExport(t *testing.T, addr, tok string, creds credentials.TransportCredentials) error {
	t.Helper()
	if creds == nil {
		creds = insecure.NewCredentials()
	}
	conn, err := grpc.NewClient(addr, grpc.WithTransportCredentials(creds))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if tok != "" {
		ctx = metadata.AppendToOutgoingContext(ctx, "authorization", "Bearer "+tok)
	}
	_, err = coltracepb.NewTraceServiceClient(conn).Export(ctx, &coltracepb.ExportTraceServiceRequest{})
	return err
}

const emptyLogs = `{"resourceLogs":[]}`

func attrs(kv ...string) string {
	var out []string
	for i := 0; i+1 < len(kv); i += 2 {
		out = append(out, fmt.Sprintf(`{"key":%q,"value":{"stringValue":%q}}`, kv[i], kv[i+1]))
	}
	return "[" + strings.Join(out, ",") + "]"
}

func trace(session string, extra ...string) string {
	return fmt.Sprintf(`{"resourceSpans":[{"resource":{"attributes":%s},"scopeSpans":[{"spans":[{"traceId":%q,"spanId":%q,"name":"claude_code.interaction","startTimeUnixNano":"1000000000","endTimeUnixNano":"2000000000","attributes":%s}]}]}]}`,
		attrs(append([]string{"service.name", "claude-code"}, extra...)...), randHex(16), randHex(8),
		attrs(append([]string{"session.id", session}, extra...)...))
}

func commitLog(session string) string {
	return fmt.Sprintf(`{"resourceLogs":[{"resource":{"attributes":%s},"scopeLogs":[{"logRecords":[{"timeUnixNano":"%d","body":{"stringValue":"sdf.git.commit"},"attributes":%s}]}]}]}`,
		attrs("service.name", "grok-cli", "sdf.git.hook", "1"), time.Now().UnixNano(),
		attrs("event.name", "sdf.git.commit", "session.id", session, "sdf.git.agent", "grok-cli",
			"vcs.ref.head.revision", randHex(20), "sdf.git.repo", "/tmp/repo", "sdf.git.branch", "main", "sdf.git.hook", "1"))
}

func openDB(t *testing.T, path string) *sql.DB {
	t.Helper()
	db, err := sql.Open("sqlite", path+"?_pragma=busy_timeout(5000)")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	return db
}

func strs(t *testing.T, db *sql.DB, q string, args ...any) []string {
	t.Helper()
	rows, err := db.Query(q, args...)
	if err != nil {
		t.Fatalf("%s: %v", q, err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var v sql.NullString
		if err := rows.Scan(&v); err != nil {
			t.Fatal(err)
		}
		out = append(out, v.String)
	}
	return out
}

func count(t *testing.T, db *sql.DB, q string, args ...any) int {
	t.Helper()
	var n int
	if err := db.QueryRow(q, args...).Scan(&n); err != nil {
		t.Fatalf("%s: %v", q, err)
	}
	return n
}

func hasCol(t *testing.T, db *sql.DB, table, col string) bool {
	t.Helper()
	return count(t, db, `SELECT COUNT(*) FROM pragma_table_info(?) WHERE name = ?`, table, col) > 0
}

func tables(t *testing.T, db *sql.DB) []string {
	return strs(t, db, `SELECT name FROM sqlite_master WHERE type='table' AND name NOT LIKE 'sqlite_%'`)
}

// cells returns every value stored in table.
func cells(t *testing.T, db *sql.DB, table string) [][]byte {
	t.Helper()
	rows, err := db.Query(`SELECT * FROM "` + table + `"`)
	if err != nil {
		t.Fatalf("table %s: %v", table, err)
	}
	defer rows.Close()
	cols, _ := rows.Columns()
	var out [][]byte
	for rows.Next() {
		vals := make([]sql.RawBytes, len(cols))
		ptrs := make([]any, len(cols))
		for i := range vals {
			ptrs[i] = &vals[i]
		}
		if err := rows.Scan(ptrs...); err != nil {
			t.Fatal(err)
		}
		for _, v := range vals {
			out = append(out, bytes.Clone(v))
		}
	}
	return out
}

// sqliteFiles lists every SQLite database under home.
func sqliteFiles(t *testing.T, home string) []string {
	var out []string
	walk(t, home, func(path string, b []byte) {
		if bytes.HasPrefix(b, []byte("SQLite format 3\x00")) && !strings.Contains(path, "/backups/") {
			out = append(out, path)
		}
	})
	return out
}

func walk(t *testing.T, root string, fn func(string, []byte)) {
	t.Helper()
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			if os.IsNotExist(err) {
				return nil
			}
			return err
		}
		if !d.Type().IsRegular() {
			return nil
		}
		b, err := os.ReadFile(path)
		if os.IsNotExist(err) {
			return nil
		}
		if err != nil {
			return err
		}
		fn(path, b)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

type seen struct {
	method, path, auth, body string
	code                     int
}

type proxy struct {
	url string
	mu  sync.Mutex
	got []seen
}

// newProxy records requests. With an empty upstream it answers 200 {}.
func newProxy(t *testing.T, upstream string) *proxy {
	t.Helper()
	p := &proxy{}
	var rp *httputil.ReverseProxy
	if upstream != "" {
		u, _ := url.Parse(upstream)
		rp = httputil.NewSingleHostReverseProxy(u)
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		rec := httptest.NewRecorder()
		if rp == nil {
			rec.Header().Set("Content-Type", "application/json")
			rec.WriteString("{}")
		} else {
			r.Body = io.NopCloser(bytes.NewReader(b))
			r.Host = r.URL.Host
			rp.ServeHTTP(rec, r)
		}
		p.mu.Lock()
		p.got = append(p.got, seen{r.Method, r.URL.Path, r.Header.Get("Authorization"), string(b), rec.Code})
		p.mu.Unlock()
		for k, v := range rec.Header() {
			w.Header()[k] = v
		}
		w.WriteHeader(rec.Code)
		w.Write(rec.Body.Bytes())
	}))
	t.Cleanup(srv.Close)
	p.url = srv.URL
	return p
}

func (p *proxy) take() []seen {
	p.mu.Lock()
	defer p.mu.Unlock()
	got := p.got
	p.got = nil
	return got
}

func find(list []seen, method, path string) (seen, bool) {
	for _, s := range list {
		if s.method == method && s.path == path {
			return s, true
		}
	}
	return seen{}, false
}

func toJSON(v any) string {
	b, _ := json.Marshal(v)
	return string(b)
}

func decisionBody(id string) map[string]any {
	return map[string]any{"id": id, "statement": "statement for " + id, "status": "decision"}
}

func edgeBody(from, to string) map[string]any {
	return map[string]any{"relation": "constrains",
		"from": map[string]string{"kind": "decision", "ref": from},
		"to":   map[string]string{"kind": "decision", "ref": to}}
}

// learnBody returns the body the sdf client posts to path, for a server
// whose request shape differs from the decision JSON.
func (s *server) learnBody(tok token, path string, args ...string) string {
	s.t.Helper()
	p := newProxy(s.t, s.base)
	client(s.t, tok).ok(append([]string{"--server", p.url}, args...)...)
	got, ok := find(p.take(), "POST", path)
	if !ok {
		s.t.Fatalf("sdf --server %v did not POST %s", args, path)
	}
	return got.body
}

func (s *server) postDecision(tok token, id string) reply {
	s.t.Helper()
	r := call(s.t, "POST", s.base+"/v1/decisions", tok.full, toJSON(decisionBody(id)))
	if r.code == 400 || r.code == 422 {
		body := s.learnBody(tok, "/v1/decisions", "decision", "add", "--id", id+"x", "--statement", "learn", "--status", "decision")
		r = call(s.t, "POST", s.base+"/v1/decisions", tok.full, strings.ReplaceAll(body, id+"x", id))
	}
	return r
}

func (s *server) postEdge(tok token, from, to string) reply {
	s.t.Helper()
	r := call(s.t, "POST", s.base+"/v1/decisions/edges", tok.full, toJSON(edgeBody(from, to)))
	if r.code == 400 || r.code == 422 {
		s.postDecision(tok, from+"x")
		body := s.learnBody(tok, "/v1/decisions/edges", "decision", "link", "--relation", "constrains", "--from", "decision:"+from+"x", "--to", "decision:"+to)
		r = call(s.t, "POST", s.base+"/v1/decisions/edges", tok.full, strings.ReplaceAll(body, from+"x", from))
	}
	return r
}

// uiGet reads a UI route with tok as a Bearer header or, when the UI
// takes only sessions, through a login.
func (s *server) uiGet(tok token, path string) reply {
	s.t.Helper()
	r := call(s.t, "GET", s.ui+path, tok.full, "")
	if r.code != 401 {
		return r
	}
	sess, err := authkit.Login(s.ui, tok.full)
	if err != nil {
		s.t.Fatal(err)
	}
	return withSession(s.t, sess, "GET", path, "")
}

func withSession(t *testing.T, sess *authkit.Session, method, path, body string) reply {
	t.Helper()
	req, _ := http.NewRequest(method, sess.Base+path, strings.NewReader(body))
	sess.Apply(req)
	if method == "POST" {
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Origin", sess.Base)
		req.Header.Set("Sec-Fetch-Site", "same-origin")
	}
	resp, err := plain.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return reply{resp.StatusCode, string(b), resp.Header}
}

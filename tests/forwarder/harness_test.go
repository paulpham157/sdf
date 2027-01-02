//go:build !windows

// Package forwarder checks `sdf serve --forward` and `sdf start --forward`
// through the built binaries.
package forwarder

import (
	"bytes"
	"compress/gzip"
	"compress/zlib"
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/base32"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"hash/crc32"
	"io"
	"io/fs"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	commonpb "go.opentelemetry.io/proto/otlp/common/v1"
	logspb "go.opentelemetry.io/proto/otlp/logs/v1"
	metricspb "go.opentelemetry.io/proto/otlp/metrics/v1"
	resourcepb "go.opentelemetry.io/proto/otlp/resource/v1"
	tracepb "go.opentelemetry.io/proto/otlp/trace/v1"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
	_ "modernc.org/sqlite"

	"github.com/paulpham157/sdf/internal/auth"
	"github.com/paulpham157/sdf/internal/otlp"
	"github.com/paulpham157/sdf/internal/record"
	"github.com/paulpham157/sdf/tests/authkit"
)

const (
	jsonType  = "application/json"
	protoType = "application/x-protobuf"
	binVar    = "FORWARDER_TEST_BIN"
	patience  = 20 * time.Second
)

var binDir string

var signals = []string{"traces", "metrics", "logs"}

func TestMain(m *testing.M) {
	if dir := os.Getenv(binVar); dir != "" {
		binDir = dir
		os.Exit(m.Run())
	}
	dir, err := os.MkdirTemp("", "forwarder-bin-")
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

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func randBytes(n int) []byte {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return b
}

func randHex(n int) string { return hex.EncodeToString(randBytes(n)) }

// word is a unique marker of letters only, so no secret rule matches it.
func word(prefix string) string {
	b := randBytes(12)
	for i := range b {
		b[i] = 'a' + b[i]%26
	}
	return prefix + string(b)
}

const base62Alphabet = "0123456789ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz"

func base62(n *big.Int, width int) string {
	out := []byte(strings.Repeat("0", width))
	v, m, b := new(big.Int).Set(n), new(big.Int), big.NewInt(62)
	for i := width - 1; i >= 0; i-- {
		v.DivMod(v, b, m)
		out[i] = base62Alphabet[m.Int64()]
	}
	return string(out)
}

// fakeToken is a well-formed per-user token no server issued.
func fakeToken(t *testing.T, kind string) string {
	t.Helper()
	id := base32.NewEncoding("abcdefghijklmnopqrstuvwxyz234567").WithPadding(base32.NoPadding).EncodeToString(randBytes(10))
	body := "sdf_" + kind + "_" + id + "_7" + base62(new(big.Int).SetBytes(randBytes(32)), 43)[1:]
	tok := body + base62(new(big.Int).SetUint64(uint64(crc32.ChecksumIEEE([]byte(body)))), 6)
	if !auth.WellFormed(tok) {
		t.Fatal("generated token is not well formed")
	}
	return tok
}

func secretOf(tok string) string { return strings.Split(tok, "_")[3][:43] }

func freePort(t *testing.T) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	must(t, err)
	defer ln.Close()
	return strconv.Itoa(ln.Addr().(*net.TCPAddr).Port)
}

func writeFile(t *testing.T, path, body string, mode os.FileMode) string {
	t.Helper()
	must(t, os.MkdirAll(filepath.Dir(path), 0o700))
	tmp := path + ".new"
	must(t, os.WriteFile(tmp, []byte(body), mode))
	must(t, os.Chmod(tmp, mode))
	must(t, os.Rename(tmp, path))
	return path
}

type host struct {
	t     *testing.T
	home  string
	work  string
	env   []string
	token string
	cred  string
}

func newHost(t *testing.T) *host {
	t.Helper()
	home, err := filepath.EvalSymlinks(t.TempDir())
	must(t, err)
	must(t, os.MkdirAll(filepath.Join(home, ".sdf", "data"), 0o700))
	return &host{t: t, home: home, work: t.TempDir()}
}

// newClient holds a credential and forwards to server.
func newClient(t *testing.T, server, tok string) *host {
	t.Helper()
	if tok == "" {
		tok = fakeToken(t, "a")
	}
	h := newHost(t)
	h.token = tok
	h.cred = writeFile(t, filepath.Join(t.TempDir(), "cred"), tok+"\n", 0o600)
	h.env = []string{"SDF_TOKEN_FILE=" + h.cred}
	h.target(server)
	return h
}

func (h *host) target(server string) {
	env := []string{"SDF_TOKEN_FILE=" + h.cred}
	if server != "" {
		env = append(env, "SDF_SERVER_URL="+server)
	}
	h.env = env
}

func (h *host) db() string    { return authkit.DefaultDB(h.home) }
func (h *host) spool() string { return filepath.Join(h.home, ".sdf", "spool") }

type result struct {
	code           int
	stdout, stderr string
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
		h.t.Fatalf("sdf %v did not exit: %s%s", args, out.String(), errb.String())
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

type proc struct {
	*host
	base, port string
	cmd        *exec.Cmd
	log        *buf
	done       chan struct{}
}

func (h *host) launch(bin, addr, port string, args ...string) *proc {
	h.t.Helper()
	p := &proc{host: h, base: "http://" + net.JoinHostPort(addr, port), port: port, log: &buf{}, done: make(chan struct{})}
	p.cmd = exec.Command(filepath.Join(binDir, bin), args...)
	p.cmd.Dir = h.work
	p.cmd.Env = authkit.Env(h.home, h.env...)
	p.cmd.Stdout, p.cmd.Stderr = p.log, p.log
	must(h.t, p.cmd.Start())
	go func() {
		_ = p.cmd.Wait()
		close(p.done)
	}()
	h.t.Cleanup(p.stop)
	waitTCP(h.t, p.base, p)
	return p
}

func (p *proc) exited() bool {
	select {
	case <-p.done:
		return true
	default:
		return false
	}
}

func (p *proc) stop() {
	if p.exited() {
		return
	}
	_ = p.cmd.Process.Signal(syscall.SIGTERM)
	select {
	case <-p.done:
	case <-time.After(10 * time.Second):
		p.kill()
	}
}

func (p *proc) kill() {
	_ = p.cmd.Process.Kill()
	<-p.done
}

func listening(base string) bool {
	c, err := net.DialTimeout("tcp", strings.TrimPrefix(base, "http://"), time.Second)
	if err != nil {
		return false
	}
	c.Close()
	return true
}

func waitTCP(t *testing.T, base string, p *proc) {
	t.Helper()
	deadline := time.Now().Add(patience)
	for time.Now().Before(deadline) {
		if p != nil && p.exited() {
			t.Fatalf("%s exited before listening: %s", strings.Join(p.cmd.Args[1:], " "), p.log)
		}
		if listening(base) {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("%s did not listen", base)
}

func (h *host) forward(extra ...string) *proc {
	h.t.Helper()
	port := freePort(h.t)
	return h.launch("sdf", "127.0.0.1", port, append([]string{"serve", "--forward", "--port", port}, extra...)...)
}

func (h *host) daemon(args ...string) {
	h.t.Helper()
	h.t.Cleanup(func() { h.run("stop") })
	h.ok(append([]string{"start"}, args...)...)
}

func eventually(t *testing.T, limit time.Duration, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(limit)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out after %s waiting for %s", limit, what)
		}
		time.Sleep(25 * time.Millisecond)
	}
}

// team is a real sdf-server with one admin token for user.
type team struct {
	*proc
	admin string
}

func (h *host) mint(kind, user string) string {
	h.t.Helper()
	r := h.run("token", "create", "--kind", kind, "--user", user)
	if r.code != 0 {
		h.t.Fatalf("sdf token create exited %d: %s", r.code, r.stderr)
	}
	tok, err := authkit.FindToken(r.stdout)
	must(h.t, err)
	return tok
}

func newTeam(t *testing.T) *team {
	t.Helper()
	h := newHost(t)
	admin := h.mint("a", "admin")
	port := freePort(t)
	return &team{h.launch("sdf-server", "127.0.0.1", port, "--port", port, "--grpc-port", freePort(t), "--no-ui"), admin}
}

func openDB(t *testing.T, path string) *sql.DB {
	t.Helper()
	db, err := sql.Open("sqlite", path+"?_pragma=busy_timeout(5000)")
	must(t, err)
	t.Cleanup(func() { db.Close() })
	return db
}

func count(t *testing.T, db *sql.DB, q string, args ...any) int {
	t.Helper()
	var n int
	if err := db.QueryRow(q, args...).Scan(&n); err != nil {
		t.Fatalf("%s: %v", q, err)
	}
	return n
}

var client = &http.Client{Timeout: 60 * time.Second, Transport: &http.Transport{DisableKeepAlives: true},
	CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}

type reply struct {
	code   int
	body   string
	header http.Header
}

func send(t *testing.T, target, ctype string, body []byte, hdr ...string) reply {
	t.Helper()
	req, err := http.NewRequest("POST", target, bytes.NewReader(body))
	must(t, err)
	req.Header.Set("Content-Type", ctype)
	for i := 0; i+1 < len(hdr); i += 2 {
		if hdr[i] == "Host" {
			req.Host = hdr[i+1]
			continue
		}
		req.Header.Set(hdr[i], hdr[i+1])
	}
	resp, err := client.Do(req)
	must(t, err)
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return reply{resp.StatusCode, string(b), resp.Header}
}

func post(t *testing.T, base, signal string, m proto.Message, hdr ...string) reply {
	t.Helper()
	r := send(t, base+"/v1/"+signal, protoType, marshal(t, m), hdr...)
	if r.code != 200 {
		t.Fatalf("POST /v1/%s = %d, want 200: %.300s", signal, r.code, r.body)
	}
	return r
}

func marshal(t *testing.T, m proto.Message) []byte {
	b, err := proto.Marshal(m)
	must(t, err)
	return b
}

func marshalJSON(t *testing.T, m proto.Message) []byte {
	b, err := protojson.Marshal(m)
	must(t, err)
	return b
}

func gzipped(b []byte) []byte {
	var out bytes.Buffer
	w := gzip.NewWriter(&out)
	w.Write(b)
	w.Close()
	return out.Bytes()
}

func gunzip(b []byte) ([]byte, bool) {
	r, err := gzip.NewReader(bytes.NewReader(b))
	if err != nil {
		return nil, false
	}
	out, err := io.ReadAll(r)
	return out, err == nil
}

type got struct {
	method, path, ctype, encoding string
	header                        http.Header
	raw, body                     []byte
	at                            time.Time
	code                          int
}

func (g got) signal() string { return strings.TrimPrefix(g.path, "/v1/") }

func (g got) has(s string) bool { return bytes.Contains(g.body, []byte(s)) }

// answer decides one stub response. code 0 drops the connection.
type answer struct {
	code   int
	header map[string]string
	stall  bool
}

type stub struct {
	url      string
	mu       sync.Mutex
	reqs     []got
	decide   func(n int, g got) answer
	upstream http.Handler
	inflight int
	peak     int
	release  chan struct{}
	delay    time.Duration
}

func newStub(t *testing.T) *stub {
	t.Helper()
	s := &stub{release: make(chan struct{})}
	srv := httptest.NewServer(s)
	s.url = srv.URL
	t.Cleanup(func() { close(s.release); srv.Close() })
	return s
}

func newProxy(t *testing.T, upstream string) *stub {
	s := newStub(t)
	u, err := url.Parse(upstream)
	must(t, err)
	rp := httputil.NewSingleHostReverseProxy(u)
	rp.Transport = &http.Transport{}
	s.upstream = rp
	return s
}

func (s *stub) always(code int) {
	s.on(func(int, got) answer { return answer{code: code} })
}

func (s *stub) on(f func(n int, g got) answer) {
	s.mu.Lock()
	s.decide = f
	s.mu.Unlock()
}

func (s *stub) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	raw, _ := io.ReadAll(r.Body)
	g := got{method: r.Method, path: r.URL.Path, ctype: r.Header.Get("Content-Type"), encoding: r.Header.Get("Content-Encoding"),
		header: r.Header.Clone(), raw: raw, body: raw, at: time.Now()}
	if g.encoding == "gzip" {
		if b, ok := gunzip(raw); ok {
			g.body = b
		}
	}
	s.mu.Lock()
	a := answer{code: 200}
	if s.decide != nil {
		a = s.decide(len(s.reqs), g)
	}
	g.code = a.code
	s.reqs = append(s.reqs, g)
	s.inflight++
	s.peak = max(s.peak, s.inflight)
	delay := s.delay
	s.mu.Unlock()
	time.Sleep(delay)
	s.mu.Lock()
	s.inflight--
	s.mu.Unlock()
	if a.stall {
		select {
		case <-s.release:
		case <-r.Context().Done():
		}
		return
	}
	if a.code == 0 {
		if c, _, err := w.(http.Hijacker).Hijack(); err == nil {
			c.Close()
		}
		return
	}
	for k, v := range a.header {
		w.Header().Set(k, v)
	}
	if a.code == 200 && s.upstream != nil {
		r.Body = io.NopCloser(bytes.NewReader(raw))
		r.Host = r.URL.Host
		s.upstream.ServeHTTP(w, r)
		return
	}
	if strings.HasPrefix(g.ctype, jsonType) {
		w.Header().Set("Content-Type", jsonType)
		w.WriteHeader(a.code)
		io.WriteString(w, "{}")
		return
	}
	w.Header().Set("Content-Type", protoType)
	w.WriteHeader(a.code)
}

func (s *stub) all() []got {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]got(nil), s.reqs...)
}

// posts are the OTLP deliveries the stub saw.
func (s *stub) posts() []got {
	var out []got
	for _, g := range s.all() {
		if g.method == "POST" && strings.HasPrefix(g.path, "/v1/") {
			out = append(out, g)
		}
	}
	return out
}

func (s *stub) delivered() []got {
	var out []got
	for _, g := range s.posts() {
		if g.code == 200 {
			out = append(out, g)
		}
	}
	return out
}

func (s *stub) wait(t *testing.T, n int) []got {
	t.Helper()
	eventually(t, patience, fmt.Sprintf("%d delivered batches", n), func() bool { return len(s.delivered()) >= n })
	return s.delivered()
}

func (s *stub) waitFor(t *testing.T, marker string) got {
	t.Helper()
	var hit got
	eventually(t, patience, "delivery of "+marker, func() bool {
		for _, g := range s.delivered() {
			if g.has(marker) {
				hit = g
				return true
			}
		}
		return false
	})
	return hit
}

func (s *stub) seen(marker string) bool {
	for _, g := range s.all() {
		if g.has(marker) {
			return true
		}
	}
	return false
}

func (s *stub) everything() string {
	var b strings.Builder
	for _, g := range s.all() {
		b.Write(g.body)
		b.WriteByte('\n')
	}
	return b.String()
}

// quiet gives a forwarder that wrongly sends something time to do it.
func quiet() { time.Sleep(700 * time.Millisecond) }

func newMsg(signal string) proto.Message {
	switch signal {
	case "traces":
		return &tracepb.TracesData{}
	case "metrics":
		return &metricspb.MetricsData{}
	}
	return &logspb.LogsData{}
}

func decode(t *testing.T, g got) proto.Message {
	t.Helper()
	m := newMsg(g.signal())
	var err error
	if strings.HasPrefix(g.ctype, jsonType) {
		err = protojson.UnmarshalOptions{DiscardUnknown: true}.Unmarshal(g.body, m)
	} else {
		err = proto.Unmarshal(g.body, m)
	}
	if err != nil {
		t.Fatalf("forwarded %s body (%s) does not decode: %v", g.path, g.ctype, err)
	}
	return m
}

func records(t *testing.T, g got) []record.Record {
	t.Helper()
	recs, err := otlp.DecodeLimited(g.signal(), g.body, g.ctype, 64<<20)
	if err != nil {
		t.Fatalf("forwarded %s body (%s) does not decode: %v", g.path, g.ctype, err)
	}
	return recs
}

func sv(s string) *commonpb.AnyValue {
	return &commonpb.AnyValue{Value: &commonpb.AnyValue_StringValue{StringValue: s}}
}

func kv(k, v string) *commonpb.KeyValue { return &commonpb.KeyValue{Key: k, Value: sv(v)} }

func kvi(k string, v int64) *commonpb.KeyValue {
	return &commonpb.KeyValue{Key: k, Value: &commonpb.AnyValue{Value: &commonpb.AnyValue_IntValue{IntValue: v}}}
}

type attrs = []*commonpb.KeyValue

func resource(extra ...*commonpb.KeyValue) *resourcepb.Resource {
	return &resourcepb.Resource{Attributes: append(attrs{kv("service.name", "claude-code")}, extra...)}
}

func now() uint64 { return uint64(time.Now().UnixNano()) }

func logRec(event string, a ...*commonpb.KeyValue) *logspb.LogRecord {
	return &logspb.LogRecord{TimeUnixNano: now(), Body: sv(event), Attributes: append(attrs{kv("event.name", event)}, a...)}
}

func logsOf(res *resourcepb.Resource, scope *commonpb.InstrumentationScope, recs ...*logspb.LogRecord) *logspb.LogsData {
	return &logspb.LogsData{ResourceLogs: []*logspb.ResourceLogs{{Resource: res, ScopeLogs: []*logspb.ScopeLogs{{Scope: scope, LogRecords: recs}}}}}
}

func span(name string, a ...*commonpb.KeyValue) *tracepb.Span {
	n := now()
	return &tracepb.Span{TraceId: randBytes(16), SpanId: randBytes(8), Name: name, StartTimeUnixNano: n, EndTimeUnixNano: n + 1e6, Attributes: a}
}

func tracesOf(res *resourcepb.Resource, scope *commonpb.InstrumentationScope, spans ...*tracepb.Span) *tracepb.TracesData {
	return &tracepb.TracesData{ResourceSpans: []*tracepb.ResourceSpans{{Resource: res, ScopeSpans: []*tracepb.ScopeSpans{{Scope: scope, Spans: spans}}}}}
}

func point(a ...*commonpb.KeyValue) *metricspb.NumberDataPoint {
	return &metricspb.NumberDataPoint{TimeUnixNano: now(), Attributes: a, Value: &metricspb.NumberDataPoint_AsInt{AsInt: 42}}
}

func metricsOf(res *resourcepb.Resource, scope *commonpb.InstrumentationScope, pts ...*metricspb.NumberDataPoint) *metricspb.MetricsData {
	m := &metricspb.Metric{Name: "claude_code.token.usage", Unit: "tokens", Data: &metricspb.Metric_Sum{Sum: &metricspb.Sum{
		AggregationTemporality: metricspb.AggregationTemporality_AGGREGATION_TEMPORALITY_DELTA, IsMonotonic: true, DataPoints: pts}}}
	return &metricspb.MetricsData{ResourceMetrics: []*metricspb.ResourceMetrics{{Resource: res, ScopeMetrics: []*metricspb.ScopeMetrics{{Scope: scope, Metrics: []*metricspb.Metric{m}}}}}}
}

// batch is one record of signal whose session id is marker.
func batch(signal, marker string) proto.Message {
	a := kv("session.id", marker)
	switch signal {
	case "traces":
		return tracesOf(resource(), nil, span("claude_code.interaction", a))
	case "metrics":
		return metricsOf(resource(), nil, point(a, kv("type", "input")))
	}
	return logsOf(resource(), nil, logRec("claude_code.user_prompt", a))
}

func resources(m proto.Message) []attrs {
	var out []attrs
	switch m := m.(type) {
	case *tracepb.TracesData:
		for _, r := range m.ResourceSpans {
			out = append(out, r.GetResource().GetAttributes())
		}
	case *metricspb.MetricsData:
		for _, r := range m.ResourceMetrics {
			out = append(out, r.GetResource().GetAttributes())
		}
	case *logspb.LogsData:
		for _, r := range m.ResourceLogs {
			out = append(out, r.GetResource().GetAttributes())
		}
	}
	return out
}

func find(a attrs, key string) []*commonpb.AnyValue {
	var out []*commonpb.AnyValue
	for _, x := range a {
		if x.GetKey() == key {
			out = append(out, x.GetValue())
		}
	}
	return out
}

// files lists every regular file under root.
func files(root string) []string {
	var out []string
	_ = filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err == nil && d.Type().IsRegular() {
			out = append(out, p)
		}
		return nil
	})
	return out
}

var b64Run = regexp.MustCompile(`[A-Za-z0-9+/_-]{24,}={0,2}`)

// expand returns b with whatever it wraps as gzip, zlib, or base64.
func expand(b []byte, depth int) []byte {
	out := bytes.Clone(b)
	if depth > 3 {
		return out
	}
	add := func(x []byte) { out = append(append(out, '\n'), expand(x, depth+1)...) }
	for off, tries := 0, 0; tries < 8; tries++ {
		i := bytes.Index(b[off:], []byte{0x1f, 0x8b, 0x08})
		if i < 0 {
			break
		}
		if x, ok := gunzip(b[off+i:]); ok {
			add(x)
			break
		}
		off += i + 1
	}
	if len(b) > 2 && b[0] == 0x78 {
		if r, err := zlib.NewReader(bytes.NewReader(b)); err == nil {
			if x, err := io.ReadAll(r); err == nil {
				add(x)
			}
		}
	}
	if len(b) < 1<<20 {
		for _, run := range b64Run.FindAll(b, 200) {
			s := strings.TrimRight(string(run), "=")
			for _, enc := range []*base64.Encoding{base64.RawStdEncoding, base64.RawURLEncoding} {
				if x, err := enc.DecodeString(s); err == nil {
					add(x)
					break
				}
			}
		}
	}
	return out
}

func (h *host) spooled() string {
	var b bytes.Buffer
	for _, f := range files(h.spool()) {
		if info, err := os.Stat(f); err != nil || info.Size() > 128<<20 {
			continue
		}
		data, err := os.ReadFile(f)
		if err == nil {
			b.Write(expand(data, 0))
			b.WriteByte('\n')
		}
	}
	return b.String()
}

func (h *host) spoolHolds(t *testing.T, marker string) string {
	t.Helper()
	s := h.spooled()
	if !strings.Contains(s, marker) {
		t.Fatalf("~/.sdf/spool does not hold the batch %q (files: %v)", marker, files(h.spool()))
	}
	return s
}

func (h *host) spoolFile(t *testing.T, marker string) string {
	t.Helper()
	for _, f := range files(h.spool()) {
		if data, err := os.ReadFile(f); err == nil && bytes.Contains(expand(data, 0), []byte(marker)) {
			return f
		}
	}
	t.Fatalf("no spool file holds %q", marker)
	return ""
}

// paused is a stub that refuses the credential, so batches stay queued.
func paused(t *testing.T) *stub {
	s := newStub(t)
	s.always(401)
	return s
}

func toJSON(v any) string {
	b, _ := json.Marshal(v)
	return string(b)
}

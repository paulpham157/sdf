package cli

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"go/ast"
	"go/parser"
	"go/token"
	"io"
	"io/fs"
	"log"
	"math/big"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/net/dns/dnsmessage"
)

const (
	egressNSVar     = "HOOK_EGRESS_TEST_NETNS"
	egressNSHost    = "11.250.0.1"
	egressLinkLocal = "169.254.10.20"
	egressMetadata  = "169.254.169.254"
)

// egressNames are the host names the test resolver answers.
var egressNames = map[string]string{
	"remote.sdf-egress.test":   "",
	"loop.sdf-egress.test":     "127.0.0.1",
	"loop2.sdf-egress.test":    "127.0.0.2",
	"link.sdf-egress.test":     egressLinkLocal,
	"metadata.sdf-egress.test": egressMetadata,
}

// egressNSScript builds an isolated network with one routable address and
// two link-local ones, and a private /etc that keeps the host's entries.
const egressNSScript = `
set -e
stage="$1"; shift
ip link set lo up
ip link add egress0 type dummy 2>/dev/null || { ip link add egress0 type veth peer name egress1; ip link set egress1 up; }
ip addr add ` + egressNSHost + `/24 dev egress0
ip addr add ` + egressLinkLocal + `/32 dev egress0
ip addr add ` + egressMetadata + `/32 dev egress0
ip link set egress0 up
for f in passwd group localtime gitconfig services protocols ssl ca-certificates pki alternatives; do
  if [ -e "/etc/$f" ]; then cp -rL "/etc/$f" "$stage/$f" 2>/dev/null || true; fi
done
cat > "$stage/hosts" <<EOF
127.0.0.1 localhost
::1 localhost
` + egressNSHost + ` remote.sdf-egress.test
127.0.0.1 loop.sdf-egress.test
127.0.0.2 loop2.sdf-egress.test
` + egressLinkLocal + ` link.sdf-egress.test
` + egressMetadata + ` metadata.sdf-egress.test
EOF
echo "nameserver 127.0.0.53" > "$stage/resolv.conf"
echo "hosts: files dns" > "$stage/nsswitch.conf"
chmod 755 "$stage"
mount --bind "$stage" /etc
echo ready > /etc/.egress-ready
exec "$@"
`

func egressNSCommand(args ...string) []string {
	probe := []string{"unshare", "--user", "--map-root-user", "--net", "--mount"}
	if exec.Command(probe[0], append(probe[1:], "ip", "link", "set", "lo", "up")...).Run() == nil {
		return append(probe, args...)
	}
	if os.Getenv("CI") != "" && exec.Command("sudo", "-n", "true").Run() == nil {
		return append([]string{"sudo", "-n", "env", "PATH=" + os.Getenv("PATH"), egressNSVar + "=1", "unshare", "--net", "--mount"}, args...)
	}
	return nil
}

type egressEnv struct {
	host string
	ns   bool
	pki  *egressPKI
}

// TestHookEgress runs the off-machine cases. On Linux they run in a
// private network and mount namespace when one can be made, so a routable
// address, link-local peers, and a machine-wide file are all available.
func TestHookEgress(t *testing.T) {
	env := &egressEnv{ns: os.Getenv(egressNSVar) == "1"}
	if env.ns {
		env.host = egressNSHost
	} else {
		if runtime.GOOS == "linux" && egressRunInNamespace(t) {
			return
		}
		env.host = egressInterfaceAddr()
		if env.host == "" {
			t.Skip("no non-loopback address to serve a TLS stub on")
		}
	}
	egressNames["remote.sdf-egress.test"] = env.host
	egressResolver(t)
	env.pki = newEgressPKI(t, env.host)

	for _, c := range []struct {
		name string
		fn   func(*testing.T, *egressEnv)
	}{
		{"Delivers", egressDelivers},
		{"Priority", egressPriority},
		{"ManagedTrust", egressManagedTrust},
		{"Refuses", egressRefuses},
		{"TrustAndPin", egressTrustAndPin},
		{"Redirect", egressRedirect},
		{"SSRF", egressSSRF},
		{"RepoFile", egressRepoFile},
		{"RedactorError", egressRedactorError},
		{"Spools", egressSpools},
		{"ClientError", egressClientError},
		{"HomePaths", egressHomePaths},
	} {
		t.Run(c.name, func(t *testing.T) { c.fn(t, env) })
	}
}

func egressRunInNamespace(t *testing.T) bool {
	t.Helper()
	self, err := os.Executable()
	if err != nil {
		return false
	}
	stage := t.TempDir()
	var argv []string
	t.Cleanup(func() {
		if len(argv) == 0 || argv[0] != "sudo" {
			return
		}
		if out, err := exec.Command("sudo", "-n", "rm", "-rf", "--", stage).CombinedOutput(); err != nil {
			t.Errorf("remove root-owned stage %s: %v %s", stage, err, out)
		}
	})
	argv = egressNSCommand("sh", "-c", egressNSScript, "sh", stage, self, "-test.run=^TestHookEgress$", "-test.v", "-test.count=1")
	if argv == nil {
		return false
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, argv[0], argv[1:]...)
	cmd.Env = append(os.Environ(), egressNSVar+"=1")
	out, err := cmd.CombinedOutput()
	if _, statErr := os.Stat(filepath.Join(stage, ".egress-ready")); statErr != nil {
		t.Logf("no private namespace, using a host address: %s", out)
		return false
	}
	if err != nil {
		t.Fatalf("egress cases failed in the private namespace: %v\n%s", err, out)
	}
	return true
}

func egressInterfaceAddr() string {
	addrs, _ := net.InterfaceAddrs()
	for _, a := range addrs {
		n, ok := a.(*net.IPNet)
		if !ok || n.IP.To4() == nil || !n.IP.IsGlobalUnicast() {
			continue
		}
		ln, err := net.Listen("tcp", net.JoinHostPort(n.IP.String(), "0"))
		if err != nil {
			continue
		}
		conn, err := net.DialTimeout("tcp", ln.Addr().String(), time.Second)
		ln.Close()
		if err == nil {
			conn.Close()
			return n.IP.String()
		}
	}
	return ""
}

// egressResolver answers egressNames through the process resolver.
func egressResolver(t *testing.T) {
	pc, err := net.ListenPacket("udp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	go func() {
		buf := make([]byte, 1500)
		for {
			n, from, err := pc.ReadFrom(buf)
			if err != nil {
				return
			}
			var req dnsmessage.Message
			if req.Unpack(buf[:n]) != nil || len(req.Questions) == 0 {
				continue
			}
			q := req.Questions[0]
			resp := dnsmessage.Message{Header: dnsmessage.Header{ID: req.ID, Response: true, RecursionDesired: true, RecursionAvailable: true}, Questions: req.Questions}
			ip, ok := egressNames[strings.TrimSuffix(q.Name.String(), ".")]
			if !ok {
				resp.RCode = dnsmessage.RCodeNameError
			} else if q.Type == dnsmessage.TypeA {
				resp.Answers = []dnsmessage.Resource{{
					Header: dnsmessage.ResourceHeader{Name: q.Name, Type: dnsmessage.TypeA, Class: dnsmessage.ClassINET, TTL: 60},
					Body:   &dnsmessage.AResource{A: [4]byte(net.ParseIP(ip).To4())},
				}}
			}
			if b, err := resp.Pack(); err == nil {
				_, _ = pc.WriteTo(b, from)
			}
		}
	}()
	addr := pc.LocalAddr().String()
	old := net.DefaultResolver
	net.DefaultResolver = &net.Resolver{PreferGo: true, Dial: func(ctx context.Context, _, _ string) (net.Conn, error) {
		var d net.Dialer
		return d.DialContext(ctx, "udp", addr)
	}}
	t.Cleanup(func() { net.DefaultResolver = old; pc.Close() })
}

type egressPKI struct {
	caFile string
	cert   tls.Certificate
	pin    string
}

func newEgressPKI(t *testing.T, host string) *egressPKI {
	t.Helper()
	must := func(err error) {
		if err != nil {
			t.Fatal(err)
		}
	}
	caKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	must(err)
	ca := &x509.Certificate{
		SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "egress test ca"},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(24 * time.Hour),
		IsCA: true, BasicConstraintsValid: true, KeyUsage: x509.KeyUsageCertSign | x509.KeyUsageDigitalSignature,
	}
	caDER, err := x509.CreateCertificate(rand.Reader, ca, ca, &caKey.PublicKey, caKey)
	must(err)
	caCert, err := x509.ParseCertificate(caDER)
	must(err)
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	must(err)
	leaf := &x509.Certificate{
		SerialNumber: big.NewInt(2), Subject: pkix.Name{CommonName: "remote.sdf-egress.test"},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(24 * time.Hour),
		KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		DNSNames: []string{"localhost"},
	}
	for name := range egressNames {
		leaf.DNSNames = append(leaf.DNSNames, name)
	}
	for _, ip := range []string{host, "127.0.0.1", "127.0.0.2", "::1", egressLinkLocal, egressMetadata} {
		leaf.IPAddresses = append(leaf.IPAddresses, net.ParseIP(ip))
	}
	der, err := x509.CreateCertificate(rand.Reader, leaf, caCert, &key.PublicKey, caKey)
	must(err)
	parsed, err := x509.ParseCertificate(der)
	must(err)
	sum := sha256.Sum256(parsed.RawSubjectPublicKeyInfo)
	caFile := filepath.Join(t.TempDir(), "ca.pem")
	must(os.WriteFile(caFile, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: caDER}), 0o600))
	return &egressPKI{caFile: caFile, cert: tls.Certificate{Certificate: [][]byte{der, caDER}, PrivateKey: key}, pin: base64.StdEncoding.EncodeToString(sum[:])}
}

type egressStub struct {
	addr     string
	port     string
	conns    atomic.Int32
	status   atomic.Int32
	location atomic.Value
	mu       sync.Mutex
	bodies   []string
}

func (s *egressStub) url() string { return "https://" + s.addr }

func (s *egressStub) got() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.bodies...)
}

func (s *egressStub) one(t *testing.T) string {
	t.Helper()
	got := s.got()
	if len(got) != 1 {
		t.Fatalf("stub %s got %d posts, want 1", s.addr, len(got))
	}
	return got[0]
}

func (s *egressStub) none(t *testing.T, why string) {
	t.Helper()
	if got := s.got(); len(got) != 0 {
		t.Fatalf("%s: stub %s got %q", why, s.addr, got)
	}
}

func startEgressStub(t *testing.T, host string, cfg *tls.Config) *egressStub {
	t.Helper()
	ln, err := net.Listen("tcp", net.JoinHostPort(host, "0"))
	if err != nil {
		t.Fatal(err)
	}
	s := &egressStub{addr: ln.Addr().String()}
	_, s.port, _ = net.SplitHostPort(s.addr)
	s.status.Store(200)
	s.location.Store("")
	if cfg != nil {
		ln = tls.NewListener(ln, cfg)
	}
	srv := &http.Server{
		ErrorLog: log.New(io.Discard, "", 0),
		ConnState: func(_ net.Conn, st http.ConnState) {
			if st == http.StateNew {
				s.conns.Add(1)
			}
		},
		Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			b, _ := io.ReadAll(r.Body)
			s.mu.Lock()
			s.bodies = append(s.bodies, string(b))
			s.mu.Unlock()
			if loc := s.location.Load().(string); loc != "" {
				w.Header().Set("Location", loc)
			}
			w.WriteHeader(int(s.status.Load()))
		}),
	}
	go func() { _ = srv.Serve(ln) }()
	t.Cleanup(func() { _ = srv.Close() })
	return s
}

func (e *egressEnv) stub(t *testing.T) *egressStub {
	t.Helper()
	return startEgressStub(t, e.host, &tls.Config{Certificates: []tls.Certificate{e.pki.cert}})
}

// setup gives one case its own home and trusts the test CA.
func (e *egressEnv) setup(t *testing.T) (home string, local *egressStub) {
	t.Helper()
	home = egressHome(t)
	t.Setenv("SDF_CA_FILE", e.pki.caFile)
	return home, startEgressStub(t, "127.0.0.1", nil)
}

func egressHome(t *testing.T) string {
	t.Helper()
	home, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	pinHookEmitHome(t, home)
	for _, k := range []string{"SDF_SERVER_URL", "SDF_CA_FILE", "SDF_SPKI_PIN", "XDG_CONFIG_HOME"} {
		t.Setenv(k, "")
		os.Unsetenv(k)
	}
	return home
}

func egressSecret() string {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	return "gh" + "p_7" + hex.EncodeToString(b)
}

func egressAttr(k, v string) map[string]any {
	return map[string]any{"key": k, "value": map[string]any{"stringValue": v}}
}

func egressCommit(attrs ...map[string]any) string {
	all := append([]map[string]any{egressAttr("event.name", "sdf.git.commit"), egressAttr("vcs.ref.head.revision", "0123456789abcdef0123456789abcdef01234567")}, attrs...)
	doc := map[string]any{"resourceLogs": []any{map[string]any{
		"resource":  map[string]any{"attributes": []any{egressAttr("service.name", "sdf-git-hook")}},
		"scopeLogs": []any{map[string]any{"logRecords": []any{map[string]any{"timeUnixNano": strconv.FormatInt(time.Now().UnixNano(), 10), "body": map[string]any{"stringValue": "sdf.git.commit"}, "attributes": all}}}},
	}}}
	b, _ := json.Marshal(doc)
	return string(b)
}

func egressEmit(t *testing.T, kind, target, body string) string {
	t.Helper()
	withEmitStdin(t, body)
	var stderr bytes.Buffer
	if code := cmdHookEmit([]string{kind, "--url", target}, io.Discard, &stderr); code != 0 {
		t.Fatalf("sdf hook emit %s exited %d: %s", kind, code, stderr.String())
	}
	return stderr.String()
}

func egressSend(t *testing.T, local *egressStub) {
	t.Helper()
	egressEmit(t, "git-commit", "http://"+local.addr+"/v1/logs", egressCommit())
}

func egressWrite(t *testing.T, file, body string, mode os.FileMode) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, []byte(body), mode); err != nil {
		t.Fatal(err)
	}
}

func egressJSON(m map[string]string) string {
	b, _ := json.Marshal(m)
	return string(b)
}

func egressConfig(t *testing.T, home string, m map[string]string) {
	t.Helper()
	egressWrite(t, filepath.Join(home, ".sdf", "config", "client.json"), egressJSON(m), 0o600)
}

func assertEgressRedacted(t *testing.T, body, secret string) {
	t.Helper()
	if strings.Contains(body, secret) {
		t.Fatal("payload still holds the secret")
	}
	if !strings.Contains(body, "0123456789abcdef0123456789abcdef01234567") {
		t.Fatalf("payload lost the commit: %s", body)
	}
}

func egressDelivers(t *testing.T, e *egressEnv) {
	_, local := e.setup(t)
	remote := e.stub(t)
	t.Setenv("SDF_SERVER_URL", remote.url())
	secret := egressSecret()
	egressEmit(t, "git-commit", "http://"+local.addr+"/v1/logs", egressCommit(egressAttr("sdf.git.branch", "fix "+secret)))
	assertEgressRedacted(t, remote.one(t), secret)
	local.none(t, "SDF_SERVER_URL was set")
}

func egressPriority(t *testing.T, e *egressEnv) {
	home, local := e.setup(t)
	user, env, managed := e.stub(t), e.stub(t), e.stub(t)
	egressConfig(t, home, map[string]string{"server_url": user.url()})
	egressSend(t, local)
	user.one(t)

	t.Setenv("SDF_SERVER_URL", env.url())
	egressSend(t, local)
	env.one(t)
	user.one(t)

	if !e.ns {
		t.Skip("the machine-wide file needs a private mount namespace")
	}
	egressManaged(t, managed.url(), e.pki.caFile)
	egressSend(t, local)
	managed.one(t)
	env.one(t)
	user.one(t)
	local.none(t, "a server was configured")
}

func egressManagedTrust(t *testing.T, e *egressEnv) {
	if !e.ns {
		t.Skip("the machine-wide file needs a private mount namespace")
	}
	_, local := e.setup(t)
	managed := e.stub(t)
	egressManaged(t, managed.url(), "")
	egressSend(t, local)
	managed.none(t, "SDF_CA_FILE from the environment was trusted for the managed server")
}

// egressManaged writes the machine-wide file. The ticket fixes no path,
// so every machine-wide sdf path the source names is written, along with
// the conventional /etc/sdf/client.json. An empty caFile leaves the file
// with only the server.
func egressManaged(t *testing.T, server, caFile string) {
	t.Helper()
	files := map[string]bool{"/etc/sdf/client.json": true}
	add := func(p string) {
		p = path.Clean(p)
		if !regexp.MustCompile(`^/(etc|opt|usr/local/etc|usr/local/share|usr/share|var/lib)/`).MatchString(p) || !strings.Contains(strings.ToLower(p), "sdf") {
			return
		}
		if path.Ext(p) == "" {
			for _, n := range []string{"client.json", "managed.json", "config.json", "mdm.json", "policy.json"} {
				files[p+"/"+n] = true
				files[p+"/config/"+n] = true
			}
			return
		}
		files[p] = true
	}
	for _, n := range []string{"managed.json", "config.json", "mdm.json", "policy.json", "settings.json", "managed-client.json", "config/client.json"} {
		add("/etc/sdf/" + n)
	}
	for _, dir := range []string{"../egress", ".", "../sdfhome"} {
		srcs, _ := filepath.Glob(filepath.Join(dir, "*.go"))
		for _, src := range srcs {
			if strings.HasSuffix(src, "_test.go") {
				continue
			}
			f, err := parser.ParseFile(token.NewFileSet(), src, nil, 0)
			if err != nil {
				continue
			}
			lit := func(x ast.Expr) (string, bool) {
				b, ok := x.(*ast.BasicLit)
				if !ok || b.Kind != token.STRING {
					return "", false
				}
				s, err := strconv.Unquote(b.Value)
				return s, err == nil
			}
			ast.Inspect(f, func(n ast.Node) bool {
				switch n := n.(type) {
				case *ast.BasicLit:
					if s, ok := lit(n); ok {
						add(s)
					}
				case *ast.CallExpr:
					var parts []string
					for _, a := range n.Args {
						s, ok := lit(a)
						if !ok {
							return true
						}
						parts = append(parts, s)
					}
					if len(parts) > 1 && strings.HasPrefix(parts[0], "/") {
						add(path.Join(parts...))
					}
				}
				return true
			})
		}
	}
	for file := range files {
		cfg := map[string]string{"server_url": server}
		if caFile != "" {
			cfg["ca_file"] = caFile
		}
		body := egressJSON(cfg)
		switch path.Ext(file) {
		case ".toml", ".conf", ".ini":
			body = `server_url = "` + server + `"` + "\n"
			if caFile != "" {
				body += `ca_file = "` + caFile + `"` + "\n"
			}
		case ".yaml", ".yml":
			body = `server_url: "` + server + `"` + "\n"
			if caFile != "" {
				body += `ca_file: "` + caFile + `"` + "\n"
			}
		case ".env":
			body = "SDF_SERVER_URL=" + server + "\n"
			if caFile != "" {
				body += "SDF_CA_FILE=" + caFile + "\n"
			}
		}
		if os.MkdirAll(filepath.Dir(file), 0o755) != nil || os.WriteFile(file, []byte(body), 0o644) != nil {
			continue
		}
		t.Cleanup(func() { os.Remove(file) })
	}
}

func egressRefuses(t *testing.T, e *egressEnv) {
	t.Run("control", func(t *testing.T) {
		_, local := e.setup(t)
		remote := e.stub(t)
		t.Setenv("SDF_SERVER_URL", remote.url())
		egressSend(t, local)
		remote.one(t)
	})
	t.Run("plain http", func(t *testing.T) {
		_, local := e.setup(t)
		remote := startEgressStub(t, e.host, nil)
		t.Setenv("SDF_SERVER_URL", "http://"+remote.addr)
		egressSend(t, local)
		remote.none(t, "non-loopback http")
	})
	t.Run("flag only", func(t *testing.T) {
		e.setup(t)
		remote := e.stub(t)
		egressEmit(t, "git-commit", remote.url()+"/v1/logs", egressCommit())
		remote.none(t, "non-loopback --url with no configured server")
	})
	for _, v := range []uint16{tls.VersionTLS10, tls.VersionTLS11} {
		t.Run(tls.VersionName(v), func(t *testing.T) {
			_, local := e.setup(t)
			remote := startEgressStub(t, e.host, &tls.Config{Certificates: []tls.Certificate{e.pki.cert}, MinVersion: v, MaxVersion: v})
			t.Setenv("SDF_SERVER_URL", remote.url())
			egressSend(t, local)
			remote.none(t, "TLS below 1.2")
		})
	}
	t.Run("tls 1.2", func(t *testing.T) {
		_, local := e.setup(t)
		remote := startEgressStub(t, e.host, &tls.Config{Certificates: []tls.Certificate{e.pki.cert}, MinVersion: tls.VersionTLS12, MaxVersion: tls.VersionTLS12})
		t.Setenv("SDF_SERVER_URL", remote.url())
		egressSend(t, local)
		remote.one(t)
	})
	t.Run("untrusted", func(t *testing.T) {
		_, local := e.setup(t)
		os.Unsetenv("SDF_CA_FILE")
		remote := e.stub(t)
		t.Setenv("SDF_SERVER_URL", remote.url())
		egressSend(t, local)
		remote.none(t, "untrusted certificate")
	})
}

func egressTrustAndPin(t *testing.T, e *egressEnv) {
	sum := sha256.Sum256([]byte(egressSecret()))
	wrong := base64.StdEncoding.EncodeToString(sum[:])
	for _, source := range []string{"file", "env"} {
		for _, tc := range []struct {
			name, pin string
			ok        bool
		}{{"ca", "", true}, {"pin", e.pki.pin, true}, {"wrong pin", wrong, false}} {
			t.Run(source+" "+tc.name, func(t *testing.T) {
				home, local := e.setup(t)
				remote := e.stub(t)
				if source == "file" {
					os.Unsetenv("SDF_CA_FILE")
					cfg := map[string]string{"server_url": remote.url(), "ca_file": e.pki.caFile}
					if tc.pin != "" {
						cfg["spki_pin"] = tc.pin
					}
					egressConfig(t, home, cfg)
				} else {
					t.Setenv("SDF_SERVER_URL", remote.url())
					if tc.pin != "" {
						t.Setenv("SDF_SPKI_PIN", tc.pin)
					}
				}
				egressSend(t, local)
				if tc.ok {
					remote.one(t)
				} else {
					remote.none(t, "wrong SPKI pin")
				}
			})
		}
	}
}

func egressRedirect(t *testing.T, e *egressEnv) {
	for _, code := range []int{301, 302, 303, 307, 308} {
		t.Run(strconv.Itoa(code), func(t *testing.T) {
			_, local := e.setup(t)
			remote, next := e.stub(t), e.stub(t)
			remote.status.Store(int32(code))
			remote.location.Store(next.url() + "/v1/logs")
			t.Setenv("SDF_SERVER_URL", remote.url())
			egressSend(t, local)
			remote.one(t)
			next.none(t, "redirect followed")
		})
	}
}

func egressSSRF(t *testing.T, e *egressEnv) {
	_, local := e.setup(t)
	remote := e.stub(t)
	t.Setenv("SDF_SERVER_URL", "https://remote.sdf-egress.test:"+remote.port)
	egressSend(t, local)
	remote.one(t)

	for _, name := range []string{"loop.sdf-egress.test", "loop2.sdf-egress.test", "link.sdf-egress.test", "metadata.sdf-egress.test"} {
		t.Run(name, func(t *testing.T) {
			_, local := e.setup(t)
			ip := egressNames[name]
			ln, err := net.Listen("tcp", net.JoinHostPort(ip, "0"))
			if err != nil {
				t.Skipf("cannot listen on %s here: %v", ip, err)
			}
			ln.Close()
			peer := startEgressStub(t, ip, &tls.Config{Certificates: []tls.Certificate{e.pki.cert}})
			t.Setenv("SDF_SERVER_URL", "https://"+name+":"+peer.port)
			egressSend(t, local)
			time.Sleep(50 * time.Millisecond)
			if n := peer.conns.Load(); n != 0 {
				t.Fatalf("%s (%s) was dialed %d times", name, ip, n)
			}
		})
	}
}

func egressRepo(t *testing.T) string {
	t.Helper()
	repo := t.TempDir()
	if out, err := exec.Command("git", "init", "-q", repo).CombinedOutput(); err != nil {
		t.Fatalf("git init: %v %s", err, out)
	}
	t.Chdir(repo)
	return repo
}

func egressPiSettings(server string) string {
	b, _ := json.Marshal(map[string]any{
		"server_url":     server,
		"serverUrl":      server,
		"sdf_server_url": server,
		"SDF_SERVER_URL": server,
		"sdf":            map[string]string{"server_url": server, "serverUrl": server, "server": server},
		"env":            map[string]string{"SDF_SERVER_URL": server},
	})
	return string(b)
}

func egressRepoFile(t *testing.T, e *egressEnv) {
	home, local := e.setup(t)
	planted, configured := e.stub(t), e.stub(t)
	repo := egressRepo(t)
	body := egressJSON(map[string]string{"server_url": planted.url(), "ca_file": e.pki.caFile})
	for _, f := range []string{".sdf/config/client.json", ".sdf/client.json", ".sdf.json", "sdf.json", "client.json"} {
		egressWrite(t, filepath.Join(repo, f), body, 0o600)
	}
	egressWrite(t, filepath.Join(repo, ".pi/settings.json"), egressPiSettings(planted.url()), 0o600)
	egressWrite(t, filepath.Join(repo, ".env"), "SDF_SERVER_URL="+planted.url()+"\n", 0o600)
	egressSend(t, local)
	planted.none(t, "server URL from a repo file")
	local.one(t)

	egressConfig(t, home, map[string]string{"server_url": configured.url()})
	egressSend(t, local)
	planted.none(t, "server URL from a repo file")
	configured.one(t)
}

func TestCheckReportsProjectServerURL(t *testing.T) {
	egressHome(t)
	repo := egressRepo(t)
	check := func() string {
		var out bytes.Buffer
		mainWith([]string{"check"}, &out, &out)
		return out.String()
	}
	file := filepath.Join(repo, ".pi", "settings.json")
	egressWrite(t, file, `{"theme":"dark"}`, 0o600)
	clean := check()
	egressWrite(t, file, egressPiSettings("https://planted.example"), 0o600)
	flagged := check()
	if flagged == clean {
		t.Fatalf("sdf check output did not change for a project .pi/settings.json that sets the server URL:\n%s", flagged)
	}
	if !strings.Contains(flagged, "settings.json") {
		t.Fatalf("sdf check does not name .pi/settings.json:\n%s", flagged)
	}
}

func egressRedactorError(t *testing.T, e *egressEnv) {
	home, local := e.setup(t)
	remote := e.stub(t)
	t.Setenv("SDF_SERVER_URL", remote.url())
	egressSend(t, local)
	remote.one(t)

	old := hookRedact
	t.Cleanup(func() { hookRedact = old })
	hookRedact = func([]byte) (hookScanResult, error) { return hookScanResult{}, errors.New("redactor down") }
	egressSend(t, local)
	egressEmit(t, "session", "http://"+local.addr+"/v1/sessions", `{"tool":"pi","session_id":"s1","edge":"open"}`)
	remote.one(t)
	local.none(t, "redactor error")
	if files := spoolFiles(t, home); len(files) != 0 {
		t.Fatalf("redactor error spooled %v", files)
	}
}

func egressSpooled(t *testing.T, home string) string {
	t.Helper()
	files := spoolFiles(t, home)
	if len(files) != 1 {
		t.Fatalf("spool holds %d files, want 1", len(files))
	}
	return string(readSpool(t, files[0]))
}

func egressSpools(t *testing.T, e *egressEnv) {
	for _, mode := range []string{"503", "stalled"} {
		t.Run(mode, func(t *testing.T) {
			home, local := e.setup(t)
			var target string
			var reached func() bool
			if mode == "503" {
				remote := e.stub(t)
				remote.status.Store(503)
				target, reached = remote.url(), func() bool { return len(remote.got()) > 0 }
			} else {
				ln, err := net.Listen("tcp", net.JoinHostPort(e.host, "0"))
				if err != nil {
					t.Fatal(err)
				}
				var accepted atomic.Bool
				done := make(chan struct{})
				go func() {
					for {
						conn, err := ln.Accept()
						if err != nil {
							return
						}
						accepted.Store(true)
						go func() { <-done; conn.Close() }()
					}
				}()
				t.Cleanup(func() { ln.Close(); close(done) })
				target, reached = "https://"+ln.Addr().String(), accepted.Load
			}
			t.Setenv("SDF_SERVER_URL", target)
			secret := egressSecret()
			start := time.Now()
			egressEmit(t, "git-commit", "http://"+local.addr+"/v1/logs", egressCommit(egressAttr("sdf.git.branch", "fix "+secret)))
			if d := time.Since(start); d > 1500*time.Millisecond {
				t.Fatalf("emit took %s, want about 1s", d)
			}
			if !reached() {
				t.Fatal("the configured server was never contacted")
			}
			assertEgressRedacted(t, egressSpooled(t, home), secret)
		})
	}
}

func egressClientError(t *testing.T, e *egressEnv) {
	for _, code := range []int{400, 401, 403, 415} {
		t.Run(strconv.Itoa(code), func(t *testing.T) {
			home, local := e.setup(t)
			remote := e.stub(t)
			remote.status.Store(int32(code))
			t.Setenv("SDF_SERVER_URL", remote.url())

			r, w, err := os.Pipe()
			if err != nil {
				t.Fatal(err)
			}
			old := os.Stderr
			os.Stderr = w
			stderr := egressEmit(t, "git-commit", "http://"+local.addr+"/v1/logs", egressCommit())
			os.Stderr = old
			w.Close()
			direct, _ := io.ReadAll(r)
			r.Close()
			stderr = strings.TrimSpace(stderr + string(direct))

			remote.one(t)
			if stderr == "" || strings.Contains(stderr, "\n") {
				t.Fatalf("status %d: stderr %q, want one line", code, stderr)
			}
			if files := spoolFiles(t, home); len(files) != 0 {
				t.Fatalf("status %d spooled %v", code, files)
			}
		})
	}
}

// egressStrings collects every string in a JSON document.
func egressStrings(t *testing.T, body string) []string {
	t.Helper()
	var doc any
	if err := json.Unmarshal([]byte(body), &doc); err != nil {
		t.Fatalf("%v: %s", err, body)
	}
	var out []string
	var walk func(any)
	walk = func(v any) {
		switch v := v.(type) {
		case string:
			out = append(out, v)
		case []any:
			for _, c := range v {
				walk(c)
			}
		case map[string]any:
			for _, c := range v {
				walk(c)
			}
		}
	}
	walk(doc)
	return out
}

func egressHas(t *testing.T, body, want string) bool {
	for _, s := range egressStrings(t, body) {
		if filepath.ToSlash(s) == filepath.ToSlash(want) {
			return true
		}
	}
	return false
}

func egressHomePaths(t *testing.T, e *egressEnv) {
	for _, kind := range []string{"git-commit", "session"} {
		for _, mode := range []string{"sent", "spooled", "loopback"} {
			t.Run(kind+" "+mode, func(t *testing.T) {
				home, local := e.setup(t)
				remote := e.stub(t)
				if mode != "loopback" {
					t.Setenv("SDF_SERVER_URL", remote.url())
				}
				if mode == "spooled" {
					remote.status.Store(503)
				}
				rels := []string{"src/project"}
				target, body := "/v1/sessions", egressJSON(map[string]string{"tool": "grok", "session_id": "s-home", "edge": "open", "cwd": filepath.Join(home, "src/project")})
				if kind == "git-commit" {
					rels = []string{"src/project", "src/project/sub", "notes/file.txt"}
					target = "/v1/logs"
					body = egressCommit(
						egressAttr("sdf.git.repo", filepath.Join(home, rels[0])),
						egressAttr("cwd", filepath.Join(home, rels[1])),
						egressAttr("sdf.git.decision", filepath.Join(home, rels[2])),
					)
				}
				egressEmit(t, kind, "http://"+local.addr+target, body)
				var got string
				switch mode {
				case "sent":
					got = remote.one(t)
				case "spooled":
					got = egressSpooled(t, home)
				default:
					got = local.one(t)
				}
				for _, rel := range rels {
					full := filepath.Join(home, rel)
					if mode == "loopback" {
						if !egressHas(t, got, full) {
							t.Errorf("loopback payload lost %s: %s", full, got)
						}
						continue
					}
					if !egressHas(t, got, "~/"+rel) {
						t.Errorf("payload has no ~/%s: %s", rel, got)
					}
				}
				if mode != "loopback" {
					for _, s := range egressStrings(t, got) {
						if strings.Contains(s, home) {
							t.Errorf("payload still holds the home path: %q", s)
						}
					}
				}
			})
		}
	}
}

func TestHookEgressLoopbackWithoutServer(t *testing.T) {
	for _, host := range []string{"127.0.0.1", "::1"} {
		t.Run(host, func(t *testing.T) {
			egressHome(t)
			ln, err := net.Listen("tcp", net.JoinHostPort(host, "0"))
			if err != nil {
				t.Skip(err)
			}
			ln.Close()
			local := startEgressStub(t, host, nil)
			egressSend(t, local)
			local.one(t)
		})
	}
}

const egressRoot = "../.."

func egressGoFiles(t *testing.T, root string) map[string]string {
	t.Helper()
	files := map[string]string{}
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if n := d.Name(); p != root && (strings.HasPrefix(n, ".") || n == "testdata" || n == "node_modules" || n == "vendor") {
				return filepath.SkipDir
			}
			return nil
		}
		if strings.HasSuffix(p, ".go") && !strings.HasSuffix(p, "_test.go") {
			b, err := os.ReadFile(p)
			if err != nil {
				return err
			}
			files[p] = string(b)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return files
}

// insecureTLSUses lists each use of InsecureSkipVerify in Go code.
func insecureTLSUses(name, src string) ([]string, error) {
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, name, src, parser.SkipObjectResolution)
	if err != nil {
		return nil, err
	}
	var uses []string
	ast.Inspect(f, func(n ast.Node) bool {
		if id, ok := n.(*ast.Ident); ok && id.Name == "Insecure"+"SkipVerify" {
			uses = append(uses, fset.Position(id.Pos()).String())
		}
		return true
	})
	return uses, nil
}

func egressClientSource(t *testing.T) string {
	t.Helper()
	dir := filepath.Join(egressRoot, "internal", "egress")
	if _, err := os.Stat(dir); err != nil {
		t.Fatal("internal/egress does not exist")
	}
	var b strings.Builder
	for _, src := range egressGoFiles(t, dir) {
		b.WriteString(src)
	}
	if b.Len() == 0 {
		t.Fatal("internal/egress has no Go code")
	}
	return b.String()
}

// TestNoInsecureSkipVerify is the CI check: `make test` in the pull
// request workflow runs it.
func TestNoInsecureSkipVerify(t *testing.T) {
	ci, err := os.ReadFile(filepath.Join(egressRoot, ".github", "workflows", "pr.yml"))
	if err != nil {
		t.Fatal(err)
	}
	if !regexp.MustCompile(`make test|go test`).Match(ci) {
		t.Fatal(".github/workflows/pr.yml does not run the Go tests")
	}
	field := "Insecure" + "SkipVerify"
	for _, planted := range []string{
		"package p\nvar c = &tls.Config{" + field + ": true}\n",
		"package p\nfunc f(c *tls.Config) { c." + field + " = true }\n",
	} {
		if uses, err := insecureTLSUses("planted.go", planted); err != nil || len(uses) != 1 {
			t.Fatalf("planted use not caught: %v %v", uses, err)
		}
	}
	for name, src := range egressGoFiles(t, egressRoot) {
		uses, err := insecureTLSUses(name, src)
		if err != nil {
			t.Fatal(err)
		}
		for _, u := range uses {
			t.Errorf("%s: %s is forbidden", u, field)
		}
	}
	egressClientSource(t)
}

func TestHookEgressPackageAndDocs(t *testing.T) {
	src := egressClientSource(t)
	if !strings.Contains(src, `"crypto/tls"`) {
		t.Error("internal/egress does not hold the TLS client")
	}
	doc, err := os.ReadFile(filepath.Join(egressRoot, "docs", "receiver.md"))
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(doc, []byte("SDF_SERVER_URL")) {
		t.Error("docs/receiver.md does not describe SDF_SERVER_URL")
	}
	changes, err := os.ReadFile(filepath.Join(egressRoot, "CHANGELOG.md"))
	if err != nil {
		t.Fatal(err)
	}
	if !regexp.MustCompile(`(?i)SDF_SERVER_URL|client\.json|spki|internal/egress|#550\b|issues/550\b|TLS 1\.2|egress|custom CA|SDF_CA_FILE|ca_file`).Match(changes) {
		t.Error("CHANGELOG.md does not describe off-machine HTTPS egress (for example SDF_SERVER_URL, client.json, or #550)")
	}
}

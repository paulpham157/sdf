//go:build !windows

package forwarder

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/pem"
	"io"
	"log"
	"math/big"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/paulpham157/sdf/tests/authkit"
)

const (
	nsVar     = "FORWARDER_TEST_NETNS"
	nsHost    = "11.250.0.1"
	linkLocal = "169.254.10.20"
	metadata  = "169.254.169.254"
)

var nsNames = map[string]string{
	"remote.sdf-fwd.test":   nsHost,
	"loop.sdf-fwd.test":     "127.0.0.1",
	"loop2.sdf-fwd.test":    "127.0.0.2",
	"link.sdf-fwd.test":     linkLocal,
	"metadata.sdf-fwd.test": metadata,
}

const nsScript = `
set -e
stage="$1"; shift
ip link set lo up
ip link add fwd0 type dummy 2>/dev/null || { ip link add fwd0 type veth peer name fwd1; ip link set fwd1 up; }
ip addr add ` + nsHost + `/24 dev fwd0
ip addr add ` + linkLocal + `/32 dev fwd0
ip addr add ` + metadata + `/32 dev fwd0
ip link set fwd0 up
for f in passwd group localtime services protocols ssl ca-certificates pki alternatives; do
  if [ -e "/etc/$f" ]; then cp -rL "/etc/$f" "$stage/$f" 2>/dev/null || true; fi
done
cat > "$stage/hosts" <<EOF
127.0.0.1 localhost
::1 localhost
` + nsHost + ` remote.sdf-fwd.test
127.0.0.1 loop.sdf-fwd.test
127.0.0.2 loop2.sdf-fwd.test
` + linkLocal + ` link.sdf-fwd.test
` + metadata + ` metadata.sdf-fwd.test
EOF
echo "nameserver 127.0.0.53" > "$stage/resolv.conf"
echo "hosts: files dns" > "$stage/nsswitch.conf"
chmod 755 "$stage"
mount --bind "$stage" /etc
echo ready > /etc/.fwd-ready
exec "$@"
`

func inNamespace(t *testing.T) bool {
	t.Helper()
	self, err := os.Executable()
	must(t, err)
	stage := t.TempDir()
	inner := []string{"sh", "-c", nsScript, "sh", stage, self, "-test.run=^TestForwardOffMachine$", "-test.v", "-test.count=1"}
	env := []string{nsVar + "=1", binVar + "=" + binDir}
	argv := []string{"unshare", "--user", "--map-root-user", "--net", "--mount"}
	if exec.Command(argv[0], append(argv[1:], "ip", "link", "set", "lo", "up")...).Run() != nil {
		if os.Getenv("CI") == "" || exec.Command("sudo", "-n", "true").Run() != nil {
			return false
		}
		argv = append(append([]string{"sudo", "-n", "env", "PATH=" + os.Getenv("PATH")}, env...), "unshare", "--net", "--mount")
		t.Cleanup(func() {
			if out, err := exec.Command("sudo", "-n", "rm", "-rf", "--", stage).CombinedOutput(); err != nil {
				t.Errorf("remove root-owned %s: %v %s", stage, err, out)
			}
		})
	}
	argv = append(argv, inner...)
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, argv[0], argv[1:]...)
	cmd.Env = append(os.Environ(), env...)
	out, err := cmd.CombinedOutput()
	if !exists(filepath.Join(stage, ".fwd-ready")) {
		t.Logf("no private namespace: %s", out)
		return false
	}
	if err != nil {
		t.Fatalf("off-machine cases failed: %v\n%s", err, out)
	}
	return true
}

func interfaceAddr() string {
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
		c, err := net.DialTimeout("tcp", ln.Addr().String(), time.Second)
		ln.Close()
		if err == nil {
			c.Close()
			return n.IP.String()
		}
	}
	return ""
}

type pki struct {
	ca, pin string
	cert    tls.Certificate
}

func newPKI(t *testing.T, ip string) *pki {
	t.Helper()
	caKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	must(t, err)
	ca := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "forwarder test ca"},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(24 * time.Hour),
		IsCA: true, BasicConstraintsValid: true, KeyUsage: x509.KeyUsageCertSign | x509.KeyUsageDigitalSignature}
	caDER, err := x509.CreateCertificate(rand.Reader, ca, ca, &caKey.PublicKey, caKey)
	must(t, err)
	caCert, err := x509.ParseCertificate(caDER)
	must(t, err)
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	must(t, err)
	leaf := &x509.Certificate{SerialNumber: big.NewInt(2), Subject: pkix.Name{CommonName: "remote"},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(24 * time.Hour),
		KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}}
	for n := range nsNames {
		leaf.DNSNames = append(leaf.DNSNames, n)
	}
	for _, a := range []string{ip, "127.0.0.1", "127.0.0.2", linkLocal, metadata} {
		leaf.IPAddresses = append(leaf.IPAddresses, net.ParseIP(a))
	}
	der, err := x509.CreateCertificate(rand.Reader, leaf, caCert, &key.PublicKey, caKey)
	must(t, err)
	parsed, err := x509.ParseCertificate(der)
	must(t, err)
	sum := sha256.Sum256(parsed.RawSubjectPublicKeyInfo)
	file := writeFile(t, filepath.Join(t.TempDir(), "ca.pem"), string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: caDER})), 0o600)
	return &pki{file, base64.StdEncoding.EncodeToString(sum[:]), tls.Certificate{Certificate: [][]byte{der, caDER}, PrivateKey: key}}
}

type peer struct {
	*stub
	port  string
	conns atomic.Int32
}

func listenPeer(t *testing.T, ip string, cfg *tls.Config) *peer {
	t.Helper()
	ln, err := net.Listen("tcp", net.JoinHostPort(ip, "0"))
	must(t, err)
	p := &peer{stub: &stub{release: make(chan struct{})}}
	addr := ln.Addr().String()
	_, p.port, _ = net.SplitHostPort(addr)
	p.url = "http://" + addr
	if cfg != nil {
		ln = tls.NewListener(ln, cfg)
		p.url = "https://" + addr
	}
	srv := &http.Server{Handler: p.stub, ErrorLog: log.New(io.Discard, "", 0), ConnState: func(_ net.Conn, st http.ConnState) {
		if st == http.StateNew {
			p.conns.Add(1)
		}
	}}
	go srv.Serve(ln)
	t.Cleanup(func() { close(p.release); srv.Close() })
	return p
}

func (k *pki) peer(t *testing.T, ip string) *peer {
	return listenPeer(t, ip, &tls.Config{Certificates: []tls.Certificate{k.cert}})
}

// attempt offers one batch to a forwarder that may refuse to start or to
// deliver, and gives it time to misbehave.
func attempt(t *testing.T, h *host) {
	t.Helper()
	port := freePort(t)
	p := &proc{host: h, base: "http://127.0.0.1:" + port, port: port, log: &buf{}, done: make(chan struct{})}
	p.cmd = exec.Command(filepath.Join(binDir, "sdf"), "serve", "--forward", "--port", port)
	p.cmd.Dir, p.cmd.Env = h.work, authkit.Env(h.home, h.env...)
	p.cmd.Stdout, p.cmd.Stderr = p.log, p.log
	must(t, p.cmd.Start())
	go func() { _ = p.cmd.Wait(); close(p.done) }()
	defer p.stop()
	eventually(t, patience, "the forwarder to start or exit", func() bool { return p.exited() || listening(p.base) })
	if p.exited() {
		return
	}
	req, err := http.NewRequest("POST", p.base+"/v1/logs", strings.NewReader(string(marshal(t, batch("logs", word("try"))))))
	must(t, err)
	req.Header.Set("Content-Type", protoType)
	if resp, err := client.Do(req); err == nil {
		resp.Body.Close()
	}
	time.Sleep(1500 * time.Millisecond)
}

func (h *host) config(cfg map[string]string) {
	writeFile(h.t, filepath.Join(h.home, ".sdf", "config", "client.json"), toJSON(cfg), 0o600)
}

func wrongPin() string {
	sum := sha256.Sum256(randBytes(8))
	return base64.StdEncoding.EncodeToString(sum[:])
}

func TestForwardPrecedenceAndTrust(t *testing.T) {
	t.Parallel()
	k := newPKI(t, "127.0.0.1")
	file, env := k.peer(t, "127.0.0.1"), k.peer(t, "127.0.0.1")

	h := newClient(t, "", "")
	h.config(map[string]string{"server_url": file.url, "ca_file": k.ca, "spki_pin": k.pin})
	f := h.forward()
	for _, sig := range signals {
		m := word("tls")
		post(t, f.base, sig, batch(sig, m))
		if g := file.waitFor(t, m); g.path != "/v1/"+sig {
			t.Errorf("%s reached %s", sig, g.path)
		}
	}
	f.stop()

	h.target(env.url)
	h.env = append(h.env, "SDF_CA_FILE="+k.ca, "SDF_SPKI_PIN="+k.pin)
	f = h.forward()
	delivers(t, env.stub, f.base)
	f.stop()
	if len(file.posts()) != 3 {
		t.Error("SDF_SERVER_URL did not take precedence over client.json")
	}

	for name, extra := range map[string][]string{"untrusted": nil, "wrong pin": {"SDF_CA_FILE=" + k.ca, "SDF_SPKI_PIN=" + wrongPin()}} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			p := k.peer(t, "127.0.0.1")
			c := newClient(t, p.url, "")
			c.env = append(c.env, extra...)
			attempt(t, c)
			if len(p.all()) != 0 {
				t.Error("delivered despite failed trust")
			}
		})
	}
}

func TestForwardOffMachine(t *testing.T) {
	ns := os.Getenv(nsVar) == "1"
	ip := nsHost
	if !ns {
		if runtime.GOOS == "linux" && inNamespace(t) {
			return
		}
		if ip = interfaceAddr(); ip == "" {
			t.Skip("no non-loopback address for a TLS stub")
		}
	}
	k := newPKI(t, ip)
	trusting := func(t *testing.T, u string) *host {
		h := newClient(t, u, "")
		h.env = append(h.env, "SDF_CA_FILE="+k.ca)
		return h
	}

	t.Run("home paths", func(t *testing.T) {
		p := listenPeer(t, ip, &tls.Config{Certificates: []tls.Certificate{k.cert}, MinVersion: tls.VersionTLS12, MaxVersion: tls.VersionTLS12})
		h := trusting(t, p.url)
		h.env = append(h.env, "SDF_SPKI_PIN="+k.pin)
		f := h.forward()
		var rels []string
		msgs := homeBatch(h.home, word("remote"), &rels)
		for _, sig := range signals {
			post(t, f.base, sig, msgs[sig])
		}
		for _, g := range p.wait(t, 3) {
			if g.header.Get("Authorization") != "Bearer "+h.token {
				t.Error("remote server did not get the credential")
			}
		}
		checkHomeRewritten(t, h.home, p.everything())
	})
	if t.Failed() {
		return
	}
	t.Run("old tls", func(t *testing.T) {
		p := listenPeer(t, ip, &tls.Config{Certificates: []tls.Certificate{k.cert}, MinVersion: tls.VersionTLS10, MaxVersion: tls.VersionTLS11})
		attempt(t, trusting(t, p.url))
		if len(p.all()) != 0 {
			t.Error("delivered over TLS below 1.2")
		}
	})
	t.Run("plain http", func(t *testing.T) {
		p := listenPeer(t, ip, nil)
		attempt(t, newClient(t, p.url, ""))
		if len(p.all()) != 0 {
			t.Error("delivered over plain http off the machine")
		}
	})
	t.Run("redirect", func(t *testing.T) {
		p, next := k.peer(t, ip), k.peer(t, ip)
		p.on(func(int, got) answer {
			return answer{code: 307, header: map[string]string{"Location": next.url + "/v1/logs"}}
		})
		attempt(t, trusting(t, p.url))
		if len(p.all()) == 0 || len(next.all()) != 0 {
			t.Errorf("first hop %d, redirect target %d", len(p.all()), len(next.all()))
		}
	})
	if !ns {
		return
	}
	t.Run("managed precedence", func(t *testing.T) {
		env, managed := k.peer(t, ip), k.peer(t, ip)
		path := writeFile(t, "/etc/sdf/client.json", toJSON(map[string]string{"server_url": managed.url, "ca_file": k.ca}), 0o644)
		defer os.Remove(path)
		f := trusting(t, env.url).forward()
		delivers(t, managed.stub, f.base)
		if len(env.all()) != 0 {
			t.Error("the managed file did not win")
		}
	})
	t.Run("dial refusal", func(t *testing.T) {
		ok := k.peer(t, ip)
		f := trusting(t, "https://remote.sdf-fwd.test:"+ok.port).forward()
		delivers(t, ok.stub, f.base)
		f.stop()
		for name, addr := range nsNames {
			if addr == nsHost {
				continue
			}
			t.Run(name, func(t *testing.T) {
				t.Parallel()
				p := k.peer(t, addr)
				attempt(t, trusting(t, "https://"+name+":"+p.port))
				if n := p.conns.Load(); n != 0 {
					t.Errorf("%s (%s) was dialed", name, addr)
				}
			})
		}
	})
}

//go:build !windows

package forwarder

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"testing"
	"time"

	collogspb "go.opentelemetry.io/proto/otlp/collector/logs/v1"
	"google.golang.org/protobuf/proto"
)

func delivers(t *testing.T, s *stub, base string) {
	t.Helper()
	waitTCP(t, base, nil)
	m := word("sess")
	post(t, base, "logs", batch("logs", m))
	s.waitFor(t, m)
}

func TestForwardLifecycle(t *testing.T) {
	t.Parallel()
	s := newStub(t)
	h := newClient(t, s.url, "")

	f := h.forward()
	delivers(t, s, f.base)
	f.stop()

	port := freePort(t)
	base := "http://127.0.0.1:" + port
	h.daemon("--forward", "--port", port)
	delivers(t, s, base)
	h.ok("status")
	h.ok("restart", "--forward", "--port", port)
	delivers(t, s, base)
	h.ok("stop")
	if r := h.run("status"); r.code == 0 {
		t.Errorf("sdf status exited 0 after sdf stop: %s", r.all())
	}
	eventually(t, 5*time.Second, "the listener to close", func() bool { return !listening(base) })

	h.daemon("--forward", "--port", port, "--write-config")
	h.ok("stop")
	h.daemon()
	delivers(t, s, base)
	h.ok("restart")
	delivers(t, s, base)
	h.ok("stop")
}

func TestForwardDefaultAndIPv6Address(t *testing.T) {
	s := newStub(t)
	h := newClient(t, s.url, "")
	t.Run("default", func(t *testing.T) {
		if ln, err := net.Listen("tcp", "127.0.0.1:4318"); err != nil {
			t.Skip("port 4318 is in use")
		} else {
			ln.Close()
		}
		h.t = t
		f := h.launch("sdf", "127.0.0.1", "4318", "serve", "--forward")
		delivers(t, s, f.base)
	})
	t.Run("ipv6", func(t *testing.T) {
		ln, err := net.Listen("tcp", "[::1]:0")
		if err != nil {
			t.Skip("no IPv6 loopback")
		}
		_, port, _ := net.SplitHostPort(ln.Addr().String())
		ln.Close()
		h.t = t
		f := h.launch("sdf", "::1", port, "serve", "--forward", "--host", "::1", "--port", port)
		delivers(t, s, f.base)
	})
}

func TestWithoutForwardStoresLocally(t *testing.T) {
	t.Parallel()
	s := newStub(t)
	h := newClient(t, s.url, "")
	port := freePort(t)
	p := h.launch("sdf", "127.0.0.1", port, "serve", "--port", port)
	post(t, p.base, "logs", batch("logs", word("local")))
	p.stop()
	h.daemon("--port", port)
	waitTCP(t, p.base, nil)
	post(t, p.base, "logs", batch("logs", word("local")))
	quiet()
	h.ok("stop")
	if n := count(t, openDB(t, h.db()), `SELECT COUNT(*) FROM records`); n != 2 {
		t.Errorf("local store holds %d records, want 2", n)
	}
	if got := s.posts(); len(got) != 0 {
		t.Errorf("server got %d posts without --forward", len(got))
	}
}

func TestForwardRefusesBadSetup(t *testing.T) {
	t.Parallel()
	s := newStub(t)
	// A working setup first, so an unknown flag cannot pass for a refusal.
	newClient(t, s.url, "").forward().stop()

	for _, cmd := range []string{"serve", "start"} {
		for _, name := range []string{"no server", "no credential", "missing credential file", "empty credential", "malformed credential", "readable credential", "wide bind", "other loopback bind", "own address"} {
			t.Run(cmd+" "+name, func(t *testing.T) {
				t.Parallel()
				port := freePort(t)
				h := newClient(t, s.url, "")
				args := []string{cmd, "--forward", "--port", port}
				switch name {
				case "no server":
					h.target("")
				case "no credential":
					if runtime.GOOS == "darwin" {
						t.Skip("the macOS keychain may hold a credential")
					}
					h.env = []string{"SDF_SERVER_URL=" + s.url}
				case "missing credential file":
					must(t, os.Remove(h.cred))
				case "empty credential":
					writeFile(t, h.cred, "\n", 0o600)
				case "malformed credential":
					writeFile(t, h.cred, "two words\nsecond line\n", 0o600)
				case "readable credential":
					must(t, os.Chmod(h.cred, 0o644))
				case "wide bind":
					args = append(args, "--host", "0.0.0.0")
				case "other loopback bind":
					args = append(args, "--host", "127.0.0.2")
				case "own address":
					h.target("http://127.0.0.1:" + port)
				}
				t.Cleanup(func() { h.run("stop") })
				r := h.run(args...)
				if r.code == 0 {
					t.Fatalf("exited 0: %s", r.all())
				}
				msg := strings.TrimSpace(r.all())
				if msg == "" || strings.Contains(msg, "\n") {
					t.Errorf("want a one-line reason, got %q", msg)
				}
				if strings.Contains(msg, secretOf(h.token)) {
					t.Error("the reason holds the token")
				}
			})
		}
	}
}

func TestForwardAcceptsEncodings(t *testing.T) {
	t.Parallel()
	s := newStub(t)
	f := newClient(t, s.url, "").forward()
	for _, sig := range signals {
		for _, ctype := range []string{jsonType, protoType} {
			for _, zip := range []bool{false, true} {
				m := word("enc")
				msg := batch(sig, m)
				body := marshal(t, msg)
				if ctype == jsonType {
					body = marshalJSON(t, msg)
				}
				var hdr []string
				if zip {
					body, hdr = gzipped(body), []string{"Content-Encoding", "gzip"}
				}
				r := send(t, f.base+"/v1/"+sig, ctype, body, hdr...)
				if r.code != 200 {
					t.Fatalf("%s %s gzip=%v = %d: %s", sig, ctype, zip, r.code, r.body)
				}
				if got := r.header.Get("Content-Type"); !strings.HasPrefix(got, ctype) {
					t.Errorf("%s answer Content-Type %q, want %q", sig, got, ctype)
				}
				if ctype == jsonType {
					var doc map[string]any
					if err := json.Unmarshal([]byte(r.body), &doc); err != nil {
						t.Errorf("JSON answer %q: %v", r.body, err)
					}
				} else if err := proto.Unmarshal([]byte(r.body), &collogspb.ExportLogsServiceResponse{}); err != nil {
					t.Errorf("protobuf answer %q: %v", r.body, err)
				}
				if g := s.waitFor(t, m); g.path != "/v1/"+sig {
					t.Errorf("%s batch reached %s", sig, g.path)
				}
			}
		}
	}
	other := word("other")
	before := len(s.posts())
	send(t, f.base+"/v1/sessions", jsonType, []byte(`{"tool":"pi","session_id":"`+other+`","edge":"open"}`))
	for _, path := range []string{"/v1/decisions", "/v1/profiles", "/v1/logs/extra", "/other"} {
		if r := send(t, f.base+path, protoType, marshal(t, batch("logs", other))); r.code < 400 {
			t.Errorf("POST %s = %d, want a refusal", path, r.code)
		}
	}
	quiet()
	if s.seen(other) || len(s.posts()) != before {
		t.Error("a path outside the three OTLP signals was forwarded")
	}
}

func TestForwardKeepsReceiverGuards(t *testing.T) {
	t.Parallel()
	s := newStub(t)
	f := newClient(t, s.url, "").forward("--max-body-bytes", "4096")
	bad := word("bad")
	body := marshal(t, batch("logs", bad))
	target := f.base + "/v1/logs"
	big := marshal(t, logsOf(resource(), nil, logRec("claude_code.user_prompt", kv("session.id", bad), kv("prompt", strings.Repeat("a", 8192)))))

	for _, tc := range []struct {
		name  string
		ctype string
		body  []byte
		hdr   []string
		want  []int
	}{
		{"host", protoType, body, []string{"Host", "attacker.example"}, []int{403, 421}},
		{"origin", protoType, body, []string{"Origin", "https://evil.example"}, []int{403, 421}},
		{"body limit", protoType, big, nil, []int{413}},
		{"gzip limit", protoType, gzipped(big), []string{"Content-Encoding", "gzip"}, []int{413}},
		{"bad gzip", protoType, body, []string{"Content-Encoding", "gzip"}, []int{400}},
		{"bad json", jsonType, []byte(`{"resourceLogs": [` + bad), nil, []int{400}},
		{"bad protobuf", protoType, append([]byte{0xff, 0xff, 0xff}, bad...), nil, []int{400}},
		{"media type", "text/plain", body, nil, []int{415}},
	} {
		r := send(t, target, tc.ctype, tc.body, tc.hdr...)
		if r.code != tc.want[0] && r.code != tc.want[len(tc.want)-1] {
			t.Errorf("%s = %d, want %v", tc.name, r.code, tc.want)
		}
	}
	delivers(t, s, f.base)
	if s.seen(bad) || len(s.posts()) != 1 {
		t.Error("a refused request was forwarded")
	}
}

func TestForwardKeepsConnectionLimit(t *testing.T) {
	t.Parallel()
	s := newStub(t)
	f := newClient(t, s.url, "").forward("--max-conns", "1")
	addr := strings.TrimPrefix(f.base, "http://")
	time.Sleep(200 * time.Millisecond)
	hold, err := net.Dial("tcp", addr)
	must(t, err)
	defer hold.Close()
	fmt.Fprintf(hold, "POST /v1/logs HTTP/1.1\r\nHost: %s\r\nContent-Type: %s\r\nContent-Length: 100\r\n\r\n", addr, protoType)
	time.Sleep(300 * time.Millisecond)
	c, err := net.Dial("tcp", addr)
	must(t, err)
	defer c.Close()
	c.SetDeadline(time.Now().Add(3 * time.Second))
	resp, err := http.ReadResponse(bufio.NewReader(c), nil)
	if err != nil {
		t.Fatalf("second connection over --max-conns 1 got no refusal: %v", err)
	}
	resp.Body.Close()
	if resp.StatusCode != 503 && resp.StatusCode != 429 {
		t.Errorf("second connection = %d, want 503", resp.StatusCode)
	}
}

func TestForwardCredentialAndHeaders(t *testing.T) {
	t.Parallel()
	s := newStub(t)
	h := newClient(t, s.url, "")
	port := freePort(t)
	t.Cleanup(func() { h.run("stop") })
	out := h.run("start", "--forward", "--port", port)
	if out.code != 0 {
		t.Fatalf("sdf start --forward: %s", out.all())
	}
	base := "http://127.0.0.1:" + port
	waitTCP(t, base, nil)
	inbound := word("inbound")
	m := word("hdr")
	post(t, base, "logs", batch("logs", m),
		"Authorization", "Bearer "+inbound, "Cookie", "sid="+inbound, "x-userid", inbound,
		"X-Custom", inbound, "User-Agent", inbound, "X-Forwarded-For", inbound, "Baggage", "k="+inbound)
	g := s.waitFor(t, m)
	if a := g.header.Values("Authorization"); len(a) != 1 || a[0] != "Bearer "+h.token {
		t.Error("server did not get exactly the stored credential as a Bearer token")
	}
	for k, v := range g.header {
		if strings.Contains(strings.Join(v, ","), inbound) {
			t.Errorf("inbound header %s was passed on", k)
		}
	}
	for _, k := range []string{"Cookie", "X-Userid", "X-Custom", "Baggage"} {
		if g.header.Get(k) != "" {
			t.Errorf("server got header %s", k)
		}
	}

	s.always(401)
	held := word("held")
	post(t, base, "logs", batch("logs", held))
	h.spoolHolds(t, held)
	eventually(t, patience, "a refused delivery", func() bool { return s.seen(held) })
	secret := secretOf(h.token)
	if strings.Contains(h.spooled(), secret) {
		t.Error("spool holds the token")
	}
	pid, err := os.ReadFile(filepath.Join(h.home, ".sdf", "sdf.pid"))
	must(t, err)
	args, err := exec.Command("ps", "-ww", "-o", "args=", "-p", strings.TrimSpace(string(pid))).Output()
	must(t, err)
	if len(bytes.TrimSpace(args)) == 0 {
		t.Error("could not read the daemon's arguments")
	}
	text := out.all() + h.run("status").all() + string(args)
	h.ok("stop")
	if strings.Contains(text, secret) {
		t.Error("command output or process arguments hold the token")
	}
	for _, f := range files(filepath.Join(h.home, ".sdf")) {
		if b, _ := os.ReadFile(f); bytes.Contains(b, []byte(secret)) {
			t.Errorf("%s holds the token", f)
		}
	}
}

func TestForwardStatus(t *testing.T) {
	t.Parallel()
	s := paused(t)
	h := newClient(t, s.url, "")
	port := freePort(t)
	h.daemon("--forward", "--port", port)
	base := "http://127.0.0.1:" + port
	waitTCP(t, base, nil)
	for range 7 {
		post(t, base, "logs", batch("logs", word("q")))
	}
	out := h.ok("status")
	if !strings.Contains(out, s.url) {
		t.Errorf("status lacks the server URL %s:\n%s", s.url, out)
	}
	rest := strings.NewReplacer(h.home, "", s.url, "", port, "").Replace(out)
	rest = regexp.MustCompile(`pid[=: ]+\d+`).ReplaceAllString(rest, "")
	if !strings.Contains(strings.ToLower(rest), "forward") {
		t.Errorf("status lacks the forward mode:\n%s", out)
	}
	if !regexp.MustCompile(`\b7\b`).MatchString(rest) {
		t.Errorf("status lacks the 7 queued batches:\n%s", out)
	}
}

func TestInitPointsAtForwarder(t *testing.T) {
	t.Parallel()
	h := newClient(t, "", "")
	h.ok("init", "--server", "https://team.example.com:9443")
	team := regexp.MustCompile(`(?i)(team|per-user|sdf-server|sdf_u_|sdf_token|credentials).*(header|bearer)|(header|bearer).*(team|per-user|sdf_u_|sdf_token|credentials)`)
	negated := regexp.MustCompile(`(?i)\b(no|not|never|don't|without)\b`)
	for _, agent := range []string{"claude-code", "codex", "pi", "qwen", "grok"} {
		r := h.run("init", agent)
		if r.code != 0 {
			t.Fatalf("sdf init %s exited %d: %s", agent, r.code, r.all())
		}
		out := r.all()
		if !regexp.MustCompile(`(127\.0\.0\.1|localhost):4318`).MatchString(out) {
			t.Errorf("sdf init %s does not point at the loopback forwarder", agent)
		}
		if strings.Contains(out, secretOf(h.token)) {
			t.Errorf("sdf init %s prints the team token", agent)
		}
		for _, line := range strings.Split(out, "\n") {
			if negated.MatchString(line) {
				continue
			}
			if strings.Contains(line, "team.example.com") && regexp.MustCompile(`(?i)endpoint`).MatchString(line) {
				t.Errorf("sdf init %s points an exporter at the server: %s", agent, line)
			}
			if team.MatchString(line) {
				t.Errorf("sdf init %s asks for a team token in an exporter header: %s", agent, line)
			}
		}
	}
}

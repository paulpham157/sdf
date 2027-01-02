//go:build !windows

package teamauth

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestRemoteCommands(t *testing.T) {
	h := newHost(t)
	tok := h.token("a", "alice")
	s := h.serve()
	want(t, 200, "POST", s.base+"/v1/traces", tok.full, trace("remote-session"))
	c := client(t, tok)
	c.add("local-only")
	before, err := os.ReadFile(c.db())
	if err != nil {
		t.Fatal(err)
	}
	p := newProxy(t, s.base)
	remote := func(method, path string, args ...string) string {
		t.Helper()
		out := c.ok(append([]string{"--server", p.url}, args...)...)
		got, ok := find(p.take(), method, path)
		if !ok {
			t.Fatalf("sdf --server %v did not call %s %s", args, method, path)
		}
		if got.auth != "Bearer "+tok.full {
			t.Errorf("sdf --server %v did not send the credential as a Bearer token", args)
		}
		return out
	}
	remote("POST", "/v1/decisions", "decision", "add", "--id", "remote-one", "--statement", "first remote choice", "--status", "decision")
	remote("POST", "/v1/decisions", "decision", "add", "--id", "remote-two", "--statement", "second remote choice", "--status", "decision")
	remote("POST", "/v1/decisions/edges", "decision", "link", "--relation", "constrains", "--from", "decision:remote-two", "--to", "decision:remote-one")

	db := openDB(t, h.db())
	if n := count(t, db, `SELECT COUNT(*) FROM decisions WHERE id IN ('remote-one','remote-two')`); n != 2 {
		t.Errorf("server holds %d remote decisions, want 2", n)
	}
	if n := count(t, db, `SELECT COUNT(*) FROM decision_edges WHERE from_ref='remote-two' AND to_ref='remote-one'`); n != 1 {
		t.Errorf("server holds %d remote edges, want 1", n)
	}
	for _, tc := range []struct {
		path, want string
		args       []string
	}{
		{"/v1/decisions", "remote-one", []string{"decision", "list"}},
		{"/v1/brief", "remote-two", []string{"decision", "brief"}},
		{"/v1/summary", "remote-session", []string{"summary"}},
	} {
		out := remote("GET", tc.path, tc.args...)
		if !strings.Contains(out, tc.want) {
			t.Errorf("sdf --server %v output lacks %q: %s", tc.args, tc.want, out)
		}
		if strings.Contains(out, "local-only") {
			t.Errorf("sdf --server %v read the local database", tc.args)
		}
	}
	after, err := os.ReadFile(c.db())
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(before, after) {
		t.Error("remote commands changed the local database")
	}
	if n := count(t, openDB(t, c.db()), `SELECT COUNT(*) FROM decisions`); n != 1 {
		t.Errorf("local database holds %d decisions, want 1", n)
	}
}

func TestSyncPushIsIdempotent(t *testing.T) {
	h := newHost(t)
	tok := h.token("r", "alice")
	s := h.serve()
	c := client(t, tok)
	c.add("sync-one")
	c.add("sync-two")
	c.ok("decision", "link", "--relation", "constrains", "--from", "decision:sync-two", "--to", "decision:sync-one")
	p := newProxy(t, s.base)
	c.ok("sync", "push", "--server", p.url)
	c.ok("sync", "push", "--server", p.url)

	db := openDB(t, h.db())
	if n := count(t, db, `SELECT COUNT(*) FROM decisions`); n != 2 {
		t.Errorf("server holds %d decisions after two pushes, want 2", n)
	}
	if n := count(t, db, `SELECT COUNT(*) FROM decision_edges`); n != 1 {
		t.Errorf("server holds %d edges after two pushes, want 1", n)
	}
	keyed := false
	for _, r := range p.take() {
		if strings.Contains(r.body, "dedup_key") {
			keyed = true
		}
	}
	for _, table := range tables(t, db) {
		if table != "records" && hasCol(t, db, table, "dedup_key") && count(t, db, `SELECT COUNT(*) FROM "`+table+`" WHERE dedup_key IS NOT NULL AND dedup_key <> ''`) > 0 {
			keyed = true
		}
	}
	if !keyed {
		t.Error("sync push used no dedup_key in its requests or in the server store")
	}
}

func reached(p *proxy) bool {
	for _, r := range p.take() {
		if r.path == "/v1/decisions" {
			return true
		}
	}
	return false
}

func TestClientConfig(t *testing.T) {
	h := newHost(t)
	tok := h.token("q", "alice")
	c := client(t, tok)
	cfg, env, flag := newProxy(t, ""), newProxy(t, ""), newProxy(t, "")

	c.ok("init", "--server", cfg.url)
	b, err := os.ReadFile(filepath.Join(c.home, ".sdf", "config", "client.json"))
	if err != nil {
		t.Fatalf("sdf init --server wrote no client config: %v", err)
	}
	var doc map[string]any
	if err := json.Unmarshal(b, &doc); err != nil {
		t.Fatal(err)
	}
	if got, _ := doc["server_url"].(string); strings.TrimRight(got, "/") != cfg.url {
		t.Fatalf("client.json server_url = %v, want %s", doc["server_url"], cfg.url)
	}
	check := func(what string, target *proxy, args ...string) {
		t.Helper()
		for _, p := range []*proxy{cfg, env, flag} {
			p.take()
		}
		r := c.run(args...)
		for _, p := range []*proxy{cfg, env, flag} {
			if reached(p) != (p == target) {
				t.Errorf("%s: wrong server used (%s): %s", what, p.url, r.all())
			}
		}
	}
	check("client.json", cfg, "decision", "list")
	check("--server over client.json", flag, "--server", flag.url, "decision", "list")
	c.env = append(c.env, "SDF_SERVER_URL="+env.url)
	check("SDF_SERVER_URL over client.json", env, "decision", "list")
	check("--server over SDF_SERVER_URL", flag, "--server", flag.url, "decision", "list")

	d := client(t, tok)
	for _, args := range [][]string{
		{"--server", "http://192.0.2.10:4318", "decision", "list"},
		{"init", "--server", "http://192.0.2.10:4318"},
	} {
		r := d.run(args...)
		if r.code == 0 || !strings.Contains(strings.ToLower(r.all()), "https") {
			t.Errorf("sdf %v = %d %q, want a refusal that requires https", args, r.code, r.all())
		}
	}
}

func sentAuth(p *proxy) string {
	got, _ := find(p.take(), "GET", "/v1/decisions")
	return got.auth
}

func TestClientCredentials(t *testing.T) {
	tok := newHost(t).token("q", "alice")
	p := newProxy(t, "")
	args := []string{"--server", p.url, "decision", "list"}

	c := newHost(t)
	file := writeCred(t, filepath.Join(t.TempDir(), "cred"), tok.full, 0o600)
	c.env = []string{"SDF_TOKEN_FILE=" + file}
	c.run(args...)
	if sentAuth(p) != "Bearer "+tok.full {
		t.Error("credential from SDF_TOKEN_FILE was not sent")
	}

	d := newHost(t)
	home := writeCred(t, filepath.Join(d.home, ".config", "sdf", "credentials"), tok.full, 0o600)
	d.run(args...)
	if sentAuth(p) != "Bearer "+tok.full {
		t.Error("credential from ~/.config/sdf/credentials was not sent")
	}

	for _, tc := range []struct {
		h    *host
		path string
	}{{c, file}, {d, home}} {
		for _, mode := range []os.FileMode{0o640, 0o644} {
			writeCred(t, tc.path, tok.full, mode)
			r := tc.h.run(args...)
			if r.code == 0 {
				t.Errorf("%s with mode %o was accepted", tc.path, mode)
			}
			if sentAuth(p) != "" {
				t.Errorf("%s with mode %o was sent", tc.path, mode)
			}
		}
	}
}

func TestHookEmitSendsStoredCredential(t *testing.T) {
	h := newHost(t)
	tok := h.token("u", "alice")
	s := h.serve()
	p := newProxy(t, s.base)
	c := client(t, tok)
	c.env = append(c.env, "SDF_SERVER_URL="+p.url)
	r := c.runIn(commitLog("hook-session"), "hook", "emit", "git-commit", "--url", p.url+"/v1/logs")
	if r.code != 0 {
		t.Fatalf("hook emit exited %d: %s", r.code, r.all())
	}
	got, ok := find(p.take(), "POST", "/v1/logs")
	if !ok {
		t.Fatalf("hook emit sent nothing: %s", r.all())
	}
	if got.auth != "Bearer "+tok.full {
		t.Error("hook emit did not send the stored credential as a Bearer token")
	}
	if got.code < 200 || got.code >= 300 {
		t.Errorf("sdf-server answered hook emit with %d", got.code)
	}
	if n := count(t, openDB(t, h.db()), `SELECT COUNT(*) FROM records WHERE session_id='hook-session'`); n == 0 {
		t.Error("hook emit record did not reach sdf-server")
	}

	call(t, "GET", s.base+"/v1/decisions", tok.full, "")
	call(t, "POST", s.base+"/v1/logs", tok.full+"x", emptyLogs)
	_ = grpcExport(t, s.grpc, tok.full, nil)
	procs, _ := filepath.Glob("/proc/[0-9]*/cmdline")
	for _, f := range procs {
		if b, err := os.ReadFile(f); err == nil && bytes.Contains(b, []byte(tok.secret)) {
			t.Errorf("%s holds the token", f)
		}
	}
	s.stop()
	if strings.Contains(r.all()+s.log.String(), tok.secret) {
		t.Error("output holds the token")
	}
	for _, dir := range []string{filepath.Join(h.home, ".sdf", "log"), filepath.Join(c.home, ".sdf", "log")} {
		walk(t, dir, func(path string, b []byte) {
			if bytes.Contains(b, []byte(tok.secret)) {
				t.Errorf("%s holds the token", path)
			}
		})
	}
}

func TestSoloReceiverIsUnchanged(t *testing.T) {
	check := func(base string) {
		t.Helper()
		want(t, 200, "GET", base+"/health", "", "")
		want(t, 200, "POST", base+"/v1/traces", "", trace("solo-session"))
		if r := call(t, "GET", base+"/v1/decisions", "", ""); r.code != 404 {
			t.Errorf("solo GET /v1/decisions = %d, want 404", r.code)
		}
	}
	h := newHost(t)
	port := freePorts(t, 1)[0]
	s := &server{host: h, base: "http://127.0.0.1:" + port, log: &buf{}, done: make(chan struct{})}
	s.start(exec.Command(filepath.Join(binDir, "sdf"), "serve", "--port", port))
	waitTCP(t, s.base, s)
	check(s.base)
	s.stop()

	d := newHost(t)
	port = freePorts(t, 1)[0]
	d.ok("start", "--port", port)
	t.Cleanup(func() { d.run("stop") })
	base := "http://127.0.0.1:" + port
	waitTCP(t, base, nil)
	check(base)
	d.ok("stop")
}

func TestDocsDescribeAuth(t *testing.T) {
	for _, name := range []string{"docs/receiver.md", "CHANGELOG.md"} {
		b, err := os.ReadFile(filepath.Join("..", "..", name))
		if err != nil {
			t.Fatal(err)
		}
		text := string(b)
		i := strings.Index(text, "sdf token create")
		if i < 0 {
			t.Errorf("%s does not describe `sdf token create`", name)
			continue
		}
		if name == "docs/receiver.md" {
			for _, w := range []string{"SDF_TOKEN_FILE", "--tls-cert"} {
				if !strings.Contains(text, w) {
					t.Errorf("%s does not mention %s", name, w)
				}
			}
		}
		near := strings.ToLower(text[max(0, i-4000):min(len(text), i+4000)])
		if !strings.Contains(near, "upgrad") && !strings.Contains(near, "migrat") && !strings.Contains(near, "existing") {
			t.Errorf("%s does not say how an existing sdf-server user upgrades", name)
		}
	}
}

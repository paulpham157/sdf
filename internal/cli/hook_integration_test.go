//go:build !windows

package cli

import (
	"bytes"
	"crypto/sha256"
	"crypto/tls"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"log"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"

	"github.com/paulpham157/sdf/tests/authkit"
)

const integOTLP = "otlp-fallback-token"

type integReq struct{ path, auth, body string }

type integStub struct {
	url, port string
	mu        sync.Mutex
	got       []integReq
}

func startIntegStub(t *testing.T, pki *egressPKI) *integStub {
	t.Helper()
	s := &integStub{}
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		s.mu.Lock()
		s.got = append(s.got, integReq{r.URL.Path, r.Header.Get("Authorization"), string(b)})
		s.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, "{}")
	}))
	srv.Config.ErrorLog = log.New(io.Discard, "", 0)
	if pki != nil {
		srv.TLS = &tls.Config{Certificates: []tls.Certificate{pki.cert}}
		srv.StartTLS()
	} else {
		srv.Start()
	}
	t.Cleanup(srv.Close)
	s.url = srv.URL
	_, s.port, _ = net.SplitHostPort(srv.Listener.Addr().String())
	return s
}

func (s *integStub) take() []integReq {
	s.mu.Lock()
	defer s.mu.Unlock()
	got := s.got
	s.got = nil
	return got
}

func (s *integStub) one(t *testing.T, stderr string) integReq {
	t.Helper()
	got := s.take()
	if len(got) != 1 {
		t.Fatalf("server got %d hook payloads, want 1: %s", len(got), stderr)
	}
	return got[0]
}

func integUnset(t *testing.T, keys ...string) {
	t.Helper()
	for _, k := range keys {
		t.Setenv(k, "")
		os.Unsetenv(k)
	}
}

func integHome(t *testing.T) string {
	t.Helper()
	if _, err := os.Stat("/etc/sdf/client.json"); !errors.Is(err, fs.ErrNotExist) {
		t.Skip("/etc/sdf/client.json exists on this machine")
	}
	home := egressHome(t)
	integUnset(t, "SDF_TOKEN_FILE", "SDF_DB", "DBUS_SESSION_BUS_ADDRESS")
	return home
}

func integNoKeychain(t *testing.T) {
	t.Helper()
	if runtime.GOOS == "darwin" && exec.Command("/usr/bin/security", "find-generic-password", "-s", "sdf").Run() == nil {
		t.Skip("the macOS keychain holds an sdf entry")
	}
}

func integRun(args ...string) (code int, stdout, stderr string) {
	var o, e bytes.Buffer
	code = mainWith(args, &o, &e)
	return code, o.String(), e.String()
}

func integOK(t *testing.T, args ...string) string {
	t.Helper()
	code, out, errOut := integRun(args...)
	if code != 0 {
		t.Fatalf("sdf %s exited %d: %s%s", strings.Join(args, " "), code, out, errOut)
	}
	return out
}

func integToken(t *testing.T) string {
	t.Helper()
	code, out, errOut := integRun("token", "create", "--kind", "a", "--user", "alice")
	if code != 0 {
		t.Fatalf("sdf token create exited %d: %s", code, errOut)
	}
	tok, err := authkit.FindToken(out)
	if err != nil {
		t.Fatal(err)
	}
	return tok
}

func integCred(t *testing.T, path, body string, mode os.FileMode) string {
	t.Helper()
	egressWrite(t, path, body, mode)
	if err := os.Chmod(path, mode); err != nil {
		t.Fatal(err)
	}
	return path
}

func integTokenFile(t *testing.T, tok string) {
	t.Helper()
	t.Setenv("SDF_TOKEN_FILE", integCred(t, filepath.Join(t.TempDir(), "cred"), tok+"\n", 0o600))
}

func integHomeCred(home string) string {
	return filepath.Join(home, ".config", "sdf", "credentials")
}

var integKinds = []string{"git-commit", "session"}

func integEmit(t *testing.T, kind, local string) string {
	t.Helper()
	target, body := local+"/v1/logs", egressCommit()
	if kind == "session" {
		target, body = local+"/v1/sessions", `{"tool":"pi","session_id":"integ-session","edge":"open"}`
	}
	withEmitStdin(t, body)
	code, _, errOut := integRun("hook", "emit", kind, "--url", target)
	if code != 0 {
		t.Fatalf("sdf hook emit %s exited %d: %s", kind, code, errOut)
	}
	return errOut
}

func integLocal(t *testing.T) string {
	t.Helper()
	return "http://" + closedLoopbackAddr(t)
}

func integWantAuth(t *testing.T, got integReq, tok, what string) {
	t.Helper()
	want := ""
	if tok != "" {
		want = "Bearer " + tok
	}
	if got.auth != want {
		t.Errorf("hook payload Authorization is not %s (header present: %v, OTLP token: %v)", what, got.auth != "", got.auth == "Bearer "+integOTLP)
	}
}

func TestIntegrateHookSendsStoredCredential(t *testing.T) {
	integHome(t)
	tok := integToken(t)
	sources := []struct {
		name  string
		store func(t *testing.T, home string)
	}{
		{"SDF_TOKEN_FILE", func(t *testing.T, _ string) { integTokenFile(t, tok) }},
		{"home credentials", func(t *testing.T, home string) {
			integNoKeychain(t)
			integCred(t, integHomeCred(home), tok+"\n", 0o600)
		}},
		{"keychain", func(t *testing.T, _ string) {
			if runtime.GOOS != "linux" {
				t.Skip("only the Linux keychain lookup can be faked")
			}
			bin := t.TempDir()
			integCred(t, filepath.Join(bin, "secret-tool"), "#!/bin/sh\nprintf '%s' '"+tok+"'\n", 0o700)
			t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
			t.Setenv("DBUS_SESSION_BUS_ADDRESS", "unix:path="+filepath.Join(bin, "bus"))
		}},
	}
	for _, src := range sources {
		for _, kind := range integKinds {
			for _, fallback := range []bool{false, true} {
				name := src.name + "/" + kind
				if fallback {
					name += "/over SDF_OTLP_TOKEN"
				}
				t.Run(name, func(t *testing.T) {
					home := integHome(t)
					src.store(t, home)
					srv := startIntegStub(t, nil)
					t.Setenv("SDF_SERVER_URL", srv.url)
					if fallback {
						t.Setenv("SDF_OTLP_TOKEN", integOTLP)
					}
					got := srv.one(t, integEmit(t, kind, integLocal(t)))
					integWantAuth(t, got, tok, "the stored credential")
					if got.path != "/v1/logs" {
						t.Errorf("%s went to %s, want /v1/logs", kind, got.path)
					}
					if kind == "session" && (!strings.Contains(got.body, `"resourceLogs"`) || !egressHas(t, got.body, "sdf.session")) {
						t.Errorf("session payload is not an OTLP sdf.session log: %s", got.body)
					}
				})
			}
		}
	}
}

func TestIntegrateHookRefusesInvalidCredential(t *testing.T) {
	integHome(t)
	tok := integToken(t)
	cases := []struct {
		name  string
		store func(t *testing.T, home string)
	}{
		{"missing SDF_TOKEN_FILE", func(t *testing.T, _ string) {
			t.Setenv("SDF_TOKEN_FILE", filepath.Join(t.TempDir(), "absent"))
		}},
		{"SDF_TOKEN_FILE mode 0644", func(t *testing.T, _ string) {
			t.Setenv("SDF_TOKEN_FILE", integCred(t, filepath.Join(t.TempDir(), "cred"), tok+"\n", 0o644))
		}},
		{"empty SDF_TOKEN_FILE", func(t *testing.T, _ string) {
			t.Setenv("SDF_TOKEN_FILE", integCred(t, filepath.Join(t.TempDir(), "cred"), "", 0o600))
		}},
		{"home credentials mode 0644", func(t *testing.T, home string) {
			integNoKeychain(t)
			integCred(t, integHomeCred(home), tok+"\n", 0o644)
		}},
		{"empty home credentials", func(t *testing.T, home string) {
			integNoKeychain(t)
			integCred(t, integHomeCred(home), "", 0o600)
		}},
	}
	for _, c := range cases {
		for _, kind := range integKinds {
			t.Run(c.name+"/"+kind, func(t *testing.T) {
				home := integHome(t)
				c.store(t, home)
				srv := startIntegStub(t, nil)
				t.Setenv("SDF_SERVER_URL", srv.url)
				t.Setenv("SDF_OTLP_TOKEN", integOTLP)
				stderr := strings.TrimSpace(integEmit(t, kind, integLocal(t)))
				if n := len(srv.take()); n != 0 {
					t.Errorf("invalid stored credential: server got %d payloads, want 0", n)
				}
				if stderr == "" || strings.Contains(stderr, "\n") {
					t.Errorf("invalid stored credential: stderr %q, want one line", strings.ReplaceAll(stderr, tok, "<token>"))
				}
			})
		}
	}
}

func TestIntegrateHookWithoutStoredCredential(t *testing.T) {
	for _, kind := range integKinds {
		for _, mode := range []string{"none", "SDF_OTLP_TOKEN", "SDF_OTLP_TOKEN_FILE"} {
			t.Run(kind+"/"+mode, func(t *testing.T) {
				integHome(t)
				integNoKeychain(t)
				want := integOTLP
				switch mode {
				case "none":
					want = ""
				case "SDF_OTLP_TOKEN":
					t.Setenv(mode, integOTLP)
				default:
					t.Setenv(mode, integCred(t, filepath.Join(t.TempDir(), "otlp"), integOTLP+"\n", 0o600))
				}
				srv := startIntegStub(t, nil)
				t.Setenv("SDF_SERVER_URL", srv.url)
				integWantAuth(t, srv.one(t, integEmit(t, kind, integLocal(t))), want, mode)
			})
		}
	}
}

func TestIntegrateHookKeepsCredentialWithoutServer(t *testing.T) {
	integHome(t)
	tok := integToken(t)
	for _, kind := range integKinds {
		for _, fallback := range []string{"", integOTLP} {
			t.Run(kind+"/"+fallback, func(t *testing.T) {
				home := integHome(t)
				integTokenFile(t, tok)
				integCred(t, integHomeCred(home), tok+"\n", 0o600)
				t.Setenv("SDF_OTLP_TOKEN", fallback)
				local := startIntegStub(t, nil)
				integWantAuth(t, local.one(t, integEmit(t, kind, local.url)), fallback, "the OTLP fallback")
			})
		}
	}
}

func integConfigPath(home string) string {
	return filepath.Join(home, ".sdf", "config", "client.json")
}

func integReadConfig(t *testing.T, home string) map[string]string {
	t.Helper()
	b, err := os.ReadFile(integConfigPath(home))
	if err != nil {
		t.Fatal(err)
	}
	var doc map[string]any
	if err := json.Unmarshal(b, &doc); err != nil {
		t.Fatalf("client.json does not parse: %v", err)
	}
	out := map[string]string{}
	for _, k := range []string{"server_url", "ca_file", "spki_pin"} {
		out[k], _ = doc[k].(string)
	}
	return out
}

func TestIntegrateInitLocalhost(t *testing.T) {
	t.Run("http localhost is stored as 127.0.0.1", func(t *testing.T) {
		home := integHome(t)
		integOK(t, "init", "--server", "http://localhost:4318")
		if got := integReadConfig(t, home)["server_url"]; got != "http://127.0.0.1:4318" {
			t.Errorf("server_url = %q, want http://127.0.0.1:4318", got)
		}
	})
	t.Run("http 127.0.0.2 is refused", func(t *testing.T) {
		integHome(t)
		code, out, errOut := integRun("init", "--server", "http://127.0.0.2:4318")
		if code != 2 || !strings.Contains(strings.ToLower(out+errOut), "https") {
			t.Errorf("sdf init --server http://127.0.0.2:4318 = %d %q, want exit 2 naming https", code, out+errOut)
		}
	})
	t.Run("https localhost is kept", func(t *testing.T) {
		home := integHome(t)
		integOK(t, "init", "--server", "https://localhost:4318")
		if got := integReadConfig(t, home)["server_url"]; got != "https://localhost:4318" {
			t.Errorf("server_url = %q, want https://localhost:4318", got)
		}
	})
}

func TestIntegrateHookLocalhost(t *testing.T) {
	for _, source := range []string{"SDF_SERVER_URL", "client.json"} {
		t.Run(source, func(t *testing.T) {
			home := integHome(t)
			integTokenFile(t, integToken(t))
			srv := startIntegStub(t, nil)
			target := "http://localhost:" + srv.port
			if source == "client.json" {
				egressConfig(t, home, map[string]string{"server_url": target})
			} else {
				t.Setenv(source, target)
			}
			got := srv.one(t, integEmit(t, "git-commit", integLocal(t)))
			if got.path != "/v1/logs" {
				t.Errorf("payload went to %s, want /v1/logs", got.path)
			}
		})
	}
}

func TestIntegrateInitKeepsTrust(t *testing.T) {
	pki := newEgressPKI(t, "127.0.0.1")
	const a, b = "https://a.example.com:4318", "https://b.example.com:4318"
	for _, c := range []struct {
		name, stored, arg string
		keep              bool
	}{
		{"same server", a, a, true},
		{"stored trailing slash", a + "/", a, true},
		{"argument trailing slash", a, a + "/", true},
		{"no stored server", "", a, true},
		{"other server", b, a, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			home := integHome(t)
			cfg := map[string]string{"ca_file": pki.caFile, "spki_pin": pki.pin}
			if c.stored != "" {
				cfg["server_url"] = c.stored
			}
			egressConfig(t, home, cfg)
			integOK(t, "init", "--server", c.arg)
			got := integReadConfig(t, home)
			if strings.TrimSuffix(got["server_url"], "/") != a {
				t.Errorf("server_url = %q, want %q", got["server_url"], a)
			}
			wantCA, wantPin := "", ""
			if c.keep {
				wantCA, wantPin = pki.caFile, pki.pin
			}
			if got["ca_file"] != wantCA {
				t.Errorf("ca_file = %q, want %q", got["ca_file"], wantCA)
			}
			if got["spki_pin"] != wantPin {
				t.Errorf("spki_pin = %q, want %q", got["spki_pin"], wantPin)
			}
		})
	}
	t.Run("unparsable file", func(t *testing.T) {
		home := integHome(t)
		egressWrite(t, integConfigPath(home), `{"server_url": `, 0o600)
		integOK(t, "init", "--server", a)
		if got := integReadConfig(t, home)["server_url"]; got != a {
			t.Errorf("server_url = %q, want %q", got, a)
		}
	})
}

var integRemote = [][]string{
	{"summary"},
	{"decision", "list"},
	{"decision", "brief"},
	{"decision", "add", "--id", "integ-remote", "--statement", "remote choice", "--status", "decision"},
	{"decision", "link", "--relation", "constrains", "--from", "decision:integ-remote", "--to", "decision:integ-local"},
	{"sync", "push"},
}

func integRemoteHome(t *testing.T, tok string) string {
	t.Helper()
	home := integHome(t)
	t.Chdir(home)
	integTokenFile(t, tok)
	integOK(t, "decision", "add", "--id", "integ-local", "--statement", "local choice", "--status", "decision")
	return home
}

func integTrust(t *testing.T, home, source, server, ca, pin string) {
	t.Helper()
	integUnset(t, "SDF_SERVER_URL", "SDF_CA_FILE", "SDF_SPKI_PIN")
	if err := os.Remove(integConfigPath(home)); err != nil && !errors.Is(err, fs.ErrNotExist) {
		t.Fatal(err)
	}
	cfg := map[string]string{}
	for _, f := range [][3]string{{"server_url", "SDF_SERVER_URL", server}, {"ca_file", "SDF_CA_FILE", ca}, {"spki_pin", "SDF_SPKI_PIN", pin}} {
		switch {
		case f[2] == "":
		case source == "env":
			t.Setenv(f[1], f[2])
		default:
			cfg[f[0]] = f[2]
		}
	}
	if len(cfg) > 0 {
		egressConfig(t, home, cfg)
	}
}

func integCall(cmd []string, flag string) string {
	args := append([]string(nil), cmd...)
	if flag != "" {
		args = append(args, "--server", flag)
	}
	_, out, errOut := integRun(args...)
	return strings.TrimSpace(out + errOut)
}

func integReached(t *testing.T, what string, s *integStub, want bool, out string) {
	t.Helper()
	if got := len(s.take()) > 0; got != want {
		t.Errorf("%s: server reached = %v, want %v: %s", what, got, want, out)
	}
}

func TestIntegrateRemoteTrust(t *testing.T) {
	integHome(t)
	tok := integToken(t)
	pki := newEgressPKI(t, "127.0.0.1")
	sum := sha256.Sum256([]byte("another key"))
	wrong := base64.StdEncoding.EncodeToString(sum[:])
	srv, other := startIntegStub(t, pki), startIntegStub(t, pki)
	for _, cmd := range integRemote {
		t.Run(strings.Join(cmd[:min(2, len(cmd))], " "), func(t *testing.T) {
			home := integRemoteHome(t, tok)
			for _, source := range []string{"file", "env"} {
				for _, c := range []struct {
					name, pin, flag string
					want            bool
				}{
					{"ca", "", "", true},
					{"pin", pki.pin, "", true},
					{"wrong pin", wrong, "", false},
					{"--server same", pki.pin, srv.url, true},
					{"--server same wrong pin", wrong, srv.url, false},
					{"--server other", "", other.url, false},
				} {
					srv.take()
					other.take()
					integTrust(t, home, source, srv.url, pki.caFile, c.pin)
					out := integCall(cmd, c.flag)
					what := source + " " + c.name
					integReached(t, what, srv, c.want, out)
					integReached(t, what+" (other server)", other, false, out)
				}
			}
		})
	}
}

func TestIntegrateRemoteConfigOrder(t *testing.T) {
	integHome(t)
	tok := integToken(t)
	pki := newEgressPKI(t, "127.0.0.1")
	file, env, flag := startIntegStub(t, pki), startIntegStub(t, pki), startIntegStub(t, nil)
	for _, cmd := range integRemote {
		t.Run(strings.Join(cmd[:min(2, len(cmd))], " "), func(t *testing.T) {
			home := integRemoteHome(t, tok)
			check := func(what, arg string, want *integStub) {
				t.Helper()
				out := integCall(cmd, arg)
				for _, s := range []*integStub{file, env, flag} {
					integReached(t, what+" "+s.url, s, s == want, out)
				}
			}
			integTrust(t, home, "file", file.url, pki.caFile, "")
			check("client.json", "", file)
			t.Setenv("SDF_SERVER_URL", file.url)
			check("same server from the environment", "", file)
			check("--server over both", flag.url, flag)
			t.Setenv("SDF_SERVER_URL", env.url)
			check("environment names another server", "", nil)
			t.Setenv("SDF_CA_FILE", pki.caFile)
			check("environment over client.json", "", env)
			check("--server over the environment", flag.url, flag)
		})
	}
}

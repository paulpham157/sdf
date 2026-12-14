package setup

import (
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

// authServer records the Authorization header of every request.
func authServer(t *testing.T) (*httptest.Server, func() []string) {
	t.Helper()
	var mu sync.Mutex
	var seen []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		seen = append(seen, r.Header.Get("Authorization"))
		mu.Unlock()
		w.WriteHeader(200)
	}))
	t.Cleanup(srv.Close)
	return srv, func() []string {
		mu.Lock()
		defer mu.Unlock()
		out := append([]string(nil), seen...)
		seen = nil
		return out
	}
}

// hookEnv is the environment without receiver tokens or Grok's markers.
func hookEnv(extra ...string) []string {
	var out []string
	for _, item := range os.Environ() {
		key, _, _ := strings.Cut(item, "=")
		switch key {
		case "SDF_OTLP_TOKEN", "SDF_OTLP_TOKEN_FILE", "GROK_HOOK_EVENT", "GROK_SESSION_ID",
			"CLAUDE_CODE_SESSION_ID", "QWEN_CODE_SESSION_ID":
			continue
		}
		out = append(out, item)
	}
	return append(out, extra...)
}

func TestSessionHooksSendTheReceiverTokenFromTheEnvironment(t *testing.T) {
	const token = "tok-7f3a9c"
	file := filepath.Join(t.TempDir(), "otlp-token")
	if err := os.WriteFile(file, []byte("  "+token+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	srv, seen := authServer(t)
	url := srv.URL + "/v1/sessions"
	in := `{"session_id":"s1","sessionId":"s1","thread_id":"s1","source":"startup"}`
	for name, command := range map[string]string{
		"claude-code": claudeHooks(url)["SessionStart"],
		"codex":       codexHookCommands(url)["SessionStart"],
		"grok":        grokSessionHookCommand("open", url),
	} {
		if strings.Contains(command, token) {
			t.Fatalf("%s: command contains the token", name)
		}
		for _, tc := range []struct {
			env  []string
			want string
		}{
			{hookEnv("SDF_OTLP_TOKEN=" + token), "Bearer " + token},
			{hookEnv("SDF_OTLP_TOKEN_FILE=" + file), "Bearer " + token},
			// Both set: sdf serve refuses to start, so the hook sends nothing.
			{hookEnv("SDF_OTLP_TOKEN="+token, "SDF_OTLP_TOKEN_FILE=/nonexistent"), ""},
			{hookEnv("SDF_OTLP_TOKEN_FILE=/nonexistent"), ""},
			{hookEnv(), ""},
		} {
			cmd := exec.Command("sh", "-c", command)
			cmd.Env = tc.env
			cmd.Stdin = strings.NewReader(in)
			if out, err := cmd.CombinedOutput(); err != nil {
				t.Fatalf("%s: %v %s", name, err, out)
			}
			got := seen()
			if len(got) != 1 || got[0] != tc.want {
				t.Fatalf("%s with %v: Authorization %q, want %q", name, tc.env[len(tc.env)-1:], got, tc.want)
			}
		}
	}
}

func TestGitHookSendsTheReceiverTokenFromTheEnvironment(t *testing.T) {
	isolateGit(t)
	t.Setenv("SDF_OTLP_TOKEN", "")
	t.Setenv("SDF_OTLP_TOKEN_FILE", "")
	const token = "git-tok-41b2"
	file := filepath.Join(t.TempDir(), "otlp-token")
	if err := os.WriteFile(file, []byte(token+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	dir := testRepo(t)
	srv, seen := authServer(t)
	if _, err := InstallGitHooks(dir, endpointOf(t, srv)); err != nil {
		t.Fatal(err)
	}
	id := "0199a1b2-c3d4-7e5f-8a9b-0c1d2e3f4a5b"
	for _, tc := range []struct {
		env  string
		want string
	}{
		{"SDF_OTLP_TOKEN=" + token, "Bearer " + token},
		{"SDF_OTLP_TOKEN_FILE=" + file, "Bearer " + token},
		{"SDF_OTLP_TOKEN=", ""},
		{"SDF_OTLP_TOKEN=  " + token + " ", "Bearer " + token},
	} {
		commitIn(t, dir, "c", "GROK_SESSION_ID="+id, tc.env)
		if got := seen(); len(got) != 1 || got[0] != tc.want {
			t.Fatalf("%s: Authorization %q, want %q", tc.env, got, tc.want)
		}
	}
	// Both set: no token, and the commit prints why (git passes the hook's
	// stderr through).
	crlf := filepath.Join(t.TempDir(), "crlf")
	if err := os.WriteFile(crlf, []byte("\r\n "+token+" \r\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	commitIn(t, dir, "c", "GROK_SESSION_ID="+id, "SDF_OTLP_TOKEN_FILE="+crlf)
	if got := seen(); len(got) != 1 || got[0] != "Bearer "+token {
		t.Fatalf("CRLF token file: Authorization %q", got)
	}
	cmd := exec.Command("git", "-C", dir, "commit", "--allow-empty", "-m", "both")
	cmd.Env = gitEnv("GROK_SESSION_ID="+id, "SDF_OTLP_TOKEN="+token, "SDF_OTLP_TOKEN_FILE="+file)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("commit: %v %s", err, out)
	}
	if got := seen(); len(got) != 1 || got[0] != "" {
		t.Fatalf("both set: Authorization %q, want none", got)
	}
	if !strings.Contains(string(out), "are both set") {
		t.Fatalf("both set: no warning in %q", out)
	}
	hooks := hooksPath(t, dir)
	for _, name := range []string{"post-commit", "post-rewrite", "prepare-commit-msg"} {
		body, err := os.ReadFile(filepath.Join(hooks, name))
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(body), token) {
			t.Fatalf("%s contains the token", name)
		}
	}
}

// The Pi extension posts through sdf hook emit. node runs the generated
// module, and a stub sdf records the arguments and the environment the
// child inherited. The token is not in the file or on the argument list.
func TestJSHooksSendTheReceiverToken(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node is not installed")
	}
	dir := t.TempDir()
	module := filepath.Join(dir, "pi.mjs")
	if err := os.WriteFile(module, []byte(piExtension("http://127.0.0.1:1/v1/sessions")), 0o600); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(piExtension("http://127.0.0.1:1/v1/sessions"), "js-tok") {
		t.Fatal("pi extension contains the token")
	}
	bin := filepath.Join(dir, "bin")
	if err := os.Mkdir(bin, 0o700); err != nil {
		t.Fatal(err)
	}
	record := filepath.Join(dir, "record")
	stub := "#!/bin/sh\nprintf '%s\\n' \"$@\" > " + shQuote(record) + "\nprintf '%s\\n' \"SDF_OTLP_TOKEN=${SDF_OTLP_TOKEN-}\" >> " + shQuote(record) + "\nprintf '%s\\n' \"SDF_OTLP_TOKEN_FILE=${SDF_OTLP_TOKEN_FILE-}\" >> " + shQuote(record) + "\n"
	if err := os.WriteFile(filepath.Join(bin, "sdf"), []byte(stub), 0o700); err != nil {
		t.Fatal(err)
	}
	driver := filepath.Join(dir, "run.mjs")
	script := `const mod = await import(process.argv[2])
const handlers = {}
mod.default({ sessionManager: { getSessionId: () => "s1" }, on: (name, fn) => { handlers[name] = fn } })
handlers.session_start({ reason: "startup" })
`
	if err := os.WriteFile(driver, []byte(script), 0o600); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(dir, "tok")
	if err := os.WriteFile(file, []byte("js-tok\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		env      []string
		wantTok  string
		wantFile string
	}{
		{[]string{"SDF_OTLP_TOKEN=js-tok"}, "js-tok", ""},
		{[]string{"SDF_OTLP_TOKEN=  js-tok \t"}, "  js-tok \t", ""},
		{[]string{"SDF_OTLP_TOKEN_FILE=" + file}, "", file},
		{[]string{"SDF_OTLP_TOKEN="}, "", ""},
		{[]string{"SDF_OTLP_TOKEN=js-tok", "SDF_OTLP_TOKEN_FILE=" + file}, "js-tok", file},
	} {
		_ = os.Remove(record)
		cmd := exec.Command(node, driver, module)
		cmd.Env = hookEnv(append(tc.env, "PATH="+bin)...)
		var stderr strings.Builder
		cmd.Stderr = &stderr
		if out, err := cmd.Output(); err != nil {
			t.Fatalf("%v: %v %s", tc.env, err, out)
		}
		body, err := os.ReadFile(record)
		if err != nil {
			t.Fatal(err)
		}
		lines := strings.Split(strings.TrimRight(string(body), "\n"), "\n")
		if len(lines) != 7 || lines[0] != "hook" || lines[1] != "emit" || lines[2] != "session" || lines[3] != "--url" || lines[4] != "http://127.0.0.1:1/v1/sessions" {
			t.Fatalf("%v: args %q", tc.env, lines)
		}
		for _, line := range lines[:5] {
			if strings.Contains(line, "js-tok") {
				t.Fatalf("%v: token on the argument list %q", tc.env, lines)
			}
		}
		if lines[5] != "SDF_OTLP_TOKEN="+tc.wantTok || lines[6] != "SDF_OTLP_TOKEN_FILE="+tc.wantFile {
			t.Fatalf("%v: inherited %q", tc.env, lines[5:])
		}
		if stderr.Len() != 0 {
			t.Fatalf("%v: stderr %q", tc.env, stderr.String())
		}
	}
}

func TestHooksNeverSendTheTokenToANonLoopbackHost(t *testing.T) {
	for u, want := range map[string]bool{
		"http://127.0.0.1:4318/v1/sessions":         true,
		"http://127.8.9.10:4318/v1/sessions":        true,
		"http://localhost:4318/v1/sessions":         true,
		"http://LOCALHOST:4318/v1/sessions":         true,
		"http://[::1]:4318/v1/sessions":             true,
		"http://10.0.0.5:4318/v1/sessions":          false,
		"http://collector.example:4318/v1/sessions": false,
		"http://localhost.example:4318/v1/sessions": false,
		"http://[::2]:4318/v1/sessions":             false,
		"https://127.0.0.1:4318/v1/sessions":        false,
		"not a url":                                 false,
	} {
		if got := loopbackURL(u); got != want {
			t.Errorf("loopbackURL(%q) = %v, want %v", u, got, want)
		}
	}
	remote := "http://collector.example:4318/v1/sessions"
	for name, text := range map[string]string{
		"claude-code": claudeHooks(remote)["SessionStart"],
		"codex":       codexHookCommands(remote)["SessionStart"],
		"grok":        grokHooks(remote),
		"pi":          piExtension(remote),
	} {
		if strings.Contains(text, "SDF_OTLP_TOKEN") || strings.Contains(text, "Bearer") {
			t.Errorf("%s hook for a non-loopback host reads or sends the token:\n%s", name, text)
		}
	}
	local := "http://127.0.0.1:4318/v1/sessions"
	for name, text := range map[string]string{
		"claude-code": claudeHooks(local)["SessionStart"],
		"grok":        grokHooks(local),
		"pi":          piExtension(local),
	} {
		if strings.Contains(text, "SDF_OTLP_TOKEN") || strings.Contains(text, "Bearer") {
			t.Errorf("%s hook source still names the token:\n%s", name, text)
		}
		if !strings.Contains(text, "hook") || !strings.Contains(text, "emit") {
			t.Errorf("%s hook does not call sdf hook emit:\n%s", name, text)
		}
	}
	if note := hookTokenNoteFor(Endpoint{Host: "collector.example", HTTPPort: 4318}); !strings.Contains(note, "sends nothing") {
		t.Errorf("note %q", note)
	}
	if note := hookTokenNoteFor(Endpoint{Host: "127.0.0.1", HTTPPort: 4318}); note != hookTokenNote {
		t.Errorf("note %q", note)
	}
}

// The hooks trim a token the way sdf serve does (strings.TrimSpace): the
// ends only. A token with an inner space reaches the receiver as it is, a
// CRLF file works, and with both variables set no token is sent and a
// warning names why.
func TestHookTokensAreTrimmedLikeSdfServe(t *testing.T) {
	dir := t.TempDir()
	write := func(name, body string) string {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		return p
	}
	crlf := write("crlf", "\r\n  tok-crlf \r\n")
	inner := write("inner", "tok with space\n")
	bare := write("bare", "tok-bare")
	srv, seen := authServer(t)
	url := srv.URL + "/v1/sessions"
	in := `{"session_id":"s1","sessionId":"s1","source":"startup"}`
	cases := []struct {
		env        []string
		want       string
		wantStderr bool
	}{
		{hookEnv("SDF_OTLP_TOKEN=\t tok-env  \n"), "Bearer tok-env", false},
		{hookEnv("SDF_OTLP_TOKEN=a b"), "Bearer a b", false},
		{hookEnv("SDF_OTLP_TOKEN_FILE=" + crlf), "Bearer tok-crlf", false},
		{hookEnv("SDF_OTLP_TOKEN_FILE=" + inner), "Bearer tok with space", false},
		{hookEnv("SDF_OTLP_TOKEN_FILE=" + bare), "Bearer tok-bare", false},
		{hookEnv("SDF_OTLP_TOKEN=x", "SDF_OTLP_TOKEN_FILE="+bare), "", true},
		{hookEnv("SDF_OTLP_TOKEN=   ", "SDF_OTLP_TOKEN_FILE="+bare), "Bearer tok-bare", false},
		{hookEnv("SDF_OTLP_TOKEN_FILE=" + filepath.Join(dir, "missing")), "", false},
	}
	for name, command := range map[string]string{
		"claude-code": claudeHooks(url)["SessionStart"],
		"grok":        grokSessionHookCommand("open", url),
	} {
		for _, tc := range cases {
			cmd := exec.Command("sh", "-c", command)
			cmd.Env = tc.env
			cmd.Stdin = strings.NewReader(in)
			var stderr strings.Builder
			cmd.Stderr = &stderr
			if err := cmd.Run(); err != nil {
				t.Fatalf("%s: %v %s", name, err, stderr.String())
			}
			got := seen()
			if len(got) != 1 || got[0] != tc.want {
				t.Errorf("%s with %q: Authorization %q, want %q", name, tc.env[len(tc.env)-2:], got, tc.want)
			}
			if warned := strings.Contains(stderr.String(), "both set"); warned != tc.wantStderr {
				t.Errorf("%s: stderr %q", name, stderr.String())
			}
			if !tc.wantStderr && stderr.Len() != 0 {
				t.Errorf("%s: unexpected stderr %q", name, stderr.String())
			}
		}
	}
}

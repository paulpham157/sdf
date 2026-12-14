package setup

import (
	"encoding/json"
	"io/fs"
	"net"
	neturl "net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
)

var sessionURLPattern = regexp.MustCompile(`http://[^\s'"\\]+/v1/sessions`)

// sessionURLs returns every session URL under the given roots.
func sessionURLs(t *testing.T, roots ...string) []string {
	t.Helper()
	var urls []string
	for _, root := range roots {
		err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() {
				return err
			}
			body, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			urls = append(urls, sessionURLPattern.FindAllString(string(body), -1)...)
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	return urls
}

// sdf hook emit posts only to the literal hosts 127.0.0.1 and [::1]. A hook
// that init writes for localhost or another 127/8 address has to name one of
// them, or the hook posts nothing.
func TestInitWritesSessionHooksThatSdfHookEmitAccepts(t *testing.T) {
	for _, host := range []string{"localhost", "LOCALHOST", "localhost.", "127.0.0.1", "127.0.0.2", "127.8.9.10", "::1", "[::1]"} {
		for _, agent := range []string{"claude-code", "codex", "grok", "pi"} {
			home := t.TempDir()
			project := t.TempDir()
			res, err := Run(Request{Agent: agent, Home: home, ProjectDir: project, Write: true, Endpoint: Endpoint{Host: host, HTTPPort: 4318}})
			if err != nil {
				t.Fatalf("%s --host %s: %v", agent, host, err)
			}
			urls := sessionURLs(t, home, project)
			if len(urls) == 0 {
				t.Fatalf("%s --host %s wrote no session URL\n%s", agent, host, res.Text)
			}
			for _, raw := range urls {
				parsed, err := neturl.Parse(raw)
				if err != nil {
					t.Fatal(err)
				}
				if got := parsed.Hostname(); got != "127.0.0.1" && got != "::1" {
					t.Errorf("%s --host %s wrote %s; sdf hook emit posts only to 127.0.0.1 or [::1]", agent, host, raw)
				}
			}
		}
	}
}

// The hook init writes for --host localhost reaches a receiver on loopback.
func TestSessionHookForHostLocalhostPosts(t *testing.T) {
	srv, seen := authServer(t)
	_, portText, err := net.SplitHostPort(strings.TrimPrefix(srv.URL, "http://"))
	if err != nil {
		t.Fatal(err)
	}
	port, err := strconv.Atoi(portText)
	if err != nil {
		t.Fatal(err)
	}
	home := t.TempDir()
	grokHome := filepath.Join(home, "grok")
	if _, err := Run(Request{Agent: "grok", Home: home, GrokHome: grokHome, Write: true, Endpoint: Endpoint{Host: "localhost", HTTPPort: port}}); err != nil {
		t.Fatal(err)
	}
	command := grokSessionHookCommandFromFile(t, filepath.Join(grokHome, "hooks", "sdf-session.json"))
	cmd := exec.Command("sh", "-c", command)
	cmd.Env = hookEnv()
	cmd.Stdin = strings.NewReader(`{"sessionId":"s-localhost"}`)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("%v %s", err, out)
	}
	if got := seen(); len(got) != 1 {
		t.Fatalf("the hook for --host localhost made %d posts, want 1", len(got))
	}
}

// Rollback rebuilds the hook it removes from the same request, so it has to
// build the same URL init wrote.
func TestRollbackRemovesTheSessionHookWrittenForLocalhost(t *testing.T) {
	home := t.TempDir()
	grokHome := filepath.Join(home, "grok")
	req := Request{Agent: "grok", Home: home, GrokHome: grokHome, Write: true, Endpoint: Endpoint{Host: "localhost", HTTPPort: 4318}}
	if _, err := Run(req); err != nil {
		t.Fatal(err)
	}
	hook := filepath.Join(grokHome, "hooks", "sdf-session.json")
	if _, err := os.Stat(hook); err != nil {
		t.Fatal(err)
	}
	res, err := Rollback(req)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(hook); !os.IsNotExist(err) {
		t.Fatalf("rollback left %s (err %v)\n%s", hook, err, res.Text)
	}
}

// Session hooks send nothing, and no token, to any host other than 127.0.0.1
// or [::1]. The init note says that for a non-loopback host and stays the
// plain token note for hosts the hook rewrites to 127.0.0.1.
func TestHookTokenNoteMatchesWhatTheHookDoes(t *testing.T) {
	for _, host := range []string{"collector.example", "10.0.0.5", "::2"} {
		note := hookTokenNoteFor(Endpoint{Host: host, HTTPPort: 4318})
		if !strings.Contains(note, "sends nothing") || !strings.Contains(note, "127.0.0.1") || !strings.Contains(note, "[::1]") {
			t.Errorf("host %s: note %q does not say the hook sends nothing there", host, note)
		}
		if strings.Contains(note, "without a token") || strings.Contains(note, "posts to") {
			t.Errorf("host %s: note %q still says the hook posts", host, note)
		}
	}
	for _, host := range []string{"localhost", "127.0.0.1", "127.0.0.2", "::1"} {
		if note := hookTokenNoteFor(Endpoint{Host: host, HTTPPort: 4318}); note != hookTokenNote {
			t.Errorf("host %s: note %q", host, note)
		}
	}
}

func grokSessionHookCommandFromFile(t *testing.T, path string) string {
	t.Helper()
	body, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Hooks map[string][]struct {
			Hooks []struct {
				Command string `json:"command"`
			} `json:"hooks"`
		} `json:"hooks"`
	}
	if err := json.Unmarshal(body, &doc); err != nil {
		t.Fatal(err)
	}
	start := doc.Hooks["SessionStart"]
	if len(start) == 0 || len(start[0].Hooks) == 0 {
		t.Fatalf("%s has no SessionStart command", path)
	}
	return start[0].Hooks[0].Command
}

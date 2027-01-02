package cli_test

import (
	"strings"
	"testing"
)

// A new user on macOS and Linux starts and stops the receiver with the
// daemon commands. sdf serve stays the foreground command, including for
// the Windows user path.
func TestQuickstartLeadsWithStartAndStop(t *testing.T) {
	for _, doc := range []struct {
		name, path string
	}{
		{"README Quickstart", "README.md"},
		{"docs/index.md Quickstart", "docs/index.md"},
	} {
		section := markdownSection(t, repoFile(t, doc.path), "## Quickstart")
		for _, want := range []string{"sdf install", "sdf start", "sdf status", "sdf stop"} {
			if !strings.Contains(section, want) {
				t.Errorf("%s lacks %q", doc.name, want)
			}
		}
		if !strings.Contains(section, "macOS") || !strings.Contains(section, "Linux") {
			t.Errorf("%s does not tell a new user on macOS and Linux which command to run", doc.name)
		}
		if got := firstReceiverCommand(section); got != "sdf start" {
			t.Errorf("%s starts the receiver with %q, want sdf start", doc.name, got)
		}
		assertWindowsLinesKeepServe(t, doc.name, section)
	}
}

func TestMissingCommandLeadsWithStart(t *testing.T) {
	out := run(t)
	if out.code != 2 {
		t.Fatalf("missing command: exit %d, want 2\nstderr=%q", out.code, out.stderr)
	}
	if strings.Contains(out.stderr, "Start with sdf serve") {
		t.Fatalf("missing-command line still says Start with sdf serve:\n%s", out.stderr)
	}
	for _, want := range []string{"sdf install", "sdf start", "sdf status", "sdf stop"} {
		if !strings.Contains(out.stderr, want) {
			t.Errorf("missing-command line lacks %q:\n%s", want, out.stderr)
		}
	}
}

func TestServeStaysTheForegroundCommand(t *testing.T) {
	help := run(t, "--help")
	if help.code != 0 {
		t.Fatalf("sdf --help: %d %s", help.code, help.stderr)
	}
	serveHelp := run(t, "serve", "--help")
	if serveHelp.code != 0 {
		t.Fatalf("sdf serve --help: %d %s", serveHelp.code, serveHelp.stderr)
	}
	if !strings.Contains(help.stdout, "foreground") {
		t.Fatal("sdf --help no longer documents sdf serve as the foreground command")
	}
	readme := repoFile(t, "README.md")
	receiver := repoFile(t, "docs/receiver.md")
	if !strings.Contains(readme, "sdf serve") {
		t.Fatal("README no longer documents sdf serve")
	}
	if !strings.Contains(receiver, "sdf serve") || !strings.Contains(receiver, "foreground") {
		t.Fatal("docs/receiver.md no longer documents sdf serve as the foreground command")
	}
}

func TestWindowsUserPathKeepsServe(t *testing.T) {
	receiver := repoFile(t, "docs/receiver.md")
	if !strings.Contains(receiver, "On Windows") || !strings.Contains(receiver, "use `sdf serve`") {
		t.Fatal("docs/receiver.md no longer tells a Windows user to use sdf serve")
	}
	assertWindowsLinesKeepServe(t, "README.md", repoFile(t, "README.md"))
	assertWindowsLinesKeepServe(t, "docs/index.md", repoFile(t, "docs/index.md"))
	assertWindowsLinesKeepServe(t, "docs/receiver.md", receiver)
}

func markdownSection(t *testing.T, body, heading string) string {
	t.Helper()
	start := strings.Index(body, heading)
	if start < 0 {
		t.Fatalf("no %s section", heading)
	}
	end := strings.Index(body[start+1:], "\n## ")
	if end < 0 {
		return body[start:]
	}
	return body[start : start+1+end]
}

// firstReceiverCommand returns the first un-commented sdf start or sdf serve
// line in a Quickstart, which is the command a new user is told to run.
func firstReceiverCommand(section string) string {
	for _, line := range strings.Split(section, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		switch {
		case line == "sdf start" || strings.HasPrefix(line, "sdf start ") || strings.HasPrefix(line, "sdf start\t"):
			return "sdf start"
		case line == "sdf serve" || strings.HasPrefix(line, "sdf serve ") || strings.HasPrefix(line, "sdf serve\t"):
			return "sdf serve"
		}
	}
	return ""
}

func assertWindowsLinesKeepServe(t *testing.T, where, text string) {
	t.Helper()
	lines := strings.Split(text, "\n")
	for i, line := range lines {
		if !strings.Contains(line, "Windows") {
			continue
		}
		para := line
		for j := i + 1; j < len(lines) && strings.TrimSpace(lines[j]) != ""; j++ {
			para += " " + lines[j]
		}
		if strings.Contains(para, "Credential Manager") || strings.Contains(strings.ToLower(para), "keychain") {
			continue
		}
		if !strings.Contains(para, "sdf serve") {
			t.Errorf("%s Windows path does not name sdf serve: %s", where, strings.TrimSpace(para))
		}
		if strings.Contains(para, "sdf start") && !windowsStartIsRefused(para) {
			t.Errorf("%s tells a Windows user to run sdf start: %s", where, strings.TrimSpace(para))
		}
	}
}

func windowsStartIsRefused(para string) bool {
	lower := strings.ToLower(para)
	for _, word := range []string{"fail", "not supported", "refuse", "do not", "don't"} {
		if strings.Contains(lower, word) {
			return true
		}
	}
	return false
}

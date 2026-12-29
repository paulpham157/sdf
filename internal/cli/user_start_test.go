package cli_test

import (
	"strings"
	"testing"
)

// A new user starts and stops the receiver with the daemon commands.
// sdf serve stays the foreground command.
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
		assertWindowsLinesUseStart(t, doc.name, section)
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
	if windowsDaemonStillRefused(out.stderr) {
		t.Fatalf("missing-command line still refuses the Windows daemon:\n%s", out.stderr)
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

func TestWindowsUserPathUsesStart(t *testing.T) {
	assertWindowsLinesUseStart(t, "README.md", repoFile(t, "README.md"))
	assertWindowsLinesUseStart(t, "docs/index.md", repoFile(t, "docs/index.md"))
	assertWindowsLinesUseStart(t, "docs/receiver.md", repoFile(t, "docs/receiver.md"))
}

func TestDaemonHelpCoversWindows(t *testing.T) {
	startHelp := run(t, "start", "--help")
	if startHelp.code != 0 {
		t.Fatalf("sdf start --help: %d %s", startHelp.code, startHelp.stderr)
	}
	if windowsDaemonStillRefused(startHelp.stdout) {
		t.Fatalf("sdf start --help still refuses Windows:\n%s", startHelp.stdout)
	}
	if strings.Contains(startHelp.stdout, "macOS and Linux") && !strings.Contains(startHelp.stdout, "Windows") {
		t.Fatalf("sdf start --help still limits daemon mode to macOS and Linux:\n%s", startHelp.stdout)
	}

	top := run(t, "--help")
	if top.code != 0 {
		t.Fatalf("sdf --help: %d %s", top.code, top.stderr)
	}
	for _, line := range strings.Split(top.stdout, "\n") {
		fields := strings.Fields(line)
		if len(fields) > 0 && fields[0] == "start" && strings.Contains(line, "macOS/Linux") && !strings.Contains(line, "Windows") {
			t.Fatalf("sdf --help still limits sdf start to macOS/Linux: %s", line)
		}
	}
}

func TestDaemonDocsDoNotRefuseWindows(t *testing.T) {
	for _, path := range []string{"GLOSSARY.md", "AGENTS.md", "CONTRIBUTING.md"} {
		text := repoFile(t, path)
		if windowsDaemonStillRefused(text) {
			t.Errorf("%s still says the Windows daemon is unsupported", path)
		}
		if path == "CONTRIBUTING.md" && strings.Contains(text, "Self-daemonize the receiver (macOS/Linux)") {
			t.Errorf("%s still limits sdf start to macOS/Linux", path)
		}
		if path == "GLOSSARY.md" && strings.Contains(text, "Unsupported on Windows") {
			t.Errorf("%s still says the daemon is unsupported on Windows", path)
		}
		if path == "AGENTS.md" && strings.Contains(text, "Windows refuses them") {
			t.Errorf("%s still says Windows refuses the daemon commands", path)
		}
	}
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

func assertWindowsLinesUseStart(t *testing.T, where, text string) {
	t.Helper()
	found := false
	lines := strings.Split(text, "\n")
	for i, line := range lines {
		if !strings.Contains(line, "Windows") {
			continue
		}
		found = true
		para := line
		for j := i + 1; j < len(lines) && strings.TrimSpace(lines[j]) != ""; j++ {
			para += " " + lines[j]
		}
		if strings.Contains(para, "Credential Manager") || strings.Contains(strings.ToLower(para), "keychain") {
			continue
		}
		if windowsDaemonStillRefused(para) {
			t.Errorf("%s still refuses the Windows daemon: %s", where, strings.TrimSpace(para))
		}
		if !strings.Contains(para, "sdf start") {
			t.Errorf("%s Windows path does not name sdf start: %s", where, strings.TrimSpace(para))
		}
	}
	if !found {
		t.Errorf("%s has no Windows daemon sentence", where)
	}
}

func windowsDaemonStillRefused(text string) bool {
	lower := strings.ToLower(text)
	for _, phrase := range []string{
		"windows: not supported",
		"not supported on windows",
		"daemon mode is not supported",
		"unsupported on windows",
		"windows refuses",
		"on windows those commands fail",
		"`sdf start`, `sdf status`, and `sdf stop` fail",
		"sdf start`, `sdf status`, and `sdf stop` fail",
	} {
		if strings.Contains(lower, phrase) {
			return true
		}
	}
	return false
}

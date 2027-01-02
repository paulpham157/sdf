//go:build !windows

package forwarder

import (
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

func repoFile(t *testing.T, name string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("..", "..", name))
	must(t, err)
	return string(b)
}

var forwarderWord = regexp.MustCompile(`(?i)--forward\b|\bforwarder\b|\bforward(ing)? mode\b`)

func TestDocsDescribeForwarder(t *testing.T) {
	stale := []*regexp.Regexp{
		regexp.MustCompile(`(?i)give each agent exporter a kind`),
		regexp.MustCompile(`(?i)agent exporters are configured separately with\s+` + "`?" + `OTEL_EXPORTER_OTLP_ENDPOINT` + "`?" + `\s+and\s+` + "`?" + `OTEL_EXPORTER_OTLP_HEADERS`),
		regexp.MustCompile(`OTEL_EXPORTER_OTLP_HEADERS\s*=\s*["']?Authorization=Bearer( |%20)(<token>|sdf_)`),
	}
	for _, name := range []string{"docs/receiver.md", "docs/agents.md"} {
		doc := repoFile(t, name)
		near := false
		for _, loc := range forwarderWord.FindAllStringIndex(doc, -1) {
			if strings.Contains(doc[max(0, loc[0]-1500):min(len(doc), loc[1]+1500)], "sdf-server") {
				near = true
				break
			}
		}
		if !near {
			t.Errorf("%s does not tell users to reach sdf-server through the forwarder", name)
		}
		for _, re := range stale {
			if m := re.FindString(doc); m != "" {
				t.Errorf("%s still tells users to put a per-user token in an exporter header: %q", name, m)
			}
		}
	}
	for _, name := range []string{"CHANGELOG.md", "GLOSSARY.md"} {
		if !forwarderWord.MatchString(repoFile(t, name)) {
			t.Errorf("%s does not describe the forwarder", name)
		}
	}
}

func goCmd(t *testing.T, env []string, args ...string) string {
	t.Helper()
	cmd := exec.Command("go", args...)
	cmd.Dir = filepath.Join("..", "..")
	cmd.Env = append(append(os.Environ(), "CGO_ENABLED=0"), env...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("go %s: %v\n%s", strings.Join(args, " "), err, out)
	}
	return string(out)
}

func TestForwarderBuild(t *testing.T) {
	t.Parallel()
	for _, dep := range strings.Fields(goCmd(t, nil, "list", "-deps", "./cmd/sdf")) {
		if dep == "google.golang.org/grpc" || dep == "github.com/paulpham157/sdf/internal/ui" {
			t.Errorf("sdf imports %s", dep)
		}
	}
	goCmd(t, []string{"GOOS=windows", "GOARCH=amd64"}, "build", "-o", os.DevNull, "./cmd/sdf")
}

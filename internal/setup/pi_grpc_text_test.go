package setup

import (
	"strings"
	"testing"
)

// TestPiInitTextSaysGRPCNeedsSDFServer checks the sdf init pi text. pi-otel
// defaults to gRPC on 4317, and sdf serve no longer listens for gRPC, so the
// text must not say sdf serve accepts that default and must name sdf-server.
func TestPiInitTextSaysGRPCNeedsSDFServer(t *testing.T) {
	home := t.TempDir()
	project := t.TempDir()
	res, err := Run(Request{
		Agent: "pi", Home: home, ProjectDir: project,
		Endpoint: Endpoint{Host: "127.0.0.1", HTTPPort: 4318, GRPCPort: 4317},
	})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(res.Text, "sdf serve accepts that") {
		t.Errorf("sdf init pi says sdf serve accepts the gRPC default:\n%s", res.Text)
	}
	line := ""
	for _, l := range strings.Split(res.Text, "\n") {
		if strings.Contains(l, "grpc") && strings.Contains(l, "4317") {
			line = l
			break
		}
	}
	if line == "" {
		t.Fatalf("sdf init pi no longer mentions the pi-otel gRPC default:\n%s", res.Text)
	}
	if !strings.Contains(line, "sdf-server") {
		t.Errorf("the gRPC line does not say gRPC needs sdf-server: %q", line)
	}
}

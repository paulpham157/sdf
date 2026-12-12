package cli

import (
	"strings"
	"testing"
)

func TestDaemonChildOmitsOTLPTokenFromArgv(t *testing.T) {
	const secret = "super-secret-token-value"
	opts := serveOpts{
		Host: "127.0.0.1", Port: 4318, GRPCPort: 4317,
		DBPath: "/tmp/sdf-telemetry.sqlite", UIOn: true, UIAddr: "127.0.0.1:4320",
		OTLPToken: secret, tokenSet: true,
	}
	args, env := daemonChild(opts, []string{"HOME=/tmp", "SDF_OTLP_TOKEN_FILE=/tmp/token", "SDF_OTLP_TOKEN=old"})
	joined := strings.Join(args, "\x00")
	if strings.Contains(joined, secret) || strings.Contains(joined, "--otlp-token") {
		t.Fatalf("argv leaked the token: %q", args)
	}
	if !strings.Contains(joined, "--db") || !strings.Contains(joined, opts.DBPath) {
		t.Fatalf("argv %q", args)
	}
	if got := envValue(env, "SDF_OTLP_TOKEN"); got != secret {
		t.Fatalf("SDF_OTLP_TOKEN=%q env %q", got, env)
	}
	if _, ok := envLookup(env, "SDF_OTLP_TOKEN_FILE"); ok {
		t.Fatalf("token file env still set: %q", env)
	}
}

func TestDaemonChildKeepsTokenFilePathOffTheSecret(t *testing.T) {
	const secret = "file-secret-not-on-argv"
	opts := serveOpts{
		Host: "127.0.0.1", Port: 4318, GRPCPort: 4317,
		DBPath: "/tmp/sdf-telemetry.sqlite", UIOn: false,
		OTLPTokenFile: "/tmp/token-file", tokenFileSet: true,
	}
	args, env := daemonChild(opts, []string{"SDF_OTLP_TOKEN=" + secret})
	joined := strings.Join(args, "\x00")
	if strings.Contains(joined, secret) {
		t.Fatalf("argv contains the file secret: %q", args)
	}
	if !strings.Contains(joined, "--otlp-token-file") || !strings.Contains(joined, "/tmp/token-file") {
		t.Fatalf("argv %q", args)
	}
	if got := envValue(env, "SDF_OTLP_TOKEN"); got != secret {
		t.Fatalf("inherited token %q", got)
	}
}

func envValue(env []string, key string) string {
	v, _ := envLookup(env, key)
	return v
}

func envLookup(env []string, key string) (string, bool) {
	prefix := key + "="
	for _, item := range env {
		if strings.HasPrefix(item, prefix) {
			return strings.TrimPrefix(item, prefix), true
		}
	}
	return "", false
}

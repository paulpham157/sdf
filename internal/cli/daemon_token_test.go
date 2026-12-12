package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/paulpham157/sdf/internal/sdfhome"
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

func TestResolveServeDBIsAbsoluteAndIgnoresCwdFile(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	if err := os.WriteFile(filepath.Join(dir, sdfhome.DefaultDBName), []byte("not a database"), 0o644); err != nil {
		t.Fatal(err)
	}
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("SDF_DB", "")
	base, err := defaultServeOpts(home)
	if err != nil {
		t.Fatal(err)
	}
	got := resolveServeDB(base.DBPath, false, false)
	if got != base.DBPath || !filepath.IsAbs(got) {
		t.Fatalf("default %q", got)
	}
	if got == filepath.Join(dir, sdfhome.DefaultDBName) {
		t.Fatal("adopted the cwd database")
	}
	rel := resolveServeDB("rel.sqlite", true, false)
	want := filepath.Join(dir, "rel.sqlite")
	if rel != want {
		t.Fatalf("relative --db %q", rel)
	}
	opts := base
	opts.DBPath = rel
	args, _ := daemonChild(opts, nil)
	joined := strings.Join(args, "\x00")
	if !strings.Contains(joined, want) {
		t.Fatalf("argv %q", args)
	}
}

func TestImplicitStorePathReadsServeConfig(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("SDF_DB", "")
	dir := t.TempDir()
	t.Chdir(dir)
	if err := os.WriteFile(filepath.Join(dir, sdfhome.DefaultDBName), []byte("not a database"), 0o644); err != nil {
		t.Fatal(err)
	}
	cfg, err := sdfhome.ServeConfigPath(home)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(cfg), 0o755); err != nil {
		t.Fatal(err)
	}
	db := filepath.Join(dir, "explicit.sqlite")
	body, err := json.Marshal(map[string]string{"db": db})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(cfg, body, 0o600); err != nil {
		t.Fatal(err)
	}
	if got := implicitStorePath(); got != db {
		t.Fatalf("serve.json db %q", got)
	}
	t.Setenv("SDF_DB", "from-env.sqlite")
	if got := implicitStorePath(); got != filepath.Join(dir, "from-env.sqlite") {
		t.Fatalf("SDF_DB %q", got)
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

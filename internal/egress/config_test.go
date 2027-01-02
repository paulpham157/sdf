//go:build unix

package egress

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"testing"
)

const (
	trustServerA = "https://a.example.com"
	trustServerB = "https://b.example.com"
)

type trustFixture struct {
	home          string
	userCA, envCA string
	userPin       string
}

func newTrustFixture(t *testing.T) trustFixture {
	t.Helper()
	if _, err := os.Stat("/etc/sdf/client.json"); !errors.Is(err, fs.ErrNotExist) {
		t.Skip("/etc/sdf/client.json exists on this machine")
	}
	home := t.TempDir()
	t.Setenv("HOME", home)
	f := trustFixture{
		home:    home,
		userCA:  filepath.Join(home, "user-ca.pem"),
		envCA:   filepath.Join(home, "env-ca.pem"),
		userPin: trustPin("user"),
	}
	for _, ca := range []string{f.userCA, f.envCA} {
		if err := os.WriteFile(ca, []byte("ca"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return f
}

func trustPin(seed string) string {
	sum := sha256.Sum256([]byte(seed))
	return base64.StdEncoding.EncodeToString(sum[:])
}

func (f trustFixture) user() Config {
	return Config{ServerURL: trustServerA, CAFile: f.userCA, SPKIPin: f.userPin}
}

func (f trustFixture) check(t *testing.T, user Config, env map[string]string, want Config) {
	t.Helper()
	dir := filepath.Join(f.home, ".sdf", "config")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	body, err := json.Marshal(user)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "client.json"), body, 0o600); err != nil {
		t.Fatal(err)
	}
	got, err := Load(func(k string) string { return env[k] })
	if err != nil {
		t.Fatal(err)
	}
	if got != want {
		t.Errorf("Load = %+v, want %+v", got, want)
	}
}

func TestLoadTrustDroppedForOtherServer(t *testing.T) {
	f := newTrustFixture(t)
	f.check(t, f.user(), map[string]string{"SDF_SERVER_URL": trustServerB}, Config{ServerURL: trustServerB})
}

func TestLoadTrustDroppedWhenLowerServerEmpty(t *testing.T) {
	f := newTrustFixture(t)
	f.check(t, Config{CAFile: f.userCA}, map[string]string{"SDF_SERVER_URL": trustServerB}, Config{ServerURL: trustServerB})
}

func TestLoadTrustOwnForOtherServer(t *testing.T) {
	f := newTrustFixture(t)
	env := map[string]string{"SDF_SERVER_URL": trustServerB, "SDF_CA_FILE": f.envCA}
	f.check(t, f.user(), env, Config{ServerURL: trustServerB, CAFile: f.envCA})
}

func TestLoadTrustKeptForSameServer(t *testing.T) {
	f := newTrustFixture(t)
	f.check(t, f.user(), map[string]string{"SDF_SERVER_URL": trustServerA}, f.user())
}

func TestLoadTrustOverrideOnlyCA(t *testing.T) {
	f := newTrustFixture(t)
	want := Config{ServerURL: trustServerA, CAFile: f.envCA, SPKIPin: f.userPin}
	f.check(t, f.user(), map[string]string{"SDF_CA_FILE": f.envCA}, want)
}

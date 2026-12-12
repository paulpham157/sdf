package sdfhome_test

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/paulpham157/sdf/internal/sdfhome"
)

func TestEnsureLayoutAndPaths(t *testing.T) {
	home := t.TempDir()
	if err := sdfhome.EnsureLayout(home); err != nil {
		t.Fatal(err)
	}
	for _, fn := range []func(string) (string, error){
		sdfhome.BinDir, sdfhome.ConfigDir, sdfhome.LogDir, sdfhome.DataDir,
	} {
		path, err := fn(home)
		if err != nil {
			t.Fatal(err)
		}
		info, err := os.Stat(path)
		if err != nil || !info.IsDir() {
			t.Fatalf("%s: %v", path, err)
		}
	}
	db, err := sdfhome.DefaultDBPath(home)
	if err != nil {
		t.Fatal(err)
	}
	want := filepath.Join(home, ".sdf", "data", "sdf-telemetry.sqlite")
	if db != want {
		t.Fatalf("db=%q want %q", db, want)
	}
}

func TestBackupsDirIsUnderTheSDFHomeAndNotCreatedByLayout(t *testing.T) {
	home := t.TempDir()
	if err := sdfhome.EnsureLayout(home); err != nil {
		t.Fatal(err)
	}
	dir, err := sdfhome.BackupsDir(home)
	if err != nil {
		t.Fatal(err)
	}
	if want := filepath.Join(home, ".sdf", "backups"); dir != want {
		t.Fatalf("BackupsDir = %q, want %q", dir, want)
	}
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Fatalf("EnsureLayout created %s (err %v)", dir, err)
	}
	if _, err := sdfhome.BackupsDir(""); err == nil {
		t.Fatal("BackupsDir accepted an unknown home")
	}
}

func TestMigrateLegacyMovesArtifacts(t *testing.T) {
	home := t.TempDir()
	legacy := filepath.Join(home, ".config", "sdf")
	if err := os.MkdirAll(filepath.Join(legacy, "git-template", "hooks"), 0o755); err != nil {
		t.Fatal(err)
	}
	token := filepath.Join(legacy, "otlp-token")
	if err := os.WriteFile(token, []byte("secret\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if err := sdfhome.MigrateLegacy(home, &out); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(home, ".sdf", "git-template", "hooks")); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(home, ".sdf", "otlp-token")); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "migrated") {
		t.Fatalf("notes: %s", out.String())
	}
}

func TestMigrateLegacySkipsExistingDestination(t *testing.T) {
	home := t.TempDir()
	legacy := filepath.Join(home, ".config", "sdf")
	if err := os.MkdirAll(legacy, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(legacy, "otlp-token"), []byte("old\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := sdfhome.EnsureLayout(home); err != nil {
		t.Fatal(err)
	}
	dst := filepath.Join(home, ".sdf", "otlp-token")
	if err := os.WriteFile(dst, []byte("keep\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if err := sdfhome.MigrateLegacy(home, &out); err != nil {
		t.Fatal(err)
	}
	body, err := os.ReadFile(dst)
	if err != nil {
		t.Fatal(err)
	}
	if string(body) != "keep\n" {
		t.Fatalf("overwrote destination: %q", body)
	}
	if !strings.Contains(out.String(), "kept existing") {
		t.Fatalf("notes: %s", out.String())
	}
}

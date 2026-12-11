package setup

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/paulpham157/sdf/internal/backup"
)

func TestCreatedLedgerRecordsAndRollbackForgets(t *testing.T) {
	t.Run("write records the created files in its backup set", func(t *testing.T) {
		clearGrokEnv(t)
		home := t.TempDir()
		if _, err := Run(homeReq("grok", home, true)); err != nil {
			t.Fatal(err)
		}
		if _, err := os.Stat(createdLedgerPath(home)); !os.IsNotExist(err) {
			t.Fatal("init wrote the creation ledger", err)
		}
		for _, path := range filesInitCreates("grok", home) {
			if _, f := setFile(t, home, path); f.Action != backup.ActionCreated {
				t.Fatalf("%s recorded as %s", path, f.Action)
			}
		}
	})

	t.Run("rollback forgets what an earlier sdf recorded", func(t *testing.T) {
		clearGrokEnv(t)
		home := t.TempDir()
		legacyWrite(t, homeReq("grok", home, true))
		if _, err := Rollback(homeReq("grok", home, false)); err != nil {
			t.Fatal(err)
		}
		info, err := os.Stat(createdLedgerPath(home))
		if err != nil {
			t.Fatal(err)
		}
		if info.Mode().Perm() != 0o600 {
			t.Fatalf("ledger mode %04o", info.Mode().Perm())
		}
		led, err := loadCreatedLedger(home)
		if err != nil {
			t.Fatal(err)
		}
		if led.Version != 1 {
			t.Fatalf("version %d", led.Version)
		}
		for _, path := range filesInitCreates("grok", home) {
			if _, ok := led.Created[path]; ok {
				t.Fatalf("ledger still has %s: %v", path, led.Created)
			}
			if _, err := os.Stat(path); !os.IsNotExist(err) {
				t.Fatalf("%s still exists: %v", path, err)
			}
		}
	})

	t.Run("failed write leaves no ledger", func(t *testing.T) {
		clearGrokEnv(t)
		home := t.TempDir()
		grokHome := filepath.Join(home, ".grok")
		failRenameOn(t, "sdf-session.json")
		_, err := Run(Request{Agent: "grok", Home: home, GrokHome: grokHome, Write: true, Endpoint: endpoint()})
		if err == nil || !strings.Contains(err.Error(), "disk full") {
			t.Fatal(err)
		}
		if _, err := os.Stat(createdLedgerPath(home)); !os.IsNotExist(err) {
			t.Fatal("ledger file exists after undo", err)
		}
		led, err := loadCreatedLedger(home)
		if err != nil {
			t.Fatal(err)
		}
		if len(led.Created) != 0 {
			t.Fatal(led.Created)
		}
	})
}

func TestPiInstallErrorStillRollsBackCreatedFiles(t *testing.T) {
	clearGrokEnv(t)
	home := t.TempDir()
	req := homeReq("pi", home, true)
	req.Install = true
	req.RunInstall = func(context.Context) (string, error) {
		return "boom\n", errors.New("pi install npm:pi-otel: exit 1")
	}
	res, err := Run(req)
	if err == nil || res.Text == "" {
		t.Fatal(err, res.Text)
	}
	for _, path := range filesInitCreates("pi", home) {
		if _, statErr := os.Stat(path); statErr != nil {
			t.Fatal(path, statErr)
		}
	}
	if _, err := Rollback(homeReq("pi", home, false)); err != nil {
		t.Fatal(err)
	}
	for _, path := range filesInitCreates("pi", home) {
		if _, statErr := os.Stat(path); !os.IsNotExist(statErr) {
			t.Fatalf("%s still exists: %v", path, statErr)
		}
	}
}

func TestSkillCopyErrorStillRollsBackCreatedFiles(t *testing.T) {
	clearGrokEnv(t)
	home := t.TempDir()
	blocker := filepath.Join(home, ".claude", "skills")
	if err := os.MkdirAll(filepath.Dir(blocker), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(blocker, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	res, err := Run(homeReq("claude-code", home, true))
	if err == nil {
		t.Fatal("expected copy error", res.Text)
	}
	settings := filepath.Join(home, ".claude", "settings.json")
	if _, statErr := os.Stat(settings); statErr != nil {
		t.Fatal(statErr)
	}
	if _, err := Rollback(homeReq("claude-code", home, false)); err != nil {
		t.Fatal(err)
	}
	if _, statErr := os.Stat(settings); !os.IsNotExist(statErr) {
		t.Fatalf("settings remain: %v", statErr)
	}
}

package setup

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCreatedLedgerRecordsAndRollbackForgets(t *testing.T) {
	t.Run("write records and rollback forgets", func(t *testing.T) {
		clearGrokEnv(t)
		home := t.TempDir()
		if _, err := Run(homeReq("grok", home, true)); err != nil {
			t.Fatal(err)
		}
		ledgerPath := createdLedgerPath(home)
		info, err := os.Stat(ledgerPath)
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
			body, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			sum := sha256.Sum256(body)
			if led.Created[path] != hex.EncodeToString(sum[:]) {
				t.Fatalf("%s hash %q, ledger %q", path, hex.EncodeToString(sum[:]), led.Created[path])
			}
		}
		if _, err := Rollback(homeReq("grok", home, false)); err != nil {
			t.Fatal(err)
		}
		led, err = loadCreatedLedger(home)
		if err != nil {
			t.Fatal(err)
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

package setup

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/paulpham157/sdf/internal/backup"
)

// createdLedger is ~/.sdf/init-created.json: the files an sdf init --write
// from before the backup journal created, keyed by the resolved target path,
// valued by the sha256 of the bytes init wrote. sdf no longer adds to it.
// The legacy rollback deletes a file that has no .sdf-bak only when the
// entry is still there and the hash still matches. A missing file is an
// empty ledger. A file that does not parse is an error, and rollback reports
// that error as a block and changes nothing.
type createdLedger struct {
	Version int               `json:"version"`
	Created map[string]string `json:"created"`
}

func createdLedgerPath(home string) string {
	return filepath.Join(home, ".sdf", "init-created.json")
}

func loadCreatedLedger(home string) (*createdLedger, error) {
	path := createdLedgerPath(home)
	body, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return &createdLedger{Version: 1, Created: map[string]string{}}, nil
	}
	if err != nil {
		return nil, createdLedgerError(path, err)
	}
	var led createdLedger
	if err := json.Unmarshal(body, &led); err != nil || led.Version != 1 {
		if err == nil {
			err = fmt.Errorf("version %d", led.Version)
		}
		return nil, createdLedgerError(path, err)
	}
	if led.Created == nil {
		led.Created = map[string]string{}
	}
	return &led, nil
}

func createdLedgerError(path string, err error) error {
	return fmt.Errorf("%s is not a valid record of files init created (%v); it was not changed", path, err)
}

func createdSum(body []byte) string {
	sum := sha256.Sum256(body)
	return hex.EncodeToString(sum[:])
}

// forget drops target. A missing entry is fine.
func (l *createdLedger) forget(target string) {
	if l == nil || l.Created == nil {
		return
	}
	delete(l.Created, target)
}

// has reports whether init recorded creating target and the bytes are still
// the ones init wrote.
func (l *createdLedger) has(target string, body []byte) bool {
	if l == nil || l.Created == nil {
		return false
	}
	sum, ok := l.Created[target]
	return ok && sum == createdSum(body)
}

// save writes the ledger through run, at 0600 in ~/.sdf (0700).
func (l *createdLedger) save(run *backup.Run, home string) error {
	if l.Created == nil {
		l.Created = map[string]string{}
	}
	l.Version = 1
	body, err := json.Marshal(l)
	if err != nil {
		return err
	}
	body = append(body, '\n')
	_, err = run.Write(backup.Write{Path: createdLedgerPath(home), Body: body, Mode: 0o600})
	return err
}

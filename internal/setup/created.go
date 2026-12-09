package setup

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
)

// createdLedger is ~/.sdf/init-created.json: the files this user's sdf init
// --write created, keyed by the resolved target path, valued by the sha256
// of the bytes init wrote. Rollback deletes a file that has no .sdf-bak
// only when the entry is still there and the hash still matches. A missing
// file is an empty ledger. A file that does not parse is an error, and
// rollback reports that error as a block and changes nothing.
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

// recordCreated remembers that init wrote body at target. target is the
// resolved path, not the symlink the caller passed.
func (l *createdLedger) recordCreated(target string, body []byte) {
	if l.Created == nil {
		l.Created = map[string]string{}
	}
	l.Created[target] = createdSum(body)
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

// save writes the ledger. writeAtomic creates ~/.sdf at 0700 and the file
// at 0600. Callers that are init treat an error as a warning; rollback
// ignores it.
func (l *createdLedger) save(home string) error {
	if l.Created == nil {
		l.Created = map[string]string{}
	}
	l.Version = 1
	body, err := json.Marshal(l)
	if err != nil {
		return err
	}
	body = append(body, '\n')
	return writeAtomic(createdLedgerPath(home), body, 0o600)
}

// noteCreatedLedger records every file this run created. A run that was
// undone records nothing: the files are already gone. A ledger read or
// write that fails does not fail init; rollback will refuse those files.
func noteCreatedLedger(home string, res *Result) {
	var created []initWrite
	for _, w := range initWrites {
		if w.created {
			created = append(created, w)
		}
	}
	if len(created) == 0 {
		return
	}
	ledger, err := loadCreatedLedger(home)
	if err != nil {
		for _, w := range created {
			writeCreatedWarning(res, w.path, err)
		}
		return
	}
	var recorded []string
	for _, w := range created {
		body, rerr := os.ReadFile(w.target)
		if rerr != nil {
			writeCreatedWarning(res, w.path, rerr)
			continue
		}
		ledger.recordCreated(w.target, body)
		recorded = append(recorded, w.path)
	}
	if len(recorded) == 0 {
		return
	}
	if err := ledger.save(home); err != nil {
		for _, path := range recorded {
			writeCreatedWarning(res, path, err)
		}
	}
}

func writeCreatedWarning(res *Result, path string, err error) {
	res.Text += fmt.Sprintf("warning: could not record that init created %s (%v); sdf init --rollback will refuse that file\n", path, err)
}

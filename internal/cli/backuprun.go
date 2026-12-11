package cli

import (
	"fmt"
	"io"
	"strings"

	"github.com/paulpham157/sdf/internal/backup"
	"github.com/paulpham157/sdf/internal/sdfhome"
)

const redactedValue = "[redacted]"

func backupJournal() (backup.Journal, error) {
	home, err := sdfhome.UserHome()
	if err != nil {
		return backup.Journal{}, err
	}
	dir, err := sdfhome.BackupsDir(home)
	if err != nil {
		return backup.Journal{}, err
	}
	return backup.Open(dir), nil
}

func beginBackup(args []string) (*backup.Run, error) {
	journal, err := backupJournal()
	if err != nil {
		return nil, fmt.Errorf("backup journal: %w", err)
	}
	return journal.Begin(redactedCommand(args)), nil
}

func closeBackup(run *backup.Run, cmd string, code int, stdout, stderr io.Writer) int {
	id, err := run.Close()
	if err != nil {
		fmt.Fprintf(stderr, "sdf %s: backup: %s\n", cmd, displayErr(err))
		return 1
	}
	if id != "" {
		fmt.Fprintf(stdout, "backup set %s; undo with: sdf rollback %s\n", id, id)
	}
	return code
}

func redactedCommand(args []string) string {
	out := make([]string, 0, len(args))
	redactNext := false
	for _, arg := range args {
		if redactNext {
			redactNext = false
			out = append(out, redactedValue)
			continue
		}
		name := strings.TrimLeft(arg, "-")
		if name != arg && !strings.Contains(name, "=") && isSecretFlagName(name) {
			redactNext = true
		}
		out = append(out, redactSecretFlag(arg))
	}
	return strings.Join(out, " ")
}

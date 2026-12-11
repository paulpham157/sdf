package cli

import (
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

// recordedCommand is the command line a backup set stores. The value of a
// secret-bearing flag is replaced in both forms, --name=value and
// --name value, so a manifest never holds a token.
func recordedCommand(args []string) string {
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

package cli

import (
	"fmt"
	"io"
	"net/url"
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
		out = append(out, redactURLSecrets(redactSecretFlag(arg)))
	}
	return strings.Join(out, " ")
}

func redactURLSecrets(arg string) string {
	flag, value := "", arg
	if eq := strings.Index(arg, "="); eq >= 0 && strings.HasPrefix(arg, "-") {
		flag, value = arg[:eq+1], arg[eq+1:]
	}
	if !strings.Contains(value, "://") {
		return arg
	}
	u, err := url.Parse(value)
	if err != nil {
		return flag + redactedValue
	}
	if u.User == nil && u.RawQuery == "" {
		return arg
	}
	out := u.Scheme + "://"
	if u.User != nil {
		out += redactedValue + "@"
	}
	out += u.Host + u.EscapedPath()
	if u.RawQuery != "" {
		out += "?" + redactedValue
	}
	return flag + out
}

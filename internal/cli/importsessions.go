package cli

import (
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/paulpham157/sdf/internal/sessionread"
	"github.com/paulpham157/sdf/internal/store"
)

func cmdImportSessions(args []string, stdout, stderr io.Writer) int {
	dbPath := implicitStorePath()
	dbSet := false
	for i := 0; i < len(args); i++ {
		arg := args[i]
		switch {
		case arg == "--help" || arg == "-h":
			fmt.Fprintln(stdout, "usage: sdf import-sessions [--db PATH]")
			fmt.Fprintln(stdout, "Reads historical Claude Code and Grok session files under the home")
			fmt.Fprintln(stdout, "directory and stores path writes, Grok reasoning blocks, and Claude Code thinking blocks. A second")
			fmt.Fprintln(stdout, "run stores nothing new. The saved session-reader cursors move to the")
			fmt.Fprintln(stdout, "end of each imported file, so sdf serve does not re-read that history.")
			fmt.Fprintln(stdout, "A transcript that cannot be read is reported, the other session files")
			fmt.Fprintln(stdout, "are still stored, and the command exits 1.")
			fmt.Fprintln(stdout, "")
			fmt.Fprintln(stdout, "  --db PATH              SQLite file (default ~/.sdf/data/sdf-telemetry.sqlite)")
			return 0
		case arg == "--db":
			v, ok := take(&i, args)
			if !ok || v == "" {
				fmt.Fprintln(stderr, "sdf import-sessions: --db requires a path")
				return 2
			}
			dbPath, dbSet = v, true
		case strings.HasPrefix(arg, "--db="):
			dbPath, dbSet = strings.TrimPrefix(arg, "--db="), true
		default:
			unrecognizedArgs(stderr, arg)
			return 2
		}
	}
	if dbSet {
		dbPath = absDB(dbPath)
	}
	home, err := os.UserHomeDir()
	if err != nil {
		fmt.Fprintf(stderr, "sdf import-sessions: %s\n", displayErr(err))
		return 1
	}
	db, err := store.Open(dbPath)
	if err != nil {
		fmt.Fprintf(stderr, "sdf import-sessions: %s\n", displayErr(err))
		return 1
	}
	defer db.Close()
	var tail sessionread.Tail
	writes, pollErr := tail.Poll(home, nil)
	if pollErr != nil {
		// One unreadable transcript does not drop history already read from
		// the other session files. The failed file gets no cursor, so a
		// later import reads it again.
		fmt.Fprintf(stderr, "sdf import-sessions: %s\n", displayErr(pollErr))
	}
	for _, w := range writes {
		row := store.PathWrite{
			Agent:     w.Agent,
			SessionID: w.SessionID,
			Repo:      w.Repo,
			Branch:    w.Branch,
			Path:      w.Path,
			Written:   w.Written,
		}
		if err := db.PutPathWrite(row); err != nil {
			fmt.Fprintf(stderr, "sdf import-sessions: %s\n", displayErr(err))
			return 1
		}
	}
	blocks, skips, reasonErr := tail.PollReasoning(home, nil)
	if reasonErr != nil {
		fmt.Fprintf(stderr, "sdf import-sessions: %s\n", displayErr(reasonErr))
	}
	for _, skip := range skips {
		fmt.Fprintf(stderr, "sdf import-sessions: skip %s: %s\n", skip.Path, skip.Reason)
	}
	if err := storeReasoning(db, blocks); err != nil {
		fmt.Fprintf(stderr, "sdf import-sessions: %s\n", displayErr(err))
		return 1
	}
	tail.CommitReasoning()
	if err := saveSessionCursors(db, &tail); err != nil {
		fmt.Fprintf(stderr, "sdf import-sessions: %s\n", displayErr(err))
		return 1
	}
	if pollErr != nil || reasonErr != nil {
		return 1
	}
	fmt.Fprintf(stdout, "imported session history into %s\n", displayPath(dbPath))
	return 0
}

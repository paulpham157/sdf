package cli

import (
	"errors"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/paulpham157/sdf/internal/backup"
	"github.com/paulpham157/sdf/internal/store"
)

// cmdRedact is sdf redact --db PATH [--dry-run]: apply selective storage
// to rows already stored, then VACUUM.
func cmdRedact(args []string, stdout, stderr io.Writer) int {
	dbPath := ""
	dryRun := false
	for i := 0; i < len(args); i++ {
		arg := args[i]
		switch {
		case arg == "--help" || arg == "-h":
			fmt.Fprintln(stdout, "usage: sdf redact --db PATH [--dry-run]")
			fmt.Fprintln(stdout, redactHelp)
			return 0
		case arg == "--db":
			v, ok := take(&i, args)
			if !ok || v == "" {
				fmt.Fprintln(stderr, "sdf redact: --db requires a path")
				return 2
			}
			dbPath = v
		case strings.HasPrefix(arg, "--db="):
			dbPath = strings.TrimPrefix(arg, "--db=")
		case arg == "--dry-run":
			dryRun = true
		default:
			unrecognizedArgs(stderr, arg)
			return 2
		}
	}
	if dbPath == "" {
		fmt.Fprintln(stderr, "sdf redact: --db PATH is required")
		return 2
	}
	info, err := os.Stat(dbPath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			fmt.Fprintf(stderr, "sdf redact: %s does not exist\n", displayPath(dbPath))
			return 1
		}
		fmt.Fprintf(stderr, "sdf redact: %s\n", displayErr(err))
		return 1
	}
	if info.IsDir() {
		fmt.Fprintf(stderr, "sdf redact: %s is a directory\n", displayPath(dbPath))
		return 1
	}
	if dryRun {
		db, err := store.OpenForScrub(dbPath, true)
		if err != nil {
			fmt.Fprintf(stderr, "sdf redact: %s: %s\n", displayPath(dbPath), displayErr(err))
			return 1
		}
		defer db.Close()
		res, err := db.Scrub(true)
		if err != nil {
			fmt.Fprintf(stderr, "sdf redact: %s\n", displayErr(err))
			return 1
		}
		fmt.Fprintf(stdout, "%s: %d of %d rows would change; nothing written\n", dbPath, res.Changed, res.Rows)
		return 0
	}
	// sdf serve holds this lock shared while it runs; holding it
	// exclusive keeps a serve from writing into the file while it is
	// rewritten and stamped.
	lock, err := store.LockForScrub(dbPath)
	if errors.Is(err, store.ErrLocked) {
		fmt.Fprintf(stderr, "sdf redact: sdf serve (or another sdf redact%s) is using %s; stop it and run sdf redact again\n", store.LockHolder(dbPath), displayPath(dbPath))
		return 1
	}
	if err != nil {
		fmt.Fprintf(stderr, "sdf redact: cannot take the lock file %s: %s\n", displayPath(store.LockPath(dbPath)), displayErr(err))
		return 1
	}
	defer lock.Release()
	peek, err := store.OpenForScrub(dbPath, true)
	if err != nil {
		fmt.Fprintf(stderr, "sdf redact: %s: %s\n", displayPath(dbPath), displayErr(err))
		return 1
	}
	preview, err := peek.Scrub(true)
	if err != nil {
		_ = peek.Close()
		fmt.Fprintf(stderr, "sdf redact: %s\n", displayErr(err))
		return 1
	}
	writes, writeErr := peek.PathWrites()
	_ = peek.Close()
	if preview.Changed == 0 && writeErr == nil && len(writes) == 0 {
		after, err := os.Stat(dbPath)
		if err != nil {
			fmt.Fprintf(stderr, "sdf redact: %s\n", displayErr(err))
			return 1
		}
		fmt.Fprintf(stdout, "%s: %d of %d rows scrubbed; %d bytes before, %d bytes after; file vacuumed\n", dbPath, preview.Changed, preview.Rows, after.Size(), after.Size())
		return 0
	}
	snap, err := store.SnapshotBytes(dbPath)
	if err != nil {
		fmt.Fprintf(stderr, "sdf redact: %s\n", displayErr(err))
		return 1
	}
	beforeSize := int64(len(snap))
	run, err := beginBackup([]string{"redact", "--db", dbPath})
	if err != nil {
		fmt.Fprintf(stderr, "sdf redact: %v\n", err)
		return 1
	}
	if _, err := run.Write(backup.Write{Path: dbPath + ".bak", Body: snap, Mode: 0o600}); err != nil {
		fmt.Fprintf(stderr, "sdf redact: backup: %s\n", displayErr(err))
		_, _ = run.Close()
		return 1
	}
	if _, err := run.Close(); err != nil {
		fmt.Fprintf(stderr, "sdf redact: backup: %s\n", displayErr(err))
		return 1
	}
	db, err := store.OpenForScrub(dbPath, false)
	if err != nil {
		fmt.Fprintf(stderr, "sdf redact: %s: %s\n", displayPath(dbPath), displayErr(err))
		return 1
	}
	defer db.Close()
	res, err := db.Scrub(false)
	if err != nil {
		fmt.Fprintf(stderr, "sdf redact: %s\n", displayErr(err))
		return 1
	}
	after, err := os.Stat(dbPath)
	if err != nil {
		fmt.Fprintf(stderr, "sdf redact: %s\n", displayErr(err))
		return 1
	}
	fmt.Fprintf(stdout, "%s: %d of %d rows scrubbed; %d bytes before, %d bytes after; file vacuumed\n", dbPath, res.Changed, res.Rows, beforeSize, after.Size())
	return 0
}

const redactHelp = `Applies selective storage to rows already in the database, by the same
rules sdf serve uses for new rows, then runs VACUUM so dropped text does
not stay in free pages, and marks the file as scrubbed. A backup is written
next to the store first. The file must be an existing sdf database. It
refuses while sdf serve is running on the file; stop it first. Needs free
disk of about twice the file's size while it runs.

  --db PATH              the SQLite file (required)
  --dry-run              only count the rows that would change; opens the
                         file read-only and writes nothing`

// warnUnscrubbed prints one line at serve start when the database holds
// rows written before selective storage kept only these fields, until
// sdf redact has run on it.
func warnUnscrubbed(db *store.Store, path string, stderr io.Writer) {
	needs, err := db.NeedsScrub()
	if err != nil || !needs {
		return
	}
	fmt.Fprintf(stderr, "warning: %s has rows written before selective storage kept only these fields; they may hold dropped text. Stop sdf serve and run: sdf redact --db %s\n", displayPath(path), shellWord(displayPath(path)))
}

func shellWord(s string) string {
	if s != "" && strings.Trim(s, "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789-_./") == "" {
		return s
	}
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

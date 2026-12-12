package cli

import (
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"github.com/paulpham157/sdf/internal/sessionread"
	"github.com/paulpham157/sdf/internal/store"
	"github.com/paulpham157/sdf/internal/summary"
)

// sessionPollInterval is how often a running serve re-reads grown transcripts.
// The first pass runs immediately, so a file already on disk is stored before
// the interval elapses.
const sessionPollInterval = 2 * time.Second

// parseReadSessions treats empty, 0, false, off, and no as off, and 1, true,
// on, and yes as on. Anything else is an error.
func parseReadSessions(v string) (bool, error) {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case "", "0", "false", "off", "no":
		return false, nil
	case "1", "true", "on", "yes":
		return true, nil
	default:
		return false, fmt.Errorf("--read-sessions: unrecognized value %q", strings.TrimSpace(v))
	}
}

func resolveReadSessions(opts serveOpts, getenv func(string) string) (bool, string, int) {
	if opts.readSessionsSet {
		return opts.ReadSessions, "--read-sessions", 0
	}
	on, err := parseReadSessions(getenv("SDF_READ_SESSIONS"))
	if err != nil {
		return false, "SDF_READ_SESSIONS: " + err.Error(), 2
	}
	return on, "SDF_READ_SESSIONS", 0
}

// startSessionReader scans the process home for local tool writes and keeps
// scanning until the returned stop function runs. A missing transcript root
// stores nothing.
func startSessionReader(db *store.Store, log io.Writer) func() {
	home, err := os.UserHomeDir()
	if err != nil {
		fmt.Fprintf(log, "sdf serve: session files: %s\n", displayErr(err))
		return func() {}
	}
	stop := make(chan struct{})
	done := make(chan struct{})
	go func() {
		defer close(done)
		pollSessions(db, home, log)
		tick := time.NewTicker(sessionPollInterval)
		defer tick.Stop()
		for {
			select {
			case <-stop:
				return
			case <-tick.C:
				pollSessions(db, home, log)
			}
		}
	}()
	return func() {
		close(stop)
		<-done
	}
}

func pollSessions(db *store.Store, home string, log io.Writer) {
	writes, err := sessionread.Scan(home)
	if err != nil {
		fmt.Fprintf(log, "sdf serve: session files: %s\n", displayErr(err))
		return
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
			fmt.Fprintf(log, "sdf serve: session files: %s\n", displayErr(err))
			return
		}
	}
}

func pathWarningsOf(rows []store.PathWriteWarning) []summary.PathWarning {
	if len(rows) == 0 {
		return nil
	}
	out := make([]summary.PathWarning, len(rows))
	for i, row := range rows {
		out[i] = summary.PathWarning{Repo: row.Repo, Path: row.Path, SessionIDs: append([]string(nil), row.SessionIDs...)}
	}
	return out
}

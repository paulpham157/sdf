package cli

import (
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"github.com/paulpham157/sdf/internal/record"
	"github.com/paulpham157/sdf/internal/sessionread"
	"github.com/paulpham157/sdf/internal/store"
	"github.com/paulpham157/sdf/internal/summary"
)

// sessionPollInterval is how often a running serve checks transcripts for
// new bytes. The first pass runs immediately, so a file already on disk is
// stored before the interval elapses. A file that did not grow is not opened.
const sessionPollInterval = 2 * time.Second

const readSessionsDeprecated = "--read-sessions, SDF_READ_SESSIONS, and read_sessions are deprecated and ignored; session reading stays on"

// parseReadSessions accepts the old flag values. Session reading stays on
// for every value, so the parsed bool is unused.
func parseReadSessions(v string) (bool, error) {
	_ = v
	return true, nil
}

func resolveReadSessions(opts ServeOpts, getenv func(string) string) (bool, string, int) {
	_ = opts
	_ = getenv
	return true, "", 0
}

func readSessionsDeprecatedUsed(opts ServeOpts, getenv func(string) string) bool {
	if opts.ReadSessionsSet {
		return true
	}
	if getenv == nil {
		return false
	}
	return strings.TrimSpace(getenv("SDF_READ_SESSIONS")) != ""
}

func noteReadSessionsDeprecated(opts ServeOpts, getenv func(string) string, log io.Writer) {
	noteReadSessionsDeprecatedAs("sdf serve", opts, getenv, log)
}

func noteReadSessionsDeprecatedAs(prefix string, opts ServeOpts, getenv func(string) string, log io.Writer) {
	if readSessionsDeprecatedUsed(opts, getenv) {
		fmt.Fprintf(log, "%s: %s\n", prefix, readSessionsDeprecated)
	}
}

// startSessionReader scans the process home for local tool writes,
// Grok reasoning blocks, and Claude Code thinking blocks and keeps
// scanning until the returned stop function runs. A missing transcript
// root stores nothing.
func startSessionReader(db *store.Store, log io.Writer) func() {
	home, err := os.UserHomeDir()
	if err != nil {
		fmt.Fprintf(log, "sdf serve: session files: %s\n", displayErr(err))
		return func() {}
	}
	stop := make(chan struct{})
	done := make(chan struct{})
	var tail sessionread.Tail
	if err := loadSessionCursors(db, &tail); err != nil {
		fmt.Fprintf(log, "sdf serve: session files: %s\n", displayErr(err))
	}
	if err := tail.BookmarkUnseen(home, nil); err != nil {
		fmt.Fprintf(log, "sdf serve: session files: %s\n", displayErr(err))
	}
	if err := saveSessionCursors(db, &tail); err != nil {
		fmt.Fprintf(log, "sdf serve: session files: %s\n", displayErr(err))
	}
	go func() {
		defer close(done)
		pollSessions(db, &tail, home, log, stop)
		tick := time.NewTicker(sessionPollInterval)
		defer tick.Stop()
		for {
			select {
			case <-stop:
				return
			case <-tick.C:
				pollSessions(db, &tail, home, log, stop)
			}
		}
	}()
	return func() {
		close(stop)
		<-done
	}
}

func pollSessions(db *store.Store, tail *sessionread.Tail, home string, log io.Writer, stop <-chan struct{}) {
	writes, err := tail.Poll(home, stop)
	if err != nil {
		// One unreadable transcript does not drop writes already read from
		// the other session files. The failed file keeps its cursor.
		fmt.Fprintf(log, "sdf serve: session files: %s\n", displayErr(err))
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
	blocks, skips, err := tail.PollReasoning(home, stop)
	if err != nil {
		fmt.Fprintf(log, "sdf serve: session files: %s\n", displayErr(err))
		return
	}
	for _, skip := range skips {
		fmt.Fprintf(log, "sdf serve: session files: skip %s: %s\n", skip.Path, skip.Reason)
	}
	if err := storeReasoning(db, blocks); err != nil {
		fmt.Fprintf(log, "sdf serve: session files: %s\n", displayErr(err))
		return
	}
	tail.CommitReasoning()
	if err := saveSessionCursors(db, tail); err != nil {
		fmt.Fprintf(log, "sdf serve: session files: %s\n", displayErr(err))
	}
}

func loadSessionCursors(db *store.Store, tail *sessionread.Tail) error {
	rows, err := db.LoadSessionCursors()
	if err != nil {
		return err
	}
	cursors := make([]sessionread.Cursor, 0, len(rows))
	for _, row := range rows {
		cursors = append(cursors, sessionread.Cursor{
			Path:          row.Path,
			Size:          row.Size,
			Mtime:         row.Mtime,
			Offset:        row.Offset,
			Rowid:         row.Rowid,
			Order:         row.Order,
			WALSize:       row.WALSize,
			WALMtime:      row.WALMtime,
			HasWAL:        row.HasWAL,
			ChangeCounter: row.ChangeCounter,
		})
	}
	tail.Restore(cursors)
	return nil
}

func saveSessionCursors(db *store.Store, tail *sessionread.Tail) error {
	snap := tail.Snapshot()
	rows := make([]store.SessionCursor, 0, len(snap))
	for _, cur := range snap {
		rows = append(rows, store.SessionCursor{
			Path:          cur.Path,
			Size:          cur.Size,
			Mtime:         cur.Mtime,
			Offset:        cur.Offset,
			Rowid:         cur.Rowid,
			Order:         cur.Order,
			WALSize:       cur.WALSize,
			WALMtime:      cur.WALMtime,
			HasWAL:        cur.HasWAL,
			ChangeCounter: cur.ChangeCounter,
		})
	}
	return db.PutSessionCursors(rows)
}

func storeReasoning(db *store.Store, blocks []sessionread.Reasoning) error {
	if len(blocks) == 0 {
		return nil
	}
	recs := make([]record.Record, 0, len(blocks))
	for _, block := range blocks {
		recs = append(recs, reasoningRecord(block))
	}
	_, err := db.Insert(recs)
	return err
}

func reasoningRecord(block sessionread.Reasoning) record.Record {
	name := "sdf.session.reasoning"
	session := block.SessionID
	event := block.EventID
	return record.Record{
		Signal:    "logs",
		SessionID: &session,
		Name:      &name,
		Attributes: map[string]any{
			"session.id":   session,
			"reasoning":    block.Text,
			"order":        int64(block.Order),
			"sdf.event_id": event,
			"event.name":   name,
		},
		Resource: map[string]any{},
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

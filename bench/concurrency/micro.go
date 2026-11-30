package main

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"time"

	"github.com/paulpham157/sdf/internal/store"
)

// runMicro measures process startup, in-process inserts, open cost, and
// commit grouping. It does not start sdf serve. dur is the timed window
// for each insert loop.
func runMicro(bin string, dur time.Duration) ([]Result, error) {
	var out []Result
	ver, err := runVersion(bin, 1, 40)
	if err != nil {
		return nil, err
	}
	out = append(out, ver)
	par, err := runVersion(bin, 32, 0)
	if err != nil {
		return nil, err
	}
	par.WallSec = 0
	// runVersion with agents 32 uses a one-second parallel burst when count is 0.
	out = append(out, par)

	id, err := runIdentity(bin)
	if err != nil {
		return nil, err
	}
	out = append(out, id)

	cold, err := runInproc(1, dur, 0)
	if err != nil {
		return nil, err
	}
	out = append(out, cold)
	warm, err := runInproc(1, dur, 10_000)
	if err != nil {
		return nil, err
	}
	out = append(out, warm)
	parallel, err := runInproc(16, dur, 0)
	if err != nil {
		return nil, err
	}
	out = append(out, parallel)

	for _, n := range []int{1, 32} {
		r, err := runOpenDecision(n, dur)
		if err != nil {
			return nil, err
		}
		out = append(out, r)
	}

	for _, syncMode := range []string{"NORMAL", "FULL"} {
		for _, group := range []int{1, 8, 32} {
			if syncMode == "FULL" && group != 1 {
				continue
			}
			r, err := runGroup(dur, syncMode, group)
			if err != nil {
				return nil, err
			}
			out = append(out, r)
		}
	}
	return out, nil
}

func runVersion(bin string, agents, count int) (Result, error) {
	res := Result{
		Scenario: "startup-version",
		Agents:   agents,
		Ops:      map[string]*samples{"version": {}},
		Note:     "sdf version does not open the database. This is process startup.",
	}
	if agents == 1 {
		t0 := time.Now()
		for i := 0; i < count; i++ {
			_, stderr, d, err := runSDF(bin, "", "version")
			res.Ops["version"].add(classifyCommand("", stderr, err), d, stderr)
		}
		res.wall = time.Since(t0)
		res.WallSec = res.wall.Seconds()
		return res, nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	var wg sync.WaitGroup
	t0 := time.Now()
	for i := 0; i < agents; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for ctx.Err() == nil {
				_, stderr, d, err := runSDF(bin, "", "version")
				res.Ops["version"].add(classifyCommand("", stderr, err), d, stderr)
			}
		}()
	}
	wg.Wait()
	res.wall = time.Since(t0)
	res.WallSec = res.wall.Seconds()
	res.Note = "32 processes running sdf version for about 1s. Startup under fork contention."
	return res, nil
}

func runIdentity(bin string) (Result, error) {
	dir, err := os.MkdirTemp("", "sdf-bench-id-")
	if err != nil {
		return Result{}, err
	}
	defer os.RemoveAll(dir)
	dbPath := filepath.Join(dir, "telemetry.sqlite")
	if err := seedDecisions(dbPath, 1); err != nil {
		return Result{}, err
	}
	res := Result{
		Scenario: "decision-add-identity",
		Agents:   1,
		Ops:      map[string]*samples{"decision-add": {}},
		Note:     "One decision add with --decided-by omitted, so the gh and git lookup runs. The other CLI cells pass --decided-by benchuser.",
	}
	t0 := time.Now()
	_, stderr, d, err := runSDF(bin, "",
		"decision", "add",
		"--db", dbPath,
		"--id", "identity-once",
		"--statement", "Record who decided without a flag.",
		"--status", "decision",
	)
	res.Ops["decision-add"].add(classifyCommand("", stderr, err), d, stderr+" "+errString(err))
	res.wall = time.Since(t0)
	res.WallSec = res.wall.Seconds()
	return res, nil
}

func runInproc(agents int, dur time.Duration, warmRows int) (Result, error) {
	dir, err := os.MkdirTemp("", "sdf-bench-inproc-")
	if err != nil {
		return Result{}, err
	}
	defer os.RemoveAll(dir)
	path := filepath.Join(dir, "telemetry.sqlite")
	s, err := store.Open(path)
	if err != nil {
		return Result{}, err
	}
	defer s.Close()
	for inserted := 0; inserted < warmRows; {
		n, err := s.Insert(benchRecords())
		if err != nil {
			return Result{}, err
		}
		inserted += n
	}
	name := "inproc-insert"
	note := "store.Insert of 8 log records on one Store, one connection, the production mutex and synchronous=NORMAL. Includes redact and JSON."
	if warmRows > 0 {
		name = "inproc-insert-warm"
		note = fmt.Sprintf("Same insert after %d rows were already committed.", warmRows)
	}
	if agents > 1 {
		note = "Sixteen goroutines call store.Insert on one Store. The mutex and the single connection serialize them."
	}
	res := Result{
		Scenario: name,
		Agents:   agents,
		Ops:      map[string]*samples{"insert": {}},
		Note:     note,
	}
	ctx, cancel := context.WithTimeout(context.Background(), dur)
	defer cancel()
	var wg sync.WaitGroup
	t0 := time.Now()
	var rows atomic.Int64
	for i := 0; i < agents; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for ctx.Err() == nil {
				t1 := time.Now()
				n, err := s.Insert(benchRecords())
				d := time.Since(t1)
				if err != nil {
					res.Ops["insert"].add(classifyText(err.Error()), d, err.Error())
					continue
				}
				rows.Add(int64(n))
				res.Ops["insert"].add(kindOK, d, "")
			}
		}()
	}
	wg.Wait()
	res.wall = time.Since(t0)
	res.WallSec = res.wall.Seconds()
	res.DBBytes = dbBytes(path)
	if res.WallSec > 0 {
		res.RowsPerSec = float64(rows.Load()) / res.WallSec
		res.CommitsPerSec = float64(res.Ops["insert"].op(res.wall).OK) / res.WallSec
	}
	return res, nil
}

func runOpenDecision(agents int, dur time.Duration) (Result, error) {
	dir, err := os.MkdirTemp("", "sdf-bench-open-")
	if err != nil {
		return Result{}, err
	}
	defer os.RemoveAll(dir)
	path := filepath.Join(dir, "telemetry.sqlite")
	if err := seedDecisions(path, 1); err != nil {
		return Result{}, err
	}
	res := Result{
		Scenario: "open-decision",
		Agents:   agents,
		Ops:      map[string]*samples{"open-add-close": {}},
		Note:     "In-process store.Open, one decision insert, and Close. No process start. Compared with decision-add, the gap is process startup.",
	}
	ctx, cancel := context.WithTimeout(context.Background(), dur)
	defer cancel()
	var wg sync.WaitGroup
	t0 := time.Now()
	for i := 0; i < agents; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for ctx.Err() == nil {
				t1 := time.Now()
				err := openAndAdd(path)
				d := time.Since(t1)
				if err != nil {
					res.Ops["open-add-close"].add(classifyText(err.Error()), d, err.Error())
					continue
				}
				res.Ops["open-add-close"].add(kindOK, d, "")
			}
		}()
	}
	wg.Wait()
	res.wall = time.Since(t0)
	res.WallSec = res.wall.Seconds()
	res.DBBytes = dbBytes(path)
	return res, nil
}

func openAndAdd(path string) error {
	s, err := store.Open(path)
	if err != nil {
		return err
	}
	err = s.InsertDecision(store.Decision{
		ID:              nextDecisionID(),
		Statement:       "Opened the store, appended one decision, and closed it.",
		Status:          "decision",
		RecordedAt:      time.Now().UTC().Format("2006-01-02T15:04:05.000000Z07:00"),
		DecidedBy:       "benchuser",
		DecidedBySource: "flag",
		Reason:          "open cost",
	})
	cerr := s.Close()
	if err != nil {
		return err
	}
	return cerr
}

const groupInsertSQL = `
INSERT INTO records (
	received_at, signal, service_name, session_id, name,
	start_unix_nano, end_unix_nano, time_unix_nano, value,
	metric_unit, metric_temporality, metric_kind,
	attributes_json, resource_json, body,
	trace_id, span_id, parent_span_id,
	status_code, status_message
) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
`

const groupAttrJSON = `{"event.name":"claude_code.api_request","gen_ai.request.model":"sample-model","gen_ai.usage.input_tokens":"1200","gen_ai.usage.output_tokens":"80","session.id":"bench-session","tool_name":"Bash"}`
const groupResJSON = `{"host.name":"bench","service.name":"claude-code","session.id":"bench-session"}`

// runGroup commits `group` exports (group * recordsPerExport rows) per
// transaction on a raw connection. It is not store.Insert. FULL with
// group 1 is the fsync comparison against the production NORMAL setting.
func runGroup(dur time.Duration, syncMode string, group int) (Result, error) {
	dir, err := os.MkdirTemp("", "sdf-bench-group-")
	if err != nil {
		return Result{}, err
	}
	defer os.RemoveAll(dir)
	path := filepath.Join(dir, "telemetry.sqlite")
	s, err := store.Open(path)
	if err != nil {
		return Result{}, err
	}
	if err := s.Close(); err != nil {
		return Result{}, err
	}
	db, err := openRaw(path, syncMode, false)
	if err != nil {
		return Result{}, err
	}
	defer db.Close()
	if _, err := db.Exec(`PRAGMA synchronous = ` + syncMode); err != nil {
		return Result{}, err
	}
	stmt, err := db.Prepare(groupInsertSQL)
	if err != nil {
		return Result{}, err
	}
	defer stmt.Close()

	res := Result{
		Scenario:    "group-commit",
		Agents:      1,
		Group:       group,
		Synchronous: syncMode,
		Ops:         map[string]*samples{"commit": {}},
		Note:        "Raw SQL on the production schema, one connection. Each commit is group exports of 8 rows plus the records_revision bump. Not the HTTP handler.",
	}
	ctx, cancel := context.WithTimeout(context.Background(), dur)
	defer cancel()
	rows := group * recordsPerExport
	var committedRows int
	t0 := time.Now()
	for ctx.Err() == nil {
		d, err := commitBatch(db, stmt, rows)
		if err != nil {
			if ctx.Err() != nil {
				break
			}
			res.Ops["commit"].add(classifyText(err.Error()), d, err.Error())
			return Result{}, err
		}
		committedRows += rows
		res.Ops["commit"].add(kindOK, d, "")
	}
	res.wall = time.Since(t0)
	res.WallSec = res.wall.Seconds()
	res.DBBytes = dbBytes(path)
	if res.WallSec > 0 {
		res.RowsPerSec = float64(committedRows) / res.WallSec
		res.CommitsPerSec = float64(res.Ops["commit"].op(res.wall).OK) / res.WallSec
	}
	return res, nil
}

func commitBatch(db *sql.DB, stmt *sql.Stmt, rows int) (time.Duration, error) {
	t0 := time.Now()
	tx, err := db.Begin()
	if err != nil {
		return time.Since(t0), err
	}
	txStmt := tx.Stmt(stmt)
	defer txStmt.Close()
	received := time.Now().UTC().Format("2006-01-02T15:04:05.000000Z07:00")
	for i := 0; i < rows; i++ {
		if _, err := txStmt.Exec(
			received, "logs", "claude-code", "bench-session", "claude_code.api_request",
			nil, nil, int64(1_700_000_000_000_000_000+i), nil,
			nil, nil, nil,
			groupAttrJSON, groupResJSON, "claude_code.api_request",
			nil, nil, nil,
			nil, nil,
		); err != nil {
			_ = tx.Rollback()
			return time.Since(t0), err
		}
	}
	res, err := tx.Exec(`UPDATE records_revision SET generation = generation + 1 WHERE id = 1`)
	if err != nil {
		_ = tx.Rollback()
		return time.Since(t0), err
	}
	n, err := res.RowsAffected()
	if err != nil {
		_ = tx.Rollback()
		return time.Since(t0), err
	}
	if n != 1 {
		_ = tx.Rollback()
		return time.Since(t0), fmt.Errorf("records_revision update affected %d rows", n)
	}
	if err := tx.Commit(); err != nil {
		return time.Since(t0), err
	}
	return time.Since(t0), nil
}

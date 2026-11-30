package main

import (
	"bytes"
	"context"
	"database/sql"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	_ "modernc.org/sqlite"

	"github.com/paulpham157/sdf/internal/store"
)

// processMode selects the mix for one cell of the matrix.
type processMode int

const (
	modeOTLP processMode = iota
	modeCLI
	modeMixed
	modePaced
)

func (m processMode) String() string {
	switch m {
	case modeOTLP:
		return "otlp"
	case modeCLI:
		return "cli"
	case modeMixed:
		return "mixed"
	case modePaced:
		return "paced"
	default:
		return "unknown"
	}
}

type cell struct {
	bin      string
	mode     processMode
	agents   int
	duration time.Duration
	raised   bool
	bodies   exportBodies
}

func (c cell) scenarioName() string {
	name := c.mode.String()
	if c.mode == modeOTLP && c.raised {
		return "otlp-raised"
	}
	if c.mode == modeOTLP {
		return "otlp"
	}
	return name
}

// runCell is one fresh database and one timed window.
func runCell(c cell) (Result, error) {
	dir, err := os.MkdirTemp("", "sdf-bench-")
	if err != nil {
		return Result{}, err
	}
	defer os.RemoveAll(dir)
	dbPath := filepath.Join(dir, "telemetry.sqlite")
	if err := seedDecisions(dbPath, 32); err != nil {
		return Result{}, err
	}

	var srv *serveProc
	if c.mode != modeCLI {
		srv, err = startServe(c.bin, dbPath, c.raised)
		if err != nil {
			return Result{}, err
		}
		defer srv.stop()
	}

	res := Result{
		Scenario: c.scenarioName(),
		Agents:   c.agents,
		Ops:      map[string]*samples{},
	}
	for _, name := range []string{"otlp", "decision-add", "hook-stop", "brief", "lock-probe", "read-probe"} {
		res.Ops[name] = &samples{}
	}

	ctx, cancel := context.WithTimeout(context.Background(), c.duration)
	defer cancel()
	var wg sync.WaitGroup
	var cpu0 time.Duration
	if srv != nil {
		cpu0, _ = serveCPU(srv.pid())
	}
	wg.Add(2)
	go func() {
		defer wg.Done()
		lockProbe(ctx, dbPath, res.Ops["lock-probe"])
	}()
	go func() {
		defer wg.Done()
		readProbe(ctx, dbPath, res.Ops["read-probe"])
	}()

	start := time.Now()
	for i := 0; i < c.agents; i++ {
		agent := i
		switch c.mode {
		case modeOTLP:
			wg.Add(1)
			go func() {
				defer wg.Done()
				otlpLoop(ctx, srv.url, c.bodies, true, res.Ops["otlp"])
			}()
		case modeCLI:
			wg.Add(1)
			go func() {
				defer wg.Done()
				cliLoop(ctx, c.bin, dbPath, res)
			}()
		case modeMixed:
			wg.Add(2)
			go func() {
				defer wg.Done()
				otlpLoop(ctx, srv.url, c.bodies, true, res.Ops["otlp"])
			}()
			go func() {
				defer wg.Done()
				cliOnce(c.bin, dbPath, res)
			}()
		case modePaced:
			wg.Add(2)
			go func() {
				defer wg.Done()
				otlpLoop(ctx, srv.url, c.bodies, false, res.Ops["otlp"])
			}()
			go func() {
				defer wg.Done()
				if c.agents > 1 {
					delay := time.Duration(agent) * c.duration / time.Duration(c.agents)
					if !sleepCtx(ctx, delay) {
						return
					}
				}
				cliOnce(c.bin, dbPath, res)
			}()
		}
	}
	wg.Wait()
	wall := time.Since(start)
	res.WallSec = wall.Seconds()
	if srv != nil {
		cpu1, err := serveCPU(srv.pid())
		if err == nil && cpu1 >= cpu0 {
			res.ServeCPUSec = (cpu1 - cpu0).Seconds()
		}
	}
	res.DBBytes = dbBytes(dbPath)
	res.wall = wall
	return res, nil
}

func otlpLoop(ctx context.Context, base string, bodies exportBodies, saturate bool, dest *samples) {
	client := &http.Client{Transport: &http.Transport{
		Proxy:               nil,
		DialContext:         (&net.Dialer{Timeout: 2 * time.Second, KeepAlive: 30 * time.Second}).DialContext,
		MaxIdleConns:        1,
		MaxIdleConnsPerHost: 1,
		MaxConnsPerHost:     1,
		IdleConnTimeout:     90 * time.Second,
		DisableCompression:  true,
		ForceAttemptHTTP2:   false,
	}}
	defer client.CloseIdleConnections()
	var i int
	var next time.Time
	for ctx.Err() == nil {
		if !saturate {
			now := time.Now()
			if next.IsZero() {
				next = now
			}
			if now.Before(next) && !sleepCtx(ctx, next.Sub(now)) {
				return
			}
			next = next.Add(pacedInterval)
		}
		path, body := bodies.at(i)
		i++
		code, d, err := postExport(client, base+path, body)
		if err != nil {
			dest.add(classifyText(err.Error()), d, err.Error())
			continue
		}
		k := kindFromStatus(code)
		dest.add(k, d, fmt.Sprintf("HTTP %d", code))
		if k == kindHTTP429 || k == kindHTTP503 {
			if !sleepCtx(ctx, rejectBackoff) {
				return
			}
		}
	}
}

func kindFromStatus(code int) kind {
	switch {
	case code >= 200 && code < 300:
		return kindOK
	case code == 429:
		return kindHTTP429
	case code == 503:
		return kindHTTP503
	case code >= 500:
		return kindHTTP5xx
	default:
		return kindOther
	}
}

func postExport(client *http.Client, url string, body []byte) (int, time.Duration, error) {
	ctx, cancel := context.WithTimeout(context.Background(), commandTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(body))
	if err != nil {
		return 0, 0, err
	}
	req.Header.Set("Content-Type", "application/x-protobuf")
	t0 := time.Now()
	resp, err := client.Do(req)
	d := time.Since(t0)
	if err != nil {
		return 0, d, err
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, resp.Body)
	return resp.StatusCode, d, nil
}

func cliLoop(ctx context.Context, bin, dbPath string, res Result) {
	for ctx.Err() == nil {
		cliOnce(bin, dbPath, res)
	}
}

func cliOnce(bin, dbPath string, res Result) {
	runBrief(bin, dbPath, res.Ops["brief"])
	runDecisionAdd(bin, dbPath, res.Ops["decision-add"])
	runHookStop(bin, dbPath, res.Ops["hook-stop"])
}

var idSeq atomic.Uint64

func nextDecisionID() string {
	return fmt.Sprintf("bench-%d", idSeq.Add(1))
}

func runDecisionAdd(bin, dbPath string, dest *samples) {
	id := nextDecisionID()
	stdout, stderr, d, err := runSDF(bin, "",
		"decision", "add",
		"--db", dbPath,
		"--id", id,
		"--statement", "Keep the local store in one SQLite file until a measured limit says otherwise.",
		"--status", "decision",
		"--decided-by", "benchuser",
		"--alternatives", "postgres or sqlite",
		"--reason", "recorded by the concurrency bench",
	)
	dest.add(classifyCommand(stdout, stderr, err), d, stderr+" "+errString(err))
}

func runBrief(bin, dbPath string, dest *samples) {
	stdout, stderr, d, err := runSDF(bin, "", "decision", "brief", "--db", dbPath)
	if err == nil && strings.Contains(stdout, "sdf decision brief unavailable") {
		dest.add(kindUnavailable, d, stdout)
		return
	}
	dest.add(classifyCommand(stdout, stderr, err), d, stderr+" "+errString(err))
}

func runHookStop(bin, dbPath string, dest *samples) {
	// A session id makes the hook open the store. The hook exits 0 when
	// the read fails, so a lock here is not visible in the status.
	stdin := `{"session_id":"bench-session","stop_hook_active":false}`
	stdout, stderr, d, err := runSDF(bin, stdin, "hook", "stop", "--agent", "claude-code", "--db", dbPath)
	dest.add(classifyCommand(stdout, stderr, err), d, stderr+" "+errString(err))
}

func classifyCommand(stdout, stderr string, err error) kind {
	if err == nil {
		return kindOK
	}
	msg := stderr + " " + err.Error()
	return classifyText(msg)
}

func errString(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}

func runSDF(bin, stdin string, args ...string) (stdout, stderr string, d time.Duration, err error) {
	ctx, cancel := context.WithTimeout(context.Background(), commandTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, bin, args...)
	cmd.Env = benchEnv()
	cmd.Stdin = strings.NewReader(stdin)
	var outBuf, errBuf bytes.Buffer
	cmd.Stdout = &outBuf
	cmd.Stderr = &errBuf
	t0 := time.Now()
	err = cmd.Run()
	d = time.Since(t0)
	stdout = outBuf.String()
	stderr = errBuf.String()
	if ctx.Err() == context.DeadlineExceeded {
		return stdout, stderr, d, fmt.Errorf("deadline exceeded: %w", err)
	}
	return stdout, stderr, d, err
}

func seedDecisions(path string, n int) error {
	s, err := store.Open(path)
	if err != nil {
		return err
	}
	defer s.Close()
	now := time.Now().UTC().Format("2006-01-02T15:04:05.000000Z07:00")
	for i := 0; i < n; i++ {
		err := s.InsertDecision(store.Decision{
			ID:              fmt.Sprintf("seed-%d", i),
			Statement:       "Seeded decision so brief has a small history to rank.",
			Status:          "decision",
			RecordedAt:      now,
			DecidedBy:       "benchuser",
			DecidedBySource: "flag",
		})
		if err != nil {
			return err
		}
	}
	return nil
}

func lockProbe(ctx context.Context, path string, dest *samples) {
	db, err := openRaw(path, "NORMAL", false)
	if err != nil {
		dest.add(kindOther, 0, err.Error())
		return
	}
	defer db.Close()
	for ctx.Err() == nil {
		t0 := time.Now()
		_, err := db.ExecContext(ctx, `BEGIN IMMEDIATE`)
		d := time.Since(t0)
		if ctx.Err() != nil {
			return
		}
		if err != nil {
			dest.add(classifyText(err.Error()), d, err.Error())
		} else {
			_, _ = db.Exec(`ROLLBACK`)
			dest.add(kindOK, d, "")
		}
		if !sleepCtx(ctx, probeGap) {
			return
		}
	}
}

func readProbe(ctx context.Context, path string, dest *samples) {
	db, err := openRaw(path, "", true)
	if err != nil {
		dest.add(kindOther, 0, err.Error())
		return
	}
	defer db.Close()
	for ctx.Err() == nil {
		t0 := time.Now()
		var id int64
		err := db.QueryRowContext(ctx, `SELECT COALESCE(MAX(id), 0) FROM records`).Scan(&id)
		d := time.Since(t0)
		if ctx.Err() != nil {
			return
		}
		if err != nil {
			dest.add(classifyText(err.Error()), d, err.Error())
		} else {
			dest.add(kindOK, d, "")
		}
		if !sleepCtx(ctx, probeGap) {
			return
		}
	}
}

func openRaw(path, syncMode string, readOnly bool) (*sql.DB, error) {
	q := "_pragma=busy_timeout(5000)"
	if syncMode != "" {
		q += "&_pragma=synchronous(" + syncMode + ")"
	}
	if readOnly {
		q += "&mode=ro"
	}
	db, err := sql.Open("sqlite", fileDSN(path, q))
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(1)
	return db, nil
}

func fileDSN(path, query string) string {
	abs, err := filepath.Abs(path)
	if err != nil {
		abs = path
	}
	p := filepath.ToSlash(abs)
	if !strings.HasPrefix(p, "/") {
		p = "/" + p
	}
	return (&url.URL{Scheme: "file", Path: p, RawQuery: query}).String()
}

func dbBytes(path string) int64 {
	var n int64
	for _, p := range []string{path, path + "-wal", path + "-shm"} {
		fi, err := os.Stat(p)
		if err == nil {
			n += fi.Size()
		}
	}
	return n
}

func sleepCtx(ctx context.Context, d time.Duration) bool {
	if d <= 0 {
		return ctx.Err() == nil
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-t.C:
		return true
	}
}

package server_test

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"math"
	"net"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	collogspb "go.opentelemetry.io/proto/otlp/collector/logs/v1"
	commonpb "go.opentelemetry.io/proto/otlp/common/v1"
	logspb "go.opentelemetry.io/proto/otlp/logs/v1"
	"google.golang.org/genproto/googleapis/rpc/errdetails"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/status"

	"github.com/paulpham157/sdf/internal/netlimit"
	"github.com/paulpham157/sdf/internal/record"
	"github.com/paulpham157/sdf/internal/server"
	"github.com/paulpham157/sdf/internal/store"
)

func TestQueuedExportsStayContiguousAndOrdered(t *testing.T) {
	db, err := store.Open(filepath.Join(t.TempDir(), "telemetry.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	srv := &server.Server{Host: "127.0.0.1", HTTPPort: 0, GRPCPort: 0, Store: db, Quiet: true}
	entered := make(chan struct{})
	release := make(chan struct{})
	var once sync.Once
	srv.SetGatherWait(func() {
		once.Do(func() { close(entered) })
		<-release
	})
	if err := srv.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		select {
		case <-release:
		default:
			close(release)
		}
		srv.Shutdown()
		_ = db.Close()
	})
	addr := srv.HTTPAddress()
	names := []string{"a", "b", "c"}
	one := len(traceBody(names[0], 2))
	errc := make(chan error, len(names))
	resc := make(chan rawResponse, len(names))
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		resc <- postTrace(t, addr, names[0], 2, errc)
	}()
	select {
	case <-entered:
	case err := <-errc:
		t.Fatal(err)
	case <-time.After(3 * time.Second):
		t.Fatal("writer did not take the first export")
	}
	for i, name := range names[1:] {
		wg.Add(1)
		go func() {
			defer wg.Done()
			resc <- postTrace(t, addr, name, 2, errc)
		}()
		waitBudget(t, srv, (i+2)*one)
		time.Sleep(50 * time.Millisecond)
	}
	close(release)
	wg.Wait()
	for range names {
		resp := <-resc
		if resp.StatusCode != 200 {
			t.Fatalf("status %d %q", resp.StatusCode, resp.body)
		}
	}
	rows := mustLoad(t, db)
	if len(rows) != 6 {
		t.Fatalf("stored %d", len(rows))
	}
	got := make([]string, len(rows))
	for i, rec := range rows {
		got[i], _ = rec.Attributes["batch"].(string)
		if i > 0 && rec.ID != rows[i-1].ID+1 {
			t.Fatalf("id %d after %d", rec.ID, rows[i-1].ID)
		}
	}
	want := []string{"a", "a", "b", "b", "c", "c"}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("order %v", got)
		}
	}
}

func TestConcurrentExportsDoNotInterleave(t *testing.T) {
	db, err := store.Open(filepath.Join(t.TempDir(), "telemetry.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	srv := &server.Server{
		Host: "127.0.0.1", HTTPPort: 0, GRPCPort: 0, Store: db, Quiet: true,
		Limits: netlimit.Limits{MaxConns: 64, MaxConnsPerIP: 64, ExemptPerIP: true},
	}
	if err := srv.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		srv.Shutdown()
		_ = db.Close()
	})
	const n = 8
	const spans = 3
	var wg sync.WaitGroup
	errc := make(chan error, n)
	wg.Add(n)
	for i := 0; i < n; i++ {
		name := string(rune('a' + i))
		go func() {
			defer wg.Done()
			resp := postTrace(t, srv.HTTPAddress(), name, spans, errc)
			if resp.StatusCode != 200 {
				errc <- errors.New(resp.body)
			}
		}()
	}
	wg.Wait()
	close(errc)
	for err := range errc {
		if err != nil {
			t.Fatal(err)
		}
	}
	rows := mustLoad(t, db)
	if len(rows) != n*spans {
		t.Fatalf("stored %d", len(rows))
	}
	var prev string
	seen := map[string]bool{}
	for i, rec := range rows {
		batch, _ := rec.Attributes["batch"].(string)
		if batch != prev {
			if seen[batch] {
				t.Fatalf("batch %s resumed at row %d", batch, i)
			}
			seen[batch] = true
			prev = batch
		}
		if i > 0 && rec.ID != rows[i-1].ID+1 {
			t.Fatalf("id %d after %d", rec.ID, rows[i-1].ID)
		}
	}
	if len(seen) != n {
		t.Fatalf("batches %d", len(seen))
	}
}

func TestDedupKeysKeepTheFirstQueuedCopy(t *testing.T) {
	db, err := store.Open(filepath.Join(t.TempDir(), "telemetry.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	srv := &server.Server{Host: "127.0.0.1", HTTPPort: 0, GRPCPort: 0, Store: db, Quiet: true}
	if err := srv.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		srv.Shutdown()
		_ = db.Close()
	})
	client := logsClient(t, srv.GRPCAddress())
	ctx := context.Background()
	for _, note := range []string{"first", "second"} {
		if _, err := client.Export(ctx, apiRequestLog(note)); err != nil {
			t.Fatal(err)
		}
		if _, err := client.Export(ctx, codexCompleted(note)); err != nil {
			t.Fatal(err)
		}
	}
	rows := mustLoad(t, db)
	if len(rows) != 4 {
		t.Fatalf("stored %d", len(rows))
	}
	if noteOf(rows[0]) != "first" || deref(rows[0].Name) != "claude_code.api_request" {
		t.Fatalf("first api row %+v", rows[0])
	}
	if noteOf(rows[1]) != "first" || deref(rows[1].Name) != "codex.sse_event" {
		t.Fatalf("first codex row %+v", rows[1])
	}
	if rows[2].ID < rows[0].ID || noteOf(rows[2]) != "second" {
		t.Fatalf("second api row %+v", rows[2])
	}
	if rows[3].ID < rows[1].ID || noteOf(rows[3]) != "second" {
		t.Fatalf("second codex row %+v", rows[3])
	}
}

func TestNaNExportDoesNotPoisonAValidOne(t *testing.T) {
	db, err := store.Open(filepath.Join(t.TempDir(), "telemetry.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	srv := &server.Server{Host: "127.0.0.1", HTTPPort: 0, GRPCPort: 0, Store: db, Quiet: true}
	if err := srv.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		srv.Shutdown()
		_ = db.Close()
	})
	client := logsClient(t, srv.GRPCAddress())
	errc := make(chan error, 1)
	go func() {
		_, err := client.Export(context.Background(), nanLog())
		errc <- err
	}()
	resp := postTrace(t, srv.HTTPAddress(), "ok", 1, nil)
	if resp.StatusCode != 200 {
		t.Fatalf("valid export %d %q", resp.StatusCode, resp.body)
	}
	err = <-errc
	if status.Code(err) != codes.Internal {
		t.Fatalf("NaN export: %v", err)
	}
	rows := mustLoad(t, db)
	if len(rows) != 1 || rows[0].Attributes["batch"] != "ok" {
		t.Fatalf("%+v", rows)
	}
}

func TestExecFailureIsNot200(t *testing.T) {
	db, err := store.Open(filepath.Join(t.TempDir(), "telemetry.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	db.SetInsertStmtHook(func() error { return errors.New("forced exec") })
	srv := &server.Server{Host: "127.0.0.1", HTTPPort: 0, GRPCPort: 0, Store: db, Quiet: true}
	if err := srv.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		srv.Shutdown()
		_ = db.Close()
	})
	resp := postTrace(t, srv.HTTPAddress(), "x", 1, nil)
	if resp.StatusCode != 500 || resp.body != "store error" {
		t.Fatalf("%d %q", resp.StatusCode, resp.body)
	}
	client := logsClient(t, srv.GRPCAddress())
	_, err = client.Export(context.Background(), apiRequestLog("x"))
	if status.Code(err) != codes.Internal {
		t.Fatalf("grpc %v", err)
	}
	if rows := mustLoad(t, db); len(rows) != 0 {
		t.Fatalf("stored %d", len(rows))
	}
}

func TestLockIsRetryable(t *testing.T) {
	db, err := store.Open(filepath.Join(t.TempDir(), "telemetry.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	db.SetInsertStmtHook(func() error { return codedLock{} })
	srv := &server.Server{Host: "127.0.0.1", HTTPPort: 0, GRPCPort: 0, Store: db, Quiet: true}
	if err := srv.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		srv.Shutdown()
		_ = db.Close()
	})
	resp := postTrace(t, srv.HTTPAddress(), "x", 1, nil)
	if resp.StatusCode != 503 || resp.body != "database is locked" || resp.Header.Get("Retry-After") != "1" || !resp.Close {
		t.Fatalf("%d %q retry %q close %v", resp.StatusCode, resp.body, resp.Header.Get("Retry-After"), resp.Close)
	}
	client := logsClient(t, srv.GRPCAddress())
	_, err = client.Export(context.Background(), apiRequestLog("x"))
	st, ok := status.FromError(err)
	if !ok || st.Code() != codes.Unavailable || st.Message() != "database is locked" {
		t.Fatalf("grpc %v", err)
	}
	var delay time.Duration
	found := false
	for _, d := range st.Details() {
		info, ok := d.(*errdetails.RetryInfo)
		if !ok {
			continue
		}
		found = true
		delay = info.GetRetryDelay().AsDuration()
	}
	if !found || delay != time.Second {
		t.Fatalf("retry info %v delay %s", st.Details(), delay)
	}
	if rows := mustLoad(t, db); len(rows) != 0 {
		t.Fatalf("stored %d", len(rows))
	}
}

func TestBeginImmediateLockTimeoutIsRetryable(t *testing.T) {
	path := filepath.Join(t.TempDir(), "telemetry.sqlite")
	db, err := store.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	hold, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	hold.SetMaxOpenConns(1)
	conn, err := hold.Conn(context.Background())
	if err != nil {
		hold.Close()
		t.Fatal(err)
	}
	if _, err := conn.ExecContext(context.Background(), `BEGIN IMMEDIATE`); err != nil {
		conn.Close()
		hold.Close()
		t.Fatal(err)
	}
	srv := &server.Server{Host: "127.0.0.1", HTTPPort: 0, GRPCPort: 0, Store: db, Quiet: true}
	if err := srv.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		srv.Shutdown()
		_, _ = conn.ExecContext(context.Background(), `ROLLBACK`)
		conn.Close()
		hold.Close()
		_ = db.Close()
	})
	start := time.Now()
	resp := postTrace(t, srv.HTTPAddress(), "x", 1, nil)
	if time.Since(start) < 4*time.Second {
		t.Fatalf("http returned in %s, want the busy_timeout", time.Since(start))
	}
	if resp.StatusCode != 503 || resp.body != "database is locked" || resp.Header.Get("Retry-After") != "1" || !resp.Close {
		t.Fatalf("%d %q retry %q close %v", resp.StatusCode, resp.body, resp.Header.Get("Retry-After"), resp.Close)
	}
	start = time.Now()
	client := logsClient(t, srv.GRPCAddress())
	_, err = client.Export(context.Background(), apiRequestLog("x"))
	if time.Since(start) < 4*time.Second {
		t.Fatalf("grpc returned in %s, want the busy_timeout", time.Since(start))
	}
	st, ok := status.FromError(err)
	if !ok || st.Code() != codes.Unavailable || st.Message() != "database is locked" {
		t.Fatalf("grpc %v", err)
	}
	var delay time.Duration
	found := false
	for _, d := range st.Details() {
		info, ok := d.(*errdetails.RetryInfo)
		if !ok {
			continue
		}
		found = true
		delay = info.GetRetryDelay().AsDuration()
	}
	if !found || delay != time.Second {
		t.Fatalf("retry info %v delay %s", st.Details(), delay)
	}
	_, _ = conn.ExecContext(context.Background(), `ROLLBACK`)
	if rows := mustLoad(t, db); len(rows) != 0 {
		t.Fatalf("stored %d", len(rows))
	}
}

// codedLock is SQLITE_BUSY. Code matches the result code store.SQLiteLock reads.
type codedLock struct{}

func (codedLock) Error() string { return "database is locked" }
func (codedLock) Code() int     { return 5 }

func TestRowsAreVisibleBefore200(t *testing.T) {
	dir := t.TempDir()
	db, err := store.Open(filepath.Join(dir, "telemetry.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	path := db.Path()
	seen := make(chan struct{})
	srv := &server.Server{Host: "127.0.0.1", HTTPPort: 0, GRPCPort: 0, Store: db, Quiet: true}
	srv.SetBlockAfterInsert(func(context.Context) {
		ro, err := store.OpenReadOnly(path)
		if err != nil {
			t.Error(err)
			close(seen)
			return
		}
		defer ro.Close()
		rows, err := ro.Load()
		if err != nil {
			t.Error(err)
		}
		if len(rows) != 1 {
			t.Errorf("read-only saw %d rows before the response", len(rows))
		}
		close(seen)
	})
	if err := srv.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		srv.Shutdown()
		_ = db.Close()
	})
	resp := postTrace(t, srv.HTTPAddress(), "vis", 1, nil)
	select {
	case <-seen:
	case <-time.After(3 * time.Second):
		t.Fatal("post-commit hook did not run")
	}
	if resp.StatusCode != 200 {
		t.Fatalf("%d %q", resp.StatusCode, resp.body)
	}
}

func TestWriteQueueFullReleasesBudget(t *testing.T) {
	db, err := store.Open(filepath.Join(t.TempDir(), "telemetry.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	release := make(chan struct{})
	entered := make(chan struct{})
	var once sync.Once
	srv := &server.Server{
		Host: "127.0.0.1", HTTPPort: 0, GRPCPort: 0, Store: db, Quiet: true,
		Limits: netlimit.Limits{
			MaxConns:          400,
			MaxConnsPerIP:     400,
			ExemptPerIP:       true,
			MaxInFlightBytes:  32 << 20,
			ReadTimeout:       30 * time.Second,
			ReadHeaderTimeout: 30 * time.Second,
		},
	}
	srv.SetBlockCommit(func() {
		once.Do(func() { close(entered) })
		<-release
	})
	if err := srv.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		select {
		case <-release:
		default:
			close(release)
		}
		srv.Shutdown()
		_ = db.Close()
	})
	// Each accepted export is a different span. The bodies are the same
	// length, so the in-flight byte budget is still one body times the
	// number of accepted requests. Identical span ids would store one row.
	bodyLen := len(traceBody("q", 1))
	addr := srv.HTTPAddress()
	errc := make(chan error, srv.CommitQueueCap()+1)
	go postRaw(addr, traceBody("q", 1), errc)
	select {
	case <-entered:
	case err := <-errc:
		t.Fatal(err)
	case <-time.After(3 * time.Second):
		t.Fatal("writer did not block")
	}
	var wg sync.WaitGroup
	wg.Add(srv.CommitQueueCap())
	for i := 0; i < srv.CommitQueueCap(); i++ {
		go func() {
			defer wg.Done()
			postRaw(addr, traceBody("q", 1), errc)
		}()
	}
	wantHeld := int64(bodyLen) * int64(srv.CommitQueueCap()+1)
	waitBudget(t, srv, int(wantHeld))
	time.Sleep(150 * time.Millisecond)
	refused := exchange(t, addr, rawRequest("/v1/traces", addr, map[string]string{
		"Content-Type": "application/json",
	}, traceBody("q", 1)))
	if refused.StatusCode != 429 || refused.body != "write queue full" || !refused.Close {
		t.Fatalf("http %d %q close %v", refused.StatusCode, refused.body, refused.Close)
	}
	if got := refused.Header.Get("Retry-After"); got != "1" {
		t.Fatalf("Retry-After %q", got)
	}
	if got := srv.BudgetUsed(); got != wantHeld {
		t.Fatalf("budget %d after refuse, want %d", got, wantHeld)
	}
	if rows := mustLoad(t, db); len(rows) != 0 {
		t.Fatalf("stored %d before the commit", len(rows))
	}
	client := traceClient(t, srv.GRPCAddress())
	_, err = client.Export(context.Background(), spanReq(0))
	assertExhausted(t, err, true)
	if st, _ := status.FromError(err); st.Message() != "write queue full" {
		t.Fatalf("grpc %v", err)
	}
	if got := srv.BudgetUsed(); got != wantHeld {
		t.Fatalf("budget %d after grpc refuse, want %d", got, wantHeld)
	}
	sess := exchange(t, addr, rawRequest("/v1/sessions", addr, map[string]string{
		"Content-Type": "application/json",
	}, `{"tool":"pi","session_id":"s","edge":"open"}`))
	if sess.StatusCode != 429 || sess.body != "write queue full" || sess.Header.Get("Retry-After") != "1" {
		t.Fatalf("session %d %q", sess.StatusCode, sess.body)
	}
	close(release)
	wg.Wait()
	deadline := time.Now().Add(5 * time.Second)
	for srv.BudgetUsed() != 0 {
		if time.Now().After(deadline) {
			t.Fatalf("budget left %d", srv.BudgetUsed())
		}
		time.Sleep(5 * time.Millisecond)
	}
	if rows := mustLoad(t, db); len(rows) != srv.CommitQueueCap()+1 {
		t.Fatalf("stored %d, want the accepted exports only", len(rows))
	}
}

func TestSessionInsertUsesTheCommitter(t *testing.T) {
	db, err := store.Open(filepath.Join(t.TempDir(), "telemetry.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	release := make(chan struct{})
	entered := make(chan struct{})
	var once sync.Once
	srv := &server.Server{Host: "127.0.0.1", HTTPPort: 0, GRPCPort: 0, Store: db, Quiet: true}
	srv.SetBlockCommit(func() {
		once.Do(func() { close(entered) })
		<-release
	})
	if err := srv.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		select {
		case <-release:
		default:
			close(release)
		}
		srv.Shutdown()
		_ = db.Close()
	})
	addr := srv.HTTPAddress()
	body := `{"tool":"claude-code","session_id":"sess-1","edge":"open"}`
	errc := make(chan error, 1)
	resc := make(chan rawResponse, 1)
	go func() {
		resc <- exchange(t, addr, rawRequest("/v1/sessions", addr, map[string]string{
			"Content-Type": "application/json",
		}, body))
	}()
	select {
	case <-entered:
	case err := <-errc:
		t.Fatal(err)
	case <-time.After(3 * time.Second):
		t.Fatal("session post did not reach the writer")
	}
	if rows := mustLoad(t, db); len(rows) != 0 {
		t.Fatalf("stored %d before the commit", len(rows))
	}
	close(release)
	resp := <-resc
	if resp.StatusCode != 200 || resp.body != "{}" {
		t.Fatalf("%d %q", resp.StatusCode, resp.body)
	}
	rows := mustLoad(t, db)
	if len(rows) != 1 || deref(rows[0].Name) != "sdf.session.open" {
		t.Fatalf("%+v", rows)
	}
}

func TestShutdownDrainsQueuedExports(t *testing.T) {
	db, err := store.Open(filepath.Join(t.TempDir(), "telemetry.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	path := db.Path()
	release := make(chan struct{})
	entered := make(chan struct{})
	var once sync.Once
	srv := &server.Server{Host: "127.0.0.1", HTTPPort: 0, GRPCPort: 0, Store: db, Quiet: true}
	srv.SetBlockCommit(func() {
		once.Do(func() { close(entered) })
		<-release
	})
	if err := srv.Start(); err != nil {
		t.Fatal(err)
	}
	addr := srv.HTTPAddress()
	errc := make(chan error, 3)
	for _, name := range []string{"a", "b", "c"} {
		go postRaw(addr, traceBody(name, 1), errc)
	}
	select {
	case <-entered:
	case err := <-errc:
		t.Fatal(err)
	case <-time.After(3 * time.Second):
		t.Fatal("writer did not block")
	}
	waitBudget(t, srv, 3*len(traceBody("a", 1)))
	time.Sleep(150 * time.Millisecond)
	done := make(chan struct{})
	go func() {
		srv.Shutdown()
		close(done)
	}()
	select {
	case <-done:
		t.Fatal("shutdown returned while the writer was blocked")
	case <-time.After(200 * time.Millisecond):
	}
	close(release)
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("shutdown did not return after the drain")
	}
	_ = db.Close()
	ro, err := store.OpenReadOnly(path)
	if err != nil {
		t.Fatal(err)
	}
	defer ro.Close()
	rows, err := ro.Load()
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 3 {
		t.Fatalf("drained %d", len(rows))
	}
}

func TestSubmitAfterCloseIs503(t *testing.T) {
	db, err := store.Open(filepath.Join(t.TempDir(), "telemetry.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	srv := &server.Server{Host: "127.0.0.1", HTTPPort: 0, GRPCPort: 0, Store: db, Quiet: true}
	var once sync.Once
	srv.SetBlockInsert(func(context.Context) error {
		once.Do(func() { srv.CloseCommitter() })
		return nil
	})
	if err := srv.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		srv.Shutdown()
		_ = db.Close()
	})
	resp := postTrace(t, srv.HTTPAddress(), "late", 1, nil)
	if resp.StatusCode != 503 || resp.body != "server stopping" || resp.Header.Get("Retry-After") != "1" {
		t.Fatalf("http %d %q", resp.StatusCode, resp.body)
	}
	client := traceClient(t, srv.GRPCAddress())
	_, err = client.Export(context.Background(), spanReq(0))
	assertExhausted(t, err, true)
	if st, _ := status.FromError(err); st.Message() != "server stopping" {
		t.Fatalf("grpc %v", err)
	}
	if rows := mustLoad(t, db); len(rows) != 0 {
		t.Fatalf("stored %d", len(rows))
	}
}

func TestOrderedFallbackKeepsValidExports(t *testing.T) {
	db, err := store.Open(filepath.Join(t.TempDir(), "telemetry.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	var n atomic.Int32
	db.SetInsertStmtHook(func() error {
		if n.Add(1) == 1 {
			return errors.New("forced exec")
		}
		return nil
	})
	srv := &server.Server{Host: "127.0.0.1", HTTPPort: 0, GRPCPort: 0, Store: db, Quiet: true}
	entered := make(chan struct{})
	release := make(chan struct{})
	var once sync.Once
	srv.SetGatherWait(func() {
		once.Do(func() { close(entered) })
		<-release
	})
	if err := srv.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		select {
		case <-release:
		default:
			close(release)
		}
		srv.Shutdown()
		_ = db.Close()
	})
	addr := srv.HTTPAddress()
	one := len(traceBody("a", 1))
	errc := make(chan error, 3)
	go postRaw(addr, traceBody("a", 1), errc)
	select {
	case <-entered:
	case err := <-errc:
		t.Fatal(err)
	case <-time.After(3 * time.Second):
		t.Fatal("writer did not take the first export")
	}
	var wg sync.WaitGroup
	// Queue b, then c, while the writer is still in the gather hook, so
	// the drain sees them in that order.
	for i, name := range []string{"b", "c"} {
		wg.Add(1)
		go func() {
			defer wg.Done()
			postRaw(addr, traceBody(name, 1), errc)
		}()
		waitBudget(t, srv, (i+2)*one)
		time.Sleep(50 * time.Millisecond)
	}
	close(release)
	wg.Wait()
	deadline := time.Now().Add(3 * time.Second)
	for srv.BudgetUsed() != 0 {
		if time.Now().After(deadline) {
			t.Fatal("exports did not finish")
		}
		time.Sleep(5 * time.Millisecond)
	}
	rows := mustLoad(t, db)
	if len(rows) != 3 {
		t.Fatalf("stored %d", len(rows))
	}
	for i, name := range []string{"a", "b", "c"} {
		if rows[i].Attributes["batch"] != name {
			t.Fatalf("order row %d %v", i, rows[i].Attributes["batch"])
		}
	}
}

func postTrace(t *testing.T, addr, marker string, spans int, errc chan error) rawResponse {
	t.Helper()
	c, err := net.DialTimeout("tcp", addr, time.Second)
	if err != nil {
		if errc != nil {
			errc <- err
		} else {
			t.Fatal(err)
		}
		return rawResponse{}
	}
	defer c.Close()
	_ = c.SetDeadline(time.Now().Add(10 * time.Second))
	body := traceBody(marker, spans)
	if _, err := c.Write([]byte(rawRequest("/v1/traces", addr, map[string]string{
		"Content-Type": "application/json",
	}, body))); err != nil {
		if errc != nil {
			errc <- err
		} else {
			t.Fatal(err)
		}
		return rawResponse{}
	}
	resp, err := readRaw(c)
	if err != nil {
		if errc != nil {
			errc <- err
		} else {
			t.Fatal(err)
		}
		return rawResponse{}
	}
	return resp
}

func postRaw(addr, body string, errc chan error) {
	c, err := net.DialTimeout("tcp", addr, time.Second)
	if err != nil {
		errc <- err
		return
	}
	defer c.Close()
	_ = c.SetDeadline(time.Now().Add(20 * time.Second))
	if _, err := c.Write([]byte(rawRequest("/v1/traces", addr, map[string]string{
		"Content-Type": "application/json",
	}, body))); err != nil {
		errc <- err
		return
	}
	if _, err := readRaw(c); err != nil {
		errc <- err
	}
}

func waitBudget(t *testing.T, srv *server.Server, n int) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for srv.BudgetUsed() < int64(n) {
		if time.Now().After(deadline) {
			t.Fatalf("budget %d, want at least %d", srv.BudgetUsed(), n)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// traceSpanSeq gives each test span its own span id. A repeated span id is
// one record, so a test that counts stored exports has to send different spans.
var traceSpanSeq atomic.Uint64

func nextSpanID() string {
	return fmt.Sprintf("%016x", traceSpanSeq.Add(1))
}

func traceBody(marker string, spans int) string {
	parts := make([]string, spans)
	for i := 0; i < spans; i++ {
		parts[i] = `{"name":"n","traceId":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa","spanId":"` + nextSpanID() + `","startTimeUnixNano":"10","endTimeUnixNano":"20","attributes":[{"key":"batch","value":{"stringValue":"` + marker + `"}}]}`
	}
	return `{"resourceSpans":[{"resource":{"attributes":[{"key":"service.name","value":{"stringValue":"pi"}},{"key":"sdf.fixture","value":{"stringValue":"sample"}}]},"scopeSpans":[{"spans":[` + strings.Join(parts, ",") + `]}]}]}`
}

func apiRequestLog(note string) *collogspb.ExportLogsServiceRequest {
	return oneLog("claude_code.api_request", "claude-code", "sample-claude-dedup", []*commonpb.KeyValue{
		kv("event.name", "api_request"),
		kv("event.timestamp", "2026-11-23T12:13:20.000Z"),
		kv("session.id", "sample-claude-dedup"),
		kv("prompt.id", "6f1c2f0e-0000-4000-8000-000000000214"),
		kv("request_id", "req_011CVdedup0000000000001"),
		kv("client_request_id", "c0ffee00-0000-4000-8000-000000000001"),
		kv("note", note),
	})
}

func codexCompleted(note string) *collogspb.ExportLogsServiceRequest {
	return oneLog("codex.sse_event", "codex", "conv-1", []*commonpb.KeyValue{
		kv("event.kind", "response.completed"),
		kv("event.timestamp", "2026-11-23T12:13:20.000Z"),
		kv("conversation.id", "conv-1"),
		kv("note", note),
	})
}

func nanLog() *collogspb.ExportLogsServiceRequest {
	return &collogspb.ExportLogsServiceRequest{
		ResourceLogs: []*logspb.ResourceLogs{{
			Resource: resource("pi", ""),
			ScopeLogs: []*logspb.ScopeLogs{{
				LogRecords: []*logspb.LogRecord{{
					TimeUnixNano: 1,
					Attributes: []*commonpb.KeyValue{{
						Key: "n",
						Value: &commonpb.AnyValue{Value: &commonpb.AnyValue_DoubleValue{
							DoubleValue: math.NaN(),
						}},
					}},
				}},
			}},
		}},
	}
}

func oneLog(name, service, session string, attrs []*commonpb.KeyValue) *collogspb.ExportLogsServiceRequest {
	return &collogspb.ExportLogsServiceRequest{
		ResourceLogs: []*logspb.ResourceLogs{{
			Resource: resource(service, session),
			ScopeLogs: []*logspb.ScopeLogs{{
				LogRecords: []*logspb.LogRecord{{
					TimeUnixNano: 1_795_400_000_000_000_000,
					EventName:    name,
					Body: &commonpb.AnyValue{Value: &commonpb.AnyValue_StringValue{
						StringValue: name,
					}},
					Attributes: attrs,
				}},
			}},
		}},
	}
}

func noteOf(rec record.Record) string {
	s, _ := rec.Attributes["note"].(string)
	return s
}

func logsClient(t *testing.T, addr string) collogspb.LogsServiceClient {
	t.Helper()
	conn, err := grpc.NewClient(addr, grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	return collogspb.NewLogsServiceClient(conn)
}

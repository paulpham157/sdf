package cli

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"google.golang.org/protobuf/proto"

	"github.com/paulpham157/sdf/internal/egress"
	"github.com/paulpham157/sdf/internal/netlimit"
	"github.com/paulpham157/sdf/internal/otlp"
	"github.com/paulpham157/sdf/internal/sdfhome"
	"github.com/paulpham157/sdf/internal/server"
)

const forwardHelp = "--forward redacts each batch and sends it to the configured sdf-server through ~/.sdf/spool instead of storing it locally. It binds only 127.0.0.1 or ::1 and needs a stored credential. --forward=false turns off a saved setting."

const (
	forwardMaxBackoff = 60 * time.Second
	forwardCredPoll   = 2 * time.Second
	forwardIdlePoll   = 30 * time.Second
)

// Test seams. No flag or environment variable sets them.
var (
	forwardRedactFault   func() error
	forwardRedactTimeout = 30 * time.Second
	forwardSendTimeout   = 30 * time.Second
	forwardBackoff       = defaultForwardBackoff
)

var forwardSignals = []string{"traces", "metrics", "logs"}

func defaultForwardBackoff(n int, retryAfter time.Duration) time.Duration {
	if retryAfter > 0 {
		return min(retryAfter, forwardMaxBackoff)
	}
	d := 500 * time.Millisecond
	for i := 1; i < n && d < forwardMaxBackoff; i++ {
		d *= 2
	}
	return min(d, forwardMaxBackoff)
}

func forwardRetryAfter(v string) time.Duration {
	v = strings.TrimSpace(v)
	if v == "" {
		return 0
	}
	if n, err := strconv.ParseInt(v, 10, 64); err == nil {
		if n <= 0 {
			return 0
		}
		return time.Duration(min(n, 3600)) * time.Second
	}
	if at, err := http.ParseTime(v); err == nil {
		return max(time.Until(at), 0)
	}
	return 0
}

type forwarder struct {
	client  *egress.Client
	base    *url.URL
	root    string
	queues  map[string]string
	targets map[string]string
	signals map[string]string
	limit   int
	log     io.Writer
	wake    chan struct{}

	mu   sync.Mutex
	last time.Time

	// Owned by the sender.
	token string
}

func forwardBase(c *egress.Client) *url.URL {
	u := *c.Target
	u.Path = strings.TrimSuffix(u.Path, "/v1/logs")
	u.RawQuery, u.ForceQuery = "", false
	return &u
}

func forwardTarget(base *url.URL, signal string) *url.URL {
	u := *base
	u.Path += "/v1/" + signal
	return &u
}

func forwardQueue(root string, base *url.URL, signal string) string {
	return hookSpoolQueue(root, "forward-"+signal, forwardTarget(base, signal))
}

func newForwarder(opts ServeOpts) (*forwarder, error) {
	if !literalLoopbackHost(opts.Host) {
		return nil, errors.New("--forward binds only 127.0.0.1 or ::1")
	}
	root, ok := hookSpoolRoot()
	if !ok {
		return nil, errors.New("--forward needs an absolute home directory")
	}
	cfg, err := egress.Load(os.Getenv)
	if err != nil {
		return nil, err
	}
	if cfg.ServerURL == "" {
		return nil, errors.New("--forward needs a server: run sdf init --server URL or set SDF_SERVER_URL")
	}
	client, err := egress.New(cfg, forwardSendTimeout)
	if err != nil {
		return nil, err
	}
	base := forwardBase(client)
	port := base.Port()
	if port == "" {
		port = "80"
		if base.Scheme == "https" {
			port = "443"
		}
	}
	if !client.Remote && base.Hostname() == opts.Host && port == strconv.Itoa(opts.Port) {
		return nil, errors.New("the configured server is the forwarder's own address")
	}
	token, err := clientCredential()
	if err != nil {
		return nil, err
	}
	f := &forwarder{client: client, base: base, root: root, token: token, limit: otlp.MaxBodyBytes,
		queues: map[string]string{}, targets: map[string]string{}, signals: map[string]string{},
		wake: make(chan struct{}, 1), log: io.Discard}
	for _, s := range forwardSignals {
		q := forwardQueue(root, base, s)
		f.queues[s], f.signals[q], f.targets[q] = q, s, forwardTarget(base, s).String()
	}
	return f, nil
}

func forwardLimits(opts ServeOpts) (netlimit.Limits, error) {
	lim, err := opts.Limits.resolve(os.Getenv)
	if err != nil {
		return lim, err
	}
	lim.ExemptPerIP = !opts.Limits.perIPExplicit(os.Getenv)
	return lim, nil
}

// checkForward refuses a bad --forward setup before a daemon starts.
func checkForward(cmd string, opts ServeOpts, stderr io.Writer) int {
	if !opts.Forward {
		return 0
	}
	_, err := forwardLimits(opts)
	if err == nil {
		_, err = newForwarder(opts)
	}
	if err != nil {
		fmt.Fprintf(stderr, "sdf %s: %s\n", cmd, oneLine(displayErr(err)))
		return 2
	}
	return 0
}

func runForward(opts ServeOpts, stdout, stderr io.Writer) int {
	f, err := newForwarder(opts)
	if err != nil {
		fmt.Fprintf(stderr, "sdf serve: %s\n", oneLine(displayErr(err)))
		return 2
	}
	defer f.client.Close()
	lim, err := forwardLimits(opts)
	if err != nil {
		fmt.Fprintf(stderr, "sdf serve: %s\n", oneLine(err.Error()))
		return 2
	}
	f.limit, f.log = lim.MaxBodyBytes, stderr
	srv := &server.Server{Host: opts.Host, HTTPPort: opts.Port, Forward: f.accept, Limits: lim, Log: stderr}
	sig := make(chan os.Signal, 1)
	signal.Notify(sig, syscall.SIGINT, syscall.SIGTERM)
	defer signal.Stop(sig)
	if err := srv.Start(); err != nil {
		fmt.Fprintln(stderr, serveListenError(err, opts.Port))
		return 1
	}
	fmt.Fprintf(stdout, "OTLP/HTTP forwarder listening on http://%s server=%s\n", srv.HTTPAddress(), f.base)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		f.send(ctx)
	}()
	<-sig
	cancel()
	srv.Shutdown()
	<-done
	fmt.Fprintln(stderr, "\nstopped")
	return 0
}

func (f *forwarder) accept(signal string, msg proto.Message) int {
	bodies, err := forwardRedact(signal, msg, f.client.Remote, f.limit)
	if err != nil {
		fmt.Fprintf(f.log, "forwarder error: redaction of a %s batch failed; nothing was queued\n", signal)
		return 500
	}
	for _, body := range bodies {
		if err := f.enqueue(signal, body); err != nil {
			fmt.Fprintf(f.log, "forwarder error: cannot write to the spool: %s\n", oneLine(displayErr(err)))
			return 503
		}
	}
	select {
	case f.wake <- struct{}{}:
	default:
	}
	return 200
}

func (f *forwarder) enqueue(signal string, body []byte) error {
	if int64(len(body)) > hookSpoolMaxBytes {
		return errors.New("batch is larger than the spool")
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	now := time.Now()
	if !now.After(f.last) {
		now = f.last.Add(time.Nanosecond)
	}
	f.last = now
	return spoolWrite(f.root, f.queues[signal], body, now)
}

func forwardSleep(ctx context.Context, d time.Duration, wake <-chan struct{}) {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
	case <-t.C:
	case <-wake:
	}
}

// send is the one sender. It posts the oldest queued batch first.
func (f *forwarder) send(ctx context.Context) {
	tries := 0
	for ctx.Err() == nil {
		var next *hookSpoolEntry
		for _, e := range hookSpoolList(f.root, time.Now()) {
			if _, ok := f.signals[e.queue]; ok {
				next = &e
				break
			}
		}
		if next == nil {
			tries = 0
			forwardSleep(ctx, forwardIdlePoll, f.wake)
			continue
		}
		signal := f.signals[next.queue]
		body, ok := spoolRead(next.path(), hookSpoolMaxBytes)
		if !ok {
			if _, err := os.Lstat(next.path()); err == nil {
				fmt.Fprintf(f.log, "forwarder warning: dropped an unreadable %s batch\n", signal)
				f.remove(ctx, next.path())
			}
			continue
		}
		code, after := f.post(ctx, f.targets[next.queue], body)
		if ctx.Err() != nil {
			return
		}
		switch {
		case code == http.StatusUnauthorized || code == http.StatusForbidden:
			fmt.Fprintf(f.log, "forwarder warning: server answered %d; delivery is paused until you replace the credential or restart the forwarder\n", code)
			for ctx.Err() == nil {
				forwardSleep(ctx, forwardCredPoll, nil)
				if tok, err := clientCredential(); err == nil && tok != f.token {
					f.token = tok
					break
				}
			}
			tries = 0
		case code == 0 || hookEmitStatus(code) == hookEmitKeep:
			tries++
			forwardSleep(ctx, forwardBackoff(tries, after), nil)
		default:
			tries = 0
			if hookEmitStatus(code) == hookEmitDrop {
				fmt.Fprintf(f.log, "forwarder warning: server answered %d; dropped a %s batch\n", code, signal)
			}
			f.remove(ctx, next.path())
		}
	}
}

// remove waits until path is gone, so a delivered batch is not resent.
func (f *forwarder) remove(ctx context.Context, path string) {
	for n := 1; ctx.Err() == nil; n++ {
		if err := forwardSpoolRemove(path); err == nil || errors.Is(err, os.ErrNotExist) {
			return
		}
		forwardSleep(ctx, forwardBackoff(n, 0), nil)
	}
}

// post builds a new request, so no inbound header is passed on. Code 0
// is a network error or a timeout.
func (f *forwarder) post(ctx context.Context, target string, body []byte) (int, time.Duration) {
	ctx, cancel := context.WithTimeout(ctx, forwardSendTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, target, bytes.NewReader(body))
	if err != nil {
		return 0, 0
	}
	req.Header.Set("Content-Type", "application/x-protobuf")
	req.Header.Set("Authorization", "Bearer "+f.token)
	resp, err := f.client.HTTP.Do(req)
	if err != nil {
		return 0, 0
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 1<<16))
	return resp.StatusCode, forwardRetryAfter(resp.Header.Get("Retry-After"))
}

func forwardStatePath(home string) (string, error) {
	p, err := sdfhome.PIDPath(home)
	if err != nil {
		return "", err
	}
	return filepath.Join(filepath.Dir(p), "forward.state"), nil
}

// writeForwardState records the daemon's server for sdf status.
func writeForwardState(home string, opts ServeOpts) error {
	path, err := forwardStatePath(home)
	if err != nil {
		return err
	}
	if !opts.Forward {
		if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		return nil
	}
	f, err := newForwarder(opts)
	if err != nil {
		return err
	}
	return os.WriteFile(path, []byte(f.base.String()+"\n"), 0o600)
}

func writeForwardStatus(w io.Writer, home string) {
	path, err := forwardStatePath(home)
	if err != nil {
		return
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return
	}
	base, err := url.Parse(strings.TrimSpace(string(raw)))
	if err != nil || base.Host == "" {
		return
	}
	queued := 0
	if root, ok := hookSpoolRoot(); ok {
		for _, e := range hookSpoolList(root, time.Now()) {
			for _, s := range forwardSignals {
				if e.queue == forwardQueue(root, base, s) {
					queued++
				}
			}
		}
	}
	fmt.Fprintf(w, "mode=forward\nserver=%s\nqueued=%d\n", base, queued)
}

// noteForwarder tells the user how agent telemetry reaches a configured server.
func noteForwarder(w io.Writer, host string, port int) {
	cfg, err := egress.Load(os.Getenv)
	if err != nil || cfg.ServerURL == "" {
		return
	}
	if host != "::1" {
		host = "127.0.0.1"
	}
	cmd := "sdf start --forward"
	if host != "127.0.0.1" {
		cmd += " --host " + host
	}
	if port != 4318 {
		cmd += " --port " + strconv.Itoa(port)
	}
	fmt.Fprintf(w, "\nA server is configured. Run `%s` so the forwarder on http://%s redacts this telemetry and sends it there. The agent needs no token.\n", cmd, net.JoinHostPort(host, strconv.Itoa(port)))
}

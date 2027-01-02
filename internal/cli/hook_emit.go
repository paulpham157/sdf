package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptrace"
	"net/url"
	"os"
	"strings"
	"sync/atomic"
	"time"

	"github.com/paulpham157/sdf/internal/egress"
)

// hookEmitTimeout is the whole send budget: dial, write, and the wait for
// a response. A receiver that accepts and never reads cannot hold git or
// an agent past this.
const hookEmitTimeout = time.Second

// hookEmitBodyLimit caps the body read from stdin. A git commit payload
// and a session JSON object are both far smaller.
const hookEmitBodyLimit = 1 << 20

const hookEmitUsage = "usage: sdf hook emit (git-commit|session) --url URL"

// cmdHookEmit posts the redacted body on stdin. With a configured server
// it goes there through internal/egress. Without one it goes over plain
// HTTP, only to the literal hosts 127.0.0.1 and [::1]. A redactor
// failure, any other --url host or scheme, a down receiver, a refused connection,
// or a stalled peer exits 0 so git commit and git push still succeed.
// hookEmitSend has the spool and status rules. A usage error exits 2. The
// token is read from the stored credential or the environment, never
// from an argument.
func cmdHookEmit(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		fmt.Fprintln(stderr, hookEmitUsage)
		return 2
	}
	kind := args[0]
	switch kind {
	case "git-commit", "session":
	case "--help", "-h":
		writeHookEmitHelp(stdout)
		return 0
	default:
		unrecognizedArgs(stderr, kind)
		return 2
	}
	rawURL := ""
	urlSet := false
	for i := 1; i < len(args); i++ {
		arg := args[i]
		switch {
		case arg == "--help" || arg == "-h":
			writeHookEmitHelp(stdout)
			return 0
		case arg == "--url":
			v, ok := take(&i, args)
			if !ok || v == "" {
				fmt.Fprintf(stderr, "sdf hook emit %s: --url requires a value\n", kind)
				return 2
			}
			rawURL, urlSet = v, true
		case strings.HasPrefix(arg, "--url="):
			rawURL, urlSet = strings.TrimPrefix(arg, "--url="), true
			if rawURL == "" {
				fmt.Fprintf(stderr, "sdf hook emit %s: --url requires a value\n", kind)
				return 2
			}
		default:
			unrecognizedArgs(stderr, arg)
			return 2
		}
	}
	if !urlSet {
		fmt.Fprintln(stderr, hookEmitUsage)
		return 2
	}
	cfg, err := egress.Load(os.Getenv)
	if err != nil {
		fmt.Fprintf(stderr, "sdf hook emit: %s; not sending\n", oneLine(err.Error()))
		return 0
	}
	var target *url.URL
	var client *egress.Client
	token := ""
	if cfg.ServerURL != "" {
		if client, err = egress.New(cfg, hookEmitTimeout); err != nil {
			fmt.Fprintf(stderr, "sdf hook emit: %s; not sending\n", oneLine(err.Error()))
			return 0
		}
		defer client.Close()
		target = client.Target
		if token, err = storedCredential(); err != nil {
			fmt.Fprintf(stderr, "sdf hook emit: %s; not sending\n", oneLine(err.Error()))
			return 0
		}
	} else {
		var ok bool
		if target, ok = hookEmitURL(rawURL); !ok {
			return 0
		}
	}
	body, err := io.ReadAll(io.LimitReader(os.Stdin, hookEmitBodyLimit))
	if err != nil {
		return 0
	}
	redacted, err := hookRedactForEmit(body)
	if err != nil || redacted == nil {
		// A redactor error sends no raw bytes.
		return 0
	}
	if client != nil && client.Remote {
		if redacted, err = egress.RewriteHome(redacted); err != nil {
			return 0
		}
	}
	send := hookSender{target: target, queueURL: target, token: token}
	if kind == "session" {
		if redacted, err = hookSessionLog(redacted, time.Now()); err != nil {
			return 0
		}
		// The queue keeps the URL the hook passed, so files an older
		// sdf spooled for /v1/sessions still drain.
		send.target = hookSessionURL(target)
		send.prepare = hookSpooledSession
	}
	if send.token == "" {
		send.token = hookEmitToken(os.Getenv, stderr)
	}
	if client != nil {
		send.client = client.HTTP
		send.remote = client.Remote
		send.stderr = stderr
	}
	// A failed post never fails the hook. Retryable failures keep the
	// already-redacted bytes. Client errors and a successful post do not.
	send.run(kind, redacted)
	return 0
}

func oneLine(s string) string {
	return strings.Join(strings.Fields(s), " ")
}

// hookSender is one emit's destination. A nil client is the plain
// loopback client.
type hookSender struct {
	target   *url.URL
	queueURL *url.URL
	token    string
	client   *http.Client
	remote   bool
	stderr   io.Writer
	prepare  func([]byte) ([]byte, bool)
	warned   bool
}

// hookEmitSend runs one emit under one hookEmitTimeout budget. It first
// drains this kind's queue for this URL, using at most
// hookSpoolDrainShare of the budget and hookSpoolDrainFiles files, then
// posts body once with what is left. When that post gets a keep result
// (down, refused, a request cut off before it was fully written, 408,
// 429, or 5xx) and the home directory is absolute, body goes into the
// queue. A fully written post with no answer is not kept. One attempt per
// payload. No retry.
func hookEmitSend(kind string, target *url.URL, body []byte, token string) {
	(&hookSender{target: target, queueURL: target, token: token}).run(kind, body)
}

func (s *hookSender) run(kind string, body []byte) {
	start := time.Now()
	ctx, cancel := context.WithDeadline(context.Background(), start.Add(hookEmitTimeout))
	defer cancel()
	root, ok := hookSpoolRoot()
	var queue string
	if ok {
		queue = hookSpoolQueue(root, kind, s.queueURL)
		drainCtx, drainCancel := context.WithDeadline(ctx, start.Add(hookSpoolDrainShare))
		hookSpoolDrain(drainCtx, root, queue, s)
		drainCancel()
	}
	if s.post(ctx, body) == hookEmitKeep && ok {
		_ = hookSpoolAppend(root, queue, body, time.Now())
	}
}

// hookEmitResult is the outcome of one POST.
type hookEmitResult int

const (
	// hookEmitPosted is a 2xx. Nothing else counts as accepted.
	hookEmitPosted hookEmitResult = iota
	// hookEmitKeep is a down receiver, a refused connection, a stall
	// past the budget, 408, 429, or any 5xx.
	hookEmitKeep
	// hookEmitUnanswered is a request that was fully written but got no
	// answer before the budget ran out. The outcome is unknown. It is
	// treated as sent: never kept, never re-queued, so it cannot arrive
	// twice. A receiver that dropped it loses that one payload.
	hookEmitUnanswered
	// hookEmitDrop is every other code: any 1xx or 3xx (a redirect is
	// not followed) and every other 4xx. The payload is not kept.
	hookEmitDrop
)

// hookRedact is the redactor cmdHookEmit runs. Only tests in this package
// replace it, to show a failing or panicking redactor sends nothing; no
// environment variable or flag reaches it.
var hookRedact = hookRedactBody

// hookRedactForEmit runs the value scanner and record.RedactWith. A panic
// or a redactor error returns an error and no bytes, so the caller sends
// nothing.
func hookRedactForEmit(body []byte) (out []byte, err error) {
	defer func() {
		if recover() != nil {
			out, err = nil, errHookRedactorFail
		}
	}()
	scanned, err := hookRedact(body)
	if err != nil {
		return nil, err
	}
	return scanned.body, nil
}

// errHookRedactorFail is a recovered redactor panic.
var errHookRedactorFail = errors.New("sdf hook emit: redactor failed")

func writeHookEmitHelp(stdout io.Writer) {
	fmt.Fprintln(stdout, hookEmitUsage)
	fmt.Fprintln(stdout, "git-commit  POST the OTLP body on stdin to --url (the git hook's /v1/logs)")
	fmt.Fprintln(stdout, "session     POST the session JSON on stdin as an OTLP sdf.session log to /v1/logs (a /v1/sessions --url is mapped there)")
	fmt.Fprintln(stdout, "A server configured in /etc/sdf/client.json, SDF_SERVER_URL, or ~/.sdf/config/client.json (highest first) replaces --url. A configured http://localhost goes to 127.0.0.1. Off this machine it must use https with TLS 1.2 or newer; SDF_CA_FILE and SDF_SPKI_PIN (or ca_file and spki_pin) set trust, and home paths are sent as ~.")
	fmt.Fprintln(stdout, "A configured server gets the stored credential (SDF_TOKEN_FILE, the OS keychain, or ~/.config/sdf/credentials) ahead of SDF_OTLP_TOKEN. An invalid stored credential sends nothing and exits 0. With no configured server the stored credential is never sent.")
	fmt.Fprintln(stdout, "The payload is redacted. With no configured server it is sent over plain HTTP only to the literal hosts 127.0.0.1 and [::1]. Any other URL, including localhost and any https URL, sends nothing and exits 0. Only a 2xx counts as sent. A down receiver, a refused connection, a request cut off before it was fully written, or a 408, 429, or 5xx keeps the already-redacted bytes in ~/.sdf/spool (one queue per kind and URL) and exits 0; any other status is dropped. A later emit with the same kind and URL sends up to 16 of those files oldest first, then the new payload, all within one 1 second budget. A relative HOME keeps nothing. A redactor failure sends nothing and exits 0. A usage error exits 2. Otherwise the receiver token is read from SDF_OTLP_TOKEN, else the file named by SDF_OTLP_TOKEN_FILE. It is not an argument.")
}

// hookEmitURL accepts plain HTTP to the literal hosts 127.0.0.1 and
// [::1] only. https (to any host), localhost, 127.0.0.2, a name, a
// userinfo URL, and any other scheme are refused, so the payload and the
// token never leave the machine through --url. Only a configured server
// (internal/egress) can be elsewhere.
func hookEmitURL(raw string) (*url.URL, bool) {
	parsed, err := url.Parse(raw)
	if err != nil || parsed.Host == "" || parsed.User != nil {
		return nil, false
	}
	if parsed.Scheme != "http" || !literalLoopbackHost(parsed.Hostname()) {
		return nil, false
	}
	return parsed, true
}

// literalLoopbackHost reports the hosts plain HTTP may dial.
func literalLoopbackHost(host string) bool {
	switch host {
	case "127.0.0.1", "::1":
		return true
	default:
		return false
	}
}

// hookEmitToken reads SDF_OTLP_TOKEN, else the file named by
// SDF_OTLP_TOKEN_FILE. Trim matches the hooks: the first non-blank line,
// with leading and trailing blanks removed, which is strings.TrimSpace for
// a one-line token. When both variables are set, nothing is sent, stderr
// names that, and the command still exits 0. A missing or empty file
// sends nothing and does not fail the command. This is not
// resolveServeOTLPToken: serve exits 2 for the same pair.
func hookEmitToken(getenv func(string) string, stderr io.Writer) string {
	envToken := firstTokenLine(getenv("SDF_OTLP_TOKEN"))
	envFile := strings.TrimSpace(getenv("SDF_OTLP_TOKEN_FILE"))
	if envToken != "" && envFile != "" {
		fmt.Fprintln(stderr, "sdf: SDF_OTLP_TOKEN and SDF_OTLP_TOKEN_FILE are both set (sdf serve refuses that too); not sending a token")
		return ""
	}
	if envToken != "" {
		return envToken
	}
	if envFile == "" {
		return ""
	}
	data, err := os.ReadFile(envFile)
	if err != nil {
		return ""
	}
	return firstTokenLine(string(data))
}

// firstTokenLine is the hook trim: drop CR, skip blank lines, then trim
// the ends of the first remaining line. Spaces inside the token stay.
func firstTokenLine(s string) string {
	s = strings.ReplaceAll(s, "\r", "")
	for _, line := range strings.Split(s, "\n") {
		line = strings.TrimSpace(line)
		if line != "" {
			return line
		}
	}
	return ""
}

// postHookEmit dials the URL and POSTs body. The client ignores HTTP_PROXY
// and every other proxy variable, does not follow a redirect, and stops at
// ctx's deadline, never later than hookEmitTimeout.
func (s *hookSender) post(ctx context.Context, body []byte) hookEmitResult {
	client, token := s.client, s.token
	if client == nil {
		dialer := &net.Dialer{Timeout: hookEmitTimeout}
		transport := &http.Transport{
			Proxy:       func(*http.Request) (*url.URL, error) { return nil, nil },
			DialContext: dialer.DialContext,
		}
		client = &http.Client{
			Timeout:   hookEmitTimeout,
			Transport: transport,
			CheckRedirect: func(*http.Request, []*http.Request) error {
				return http.ErrUseLastResponse
			},
		}
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, s.target.String(), strings.NewReader(string(body)))
	if err != nil {
		return hookEmitKeep
	}
	req.Header.Set("Content-Type", "application/json")
	if token != "" && !strings.ContainsAny(token, "\r\n") {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	var wrote atomic.Bool
	req = req.WithContext(httptrace.WithClientTrace(ctx, &httptrace.ClientTrace{
		WroteRequest: func(info httptrace.WroteRequestInfo) {
			if info.Err == nil {
				wrote.Store(true)
			}
		},
	}))
	resp, err := client.Do(req)
	if err != nil {
		if s.remote {
			// A stalled remote server keeps the payload for a later
			// emit. The receiver drops a duplicate.
			return hookEmitKeep
		}
		if wrote.Load() {
			// The whole request reached the peer and only the answer is
			// missing. The receiver may have stored it, so it is not
			// kept: a later run would deliver it twice.
			return hookEmitUnanswered
		}
		return hookEmitKeep
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 1<<16))
	result := hookEmitStatus(resp.StatusCode)
	if result == hookEmitDrop && s.stderr != nil && !s.warned {
		s.warned = true
		fmt.Fprintf(s.stderr, "sdf hook emit: server answered %d; payload dropped\n", resp.StatusCode)
	}
	return result
}

// hookEmitStatus maps one response code. 2xx is accepted. 408, 429, and
// 5xx are kept. Every other code is dropped.
func hookEmitStatus(code int) hookEmitResult {
	switch {
	case code >= 200 && code < 300:
		return hookEmitPosted
	case code == http.StatusRequestTimeout, code == http.StatusTooManyRequests, code >= 500:
		return hookEmitKeep
	default:
		return hookEmitDrop
	}
}

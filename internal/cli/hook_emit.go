package cli

import (
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"
)

// hookEmitTimeout is the whole send budget: dial, write, and the wait for
// a response. A receiver that accepts and never reads cannot hold git or
// an agent past this.
const hookEmitTimeout = time.Second

// hookEmitBodyLimit caps the body read from stdin. A git commit payload
// and a session JSON object are both far smaller.
const hookEmitBodyLimit = 1 << 20

const hookEmitUsage = "usage: sdf hook emit (git-commit|session) --url URL"

// cmdHookEmit posts the redacted body on stdin over plain HTTP, only to
// the literal hosts 127.0.0.1 and [::1]. A redactor failure, any other
// host or scheme (https included), a down receiver, a refused connection,
// or a stalled peer exits 0 so git commit and git push still succeed.
// When the post fails because the receiver is down, the connection is
// refused, the peer stalls past the budget, or the receiver returns 429,
// 503, or another 5xx, the already-redacted bytes are appended to
// ~/.sdf/spool. A later emit sends those files oldest first, then the
// new payload, and deletes a file only after that post succeeds. A 400,
// 401, 403, or 415 is not kept. A usage error exits 2. The token is read
// from the environment, never from an argument.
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
	target, ok := hookEmitURL(rawURL)
	if !ok {
		return 0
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
	token := hookEmitToken(os.Getenv, stderr)
	// A failed post never fails the hook. Retryable failures keep the
	// already-redacted bytes. Client errors and a successful post do not.
	hookEmitDeliver(target, redacted, token)
	return 0
}

// hookEmitDeliver sends every spooled payload, oldest first, then body.
// A spooled file is removed only after its post succeeds. The first
// failure stops the drain, and body is still posted once after that.
// A retryable failure of body appends it. A client error of body does
// not. One attempt per payload. No retry.
func hookEmitDeliver(target *url.URL, body []byte, token string) {
	dir, err := hookSpoolDir()
	var pending []hookSpoolEntry
	if err == nil {
		pending, err = hookSpoolList(dir, time.Now())
	}
	if err == nil {
		for _, ent := range pending {
			stored, readErr := hookSpoolRead(ent.path)
			if readErr != nil {
				continue
			}
			if postHookEmit(target, stored, token) != hookEmitPosted {
				break
			}
			_ = hookSpoolRemove(ent.path)
		}
	}
	if postHookEmit(target, body, token) == hookEmitKeep {
		_ = hookSpoolAppend(body)
	}
}

// hookEmitResult is the outcome of one POST.
type hookEmitResult int

const (
	// hookEmitPosted is a response the receiver accepted. 2xx and 3xx
	// count. A redirect is not followed, and the payload is not kept.
	hookEmitPosted hookEmitResult = iota
	// hookEmitKeep is a down receiver, a refused connection, a stall
	// past the budget, or 429, 503, or another 5xx.
	hookEmitKeep
	// hookEmitDrop is 400, 401, 403, or 415. The payload is not kept
	// and the command does not create the spool for it.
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
	fmt.Fprintln(stdout, "session     POST the session JSON on stdin to --url (the session hook's /v1/sessions)")
	fmt.Fprintln(stdout, "The payload is redacted, then sent over plain HTTP only to the literal hosts 127.0.0.1 and [::1]. Any other URL, including localhost and any https URL, sends nothing and exits 0. A down receiver, a refused connection, a peer that stalls past 1 second, or a 429, 503, or other 5xx appends the already-redacted bytes to ~/.sdf/spool and exits 0. A later emit sends those files oldest first, then the new payload, and deletes a file only after that post succeeds. A 400, 401, 403, or 415 is not kept. A redactor failure sends nothing and exits 0. A usage error exits 2. The receiver token is read from SDF_OTLP_TOKEN, else the file named by SDF_OTLP_TOKEN_FILE. It is not an argument.")
}

// hookEmitURL accepts plain HTTP to the literal hosts 127.0.0.1 and
// [::1] only. https (to any host), localhost, 127.0.0.2, a name, a
// userinfo URL, and any other scheme are refused, so the payload and the
// token never leave the machine. The returned URL is what is dialed.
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
// hookEmitTimeout.
func postHookEmit(target *url.URL, body []byte, token string) hookEmitResult {
	dialer := &net.Dialer{Timeout: hookEmitTimeout}
	transport := &http.Transport{
		Proxy:       func(*http.Request) (*url.URL, error) { return nil, nil },
		DialContext: dialer.DialContext,
	}
	client := &http.Client{
		Timeout:   hookEmitTimeout,
		Transport: transport,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	req, err := http.NewRequest(http.MethodPost, target.String(), strings.NewReader(string(body)))
	if err != nil {
		return hookEmitKeep
	}
	req.Header.Set("Content-Type", "application/json")
	if token != "" && !strings.ContainsAny(token, "\r\n") {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := client.Do(req)
	if err != nil {
		return hookEmitKeep
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 1<<16))
	return hookEmitStatus(resp.StatusCode)
}

// hookEmitStatus maps one response code. 429, 503, and every other 5xx
// are kept. 400, 401, 403, and 415 are dropped. Any other code, including
// 2xx and an unfollowed redirect, is a successful post.
func hookEmitStatus(code int) hookEmitResult {
	switch code {
	case http.StatusBadRequest, http.StatusUnauthorized, http.StatusForbidden, http.StatusUnsupportedMediaType:
		return hookEmitDrop
	}
	if code == http.StatusTooManyRequests || code >= 500 {
		return hookEmitKeep
	}
	return hookEmitPosted
}

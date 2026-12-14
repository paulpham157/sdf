package cli

import (
	"context"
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

// cmdHookEmit posts the body on stdin to a literal loopback URL. A host
// that is not 127.0.0.1 or [::1], a non-http URL, a down receiver, a
// refused connection, or a stalled peer sends nothing and exits 0 so git
// commit and git push still succeed. A usage error exits 2. The token is
// read from the environment, never from an argument.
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
	target, ok := literalLoopbackURL(rawURL)
	if !ok {
		return 0
	}
	body, err := io.ReadAll(io.LimitReader(os.Stdin, hookEmitBodyLimit))
	if err != nil {
		return 0
	}
	token := hookEmitToken(os.Getenv, stderr)
	if err := postHookEmit(target, body, token); err != nil {
		return 0
	}
	return 0
}

func writeHookEmitHelp(stdout io.Writer) {
	fmt.Fprintln(stdout, hookEmitUsage)
	fmt.Fprintln(stdout, "git-commit  POST the OTLP body on stdin to --url (the git hook's /v1/logs)")
	fmt.Fprintln(stdout, "session     POST the session JSON on stdin to --url (the session hook's /v1/sessions)")
	fmt.Fprintln(stdout, "Sends only to the literal hosts 127.0.0.1 and [::1]. Any other host, including localhost, sends nothing and exits 0. A down receiver, a refused connection, or a stalled peer also exits 0. A usage error exits 2. The receiver token is read from SDF_OTLP_TOKEN, else the file named by SDF_OTLP_TOKEN_FILE. It is not an argument.")
}

// literalLoopbackURL accepts an http URL whose host is the literal address
// 127.0.0.1 or [::1]. localhost, 127.0.0.2, a DNS name, and a non-http URL
// are refused. The returned URL is what is dialed, so a later lookup cannot
// move the connection.
func literalLoopbackURL(raw string) (*url.URL, bool) {
	parsed, err := url.Parse(raw)
	if err != nil || parsed.Scheme != "http" || parsed.Host == "" {
		return nil, false
	}
	if parsed.User != nil {
		return nil, false
	}
	host := parsed.Hostname()
	switch host {
	case "127.0.0.1", "::1":
	default:
		return nil, false
	}
	return parsed, true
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

// postHookEmit dials the URL's literal host and POSTs body. The client
// ignores HTTP_PROXY and every other proxy variable, does not follow a
// redirect, and stops at hookEmitTimeout.
func postHookEmit(target *url.URL, body []byte, token string) error {
	dialer := &net.Dialer{Timeout: hookEmitTimeout}
	transport := &http.Transport{
		Proxy: func(*http.Request) (*url.URL, error) { return nil, nil },
		DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
			// addr is host:port from the URL. Dial that host as given.
			// literalLoopbackURL already required 127.0.0.1 or ::1, so this
			// is not a name that a resolver could send elsewhere.
			return dialer.DialContext(ctx, network, addr)
		},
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
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	if token != "" && !strings.ContainsAny(token, "\r\n") {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 1<<16))
	return nil
}

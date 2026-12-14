package cli

import (
	"context"
	"crypto/tls"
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

// cmdHookEmit posts the redacted body on stdin. Plain HTTP goes only to
// the literal hosts 127.0.0.1 and [::1]. Any other host needs https.
// A redactor failure, a non-https host that is not loopback, a down
// receiver, a refused connection, or a stalled peer exits 0 so git commit
// and git push still succeed. A down receiver spools the redacted body.
// A usage error exits 2. The token is read from the environment, never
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
		// A redactor error sends no raw bytes and does not spool them.
		return 0
	}
	token := hookEmitToken(os.Getenv, stderr)
	// A failed post never fails the hook. The spool holds the redacted body.
	if err := postHookEmit(target, redacted, token); err != nil {
		_ = spoolHookPayload(redacted)
	}
	return 0
}

// hookRedactForEmit runs record.RedactWith and the value scanner. A panic
// or a redactor error returns an error and no bytes, so the caller sends
// nothing and does not spool the raw payload.
func hookRedactForEmit(body []byte) (out []byte, err error) {
	defer func() {
		if recover() != nil {
			out, err = nil, errHookRedactorFail
		}
	}()
	home, _ := os.UserHomeDir()
	scanned, err := hookRedactBody(body, home)
	if err != nil {
		return nil, err
	}
	return scanned.body, nil
}

func writeHookEmitHelp(stdout io.Writer) {
	fmt.Fprintln(stdout, hookEmitUsage)
	fmt.Fprintln(stdout, "git-commit  POST the OTLP body on stdin to --url (the git hook's /v1/logs)")
	fmt.Fprintln(stdout, "session     POST the session JSON on stdin to --url (the session hook's /v1/sessions)")
	fmt.Fprintln(stdout, "Plain HTTP sends only to the literal hosts 127.0.0.1 and [::1]. Any other host needs https. An http URL for any other host, including localhost, sends nothing and exits 0. A down receiver spools the redacted payload and exits 0. A refused connection or a stalled peer also exits 0. A usage error exits 2. The receiver token is read from SDF_OTLP_TOKEN, else the file named by SDF_OTLP_TOKEN_FILE. It is not an argument.")
}

// hookEmitURL accepts plain HTTP only for the literal hosts 127.0.0.1 and
// [::1]. Any other host needs https. https to those loopback hosts is
// refused, as is localhost, 127.0.0.2, a userinfo URL, and any other
// scheme. The returned URL is what is requested. The dial uses that host
// unless SDF_HOOK_EMIT_DIAL is set.
func hookEmitURL(raw string) (*url.URL, bool) {
	parsed, err := url.Parse(raw)
	if err != nil || parsed.Host == "" || parsed.User != nil {
		return nil, false
	}
	switch parsed.Scheme {
	case "http":
		if !literalLoopbackHost(parsed.Hostname()) {
			return nil, false
		}
	case "https":
		if literalLoopbackHost(parsed.Hostname()) {
			return nil, false
		}
	default:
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

// hookEmitDialEnv is the sealed test's dial seam. When it is set the
// client dials that host:port and keeps the URL host on the Host header.
// It is not user-facing configuration. While it is set, TLS verification
// accepts the certificate the test generated. A user URL, with the seam
// unset, still verifies TLS.
const hookEmitDialEnv = "SDF_HOOK_EMIT_DIAL"

// postHookEmit dials the URL and POSTs body. The client ignores HTTP_PROXY
// and every other proxy variable, does not follow a redirect, and stops at
// hookEmitTimeout. A 3xx is returned to the caller as success so the hook
// does not spool a payload the receiver answered.
func postHookEmit(target *url.URL, body []byte, token string) error {
	dialer := &net.Dialer{Timeout: hookEmitTimeout}
	dialSeam := strings.TrimSpace(os.Getenv(hookEmitDialEnv))
	transport := &http.Transport{
		Proxy: func(*http.Request) (*url.URL, error) { return nil, nil },
		DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
			if dialSeam != "" {
				addr = dialSeam
			}
			return dialer.DialContext(ctx, network, addr)
		},
	}
	if target.Scheme == "https" && dialSeam != "" {
		transport.TLSClientConfig = &tls.Config{
			ServerName:         target.Hostname(),
			InsecureSkipVerify: true,
		}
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

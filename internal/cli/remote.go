package cli

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"
	"unicode"

	"github.com/paulpham157/sdf/internal/auth"
	"github.com/paulpham157/sdf/internal/backup"
	"github.com/paulpham157/sdf/internal/httphost"
	"github.com/paulpham157/sdf/internal/sdfhome"
)

const (
	remoteTimeout  = 60 * time.Second
	remoteMaxBytes = 256 << 20
	keychainName   = "sdf"
)

type clientConfig struct {
	ServerURL string `json:"server_url"`
}

func absHome() (string, error) {
	home, err := sdfhome.UserHome()
	if err != nil {
		return "", err
	}
	if !filepath.IsAbs(home) {
		return "", errors.New("home directory is not absolute")
	}
	return home, nil
}

func defaultDBPath() string {
	home, _ := sdfhome.UserHome()
	p, err := sdfhome.DefaultDBPath(home)
	if err != nil {
		return sdfhome.DefaultDBName
	}
	return p
}

func clientConfigPath() (string, error) {
	home, err := absHome()
	if err != nil {
		return "", err
	}
	dir, err := sdfhome.ConfigDir(home)
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "client.json"), nil
}

// parseServerURL accepts https anywhere and http only on loopback.
func parseServerURL(raw string) (*url.URL, error) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Hostname() == "" {
		return nil, errors.New("server URL must look like https://HOST[:PORT]")
	}
	if u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return nil, errors.New("server URL must not carry credentials, a query, or a fragment")
	}
	switch u.Scheme {
	case "https":
	case "http":
		if !httphost.Loopback(u.Hostname()) {
			return nil, fmt.Errorf("server URL for %s must use https; plain http is allowed only on loopback", u.Hostname())
		}
	default:
		return nil, errors.New("server URL must use https")
	}
	u.Path = strings.TrimRight(u.Path, "/")
	u.RawPath = ""
	return u, nil
}

// configuredServer is SDF_SERVER_URL, else client.json. Empty is local.
func configuredServer() (string, error) {
	if v := strings.TrimSpace(os.Getenv("SDF_SERVER_URL")); v != "" {
		return v, nil
	}
	path, err := clientConfigPath()
	if err != nil {
		return "", nil
	}
	body, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	var cfg clientConfig
	if err := json.Unmarshal(body, &cfg); err != nil {
		return "", fmt.Errorf("parse %s: %w", path, err)
	}
	return strings.TrimSpace(cfg.ServerURL), nil
}

func cmdInitServer(args []string, stdout, stderr io.Writer) int {
	flags, err := valueFlags("init", args, "server")
	if err != nil {
		fmt.Fprintln(stderr, err)
		fmt.Fprintln(stderr, "usage: sdf init --server URL")
		return 2
	}
	u, err := parseServerURL(flags["server"])
	if err != nil {
		fmt.Fprintf(stderr, "sdf init: %s\n", displayErr(err))
		return 2
	}
	path, err := clientConfigPath()
	if err != nil {
		fmt.Fprintf(stderr, "sdf init: %s\n", displayErr(err))
		return 1
	}
	body, _ := json.MarshalIndent(clientConfig{ServerURL: u.String()}, "", "  ")
	run, err := beginBackup(append([]string{"init"}, args...))
	if err != nil {
		fmt.Fprintf(stderr, "sdf init: %s\n", displayErr(err))
		return 1
	}
	if _, err := run.Write(backup.Write{Path: path, Body: append(body, '\n'), Mode: 0o600, DirMode: 0o755}); err != nil {
		fmt.Fprintf(stderr, "sdf init: %s\n", displayErr(err))
		return closeBackup(run, "init", 1, stdout, stderr)
	}
	fmt.Fprintf(stdout, "wrote server_url %s to %s\n", u, path)
	return closeBackup(run, "init", 0, stdout, stderr)
}

func hasServerFlag(args []string) bool {
	for _, a := range args {
		if a == "--server" || strings.HasPrefix(a, "--server=") {
			return true
		}
	}
	return false
}

// serverFlag takes --server off args[i].
type serverFlag struct {
	url   string
	set   bool
	dbSet bool
}

func (f *serverFlag) match(arg string) bool {
	if arg == "--db" || strings.HasPrefix(arg, "--db=") {
		f.dbSet = true
	}
	return arg == "--server" || strings.HasPrefix(arg, "--server=")
}

func (f *serverFlag) take(i *int, args []string, cmd string, stderr io.Writer) bool {
	v, inline := strings.CutPrefix(args[*i], "--server=")
	if !inline {
		v, _ = take(i, args)
	}
	if strings.TrimSpace(v) == "" {
		fmt.Fprintf(stderr, "sdf %s: --server requires a URL\n", cmd)
		return false
	}
	f.url, f.set = v, true
	return true
}

// client returns nil for the local store. An explicit --db without
// --server keeps the local store even when a server is configured.
func (f *serverFlag) client() (*remoteClient, error) {
	raw := f.url
	if !f.set {
		if f.dbSet {
			return nil, nil
		}
		var err error
		if raw, err = configuredServer(); err != nil || raw == "" {
			return nil, err
		}
	} else if f.dbSet {
		return nil, errors.New("--server and --db cannot be combined")
	}
	return newRemoteClient(raw)
}

func isRemoteCommand(args []string) bool {
	if len(args) == 0 {
		return false
	}
	switch args[0] {
	case "summary":
		return true
	case "sync":
		return len(args) > 1 && args[1] == "push"
	case "decision":
		if len(args) > 1 {
			switch args[1] {
			case "add", "link", "list", "brief":
				return true
			}
		}
	}
	return false
}

// cmdGlobalServer runs `sdf --server URL <command>`.
func cmdGlobalServer(args []string, stdout, stderr io.Writer) int {
	var f serverFlag
	i := 0
	if !f.take(&i, args, "--server", stderr) {
		return 2
	}
	if _, err := parseServerURL(f.url); err != nil {
		fmt.Fprintf(stderr, "sdf: %s\n", displayErr(err))
		return 2
	}
	rest := args[i+1:]
	if !isRemoteCommand(rest) {
		fmt.Fprintln(stderr, "sdf: --server works with summary, sync push, and decision add|link|list|brief")
		return 2
	}
	return mainWith(append(append([]string{}, rest...), "--server="+f.url), stdout, stderr)
}

func readCredential(path string) (string, error) {
	info, err := os.Stat(path)
	if err != nil {
		return "", err
	}
	if !info.Mode().IsRegular() {
		return "", fmt.Errorf("credential file %s is not a regular file", path)
	}
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	if info, err = f.Stat(); err != nil {
		return "", err
	}
	if err := auth.CheckPrivate(path, info.Mode()); err != nil {
		return "", fmt.Errorf("credential file %w", err)
	}
	body, err := io.ReadAll(io.LimitReader(f, 4096))
	if err != nil {
		return "", err
	}
	return checkCredential(string(body), path)
}

func checkCredential(raw, where string) (string, error) {
	tok := strings.TrimSpace(raw)
	if tok == "" {
		return "", fmt.Errorf("credential in %s is empty", where)
	}
	for i := 0; i < len(tok); i++ {
		if tok[i] < 0x21 || tok[i] > 0x7e {
			return "", fmt.Errorf("credential in %s must be one token", where)
		}
	}
	return tok, nil
}

// keychainCredential reads the OS keychain entry for service "sdf". Only
// the lookup keys go on the command line.
func keychainCredential() string {
	var argv []string
	switch runtime.GOOS {
	case "darwin":
		argv = []string{"/usr/bin/security", "find-generic-password", "-s", keychainName, "-w"}
	case "linux":
		if os.Getenv("DBUS_SESSION_BUS_ADDRESS") == "" {
			return ""
		}
		bin, err := exec.LookPath("secret-tool")
		if err != nil {
			return ""
		}
		argv = []string{bin, "lookup", "service", keychainName}
	default:
		return ""
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, argv[0], argv[1:]...)
	cmd.WaitDelay = 500 * time.Millisecond
	out, err := cmd.Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}

// clientCredential is SDF_TOKEN_FILE, else the OS keychain, else
// ~/.config/sdf/credentials.
func clientCredential() (string, error) {
	if p := strings.TrimSpace(os.Getenv("SDF_TOKEN_FILE")); p != "" {
		return readCredential(p)
	}
	if tok := keychainCredential(); tok != "" {
		return checkCredential(tok, "the OS keychain")
	}
	home, err := absHome()
	if err != nil {
		return "", err
	}
	path := filepath.Join(sdfhome.LegacyConfigDir(home), sdfhome.CredentialsName)
	tok, err := readCredential(path)
	if errors.Is(err, fs.ErrNotExist) {
		return "", fmt.Errorf("no sdf-server credential: set SDF_TOKEN_FILE, add an %q entry to the OS keychain, or write the token to %s with mode 0600", keychainName, path)
	}
	return tok, err
}

type remoteClient struct {
	base  string
	token string
	http  *http.Client
}

func newRemoteClient(raw string) (*remoteClient, error) {
	u, err := parseServerURL(raw)
	if err != nil {
		return nil, err
	}
	tok, err := clientCredential()
	if err != nil {
		return nil, err
	}
	tr := &http.Transport{
		Proxy:               http.ProxyFromEnvironment,
		DialContext:         (&net.Dialer{Timeout: 10 * time.Second}).DialContext,
		TLSClientConfig:     &tls.Config{MinVersion: tls.VersionTLS12},
		TLSHandshakeTimeout: 10 * time.Second,
	}
	if u.Scheme == "http" {
		tr.Proxy = nil
	}
	return &remoteClient{base: u.String(), token: tok, http: &http.Client{
		Timeout:       remoteTimeout,
		Transport:     tr,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}}, nil
}

func (c *remoteClient) do(method, path string, q url.Values, accept string, in any) ([]byte, error) {
	var body io.Reader
	if in != nil {
		b, err := json.Marshal(in)
		if err != nil {
			return nil, err
		}
		body = bytes.NewReader(b)
	}
	target := c.base + path
	if len(q) > 0 {
		target += "?" + q.Encode()
	}
	req, err := http.NewRequest(method, target, body)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+c.token)
	req.Header.Set("Accept", accept)
	if in != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	out, err := io.ReadAll(io.LimitReader(resp.Body, remoteMaxBytes+1))
	if err != nil {
		return nil, err
	}
	if len(out) > remoteMaxBytes {
		return nil, errors.New("server response is too large")
	}
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		msg := strings.TrimSpace(string(out[:min(len(out), 500)]))
		msg = strings.ReplaceAll(msg, c.token, redactedValue)
		return nil, fmt.Errorf("server answered %d: %s", resp.StatusCode, msg)
	}
	return out, nil
}

func (c *remoteClient) call(method, path string, q url.Values, in, out any) error {
	b, err := c.do(method, path, q, "application/json", in)
	if err != nil {
		return err
	}
	if err := json.Unmarshal(b, out); err != nil {
		return fmt.Errorf("server sent invalid JSON for %s", path)
	}
	return nil
}

// terminalSafe drops control characters a server could use on a terminal.
func terminalSafe(b []byte) []byte {
	return []byte(strings.Map(func(r rune) rune {
		if r != '\n' && r != '\t' && unicode.IsControl(r) {
			return -1
		}
		return r
	}, string(b)))
}

// hookServerTarget routes a hook to the configured sdf-server. ok is false
// when no server is configured.
func hookServerTarget(kind string) (target *url.URL, ok bool, err error) {
	raw, err := configuredServer()
	if err != nil {
		return nil, true, err
	}
	if raw == "" {
		return nil, false, nil
	}
	u, err := parseServerURL(raw)
	if err != nil {
		return nil, true, err
	}
	if kind == "session" {
		u.Path += "/v1/sessions"
	} else {
		u.Path += "/v1/logs"
	}
	return u, true, nil
}

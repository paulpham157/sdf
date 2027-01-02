//go:build e2e

package e2e

import (
	"net/http"
	"net/url"
	"os/exec"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/paulpham157/sdf/tests/authkit"
)

// serverCreds maps a host:port served by sdf-server to its token.
var serverCreds sync.Map

func createServerToken(t *testing.T, env []string) string {
	t.Helper()
	cmd := exec.Command(binPath(t), "token", "create", "--kind", "a", "--user", "e2e")
	cmd.Env = env
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("sdf token create: %v", err)
	}
	tok, err := authkit.FindToken(string(out))
	if err != nil {
		t.Fatal(err)
	}
	return tok
}

func rememberServer(t *testing.T, srv *serveProc, tok string) {
	t.Helper()
	for _, addr := range []string{srv.httpBase, srv.grpcAddr, srv.uiURL} {
		addr = strings.TrimSuffix(strings.TrimPrefix(addr, "http://"), "/")
		if addr == "" {
			continue
		}
		serverCreds.Store(addr, tok)
		t.Cleanup(func() { serverCreds.Delete(addr) })
	}
}

func serverToken(target string) string {
	if strings.Contains(target, "://") {
		if u, err := url.Parse(target); err == nil {
			target = u.Host
		}
	}
	tok, _ := serverCreds.Load(target)
	s, _ := tok.(string)
	return s
}

func ingestClient(target string, timeout time.Duration) *http.Client {
	if tok := serverToken(target); tok != "" {
		return authkit.BearerClient(tok, timeout)
	}
	return &http.Client{Timeout: timeout}
}

func uiClient(target string, timeout time.Duration) (*http.Client, error) {
	tok := serverToken(target)
	if tok == "" {
		return &http.Client{Timeout: timeout}, nil
	}
	u, err := url.Parse(target)
	if err != nil {
		return nil, err
	}
	return authkit.UIClient(u.Scheme+"://"+u.Host, tok, timeout)
}

func mustUIClient(t *testing.T, target string, timeout time.Duration) *http.Client {
	t.Helper()
	c, err := uiClient(target, timeout)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

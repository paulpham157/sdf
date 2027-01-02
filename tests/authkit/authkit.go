// Package authkit holds helpers that tests use to run an authenticated
// sdf-server.
package authkit

import (
	"fmt"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

// TokenPattern finds an sdf token in command output.
var TokenPattern = regexp.MustCompile(`sdf_[uqra]_[A-Za-z0-9]{16}_[A-Za-z0-9]{7,}`)

// FindToken returns the one token in out.
func FindToken(out string) (string, error) {
	found := TokenPattern.FindAllString(out, -1)
	if len(found) != 1 {
		return "", fmt.Errorf("want one sdf_<kind>_<id>_<secret><crc> token, found %d", len(found))
	}
	return found[0], nil
}

// DefaultDB is the store sdf and sdf-server use under home.
func DefaultDB(home string) string {
	return filepath.Join(home, ".sdf", "data", "sdf-telemetry.sqlite")
}

// Env returns the process environment without SDF_ variables, rooted at home.
func Env(home string, extra ...string) []string {
	var env []string
	for _, kv := range os.Environ() {
		key, _, _ := strings.Cut(kv, "=")
		switch {
		case strings.HasPrefix(key, "SDF_"), strings.HasPrefix(key, "XDG_"), strings.HasPrefix(key, "OTEL_"),
			strings.HasPrefix(key, "GROK_"), strings.HasPrefix(key, "CLAUDE"), strings.HasPrefix(key, "GIT_"),
			strings.HasPrefix(key, "GH_"), strings.HasPrefix(key, "GITHUB_"),
			strings.HasSuffix(strings.ToUpper(key), "_PROXY"),
			key == "HOME", key == "USERPROFILE", key == "DBUS_SESSION_BUS_ADDRESS":
			continue
		}
		env = append(env, kv)
	}
	env = append(env, "HOME="+home, "USERPROFILE="+home, "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL="+os.DevNull)
	return append(env, extra...)
}

// LoginPaths are the UI routes a login may live on. The ticket names no
// route, so tests try the usual ones.
var LoginPaths = []string{
	"/login", "/api/login", "/auth/login", "/api/auth/login",
	"/session", "/api/session", "/sessions", "/api/sessions",
	"/auth/session", "/api/auth/session", "/auth", "/api/auth",
	"/signin", "/api/signin", "/ui/login", "/login/session",
}

// Session is a UI session obtained by exchanging a token.
type Session struct {
	Base    string
	Cookies []*http.Cookie
	Header  http.Header
	Body    string
}

func noRedirect(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }

// Login exchanges token for a session cookie on the UI at base.
func Login(base, token string) (*Session, error) {
	base = strings.TrimRight(base, "/")
	client := &http.Client{Timeout: 10 * time.Second, CheckRedirect: noRedirect, Transport: &http.Transport{DisableKeepAlives: true}}
	forms := []struct {
		ctype, body string
		bearer      bool
	}{
		{"application/json", `{"token":"` + token + `"}`, false},
		{"application/x-www-form-urlencoded", url.Values{"token": {token}}.Encode(), false},
		{"application/json", `{}`, true},
		{"", "", true},
		{"application/json", `{"token":"` + token + `"}`, true},
	}
	for _, path := range LoginPaths {
		for _, f := range forms {
			req, err := http.NewRequest(http.MethodPost, base+path, strings.NewReader(f.body))
			if err != nil {
				return nil, err
			}
			if f.ctype != "" {
				req.Header.Set("Content-Type", f.ctype)
			}
			if f.bearer {
				req.Header.Set("Authorization", "Bearer "+token)
			}
			req.Header.Set("Origin", base)
			req.Header.Set("Sec-Fetch-Site", "same-origin")
			resp, err := client.Do(req)
			if err != nil {
				return nil, err
			}
			body, _ := io.ReadAll(resp.Body)
			resp.Body.Close()
			if resp.StatusCode == http.StatusNotFound || resp.StatusCode == http.StatusMethodNotAllowed {
				break
			}
			if resp.StatusCode >= 200 && resp.StatusCode < 400 && len(resp.Cookies()) > 0 {
				return &Session{Base: base, Cookies: resp.Cookies(), Header: resp.Header, Body: string(body)}, nil
			}
		}
	}
	return nil, fmt.Errorf("no UI login route exchanged a token for a session cookie; tried POST %s with a JSON or form \"token\" field or a Bearer header", strings.Join(LoginPaths, ", "))
}

// Apply puts the session cookies on req.
func (s *Session) Apply(req *http.Request) {
	for _, c := range s.Cookies {
		req.AddCookie(&http.Cookie{Name: c.Name, Value: c.Value})
	}
}

type transport struct {
	token   string
	session *Session
	next    http.RoundTripper
}

func (t transport) RoundTrip(req *http.Request) (*http.Response, error) {
	r := req.Clone(req.Context())
	if t.session != nil {
		t.session.Apply(r)
	} else {
		r.Header.Set("Authorization", "Bearer "+t.token)
	}
	return t.next.RoundTrip(r)
}

// BearerClient sends token as a Bearer credential.
func BearerClient(token string, timeout time.Duration) *http.Client {
	return &http.Client{Timeout: timeout, Transport: transport{token: token, next: &http.Transport{}}}
}

// UIClient returns a client the UI at base accepts: a Bearer header when
// the UI takes one, otherwise a login session.
func UIClient(base, token string, timeout time.Duration) (*http.Client, error) {
	base = strings.TrimRight(base, "/")
	c := BearerClient(token, timeout)
	resp, err := c.Get(base + "/api/decisions")
	if err != nil {
		return nil, err
	}
	_, _ = io.Copy(io.Discard, resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized && resp.StatusCode != http.StatusForbidden {
		return c, nil
	}
	s, err := Login(base, token)
	if err != nil {
		return nil, err
	}
	jar, _ := cookiejar.New(nil)
	u, _ := url.Parse(base)
	jar.SetCookies(u, s.Cookies)
	return &http.Client{Timeout: timeout, Jar: jar}, nil
}

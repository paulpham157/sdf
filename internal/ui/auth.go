package ui

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"net/url"
	"path"
	"strings"
	"sync"
	"time"

	"github.com/paulpham157/sdf/internal/auth"
)

// Authenticator verifies sdf-server tokens.
type Authenticator interface {
	Verify(token string) (auth.Principal, error)
	Active(tokenID string) (auth.Principal, error)
}

const (
	sessionCookie = "sdf_session"
	csrfCookie    = "sdf_csrf"
	csrfHeader    = "X-CSRF-Token"
	sessionTTL    = 12 * time.Hour
	maxSessions   = 1024
)

type uiSession struct {
	tokenID string
	csrf    string
	expires time.Time
}

type gate struct {
	auth     Authenticator
	mu       sync.Mutex
	sessions map[[32]byte]uiSession
}

func newGate(a Authenticator) *gate {
	if a == nil {
		return nil
	}
	return &gate{auth: a, sessions: map[[32]byte]uiSession{}}
}

func randomID() string {
	b := make([]byte, 32)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

func (g *gate) open(tokenID string) (string, uiSession) {
	g.mu.Lock()
	defer g.mu.Unlock()
	now := time.Now()
	var oldest [32]byte
	var at time.Time
	for k, s := range g.sessions {
		if now.After(s.expires) {
			delete(g.sessions, k)
			continue
		}
		if at.IsZero() || s.expires.Before(at) {
			oldest, at = k, s.expires
		}
	}
	if len(g.sessions) >= maxSessions {
		delete(g.sessions, oldest)
	}
	id := randomID()
	s := uiSession{tokenID: tokenID, csrf: randomID(), expires: now.Add(sessionTTL)}
	g.sessions[sha256.Sum256([]byte(id))] = s
	return id, s
}

func (g *gate) lookup(r *http.Request) (uiSession, [32]byte, bool) {
	c, err := r.Cookie(sessionCookie)
	if err != nil {
		return uiSession{}, [32]byte{}, false
	}
	k := sha256.Sum256([]byte(c.Value))
	g.mu.Lock()
	defer g.mu.Unlock()
	s, ok := g.sessions[k]
	if ok && time.Now().After(s.expires) {
		delete(g.sessions, k)
		return uiSession{}, k, false
	}
	return s, k, ok
}

func (g *gate) drop(k [32]byte) {
	g.mu.Lock()
	delete(g.sessions, k)
	g.mu.Unlock()
}

func safeMethod(m string) bool { return m == http.MethodGet || m == http.MethodHead }

func setCookie(w http.ResponseWriter, r *http.Request, name, value string, httpOnly bool, age int) {
	http.SetCookie(w, &http.Cookie{
		Name: name, Value: value, Path: "/", MaxAge: age,
		HttpOnly: httpOnly, Secure: r.TLS != nil, SameSite: http.SameSiteStrictMode,
	})
}

// identify returns the caller. viaSession is set when a cookie proved it.
func (g *gate) identify(r *http.Request) (p auth.Principal, s uiSession, viaSession bool, err error) {
	if raw := r.Header.Get("Authorization"); raw != "" {
		p, err = g.auth.Verify(auth.Bearer(raw))
		return p, s, false, err
	}
	s, k, ok := g.lookup(r)
	if !ok {
		return p, s, false, auth.ErrUnauthenticated
	}
	p, err = g.auth.Active(s.tokenID)
	if errors.Is(err, auth.ErrUnauthenticated) {
		g.drop(k)
	}
	return p, s, true, err
}

func csrfOK(r *http.Request, s uiSession) bool {
	got := r.Header.Get(csrfHeader)
	return got != "" && subtle.ConstantTimeCompare([]byte(got), []byte(s.csrf)) == 1
}

// serveAuth runs before routing. It reports true when it answered.
func (h *handler) serveAuth(w http.ResponseWriter, r *http.Request) bool {
	clean := path.Clean("/" + r.URL.Path)
	switch {
	case r.URL.Path == "/login" && r.Method == http.MethodPost:
		h.login(w, r)
		return true
	case r.URL.Path == "/login" && safeMethod(r.Method):
		serveLogin(w)
		return true
	case r.URL.Path == "/login.js" && safeMethod(r.Method):
		w.Header().Set("Content-Type", "text/javascript; charset=utf-8")
		_, _ = io.WriteString(w, loginJS)
		return true
	case r.URL.Path == "/logout" && r.Method == http.MethodPost:
		s, k, ok := h.gate.lookup(r)
		if !ok {
			writeText(w, http.StatusUnauthorized, "unauthorized")
			return true
		}
		if !csrfOK(r, s) {
			writeText(w, http.StatusForbidden, "missing or invalid CSRF token")
			return true
		}
		h.gate.drop(k)
		setCookie(w, r, sessionCookie, "", true, -1)
		setCookie(w, r, csrfCookie, "", false, -1)
		w.WriteHeader(http.StatusNoContent)
		return true
	}
	isAPI := clean == "/api" || strings.HasPrefix(clean, "/api/") || strings.HasPrefix(r.URL.Path, "/api/")
	isPage := clean == "/"
	if !isAPI && !isPage && safeMethod(r.Method) {
		return false
	}
	p, s, viaSession, err := h.gate.identify(r)
	if err != nil {
		switch {
		case !errors.Is(err, auth.ErrUnauthenticated):
			writeText(w, http.StatusServiceUnavailable, "auth unavailable")
		case isPage && safeMethod(r.Method):
			serveLogin(w)
		default:
			w.Header().Set("WWW-Authenticate", "Bearer")
			writeText(w, http.StatusUnauthorized, "unauthorized")
		}
		return true
	}
	if !p.Can(auth.ScopeQuery) {
		writeText(w, http.StatusForbidden, "forbidden: token lacks the query:read scope")
		return true
	}
	if !safeMethod(r.Method) {
		if viaSession && !csrfOK(r, s) {
			writeText(w, http.StatusForbidden, "missing or invalid CSRF token")
			return true
		}
		if !p.Can(auth.ScopeModerate) {
			writeText(w, http.StatusForbidden, "forbidden: token lacks the ledger:moderate scope")
			return true
		}
	}
	return false
}

func (h *handler) login(w http.ResponseWriter, r *http.Request) {
	if site := strings.ToLower(strings.TrimSpace(r.Header.Get("Sec-Fetch-Site"))); site != "" && site != "same-origin" && site != "none" {
		writeText(w, http.StatusForbidden, "cross-site request forbidden")
		return
	}
	if origin := strings.TrimSpace(r.Header.Get("Origin")); origin != "" && !h.originAllowed(origin, r) {
		writeText(w, http.StatusForbidden, "origin forbidden")
		return
	}
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 4096))
	if err != nil {
		writeText(w, http.StatusRequestEntityTooLarge, "request body too large")
		return
	}
	token := ""
	media, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
	switch media {
	case "application/json":
		var in struct {
			Token string `json:"token"`
		}
		if len(body) > 0 && json.Unmarshal(body, &in) != nil {
			writeText(w, http.StatusBadRequest, "could not parse login JSON")
			return
		}
		token = strings.TrimSpace(in.Token)
	case "application/x-www-form-urlencoded":
		form, err := url.ParseQuery(string(body))
		if err != nil {
			writeText(w, http.StatusBadRequest, "could not parse login form")
			return
		}
		token = strings.TrimSpace(form.Get("token"))
	}
	if token == "" {
		token = auth.Bearer(r.Header.Get("Authorization"))
	}
	p, err := h.gate.auth.Verify(token)
	if errors.Is(err, auth.ErrUnauthenticated) {
		writeText(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	if err != nil {
		writeText(w, http.StatusServiceUnavailable, "auth unavailable")
		return
	}
	if !p.Can(auth.ScopeQuery) {
		writeText(w, http.StatusForbidden, "forbidden: token lacks the query:read scope")
		return
	}
	if _, k, ok := h.gate.lookup(r); ok {
		h.gate.drop(k)
	}
	id, s := h.gate.open(p.TokenID)
	age := int(sessionTTL / time.Second)
	setCookie(w, r, sessionCookie, id, true, age)
	setCookie(w, r, csrfCookie, s.csrf, false, age)
	w.Header().Set(csrfHeader, s.csrf)
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]string{"user": p.ID, "csrf_token": s.csrf})
}

func serveLogin(w http.ResponseWriter) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_, _ = io.WriteString(w, loginPage)
}

const loginPage = `<!DOCTYPE html>
<html lang="en">
<head>
  <meta charset="utf-8">
  <meta name="viewport" content="width=device-width, initial-scale=1">
  <title>Sign in - SDF</title>
  <link rel="icon" href="/favicon.svg" type="image/svg+xml">
  <link rel="stylesheet" href="/tokens.css">
  <link rel="stylesheet" href="/app.css">
</head>
<body>
  <main id="main">
    <h1>Sign in to SDF</h1>
    <form id="login">
      <label for="token">Access token</label>
      <input id="token" name="token" type="password" autocomplete="current-password" required autofocus>
      <button type="submit">Sign in</button>
    </form>
    <p id="error" role="alert"></p>
  </main>
  <script src="/login.js"></script>
</body>
</html>
`

const loginJS = `(function () {
  var form = document.getElementById("login");
  var error = document.getElementById("error");
  form.addEventListener("submit", function (event) {
    event.preventDefault();
    error.textContent = "";
    fetch("/login", {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify({ token: document.getElementById("token").value.trim() }),
    }).then(function (response) {
      if (response.ok) { window.location.replace("/"); return; }
      error.textContent = response.status === 403 ? "This token cannot read the UI." : "That token was not accepted.";
    }).catch(function () { error.textContent = "sdf-server could not be reached."; });
  });
})();
`

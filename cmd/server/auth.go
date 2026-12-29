package main

import (
	"context"
	"crypto/rand"
	"crypto/sha256"

	_ "embed"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"html/template"
	"net"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"strings"
	"sync"
	"time"

	"golang.org/x/crypto/bcrypt"
)

//go:embed web/login.html
var loginPage string
var loginTemplate = template.Must(template.New("login").Parse(loginPage))
var savedRead = regexp.MustCompile(`^/api/saved-rankings/[1-9][0-9]*$`)

const sessionName = "tourknee_admin"
const sessionLife = 8 * time.Hour

type adminAuth struct {
	username   string
	hash       []byte
	configured bool
	mu         sync.Mutex
	sessions   map[string]time.Time
	attempts   int
	reset      time.Time
}

func loadAdminAuth(path string) (*adminAuth, error) {
	a := &adminAuth{sessions: make(map[string]time.Time)}
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return a, nil
	}
	if err != nil {
		return nil, err
	}
	username, hash, ok := strings.Cut(strings.TrimSpace(string(data)), ":")
	if !ok || username == "" || len(hash) != 60 {
		return nil, errors.New("expected a single bcrypt htpasswd entry")
	}
	if _, err := bcrypt.Cost([]byte(hash)); err != nil {
		return nil, errors.New("invalid admin password hash")
	}
	a.username = username
	a.hash = []byte(hash)
	a.configured = true
	return a, nil
}

// Public access is limited to exact read routes for rankings and the public API.
// New handlers and all mutations require a session by default.
func publicRead(r *http.Request) bool {
	if r.Method != "GET" && r.Method != "HEAD" {
		return false
	}
	switch r.URL.Path {
	case "/api/v1", "/api/v1/", "/api/v1/openapi.json",
		"/ranking", "/ranking.html", "/ranking/", "/league.js", "/app.css", "/ranking.css", "/matchup-picker.js", "/doubles.js", "/assets/tourknee-mark.svg",
		"/api/health", "/api/attendance", "/api/player-events", "/api/matchup-events", "/api/ranking-players", "/api/rankings", "/api/doubles-rankings", "/api/doubles-history", "/api/saved-rankings":
		return true
	}
	_, v1 := publicV1[r.URL.Path]
	return v1 || savedRead.MatchString(r.URL.Path)
}

func localHTTP(r *http.Request) bool {
	host, _, err := net.SplitHostPort(r.Host)
	if err != nil {
		host = r.Host
	}
	return r.TLS == nil && (host == "localhost" || net.ParseIP(host).IsLoopback())
}

func (a *adminAuth) valid(token string) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	if time.Now().Before(a.sessions[token]) {
		return true
	}
	delete(a.sessions, token)
	return false
}

type publicGuest struct{}

func guestRead(r *http.Request) bool { return r.Context().Value(publicGuest{}) != nil }

// Only the embedded inline scripts are allowed, including on the public
// ranking page where a signed-in administrator may also be browsing.
func pagePolicy() string {
	policy := "default-src 'self'; style-src 'self' 'unsafe-inline'; base-uri 'self'; form-action 'self'; frame-ancestors 'none'; object-src 'none'; script-src 'self'"
	inline := regexp.MustCompile(`(?s)<script(?: type="module")?>(.*?)</script>`)
	for _, file := range []string{"web/login.html", "web/index.html", "web/ranking.html", "web/api.html"} {
		page, err := embeddedFiles.ReadFile(file)
		if err != nil {
			panic(err)
		}
		for _, script := range inline.FindAllSubmatch(page, -1) {
			sum := sha256.Sum256(script[1])
			policy += " 'sha256-" + base64.StdEncoding.EncodeToString(sum[:]) + "'"
		}
	}
	return policy
}

func (a *adminAuth) protect(next http.Handler) http.Handler {
	policy := pagePolicy()
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("X-Frame-Options", "DENY")
		w.Header().Set("Referrer-Policy", "same-origin")
		w.Header().Set("Content-Security-Policy", policy)
		if _, ok := publicV1[r.URL.Path]; ok && r.Method == http.MethodOptions {
			v1Headers(w)
			w.Header().Set("Access-Control-Allow-Methods", "GET, HEAD")
			w.Header().Set("Access-Control-Allow-Headers", "If-None-Match")
			w.WriteHeader(http.StatusNoContent)
			return
		}
		cookie, err := r.Cookie(sessionName)
		signedIn := err == nil && a.valid(cookie.Value)
		if publicRead(r) {
			if strings.HasPrefix(r.URL.Path, "/api/") {
				w.Header().Set("Cache-Control", "no-store")
				if !signedIn {
					r = r.WithContext(context.WithValue(r.Context(), publicGuest{}, true))
				}
			}
			next.ServeHTTP(w, r)
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		path := r.URL.Path
		if r.Method != "GET" && r.Method != "HEAD" {
			scheme := "https://"
			if localHTTP(r) {
				scheme = "http://"
			}
			if r.Header.Get("Origin") != scheme+r.Host || (path != "/login" && path != "/logout" && r.Header.Get("X-Tourknee-Admin") != "1") {
				http.Error(w, "Invalid request origin", 403)
				return
			}
		}
		if path == "/login" && r.Method == "POST" {
			a.login(w, r)
			return
		}
		if !signedIn {
			if (path == "/" || path == "/index.html" || path == "/login") && r.Method == "GET" {
				msg := ""
				if !a.configured {
					msg = "Admin access is disabled until credentials are configured."
				}
				showLogin(w, 200, msg)
				return
			}
			writeError(w, 401, errors.New("admin login required"))
			return
		}
		if path == "/logout" && r.Method == "POST" {
			a.mu.Lock()
			delete(a.sessions, cookie.Value)
			a.mu.Unlock()
			finishLogin(w, r, "", -1)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func showLogin(w http.ResponseWriter, status int, message string) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(status)
	_ = loginTemplate.Execute(w, message)
}

func (a *adminAuth) login(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 1024)
	if err := r.ParseForm(); err != nil {
		http.Error(w, "Invalid form", 400)
		return
	}
	password := []byte(r.PostForm.Get("password"))
	now := time.Now()
	a.mu.Lock()
	if !now.Before(a.reset) {
		a.attempts = 0
		a.reset = now.Add(time.Minute)
	}
	if a.attempts >= 12 {
		a.mu.Unlock()
		showLogin(w, 429, "Too many attempts. Try again in a minute.")
		return
	}
	a.attempts++
	a.mu.Unlock()
	// Run bcrypt outside the session lock and do the same work for an unknown username.
	if !a.configured || bcrypt.CompareHashAndPassword(a.hash, password) != nil || len(password) > 72 || r.PostForm.Get("username") != a.username {
		showLogin(w, 401, "Invalid username or password.")
		return
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	var b [32]byte
	if _, err := rand.Read(b[:]); err != nil {
		http.Error(w, "Session unavailable", 500)
		return
	}
	for token, expiry := range a.sessions {
		if !now.Before(expiry) {
			delete(a.sessions, token)
		}
	}
	if old, err := r.Cookie(sessionName); err == nil {
		delete(a.sessions, old.Value)
	}
	token := hex.EncodeToString(b[:])
	a.sessions[token] = now.Add(sessionLife)
	finishLogin(w, r, token, int(sessionLife.Seconds()))
}

func finishLogin(w http.ResponseWriter, r *http.Request, token string, age int) {
	// Default browser path scopes the cookie to the proxy mount (e.g. /tourknee).
	http.SetCookie(w, &http.Cookie{Name: sessionName, Value: token, MaxAge: age, HttpOnly: true, Secure: !localHTTP(r), SameSite: http.SameSiteStrictMode})
	target := "./"
	if league := r.URL.Query().Get("league"); league != "" {
		target += "?league=" + url.QueryEscape(league)
	}
	w.Header().Set("Location", target)
	w.WriteHeader(http.StatusSeeOther)
}

package main

import (
	"braacketreplacement/internal/savedrankings"
	"golang.org/x/crypto/bcrypt"

	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestAdminBoundary(t *testing.T) {
	dir := t.TempDir()
	key := strings.Repeat("ab", 32)
	path := filepath.Join(dir, "admin.htpasswd")
	a, err := loadAdminAuth(path)
	if err != nil {
		t.Fatal(err)
	}
	server := &app{dbPath: filepath.Join(dir, "test.sqlite")}
	routes := server.routes()
	const site = "https://rankings.example"
	send := func(method, path, origin, body string, cookie *http.Cookie) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, site+path, strings.NewReader(body))
		r.Header.Set("Origin", origin)
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		r.Header.Set("X-Tourknee-Admin", "1")
		if cookie != nil {
			r.AddCookie(cookie)
		}
		w := httptest.NewRecorder()
		a.protect(routes).ServeHTTP(w, r)
		return w
	}
	if w := send("POST", "/login", site, "username=owner&password="+key, nil); w.Code != 401 {
		t.Fatal("login without configuration")
	}
	hash, err := bcrypt.GenerateFromPassword([]byte(key), bcrypt.MinCost)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("owner:"+string(hash)+"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	a, err = loadAdminAuth(path)
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{"/", "/index.html", "/?league=comeleeammy"} {
		w := send("GET", p, "", "", nil)
		if !strings.Contains(w.Body.String(), "Admin sign in") || strings.Contains(w.Body.String(), "sync-parry-now") || w.Header().Get("Cache-Control") != "no-store" {
			t.Fatalf("unexpected login page %s", p)
		}
	}
	for _, p := range []string{"/api/players", "/api/regions", "/api/overview", "/api/league-settings", "/api/sync/source-page", "/api/reconcile/report", "/api/future", "/api/sync/summary?league=comeleeammy"} {
		if w := send("GET", p, "", "", nil); w.Code != 401 {
			t.Fatalf("GET %s = %d", p, w.Code)
		}
	}
	for _, p := range []string{"/api/saved-rankings", "/api/saved-rankings/1/default", "/api/sync/run", "/api/league-settings", "/api/regions/assign", "/api/reconcile/fix-mixed-name-only"} {
		if w := send("POST", p, site, "", nil); w.Code != 401 {
			t.Fatalf("POST %s = %d", p, w.Code)
		}
	}
	if w := send("GET", "/ranking", "", "", nil); w.Code != 200 || !strings.Contains(w.Body.String(), "ranking-format") {
		t.Fatal("public ranking unavailable")
	}
	if w := send("GET", "/ranking.css", "", "", nil); w.Code != 200 || !strings.HasPrefix(w.Header().Get("Content-Type"), "text/css") {
		t.Fatal("public ranking stylesheet unavailable")
	}
	if w := send("POST", "/login", site, "username=owner&password=bad", nil); w.Code != 401 {
		t.Fatal("bad password accepted")
	}
	if w := send("POST", "/login", site, "username=other&password="+key, nil); w.Code != 401 {
		t.Fatal("wrong username accepted")
	}
	login := func() *http.Cookie {
		w := send("POST", "/login", site, "username=owner&password="+key, nil)
		if w.Code != 303 {
			t.Fatal(w.Code)
		}
		c := w.Result().Cookies()[0]
		if !c.HttpOnly || !c.Secure || c.SameSite != http.SameSiteStrictMode || c.MaxAge <= 0 {
			t.Fatal("unsafe session cookie")
		}
		return c
	}
	c := login()
	if w := send("GET", "/", "", "", c); !strings.Contains(w.Body.String(), "sync-parry-now") {
		t.Fatal("no dashboard")
	}
	if w := send("DELETE", "/api/saved-rankings/1", "https://elsewhere.example", "", c); w.Code != 403 {
		t.Fatal("cross-origin mutation")
	}
	if w := send("POST", "/logout", site, "", c); w.Code != 303 || a.valid(c.Value) {
		t.Fatal("session not revoked")
	}
	c = login()
	a.sessions[c.Value] = time.Now().Add(-time.Minute)
	if w := send("GET", "/api/overview", "", "", c); w.Code != 401 {
		t.Fatal("expired session accepted")
	}
	for i := 0; i < 13; i++ {
		send("POST", "/login", site, "password=wrong", nil)
	}
	if w := send("POST", "/login", site, "password=wrong", nil); w.Code != 429 {
		t.Fatal("no throttling")
	}
}

func TestGuestRankings(t *testing.T) {
	path := savedRankingFixture(t)
	svc, err := openSavedRankingService(path, "comelee")
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Close()
	for _, name := range []string{"Draft", "Published"} {
		entry, err := svc.Create(name, savedrankings.Query{System: "elo", StartDate: "2026-01-01", EndDate: "2026-01-31", MinTournaments: 1}, savedrankings.Snapshot{Status: "ready"})
		if err != nil {
			t.Fatal(err)
		}
		if name == "Published" {
			if _, err = svc.SetDefault(entry.ID); err != nil {
				t.Fatal(err)
			}
		}
	}
	a := &app{dbPath: path}
	auth := &adminAuth{}
	handler := auth.protect(a.routes())
	for _, tc := range []struct {
		url    string
		status int
		want   string
	}{
		{"/api/saved-rankings", 200, "Published"},
		{"/api/saved-rankings/1", 404, ""},
		{"/api/saved-rankings/2", 200, "Published"},
		{"/api/ranking-players?search=ali", 200, "Alice"},
	} {
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, httptest.NewRequest("GET", tc.url, nil))
		body := w.Body.String()
		if w.Code != tc.status || !strings.Contains(body, tc.want) || strings.Contains(body, "Draft") || strings.Contains(body, "autoRefresh") || strings.Contains(body, "braacketLeaguePlayerId") {
			t.Fatalf("%s: %d %s", tc.url, w.Code, body)
		}
	}
}

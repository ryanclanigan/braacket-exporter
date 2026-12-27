package main

import (
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
)

func TestLeagueAttendanceVisibility(t *testing.T) {
	path := filepath.Join(t.TempDir(), "settings.sqlite")
	repo, err := openSyncRepo(path, "comelee")
	if err != nil {
		t.Fatal(err)
	}
	repo.Close()
	check := func(slug string, hide bool) {
		t.Helper()
		server := &app{leagueSlug: slug, dbPath: path}
		w := httptest.NewRecorder()
		server.routes().ServeHTTP(w, httptest.NewRequest("GET", "/ranking", nil))
		if w.Code != 200 || strings.Contains(w.Body.String(), `class="public-ranking-page" data-hide-points`) != hide {
			t.Fatalf("unexpected visibility for %s", slug)
		}
	}
	check("comelee", false)
	check("comeleeammy", true)
	server := &app{leagueSlug: "comeleeammy", dbPath: path}
	for _, test := range []struct {
		body string
		code int
	}{{"{}", 400}, {`{"showAttendancePoints":true}`, 200}} {
		r := httptest.NewRequest("POST", "/api/league-settings", strings.NewReader(test.body))
		r.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		server.routes().ServeHTTP(w, r)
		if w.Code != test.code {
			t.Fatal(w.Code, w.Body.String())
		}
	}
	check("comeleeammy", false)
	check("comelee", false)
}

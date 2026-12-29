package main

import (
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
)

func TestOORAttendance(t *testing.T) {
	path := filepath.Join(t.TempDir(), "oor.sqlite")
	repo, err := openSyncRepo(path, "comelee")
	if err != nil {
		t.Fatal(err)
	}
	repo.Close()
	setupSQLiteFixture(t, path, `
 PRAGMA foreign_keys=OFF;
 INSERT INTO players(id,name,canonical_name,first_seen_at,last_seen_at) VALUES(1,'A','a','',''),(2,'B','b','','');
 WITH RECURSIVE nums(n) AS (SELECT 1 UNION ALL SELECT n+1 FROM nums WHERE n<8)
 INSERT INTO tournaments(id,braacket_id,url,league_slug,queue_state,name,tournament_date,first_seen_at,last_seen_at)
 SELECT n,n,'https://parry.gg/home'||n||'/singles','comelee','imported','Home #'||n,'2026-01-0'||n,'','' FROM nums;
 INSERT INTO tournament_players(tournament_id,attempt_id,name,canonical_player_id)
 SELECT t.id,1,'entry'||n,n FROM tournaments t CROSS JOIN (SELECT 1 n UNION SELECT 2 UNION SELECT 3 UNION SELECT 4 UNION SELECT 5 UNION SELECT 6 UNION SELECT 7 UNION SELECT 8);
 `)
	a := &app{dbPath: path}
	handler := a.routes()
	call := func(method, path, body string, code int) string {
		t.Helper()
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, httptest.NewRequest(method, path, strings.NewReader(body)))
		if w.Code != code {
			t.Fatalf("%s %s: %d %s", method, path, w.Code, w.Body.String())
		}
		return w.Body.String()
	}
	save := func(n int, code int) {
		p := &oorPreview{key: fmt.Sprint(n), oorEvent: oorEvent{Date: "2026-01-01", Name: "Away", URL: fmt.Sprintf("https://parry.gg/away%d/singles", n)}, Entrants: map[string]*oorEntrant{}}
		p.addSet("Finals", "a", "b", "A", "Rival", "a", nil, nil)
		if err := a.oor.remember(p); err != nil {
			t.Fatal(err)
		}
		call("POST", "/api/oor", fmt.Sprintf(`{"playerId":1,"entrant":"a","token":"%s"}`, p.Token), code)
	}
	save(1, 200)
	save(1, 409)
	save(2, 200)
	call("POST", "/api/oor", `{"playerId":1,"entrant":"a","token":"invalid"}`, 400)
	check := func(query string, points, events, count int) {
		t.Helper()
		data := call("GET", "/api/attendance?startDate=2026-01-01&endDate=2026-01-0"+query, "", 200)
		var totals map[int]attendanceTotal
		if err := json.Unmarshal([]byte(data), &totals); err != nil {
			t.Fatal(err)
		}
		got := totals[1]
		if got.Points != points || got.Events != events || len(got.OOR) != count || len(totals[2].OOR) != 0 {
			t.Fatalf("attendance: %+v", got)
		}
		if count > 0 && got.OOR[0].Matches[0].Opponent != "Rival" {
			t.Fatal(got)
		}
	}
	check("7", 7, 9, 2)
	check("8", 10, 10, 2)
	check("8&tournamentNameLike=Home", 8, 8, 0)
	data := call("GET", "/api/attendance?startDate=2026-01-01&endDate=2026-01-08&sort=points", "", 200)
	if !strings.Contains(data, `"oorPoints": 2`) {
		t.Fatal(data)
	}
	call("DELETE", "/api/oor", `{"playerId":2,"id":1}`, 200)
	check("8", 10, 10, 2)
	call("DELETE", "/api/oor", `{"playerId":1,"id":1}`, 200)
	check("8", 9, 9, 1)
	db, err := openAppDB(path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	for table, want := range map[string]int{"matches": 0, "tournaments": 8, "tournament_players": 64, "players": 2} {
		var n int
		if err := db.QueryRow("SELECT count(*) FROM " + table).Scan(&n); err != nil || n != want {
			t.Fatal(table, n, err)
		}
	}
	other := map[int]*attendanceTotal{}
	if err := addOOR(db, other, "comeleeammy", "2026-01-01", "2026-01-08", ""); err != nil || len(other) != 0 {
		t.Fatal(err, other)
	}
}

func TestOORExtraction(t *testing.T) {
	for _, link := range []string{"https://example.org/event", "https://parry.gg:8080/a/b", "https://parry.gg/a/..", "https://start.gg/tournament/one"} {
		if _, err := extractOOR(link, func(string) ([]byte, error) { t.Fatal("unexpected fetch"); return nil, nil }); err == nil {
			t.Fatal(link)
		}
	}
	p, err := extractOOR("https://start.gg/tournament/open/event/singles/brackets/1", func(link string) ([]byte, error) {
		switch {
		case strings.Contains(link, "/tournament/"):
			return []byte(`{"entities":{"tournament":{"name":"Open","startAt":1770000000},"event":[{"id":3,"videogameId":1,"state":3,"slug":"tournament/open/event/singles"}]}}`), nil
		case strings.Contains(link, "/event/"):
			return []byte(`{"entities":{"groups":[{"id":1},{"id":2}]}}`), nil
		default:
			return []byte(`{"entities":{"entrants":[{"id":1,"name":"One"},{"id":2,"name":"Two"}],"sets":[
 {"id":10,"state":3,"entrant1Id":1,"entrant2Id":2,"winnerId":2,"entrant1Score":1,"entrant2Score":2},
 {"id":11,"state":3,"entrant1Id":1,"entrant2Id":2,"winnerId":2,"entrant1Score":-1,"entrant2Score":0}]}}`), nil
		}
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(p.Entrants["1"].Matches) != 1 || p.Entrants["1"].Matches[0].Won || p.Entrants["2"].Matches[0].Score != "2–1" {
		t.Fatal(p)
	}
}

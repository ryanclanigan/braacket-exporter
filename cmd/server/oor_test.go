package main

import (
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"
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
		if _, err := new(oorPreviews).extract(link, func(string) ([]byte, error) { t.Fatal("unexpected fetch"); return nil, nil }); err == nil {
			t.Fatal(link)
		}
	}
	p, err := new(oorPreviews).extract("https://start.gg/tournament/open/event/singles/brackets/1", func(link string) ([]byte, error) {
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

func TestParryOORCombinesPhasesByAccount(t *testing.T) {
	const root = "https://parry.gg/the-big-shorten-019f809e/melee-singles"
	var cache oorPreviews
	preview, err := cache.extract(root+"/top-64/bracket", func(link string) ([]byte, error) {
		var payload string
		switch link {
		case root:
			payload = `{"event":{"id":"singles","entrantSize":1,"game":{"name":"Super Smash Bros. Melee"},"state":4,"name":"Big Shorten","startDate":{"seconds":1770000000},"phasesList":[
 {"name":"Pools","slug":"pools","bracketsList":[{"slug":"b1"}]},
 {"name":"Top 64","slug":"top-64","bracketsList":[{"slug":"bracket"}]}]}}`
		case root + "/pools/b1", root + "/top-64/bracket":
			phase, count := "pool", 3
			if strings.HasSuffix(link, "/bracket") {
				phase, count = "top", 2
			}
			// Both players use the same tag, but only the first account advances.
			var sets []string
			for i := 0; i < count; i++ {
				sets = append(sets, fmt.Sprintf(`{"id":"%s-%d","state":4,"slotsList":[{"seedId":"%s","placement":%d,"score":%d},{"seedId":"other","placement":%d,"score":%d}]}`, phase, i, phase, i%2, 2-i%2, 1-i%2, 1+i%2))
			}
			payload = fmt.Sprintf(`{"bracketProto":{"id":"%[1]s","seedsList":[
 {"id":"%[1]s","eventEntrant":{"entrant":{"usersList":[{"id":"k","gamerTag":"Kacey"}]}}},
 {"id":"other","eventEntrant":{"entrant":{"usersList":[{"id":"%[1]s-other","gamerTag":"Kacey"}]}}}],
 "matchesList":[%[2]s]}}`, phase, strings.Join(sets, ","))
		default:
			t.Fatalf("unexpected request %s", link)
		}
		return []byte(`window.__remixContext = {"state":{"loaderData":{"route":` + payload + `}}};</script>`), nil
	})
	if err != nil {
		t.Fatal(err)
	}
	noFetch := func(string) ([]byte, error) { t.Fatal("re-fetched cached bracket"); return nil, nil }
	again, err := cache.extract(root+"?tab=standings", noFetch)
	if err != nil || again != preview || len(cache.items) != 1 {
		t.Fatal("expected same preview", err)
	}
	preview.expires = time.Time{}
	if cache.get(preview.Token) != nil || cache.byURL(root) != nil {
		t.Fatal("expired preview reused")
	}
	k := preview.Entrants["parry:k"]
	if len(preview.Entrants) != 3 || k == nil || len(k.Matches) != 5 {
		t.Fatalf("expected five sets for one account, got %+v", preview.Entrants)
	}
	pools, top, wins := 0, 0, 0
	for _, m := range k.Matches {
		if strings.HasPrefix(m.Round, "Pools") {
			pools++
		}
		if strings.HasPrefix(m.Round, "Top 64") {
			top++
		}
		if m.Won {
			wins++
		}
	}
	if pools != 3 || top != 2 || wins != 3 {
		t.Fatal(k.Matches)
	}
}

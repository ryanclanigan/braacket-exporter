package main

import (
	"encoding/json"
	"net/http/httptest"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestDoublesRanking(t *testing.T) {
	a := &app{dbPath: filepath.Join(t.TempDir(), "rank.sqlite")}
	db, err := openAppDB(a.dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	const query = "/api/doubles-rankings?startDate=2025-01-01&endDate=2025-12-31&minTournaments="
	handler := a.routes()
	get := func(path string, status int) doublesBoard {
		t.Helper()
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, httptest.NewRequest("GET", path, nil))
		if rec.Code != status {
			t.Fatalf("%s: %d %s", path, rec.Code, rec.Body.String())
		}
		var result doublesBoard
		if status == 200 {
			if err := json.Unmarshal(rec.Body.Bytes(), &result); err != nil {
				t.Fatal(err)
			}
		}
		return result
	}
	get(query+"1", 503)
	get(query+"0", 400)
	get("/api/doubles-rankings?startDate=2026-01-01&endDate=2025-01-01&minTournaments=1", 400)
	_, err = db.Exec(`
 create table doubles_events(id,date,name);
 create table doubles_sets(event_id,set_id,winner,loser,dq);
 create table doubles_resolved_members(event_id,team_id,player_id,canonical_player_id,tag,method);
 create table doubles_display_names(player_id,name);
 create table doubles_review(account,decision);
 create table players(id,name);
 insert into players values(1,'Old');
 insert into doubles_display_names values(1,'A');
 insert into doubles_review values('g','ignored');
 insert into doubles_events values('x','2025-01-01','Weekly'),('y','2025-12-31','Monthly'),('z','2026-01-01','Future');
 insert into doubles_sets values('x','1','ab','cd',0),('x','2','cd','ab',1),
 ('x','3','ab','bad',0),('x','4','ab','ignored',0),('y','5','ac','bd',0),('z','6','ab','cd',0);
 insert into doubles_resolved_members values
 ('x','ab','a',1,'a',null),('x','ab','b',null,'B',null),
 ('x','cd','c',null,'C',null),('x','cd','d',null,'D',null),
 ('x','bad','another-a',1,'A',null),('x','bad','e',null,'E',null),
 ('x','ignored','g',null,'G',null),('x','ignored','e',null,'E',null),
 ('y','ac','c',null,'C',null),('y','ac','aa',1,'alias',null),
 ('y','bd','b',null,'B',null),('y','bd','d',null,'D',null);
 insert into doubles_resolved_members select 'z',team_id,player_id,canonical_player_id,tag,method from doubles_resolved_members where event_id='x';
 `)
	if err != nil {
		t.Fatal(err)
	}
	b := get(query+"1", 200)
	if len(b.Teams) != 4 || b.Events != 2 || b.Sets != 2 {
		t.Fatalf("%+v", b)
	}
	var wins []*doublesTeam
	for _, team := range b.Teams {
		if team.Wins == 1 {
			wins = append(wins, team)
		}
	}
	if len(wins) != 2 || wins[0].Partnership != wins[1].Partnership || wins[0].Skill == wins[1].Skill {
		t.Fatalf("expected shared-player effects only in skill ratings: %+v", wins)
	}
	filtered := get(query+"1&tournamentNameLike=week", 200)
	if filtered.Sets != 1 || filtered.Teams[0].Players != (doublesPair{"B", "A"}) {
		t.Fatalf("%+v", filtered)
	}
	board := get(query+"2", 200)
	if len(board.Individuals) != 4 || board.Individuals[0].Name != "A" || board.Individuals[0].Wins != 2 || board.Individuals[0].Events != 2 || board.Individuals[3].Losses != 2 {
		t.Fatalf("incorrect individual records %+v", board.Individuals)
	}
	if len(board.Teams) != 0 || board.Sets != 2 {
		t.Fatalf("%+v", board)
	}
	a.leagueSlug = "comeleeammy"
	get(query+"1", 404)
}

func TestDoublesSnapshotCaptureAndRefresh(t *testing.T) {
	path := savedRankingFixture(t)
	setupSQLiteFixture(t, path, `
 create table doubles_events(id,date,name);
 create table doubles_sets(event_id,set_id,winner,loser,dq);
 create table doubles_resolved_members(event_id,team_id,player_id,canonical_player_id,tag,method);
 create table doubles_display_names(player_id,name);
 create table doubles_review(account,decision);
 insert into doubles_events values('x','2026-01-01','Weekly'),('y','2026-01-31','Weekly'),('z','2026-01-10','Monthly');
 insert into doubles_sets select id,'1','ab','cd',0 from doubles_events;
 insert into doubles_resolved_members select id,'ab','a',1,'Alice',null from doubles_events;
 insert into doubles_resolved_members select id,'ab','b',2,'Bob',null from doubles_events;
 insert into doubles_resolved_members select id,'cd','c',null,'C',null from doubles_events;
 insert into doubles_resolved_members select id,'cd','d',null,'D',null from doubles_events;`)
	a := &app{dbPath: path, cache: rankingCache{items: map[string]cachedRankingResult{}}}
	handler := a.routes()
	request := func(method, url, body string, code int) doublesBoard {
		t.Helper()
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, httptest.NewRequest(method, "/api/saved-rankings"+url, strings.NewReader(body)))
		if rec.Code != code {
			t.Fatalf("%d %s", rec.Code, rec.Body.String())
		}
		var data struct {
			Snapshot struct {
				Doubles               doublesBoard
				DoublesMinTournaments int
			}
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &data); err != nil {
			t.Fatal(err)
		}
		if code < 300 && data.Snapshot.DoublesMinTournaments != 2 {
			t.Fatal("lost doubles threshold")
		}
		return data.Snapshot.Doubles
	}
	initial := request("POST", "", `{"name":"Combined","system":"elo","startDate":"2026-01-01","endDate":"2026-01-31","minTournaments":1,"doublesMinTournaments":2,"tournamentNameLike":"Weekly"}`, 201)
	if len(initial.Individuals) != 4 || initial.Events != 2 || len(initial.Teams) != 2 || initial.Teams[0].Wins != 2 || initial.Teams[0].Partnership == 0 || initial.Teams[0].Skill == 0 {
		t.Fatalf("wrong capture %+v", initial)
	}
	setupSQLiteFixture(t, path, "delete from doubles_sets where event_id='y';")
	a.invalidateImportedRankings(1)
	if got := request("GET", "/1?limit=1", "", 200); !reflect.DeepEqual(initial, got) {
		t.Fatal("live changes leaked into frozen rankings")
	}
	post := func(path, body string, status int) {
		t.Helper()
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, httptest.NewRequest("POST", "/api/saved-rankings"+path, strings.NewReader(body)))
		if rec.Code != status {
			t.Fatalf("%s: %d %s", path, rec.Code, rec.Body.String())
		}
	}
	post("/1/auto-refresh", `{"enabled":true}`, 404)
	post("/1/default", "", 200)
	post("/1/auto-refresh", `{}`, 400)
	if err := a.refreshPublishedLocked(); err != nil {
		t.Fatal(err)
	}
	if got := request("GET", "/1", "", 200); got.Events != 2 {
		t.Fatal("default refreshed without opt-in")
	}
	post("/1/auto-refresh", `{"enabled":true}`, 200)
	if err := a.refreshPublishedLocked(); err != nil {
		t.Fatal(err)
	}
	if got := request("GET", "/1", "", 200); got.Events != 1 || len(got.Teams) != 0 {
		t.Fatal("nightly refresh lost saved filters or threshold")
	}
	if got := request("POST", "/1/refresh", "", 200); got.Events != 1 || len(got.Teams) != 0 {
		t.Fatalf("unexpected refresh %+v", got)
	}
	setupSQLiteFixture(t, path, "drop table doubles_resolved_members")
	if err := a.refreshPublishedLocked(); err == nil {
		t.Fatal("automatic refresh failed to detect unavailable doubles")
	}
	request("POST", "/1/refresh", "", 503)
	if got := request("GET", "/1", "", 200); got.Events != 1 {
		t.Fatal("failed refresh overwrote doubles")
	}
}

package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"braacketreplacement/tools/comelee"
)

func v1Fixture(t *testing.T) http.Handler {
	t.Helper()
	path := savedRankingFixture(t)
	db, err := openSavedRankingService(path, "comelee")
	if err != nil {
		t.Fatal(err)
	}
	db.Close()
	setupSQLiteFixture(t, path, comelee.DoublesSchema+`
 ALTER TABLE tournaments ADD COLUMN url TEXT;
 UPDATE tournaments SET url='https://example.org/old';
 INSERT INTO braacket_event_sources VALUES(1,'https://example.org/original');
 UPDATE tournaments SET league_slug='comeleeammy' WHERE id=2;
 INSERT INTO tournaments VALUES(3,'comelee','Not ready','2026-01-31','pending','private');
 INSERT INTO players(id,name) VALUES(3,'Cara'),(4,'Private');
 INSERT INTO tournament_players VALUES(23,2,3,'Cara'),(31,3,4,'Private');
 INSERT INTO matches VALUES(103,1,11,12,12,0,2),(104,1,11,12,11,1,-1),(105,1,11,12,NULL,NULL,NULL);
 INSERT INTO doubles_events VALUES ('parry:1','Weekly - Doubles','2026-01-10','https://example.org/teams');
 INSERT INTO doubles_members VALUES ('parry:1','a','secret-1','Alice old'),('parry:1','a','secret-2','Bob'),('parry:1','b','secret-3','New'),('parry:1','b','secret-4','Other'),('parry:1','c','secret-5','Ignored'),('parry:1','c','secret-6','Other');
 INSERT INTO doubles_review VALUES ('secret-5',NULL,'ignored','private');
 INSERT INTO doubles_player_links VALUES ('secret-1',1,'confirmed'),('secret-2',2,'confirmed');
 INSERT INTO doubles_sets VALUES ('parry:1','1','a','c',2,0,0),('parry:1','2','b','a',NULL,NULL,0),('parry:1','3','a','b',1,-1,1),('parry:1','4','a','b',3,1,0);
 INSERT INTO saved_rankings (name, system, start_date,end_date,min_tournaments,snapshot_json,total_players,generated_at,saved_at,created_at,is_default)
 VALUES('Winter','colley','2026-01-01','2026-01-31',3,
 '{"players":[{"rank":1,"canonicalPlayerId":1,"name":"Alice","score":0.6,"wins":3,"losses":2,"tournaments":3,"records":[{"name":"private"}]}],
 "doubles":{"system":"colley","teams":[
 {"ids":["player:1","secret-2"],"players":["Alice","Bob"],"skill":0.8,"partnership":0.5},
 {"ids":["player:3","player:4"],"players":["C","D"],"skill":0.5,"partnership":0.7}],
 "individuals":[{"id":"player:1","name":"Alice","skill":0.8}]}}',1,'2026-02-01T12:00:00Z','','',1),
 ('private','colley','2024-01-01','2024-01-31',3,'{}',0,'','','',0);
 `)
	handlers := map[string]http.Handler{}
	for _, league := range []string{"comelee", "comeleeammy"} {
		handlers[league] = (&app{dbPath: path, leagueSlug: league}).routes()
	}
	return (&adminAuth{}).protect(leagueRouter("comelee", handlers))
}

func v1Get(t *testing.T, h http.Handler, path string, status int) map[string]any {
	t.Helper()
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest("GET", "/api/v1/"+path, nil))
	var response map[string]any
	if w.Code != status || json.Unmarshal(w.Body.Bytes(), &response) != nil || w.Header().Get("Access-Control-Allow-Origin") != "*" || w.Header().Get("Access-Control-Allow-Credentials") != "" {
		t.Fatalf("%s: %d %s", path, w.Code, w.Body)
	}
	if strings.Contains(w.Body.String(), "secret-") || strings.Contains(w.Body.String(), "private") {
		t.Fatalf("unexpected internal data: %s", w.Body)
	}
	if status >= 400 && response["error"] == nil {
		t.Fatal("missing API error")
	}
	return response
}
func v1Item(t *testing.T, page map[string]any) map[string]any {
	t.Helper()
	items := page["data"].([]any)
	if len(items) != 1 {
		t.Fatalf("expected one item: %v", page)
	}
	return items[0].(map[string]any)
}

func TestPublicRankingV1(t *testing.T) {
	h := v1Fixture(t)
	for _, tc := range []struct {
		view  string
		score float64
		id    float64
	}{
		{"singles", .6, 1}, {"skill", .8, 1}, {"individual", .8, 1}, {"partnership", .7, 3},
	} {
		page := v1Get(t, h, "rankings?limit=1&view="+tc.view, 200)
		row := v1Item(t, page)
		if row["score"] != tc.score || row["players"].([]any)[0].(map[string]any)["id"] != tc.id || row["rank"] != 1.0 {
			t.Fatal(row)
		}
	}
	page := v1Get(t, h, "rankings?view=partnership&offset=1&limit=1", 200)
	row := v1Item(t, page)
	if row["rank"] != 2.0 || row["players"].([]any)[1].(map[string]any)["id"] != nil || page["nextOffset"] != nil {
		t.Fatal(page)
	}
	for _, path := range []string{"rankings?league=comeleeammy", "events?league=unknown", "sets?eventId=singles:2", "sets?eventId=singles:3", "sets?eventId=doubles:parry:1&league=comeleeammy", "events?league=comeleeammy&format=doubles"} {
		v1Get(t, h, path, 404)
	}
	for _, path := range []string{"sets", "sets?eventId=no", "rankings?view=x", "rankings?limit=201", "events?limit=0", "events?limit=1&limit=2", "events?offset=-1", "events?endDate=2025-02-29", "events?startDate=2026-02-01&endDate=2026-01-01", "players?admin=true", "rankings?snapshot=2"} {
		v1Get(t, h, path, 400)
	}
}

func TestPublicResultsV1(t *testing.T) {
	h := v1Fixture(t)
	if event := v1Item(t, v1Get(t, h, "events?startDate=2026-01-10&endDate=2026-01-10", 200)); event["url"] != "https://example.org/original" || event["id"] != "singles:1" {
		t.Fatal(event)
	}
	if event := v1Item(t, v1Get(t, h, "events?format=doubles", 200)); event["id"] != "doubles:parry:1" {
		t.Fatal(event)
	}
	if event := v1Item(t, v1Get(t, h, "events?league=comeleeammy", 200)); event["id"] != "singles:2" {
		t.Fatal(event)
	}
	if page := v1Get(t, h, "players?search=cara", 200); len(page["data"].([]any)) != 0 {
		t.Fatal(page)
	}
	if p := v1Item(t, v1Get(t, h, "players?league=comeleeammy&search=cara", 200)); p["id"] != 3.0 {
		t.Fatal(p)
	}
	for _, id := range []string{"singles:1", "doubles:parry:1"} {
		first := v1Get(t, h, "sets?limit=1&eventId="+id, 200)
		row := v1Item(t, first)
		if first["nextOffset"] != 1.0 {
			t.Fatal(first)
		}
		if id == "doubles:parry:1" && (row["id"] != "2" || row["winnerScore"] != nil || len(row["winner"].([]any)) != 2) {
			t.Fatal(row)
		}
		last := v1Get(t, h, "sets?limit=1&offset=1&eventId="+id, 200)
		row = v1Item(t, last)
		if last["nextOffset"] != nil {
			t.Fatal(last)
		}
		if id == "singles:1" && (row["winnerScore"] != 2.0 || row["loserScore"] != 0.0 || row["winner"].([]any)[0].(map[string]any)["name"] != "Bob") {
			t.Fatal(row)
		}
		if id == "doubles:parry:1" && (row["id"] != "4" || row["winner"].([]any)[0].(map[string]any)["name"] != "Alice") {
			t.Fatal(row)
		}
	}
}

func TestV1ReadBoundary(t *testing.T) {
	h := v1Fixture(t)
	send := func(method, path, tag string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, path, nil)
		r.Header.Set("Origin", "https://community.example")
		r.Header.Set("If-None-Match", tag)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}
	const path = "/api/v1/rankings"
	tag := send("GET", path, "").Header().Get("ETag")
	if tag == "" || send("GET", path, tag).Code != 304 || send("HEAD", path, "").Body.Len() != 0 {
		t.Fatal("conditional reads failed")
	}
	for _, p := range []string{"/api/players", "/api/v1/admin", "/api/v1/rankings/private"} {
		if w := send("GET", p, ""); w.Code != 401 || w.Header().Get("Access-Control-Allow-Origin") != "" {
			t.Fatal(p, w.Code)
		}
	}
	if w := send("POST", path, ""); w.Code != 403 || w.Header().Get("Access-Control-Allow-Origin") != "" {
		t.Fatal(w.Code)
	}
}

func TestV1Reference(t *testing.T) {
	h := v1Fixture(t)
	get := func(method, path string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest(method, path, nil))
		return w
	}
	if w := get("GET", "/api/v1"); w.Code != 200 || !strings.Contains(w.Body.String(), "OpenAPI") {
		t.Fatal("missing public documentation")
	}
	if w := get("GET", "/api/v1/"); w.Code != 308 || w.Header().Get("Location") != "../v1" {
		t.Fatal("expected prefix-safe redirect")
	}
	w := get("GET", "/api/v1/openapi.json")
	var spec struct{ Paths map[string]json.RawMessage }
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &spec) != nil || len(spec.Paths) != len(publicV1) {
		t.Fatal("invalid or stale API specification")
	}
	for path := range publicV1 {
		if spec.Paths[strings.TrimPrefix(path, "/api/v1")] == nil {
			t.Errorf("missing spec for %s", path)
		}
		preflight := get("OPTIONS", path)
		if preflight.Code != 204 || preflight.Header().Get("Access-Control-Allow-Methods") != "GET, HEAD" || preflight.Header().Get("Access-Control-Allow-Headers") != "If-None-Match" {
			t.Errorf("missing conditional CORS reads on %s", path)
		}
	}
	if w := get("OPTIONS", "/api/players"); w.Header().Get("Access-Control-Allow-Origin") != "" {
		t.Fatal("unexpected CORS on admin route")
	}
}

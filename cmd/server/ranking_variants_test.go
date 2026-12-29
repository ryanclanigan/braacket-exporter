package main

import (
	"encoding/json"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
)

func TestFrozenRankingSystems(t *testing.T) {
	for _, league := range []string{"comelee", "comeleeammy"} {
		t.Run(league, func(t *testing.T) {
			path := savedRankingFixture(t)
			if league == "comeleeammy" {
				setupSQLiteFixture(t, path, "update tournaments set league_slug='comeleeammy'")
			}
			a := app{dbPath: path, leagueSlug: league, cache: rankingCache{items: map[string]cachedRankingResult{}}}
			h := a.routes()
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, httptest.NewRequest("POST", "/api/saved-rankings", strings.NewReader(`{"name":"January","system":"colley","startDate":"2026-01-01","endDate":"2026-01-31","minTournaments":1}`)))
			if rec.Code != 201 {
				t.Fatal(rec.Body.String())
			}
			setupSQLiteFixture(t, path, "update saved_rankings set is_default=1;")
			service, err := openSavedRankingService(path, league)
			if err != nil {
				t.Fatal(err)
			}
			defer service.Close()
			original, err := service.Get(1)
			if err != nil {
				t.Fatal(err)
			}
			variant := original.Snapshot.Variants["trueskill"]
			if variant == nil || len(variant.Players) != 2 || variant.Players[0]["score"] == original.Snapshot.Players[0]["score"] {
				t.Fatal("missing distinct TrueSkill ranking")
			}
			// A legacy snapshot keeps its original result and timestamps during backfill.
			setupSQLiteFixture(t, path, `
 UPDATE saved_rankings SET generated_at='2026-01-25T12:00:00Z',
 snapshot_json=json_set(json_remove(snapshot_json,'$.variants'),'$.generatedAt','2026-01-25T12:00:00Z');
 INSERT INTO tournaments SELECT 3,league_slug,'Late Weekly','2026-01-30','imported' FROM tournaments WHERE id=1;
 INSERT INTO tournament_players VALUES (31,3,1,'Alice'),(32,3,2,'Bob');
 INSERT INTO matches VALUES(103,3,31,32,32,0,2);`)
			if err := a.backfillRankingVariants(); err != nil {
				t.Fatal(err)
			}
			setupSQLiteFixture(t, path, "delete from matches;")
			if err := a.backfillRankingVariants(); err != nil {
				t.Fatal(err)
			}
			after, err := service.Get(1)
			if err != nil {
				t.Fatal(err)
			}
			if original.SavedAt != after.SavedAt || !reflect.DeepEqual(original.Snapshot.Players, after.Snapshot.Players) || !reflect.DeepEqual(variant.Players, after.Snapshot.Variants["trueskill"].Players) {
				t.Fatal("frozen rankings changed")
			}
			guest := (&adminAuth{}).protect(h)
			for _, system := range []string{"colley", "trueskill"} {
				route := "/api/saved-rankings/1?limit=1&offset=1"
				if system == "trueskill" {
					route += "&system=trueskill"
				}
				w := httptest.NewRecorder()
				guest.ServeHTTP(w, httptest.NewRequest("GET", route, nil))
				var data struct {
					Snapshot struct {
						System       string
						Players      []map[string]any
						TotalPlayers int
					}
				}
				if json.Unmarshal(w.Body.Bytes(), &data) != nil || data.Snapshot.System != system || len(data.Snapshot.Players) != 1 || data.Snapshot.TotalPlayers != 2 || strings.Contains(w.Body.String(), "\"variants\"") {
					t.Fatal(w.Body.String())
				}
				page := v1Get(t, guest, "rankings?system="+system+"&limit=1&offset=1", 200)
				if page["snapshot"].(map[string]any)["system"] != system || v1Item(t, page)["score"] != data.Snapshot.Players[0]["score"] {
					t.Fatal(page)
				}
			}
			v1Get(t, guest, "rankings?system=unknown", 400)
		})
	}
}

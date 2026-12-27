package synccore

import (
	"errors"
	"net/http"
	"path/filepath"
	"strings"
	"testing"
)

func TestAmateurSinglesRules(t *testing.T) {
	for _, tc := range []struct {
		name, phase, game string
		size              int
		want              bool
	}{
		{"Super AMMY", "main", "Super Smash Bros. Melee", 1, true},
		{"Melee Amateur Bracket", "main", "Super Smash Bros. Melee", 1, true},
		{"Singles", "aMmY", "Super Smash Bros. Melee", 1, true},
		{"Singles", "Bronze", "Super Smash Bros. Melee", 1, false},
		{"Singles", "Silver", "Super Smash Bros. Melee", 1, false},
		{"Singles", "Redemption", "Super Smash Bros. Melee", 1, false},
		{"Ammy Doubles", "main", "Super Smash Bros. Melee", 1, false},
		{"Amateur", "main", "Super Smash Bros. Melee", 2, false},
		{"Singles", "Amateur Crews", "Super Smash Bros. Melee", 1, false},
		{"Amateur", "main", "Ultimate", 1, false},
	} {
		event := ParryEvent{Name: tc.name, EntrantSize: tc.size, PhasesList: []ParryPhase{{Name: tc.phase, Slug: "phase", BracketsList: []ParryBracket{{Slug: "bracket", State: 4}}}}}
		event.Game.Name = tc.game
		got, err := amateurSelectors(event, nil)
		if tc.want && (err != nil || len(got) != 1) || !tc.want && !errors.Is(err, errNoAmateur) {
			t.Errorf("%+v: %v %v", tc, got, err)
		}
	}
}

func TestAmateurDiscoveryFromMain(t *testing.T) {
	repo := openDiscoveryTestRepository(t)
	defer repo.Close()
	const root = "https://parry.gg/weekly-1-12345678/singles"
	const eventPage = `<script>window.__remixContext = {"state":{"loaderData":{"event":{"event":{"name":"Singles","entrantSize":1,"game":{"name":"Super Smash Bros. Melee"},"state":4,"startDate":{"seconds":1788225300},"phasesList":[{"name":"Main","slug":"main","bracketsList":[{"slug":"bracket","state":4}]},{"name":"Amateur","slug":"extra","bracketsList":[{"slug":"bracket","state":4}]},{"name":"Silver","slug":"silver","bracketsList":[{"slug":"bracket","state":4}]}]},"breadcrumbHierarchy":{"pathsList":[{"type":0,"name":"Weekly #1"}],"siblingPathsList":[{"type":1,"slug":"extra-event","name":"Ammy Singles"},{"type":1,"slug":"teams","name":"Amateur Doubles"}]}}}}};</script>`
	run, err := repo.CreateRun("test")
	if err != nil {
		t.Fatal(err)
	}
	_, err = repo.db.Exec("INSERT INTO tournaments (id,braacket_id,url,league_slug,queue_state,first_seen_at,last_seen_at) VALUES (1,'main',?,'comelee','imported',?,?)", root, nowISO(), nowISO())
	if err != nil {
		t.Fatal(err)
	}
	id, status, html := 1, 200, eventPage
	if err = repo.StoreSourcePage(run, &id, nil, root, "parry-event", &status, nil, nil, &html); err != nil {
		t.Fatal(err)
	}
	repo.leagueSlug = amateurLeague
	candidates, err := repo.amateurCandidates(nil)
	if err != nil || len(candidates) != 2 || !strings.HasSuffix(candidates[0], "/extra-event") || candidates[1] != root {
		t.Fatalf("%v %v", candidates, err)
	}

	client := roundTripClient(func(req *http.Request) (*http.Response, error) {
		switch req.URL.String() {
		case root:
			return htmlResponse(200, eventPage), nil
		case root + "/extra/bracket":
			return htmlResponse(200, bracketHTML), nil
		case candidates[0]:
			return htmlResponse(200, strings.Replace(eventPage, "Super Smash Bros. Melee", "Other game", 1)), nil
		default:
			t.Fatalf("unexpected fetch %s", req.URL)
			return nil, nil
		}
	})
	service := NewService(repo, NewBrowserSession(filepath.Join(t.TempDir(), "cookies.json"), HeaderProfile{}, RetryPolicy{}, client), SyncConfig{})
	if n, err := service.SyncParrySeries(); err != nil || n != 1 {
		t.Fatalf("imported %d: %v", n, err)
	}
	_, imported, err := repo.trackedParrySeries(amateurLeague)
	if err != nil || !imported[root] || len(imported) != 1 {
		t.Fatalf("%v %v", imported, err)
	}
	var matches int
	if err = repo.db.QueryRow("SELECT COUNT(*) FROM matches m JOIN tournaments t ON t.id=m.tournament_id WHERE league_slug='comeleeammy'").Scan(&matches); err != nil || matches != 1 {
		t.Fatalf("matches %d %v", matches, err)
	}
	if err = repo.SetParrySeriesEnabled("weekly", false); err != nil {
		t.Fatal(err)
	}
	if n, err := service.SyncParrySeries(); err != nil || n != 0 {
		t.Fatalf("disabled prefix imported %d: %v", n, err)
	}
}

func TestAmateurOverlapAndManualSelections(t *testing.T) {
	r := openDiscoveryTestRepository(t)
	defer r.Close()
	_, err := r.db.Exec("INSERT INTO tournaments (braacket_id,url,league_slug,name,tournament_date,queue_state,first_seen_at,last_seen_at) VALUES ('id','https://braacket.com/tournament/id',?,'Weekly #500 - Super Ammy','2026-08-25','imported',?,?)", amateurLeague, nowISO(), nowISO())
	if err != nil {
		t.Fatal(err)
	}
	event := ParryEvent{TournamentName: "Weekly #500", TournamentDate: "2026-08-24", Name: "Singles", EntrantSize: 1}
	if exists, err := r.hasBraacketAmateurEdition(event); !exists || err != nil {
		t.Fatalf("overlap %v %v", exists, err)
	}
	event.TournamentName = "Weekly #50"
	if exists, err := r.hasBraacketAmateurEdition(event); exists || err != nil {
		t.Fatalf("different edition %v %v", exists, err)
	}
	event.Game.Name = "Super Smash Bros. Melee"
	for _, slug := range []string{"bronze", "silver", "main", "ammy"} {
		event.PhasesList = append(event.PhasesList, ParryPhase{Name: slug, Slug: slug, BracketsList: []ParryBracket{{Slug: "bracket", State: 4}}})
	}
	got, err := amateurSelectors(event, map[string]bool{"bronze/bracket": true, "ammy/bracket": false})
	if err != nil || strings.Join(got, ",") != "bronze/bracket" {
		t.Fatalf("unexpected phases %v %v", got, err)
	}
}

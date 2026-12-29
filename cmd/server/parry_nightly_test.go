package main

import (
	"testing"
	"time"

	"braacketreplacement/internal/savedrankings"
)

func TestParryImportRefreshesMatchingSnapshots(t *testing.T) {
	path := savedRankingFixture(t)
	setupSQLiteFixture(t, path, "UPDATE tournaments SET league_slug='comeleeammy'")
	a := &app{dbPath: path, leagueSlug: "comeleeammy", cache: rankingCache{items: map[string]cachedRankingResult{}}}
	open := func(league string) *savedrankings.Service {
		t.Helper()
		service, err := openSavedRankingService(path, league)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { service.Close() })
		return service
	}
	ammy, main := open(a.league()), open("comelee")
	create := func(service *savedrankings.Service, end, filter string) int {
		t.Helper()
		q := savedrankings.Query{System: "colley", StartDate: "2026-01-01", EndDate: end, MinTournaments: 1, TournamentNameLike: filter}
		e, err := service.Create("Season", q, savedrankings.Snapshot{System: "colley", GeneratedAt: "original"})
		if err != nil {
			t.Fatal(err)
		}
		return e.ID
	}
	published := create(ammy, "2026-01-31", "")
	filtered := create(ammy, "2026-01-24", "weekly")
	frozen := create(ammy, "2026-01-23", "")
	other := create(ammy, "2026-01-31", "Monthly")
	crossLeague := create(main, "2026-01-31", "")
	if _, err := ammy.SetDefault(published); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := ammy.QueueImport("2026-01-24", "Weekly Wednesday #2", false); err != nil {
			t.Fatal(err)
		}
	}
	a.exportCache.expires = time.Now().Add(time.Hour)
	// Even a partially failed run must refresh its committed imports.
	if n, err := a.refreshRankingsLocked(false); err != nil || n != 2 {
		t.Fatalf("refresh: %d, %v", n, err)
	}
	if !a.exportCache.expires.IsZero() {
		t.Fatal("stale bulk archive")
	}
	for _, id := range []int{published, filtered} {
		e, err := ammy.Get(id)
		if err != nil {
			t.Fatal(err)
		}
		ts := e.Snapshot.Variants["trueskill"]
		if e.AutoRefresh || e.IsDefault != (id == published) || e.Snapshot.TotalPlayers != 2 || ts == nil || ts.TotalPlayers != 2 {
			t.Fatal("missing refreshed rankings", id)
		}
	}
	for _, id := range []int{frozen, other, crossLeague} {
		svc := ammy
		if id == crossLeague {
			svc = main
		}
		if e, err := svc.Get(id); err != nil || e.Snapshot.GeneratedAt != "original" {
			t.Fatalf("unrelated snapshot %d changed: %v", id, err)
		}
	}
	if n, err := a.refreshRankingsLocked(true); err != nil || n != 0 {
		t.Fatal(n, err)
	}
}

func TestParryFailedRefreshRetriedIndependently(t *testing.T) {
	path := savedRankingFixture(t)
	a := &app{dbPath: path, cache: rankingCache{items: map[string]cachedRankingResult{}}}
	svc, err := openSavedRankingService(path, a.league())
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Close()
	for _, system := range []string{"broken", "colley"} {
		_, err := svc.Create(system, savedrankings.Query{System: system, StartDate: "2026-01-01", EndDate: "2026-01-31", MinTournaments: 1, TournamentNameLike: "Weekly"}, savedrankings.Snapshot{GeneratedAt: "original"})
		if err != nil {
			t.Fatal(err)
		}
	}
	if err := svc.QueueImport("2026-01-01", "WEEKLY - Melee Doubles", true); err != nil {
		t.Fatal(err)
	}
	if n, err := a.refreshRankingsLocked(false); err == nil || n != 1 {
		t.Fatal(n, err)
	}
	if ids, err := svc.RefreshIDs(false); err != nil || len(ids) != 1 || ids[0] != 1 {
		t.Fatal(ids, err)
	}
	if e, err := svc.Get(1); err != nil || e.Snapshot.GeneratedAt != "original" {
		t.Fatal(err)
	}
	setupSQLiteFixture(t, path, "UPDATE saved_rankings SET system='colley' WHERE id=1")
	if n, err := a.refreshRankingsLocked(false); err != nil || n != 1 {
		t.Fatal(n, err)
	}
}

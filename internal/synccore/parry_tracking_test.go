package synccore

import (
	"net/http"
	"path/filepath"
	"testing"
)

func TestParrySeriesTrackingStoresSeedAndRemovesItFromSync(t *testing.T) {
	repo := openDiscoveryTestRepository(t)
	defer repo.Close()
	const seedURL = "https://parry.gg/new-weekly-42-12345678/melee-singles"
	const seedPage = `<script>window.__remixContext = {"state":{"loaderData":{"event":{"event":{"name":"Melee Singles","state":4,"startDate":{"seconds":1788225300},"phasesList":[{"slug":"main","bracketsList":[{"slug":"bracket","state":4}]}]},"breadcrumbHierarchy":{"pathsList":[{"type":0,"name":"New Weekly #42"}]}}}}};</script>`
	client := roundTripClient(func(req *http.Request) (*http.Response, error) {
		if req.URL.String() != seedURL {
			t.Fatalf("unexpected Parry request %s", req.URL)
		}
		return htmlResponse(http.StatusOK, seedPage), nil
	})
	session := NewBrowserSession(filepath.Join(t.TempDir(), "cookies.json"), HeaderProfile{}, RetryPolicy{}, client)
	service := NewService(repo, session, SyncConfig{})

	prefix, err := service.TrackParryEvent(seedURL)
	if err != nil || prefix != "new-weekly" {
		t.Fatalf("track seed returned %q, %v", prefix, err)
	}
	series, imported, err := repo.trackedParrySeries(repo.leagueSlug)
	group := series[prefix]
	if err != nil || group == nil || !group.editions["new-weekly-42-12345678"] || group.events["melee-singles"] == nil || imported[seedURL] {
		t.Fatalf("tracking should store an organizer seed without importing it: series=%+v imported=%v err=%v", series, imported, err)
	}
	if err := repo.SetParrySeriesEnabled(prefix, false); err != nil {
		t.Fatal(err)
	}
	if n, err := service.SyncParrySeries(); err != nil || n != 0 {
		t.Fatalf("sync with no tracked series returned %d, %v", n, err)
	}
	if err := repo.SetParrySeriesEnabled(prefix, true); err != nil {
		t.Fatal(err)
	}
	prefixes, err := repo.ListParrySeriesPrefixes(repo.leagueSlug)
	if err != nil || len(prefixes) != 1 || prefixes[0] != (ParrySeriesPrefix{Prefix: prefix, Name: "New Weekly"}) {
		t.Fatalf("restoring prefix returned %+v, %v", prefixes, err)
	}
}

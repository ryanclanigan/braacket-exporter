package synccore

import (
	"bytes"
	"encoding/binary"
	"io"
	"net/http"
	"path/filepath"
	"strings"
	"testing"

	"google.golang.org/protobuf/encoding/protowire"
)

const bracketHTML = `<script>window.__remixContext = {"state":{"loaderData":{"bracket":{"bracketProto":{"id":"bracket-id","seedsList":[{"id":"a","eventEntrant":{"name":"Alpha","entrant":{"id":"a"}}},{"id":"b","eventEntrant":{"name":"Beta","entrant":{"id":"b"}}}],"matchesList":[{"id":"m","state":4,"slotsList":[{"slot":1,"seedId":"a","score":3},{"slot":2,"seedId":"b","placement":1,"score":1}]}]}}}}};</script>`

func TestSyncParrySeriesImportsCompletedTrackedEventsOnce(t *testing.T) {
	repo := openDiscoveryTestRepository(t)
	defer repo.Close()
	_, err := repo.db.Exec(`
INSERT INTO tournaments
 (braacket_id, url, league_slug, name, tournament_date, queue_state, first_seen_at, last_seen_at, last_imported_at)
VALUES
 ('parry:legacy', 'https://parry.gg/rocky-weekly-1-12345678/melee-singles/final/main',
  ?, 'Rocky Weekly #1 - Melee Singles - Final - Main', '2026-08-24', 'imported', ?, ?, ?)`,
		repo.leagueSlug, nowISO(), nowISO(), nowISO())
	if err != nil {
		t.Fatal(err)
	}

	const newEvent = "https://parry.gg/rocky-weekly-2-12345678/melee-singles"
	const eventHTML = `<script>window.__remixContext = {"state":{"loaderData":{"event":{"event":{"name":"Melee Singles","state":4,"startDate":{"seconds":1788225300},"phasesList":[{"slug":"main","bracketsList":[{"slug":"bracket","state":4}]}]},"breadcrumbHierarchy":{"pathsList":[{"type":0,"name":"Rocky Weekly #2"}]}}}}};</script>`

	const doublesURL = "https://parry.gg/rocky-weekly-4-12345678/melee-doubles"
	doublesHTML := strings.Replace(eventHTML, `"name":"Melee Singles"`, `"id":"event-4","name":"Teams","entrantSize":2,"game":{"name":"Super Smash Bros. Melee"}`, 1)
	doublesHTML = strings.Replace(doublesHTML, `"slug":"bracket"`, `"slug":"bracket","id":"bracket-id"`, 1)
	doublesBracket := strings.NewReplacer(
		`"entrant":{"id":"a"}`, `"entrant":{"id":"a","usersList":[{"id":"1","gamerTag":"Alpha"},{"id":"2","gamerTag":"Beta"}]}`,
		`"entrant":{"id":"b"}`, `"entrant":{"id":"b","usersList":[{"id":"3","gamerTag":"Gamma"},{"id":"4","gamerTag":"Delta"}]}`,
	).Replace(bracketHTML)
	if _, err := repo.db.Exec(`INSERT INTO players(canonical_name,name,braacket_league_player_id,first_seen_at,last_seen_at) VALUES('alpha','Alpha','parry:1','now','now')`); err != nil {
		t.Fatal(err)
	}
	doublesFetches := 0
	pages, eventFetches := 0, 0
	client := roundTripClient(func(req *http.Request) (*http.Response, error) {
		switch req.URL.String() {
		case parryTournamentSearchURL:
			pages++
			if req.Method != http.MethodPost || req.Header.Get("Content-Type") != parrySearchMediaType {
				t.Fatalf("unexpected Parry search request: %s %s", req.Method, req.Header.Get("Content-Type"))
			}
			request, err := io.ReadAll(req.Body)
			if err != nil || !bytes.Contains(request, []byte("Rocky Weekly")) {
				t.Fatalf("unexpected search body %q: %v", request, err)
			}
			if pages%2 == 1 {
				body := parryProtoBytes(nil, 1, testParrySearchTournament("rocky-weekly-2-12345678", "organizer", "melee-singles", parryCompleted))
				body = parryProtoBytes(body, 1, testParrySearchTournament("rocky-weekly-3-12345678", "organizer", "melee-singles", 3))
				body = parryProtoBytes(body, 1, testParrySearchTournament("rocky-weekly-4-12345678", "organizer", "melee-doubles", parryCompleted))
				body = parryProtoBytes(body, 1, testParrySearchTournament("rocky-weekly-5-12345678", "different-organizer", "melee-singles", parryCompleted))
				page := parryProtoBytes(nil, 1, []byte("test-cursor"))
				page = protowire.AppendVarint(protowire.AppendTag(page, 2, protowire.VarintType), 1)
				return testParrySearchResponse(parryProtoBytes(body, 3, page)), nil
			}
			if !bytes.Contains(request, []byte("test-cursor")) {
				t.Fatal("second search omitted the next page cursor")
			}
			return testParrySearchResponse(parryProtoBytes(nil, 1, testParrySearchTournament("rocky-weekly-1-12345678", "organizer", "melee-singles", parryCompleted))), nil
		case doublesURL:
			doublesFetches++
			return htmlResponse(200, doublesHTML), nil
		case doublesURL + "/main/bracket":
			return htmlResponse(200, doublesBracket), nil
		case newEvent:
			eventFetches++
			return htmlResponse(200, eventHTML), nil
		case newEvent + "/main/bracket":
			return htmlResponse(200, bracketHTML), nil
		default:
			t.Fatalf("unexpected event or bracket request: %s", req.URL)
			return nil, nil
		}
	})
	session := NewBrowserSession(filepath.Join(t.TempDir(), "cookies.json"), HeaderProfile{}, RetryPolicy{}, client)
	service := NewService(repo, session, SyncConfig{})
	missing, err := service.MissingParryEvents("2010-01-01")
	if err != nil || len(missing) != 2 || missing[0] != newEvent || !strings.HasSuffix(missing[1], "/melee-doubles") || eventFetches != 0 {
		t.Fatalf("unexpected discovery results %v, %v, fetches %d", missing, err, eventFetches)
	}
	for _, want := range []int{2, 0} {
		var reported []bool
		got, err := service.SyncParrySeriesReporting(func(date, name string, doubles bool) {
			if date == "" || !strings.HasPrefix(name, "Rocky Weekly #") {
				t.Errorf("missing import metadata: %q %q", date, name)
			}
			reported = append(reported, doubles)
		})
		if len(reported) != want || (want == 2 && reported[0] == reported[1]) {
			t.Fatalf("reported events %v", reported)
		}
		if err != nil || got != want {
			t.Fatalf("SyncParrySeries = %d, %v, want %d, nil", got, err, want)
		}
	}
	missing, err = service.MissingParryEvents("2010-01-01")
	if err != nil || len(missing) != 0 {
		t.Fatalf("still missing %v: %v", missing, err)
	}
	var members, sets, linked int
	err = repo.db.QueryRow(`select count(*), (select count(*) from doubles_sets where winner='a' and winner_score=3 and loser_score=1 and dq=0), count(canonical_player_id) from doubles_resolved_members where event_id='parry:event-4'`).Scan(&members, &sets, &linked)
	if err != nil || members != 4 || sets != 1 || linked != 1 || doublesFetches != 1 {
		t.Fatalf("doubles members=%d sets=%d linked=%d fetches=%d err=%v", members, sets, linked, doublesFetches, err)
	}
	if eventFetches != 1 {
		t.Fatalf("fetched event %d times, want 1", eventFetches)
	}
	record, err := repo.GetTournamentByBraacketID("parry:parry.gg:rocky-weekly-2-12345678:melee-singles")
	if err != nil || record.QueueState != "imported" {
		t.Fatalf("unexpected imported record: %+v, %v", record, err)
	}
	if _, count, err := repo.GetDependentCounts(record.ID); err != nil || count != 1 {
		t.Fatalf("record has %d matches, %v, want one match", count, err)
	}
}

func TestDoublesBadSecondBracketRollsBack(t *testing.T) {
	r := openDiscoveryTestRepository(t)
	defer r.Close()
	if err := r.loadDoublesImports(map[string]bool{}, true); err != nil {
		t.Fatal(err)
	}
	b, err := ParseParryBracketPage(bracketHTML)
	if err != nil {
		t.Fatal(err)
	}
	for _, seed := range b.SeedsList {
		seed.EventEntrant.Entrant.UsersList = []ParryUser{{ID: seed.ID + "1"}, {ID: seed.ID + "2"}}
	}
	bad := ParryBracket{MatchesList: b.MatchesList}
	if _, err := r.saveDoubles("event", "test", "2026-01-01", "url", []ParryBracket{b, bad}); err == nil {
		t.Fatal("missing teams accepted")
	}
	var count int
	if err := r.db.QueryRow("select count(*) from doubles_events").Scan(&count); err != nil || count != 0 {
		t.Fatalf("partial import: %d %v", count, err)
	}
}

func testParrySearchTournament(slug, owner, event string, state uint64) []byte {
	start := protowire.AppendVarint(protowire.AppendTag(nil, 1, protowire.VarintType), 1788225300)
	entry := parryProtoBytes(nil, 9, start)
	eventProto := protowire.AppendVarint(protowire.AppendTag(nil, 12, protowire.VarintType), state)
	if event == "melee-doubles" {
		eventProto = parryProtoBytes(eventProto, 1, []byte("event-4"))
		eventProto = protowire.AppendVarint(protowire.AppendTag(eventProto, 9, protowire.VarintType), 2)
	}
	entry = parryProtoBytes(entry, 13, parryProtoBytes(eventProto, 13, []byte(event)))
	entry = parryProtoBytes(entry, 15, []byte(owner))
	slugProto := parryProtoBytes(nil, 1, []byte(slug))
	slugProto = protowire.AppendVarint(protowire.AppendTag(slugProto, 2, protowire.VarintType), 1)
	return parryProtoBytes(entry, 16, slugProto)
}

func testParrySearchResponse(payload []byte) *http.Response {
	data := binary.BigEndian.AppendUint32([]byte{0}, uint32(len(payload)))
	data = append(data, payload...)
	status := "grpc-status: 0\r\n"
	data = append(data, binary.BigEndian.AppendUint32([]byte{0x80}, uint32(len(status)))...)
	data = append(data, status...)
	return &http.Response{
		StatusCode: http.StatusOK,
		Header:     http.Header{"Content-Type": {parrySearchMediaType}},
		Body:       io.NopCloser(strings.NewReader(string(data))),
	}
}

func TestParrySeriesSelectorsFollowSelectedPhases(t *testing.T) {
	event := ParryEvent{PhasesList: []ParryPhase{
		{Slug: "main", BracketsList: []ParryBracket{{Slug: "pool-1", State: 4}, {Slug: "pool-2", State: 4}}},
		{Slug: "amateur", BracketsList: []ParryBracket{{Slug: "bracket", State: 3}}},
	}}
	preferences := map[string]bool{"main/pool-1": true, "amateur/bracket": false}
	got, err := parrySeriesSelectors(event, preferences)
	if err != nil || strings.Join(got, ",") != "main/pool-1,main/pool-2" {
		t.Fatalf("selectors = %v, %v", got, err)
	}
	event.PhasesList[0].BracketsList[1].State = 3
	if _, err := parrySeriesSelectors(event, preferences); err == nil {
		t.Fatal("expected an incomplete selected bracket to prevent import")
	}
}

func TestParrySinglesRename(t *testing.T) {
	for _, pair := range [][2]string{{"singles", "melee-singles"}, {"melee-singles", "singles"}} {
		old, next := pair[0], pair[1]
		series := parrySeries{events: map[string]map[string]bool{old: {"main/bracket": true}}}
		tournament := parrySearchTournament{events: []parrySearchEvent{{slug: next}}}
		if prefs, ok := series.eventPreferences("comelee", tournament, next); !ok || !prefs["main/bracket"] {
			t.Fatal("lost selected bracket on rename")
		}
		for _, slug := range []string{"p-singles", "amateur-singles", "doubles"} {
			if _, ok := series.eventPreferences("comelee", tournament, slug); ok {
				t.Fatal(slug)
			}
		}
		if _, ok := series.eventPreferences(amateurLeague, tournament, next); ok {
			t.Fatal("unexpected amateur fallback")
		}
		tournament.events = append(tournament.events, parrySearchEvent{slug: old})
		if _, ok := series.eventPreferences("comelee", tournament, next); ok {
			t.Fatal("two distinct events treated as rename")
		}
	}
}

func TestParrySeriesSkipsLinkedBraacketSources(t *testing.T) {
	repo := openDiscoveryTestRepository(t)
	defer repo.Close()
	_, err := repo.db.Exec(`CREATE TABLE IF NOT EXISTS braacket_event_sources(tournament_id INTEGER PRIMARY KEY,source_url TEXT);
 INSERT INTO tournaments (id,braacket_id,url,league_slug,queue_state,first_seen_at,last_seen_at,last_imported_at)
 VALUES(81,'archived','https://braacket.com/tournament/archived','comelee','imported','a','a','a');
 INSERT INTO braacket_event_sources VALUES(81,'https://parry.gg/weekly-5-12345678/singles/main/bracket');`)
	if err != nil {
		t.Fatal(err)
	}
	const root = "https://parry.gg/weekly-5-12345678/singles"
	series, seen, err := repo.trackedParrySeries("comelee")
	if err != nil || !seen[root] || len(series) != 0 {
		t.Fatalf("history %v %v %v", series, seen, err)
	}
	_, seen, err = repo.trackedParrySeries(amateurLeague)
	if err != nil || seen[root] {
		t.Fatalf("leaked history %v %v", seen, err)
	}
}

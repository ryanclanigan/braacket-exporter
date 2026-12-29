package synccore

import (
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"
)

var (
	errNotMeleeSingles = errors.New("not a Melee singles event")
	parrySlugSuffix    = regexp.MustCompile(`-[0-9a-f]{8}$`)
	parryEdition       = regexp.MustCompile(`\s+(?:#\s*)?(?:[0-9]+|[IVXLCDM]+)\b.*$`)
	parrySlugEdition   = regexp.MustCompile(`-(?:[0-9]+|i|ii|iii|iv|v|vi|vii|viii|ix|x|xi|xii|xiii|xiv|xv|xvi|xvii|xviii|xix|xx)(?:-|$).*$`)
	parrySafeSlug      = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]*$`)
)

type parrySeries struct {
	query     string
	firstDate string
	events    map[string]map[string]bool
	editions  map[string]bool
}

func parrySeriesKey(slug string) string {
	return parrySlugEdition.ReplaceAllString(parrySlugSuffix.ReplaceAllString(slug, ""), "")
}

// SyncParrySeriesReporting scopes the callback to this run, including successful
// imports in a batch where another event fails.
func (s Service) SyncParrySeriesReporting(report func(date, name string, doubles bool)) (int, error) {
	s.onSeriesImport = report
	return s.SyncParrySeries()
}

// SyncParrySeries imports completed editions of the league’s tracked Parry events. A failed search or import is retried
// on the next run while other series can still be processed.
func (s *Service) SyncParrySeries() (int, error) {
	runID, err := s.repo.CreateRun("parry-series")
	if err != nil {
		return 0, err
	}
	series, imported, err := s.repo.trackedParrySeries(s.repo.leagueSlug)
	if err != nil {
		return 0, errors.Join(err, s.repo.FinishRun(runID, "failed", err.Error()))
	}

	if s.repo.leagueSlug == "comelee" {
		if err := s.repo.loadDoublesImports(imported, true); err != nil {
			return 0, errors.Join(err, s.repo.FinishRun(runID, "failed", err.Error()))
		}
	}
	var keys []string
	for key := range series {
		keys = append(keys, key)
	}
	slices.Sort(keys)

	count := 0
	var problems []error
	for _, key := range keys {
		group := series[key]
		started, err := s.syncParrySeries(runID, key, group, imported)
		count += started
		if err != nil {
			problems = append(problems, fmt.Errorf("%s: %w", group.query, err))
		}
	}
	if s.repo.leagueSlug == amateurLeague {
		urls, err := s.repo.amateurCandidates(imported)
		if err != nil {
			problems = append(problems, err)
		}
		for _, url := range urls {
			slug, event, _, _ := ParseParryEventURL(url)
			prefs := map[string]bool{}
			if group := series[parrySeriesKey(slug)]; group != nil && group.events[event] != nil {
				prefs = group.events[event]
			}
			added, err := s.importSeriesEvent(runID, url, prefs, imported)
			count += added
			if err != nil {
				problems = append(problems, err)
			}
		}
	}
	if s.repo.leagueSlug == "comelee" {
		if err := s.repo.linkDoublesAccounts(); err != nil {
			problems = append(problems, err)
		}
	}
	summary := fmt.Sprintf("Checked %d Parry series and imported %d event(s)", len(series), count)
	status := "succeeded"
	if err := errors.Join(problems...); err != nil {
		summary += ". " + err.Error()
		status = "failed"
	}
	return count, errors.Join(errors.Join(problems...), s.repo.FinishRun(runID, status, summary))
}

// A series may rename its main singles bracket when adding a second game.
// Do not infer a rename if the original event is still on the schedule.
func (series *parrySeries) eventPreferences(league string, tournament parrySearchTournament, slug string) (map[string]bool, bool) {
	prefs, tracked := series.events[slug]
	if tracked || league != "comelee" {
		return prefs, tracked
	}
	var alt string
	switch slug {
	case "singles":
		alt = "melee-singles"
	case "melee-singles":
		alt = "singles"
	default:
		return nil, false
	}
	for _, e := range tournament.events {
		if e.slug == alt {
			return nil, false
		}
	}
	prefs, tracked = series.events[alt]
	return prefs, tracked
}

func (s *Service) syncParrySeries(runID int, key string, series *parrySeries, imported map[string]bool) (int, error) {
	tournaments, err := s.findParrySeries(key, series)
	if err != nil {
		return 0, err
	}
	count := 0
	var problems []error
	for _, tournament := range tournaments {
		for _, event := range tournament.events {
			preferences, tracked := series.eventPreferences(s.repo.leagueSlug, tournament, event.slug)
			if !tracked && s.repo.leagueSlug == amateurLeague && amateurName(event.slug) && singlesLabel(event.slug) {
				tracked = true
				preferences = map[string]bool{}
			}
			doubles := s.repo.leagueSlug == "comelee" && event.entrantSize == 2
			if (!tracked && !doubles) || event.state != parryCompleted || !parrySafeSlug.MatchString(event.slug) {
				continue
			}
			eventURL := "https://parry.gg/" + tournament.slug + "/" + event.slug
			alreadyImported := imported[eventURL] || (doubles && imported["parry:"+event.id])
			for _, alias := range tournament.aliases {
				alreadyImported = alreadyImported || imported["https://parry.gg/"+alias+"/"+event.slug]
			}
			if alreadyImported {
				continue
			}
			var added int
			var err error
			if doubles {
				added, err = s.importDoublesEvent(runID, eventURL, event.id, imported)
			} else {
				added, err = s.importSeriesEvent(runID, eventURL, preferences, imported)
			}
			count += added
			if err != nil {
				problems = append(problems, err)
			}
		}
	}
	return count, errors.Join(problems...)
}

func (s *Service) importSeriesEvent(runID int, url string, prefs map[string]bool, imported map[string]bool) (int, error) {
	if err := s.repo.IncrementRunCounter(runID, "discovered_count", 1); err != nil {
		return 0, err
	}
	// Also deduplicate the archive pass against failed or skipped searches
	// within this run. The next run starts fresh and can retry failures.
	imported[url] = true
	if err := s.syncParryEventSelected(url, false, nil, prefs); err != nil {
		if errors.Is(err, errNotMeleeSingles) || errors.Is(err, errNoAmateur) || errors.Is(err, errAlreadyOnBraacket) {
			return 0, s.repo.IncrementRunCounter(runID, "skipped_count", 1)
		}
		return 0, errors.Join(fmt.Errorf("%s: %w", url, err), s.repo.IncrementRunCounter(runID, "failed_count", 1))
	}
	return 1, s.repo.IncrementRunCounter(runID, "imported_count", 1)
}

func (s *Service) findParrySeries(key string, series *parrySeries) ([]parrySearchTournament, error) {
	var cursor []byte
	var candidates []parrySearchTournament
	seenCursors := map[string]bool{}
	owners := map[string]bool{}
	for {
		s.session.waitForRequestSpacing()
		tournaments, next, err := searchParryTournaments(s.session.client, series.query, cursor)
		if err != nil {
			return nil, err
		}
		for _, tournament := range tournaments {
			knownEdition := series.editions[tournament.slug]
			for _, alias := range tournament.aliases {
				knownEdition = knownEdition || series.editions[alias]
			}
			if knownEdition && tournament.owner != "" {
				owners[tournament.owner] = true
			}
			if parrySafeSlug.MatchString(tournament.slug) && parrySeriesKey(tournament.slug) == key && parryDate(tournament.start) >= series.firstDate {
				candidates = append(candidates, tournament)
			}
		}
		if len(next) == 0 {
			break
		}
		if seenCursors[string(next)] {
			return nil, fmt.Errorf("Parry search repeated a page cursor")
		}
		seenCursors[string(next)] = true
		cursor = next
	}
	if len(owners) == 0 {
		return nil, fmt.Errorf("Parry search did not return an organizer for any imported edition")
	}
	return slices.DeleteFunc(candidates, func(tournament parrySearchTournament) bool {
		return !owners[tournament.owner]
	}), nil
}

// ParrySeriesStartedSince lets the nightly schedule survive a server restart.
func (r *Repository) ParrySeriesStartedSince(since time.Time) (bool, error) {
	var started bool
	err := r.db.QueryRow(`SELECT EXISTS (
  SELECT 1 FROM sync_runs WHERE league_slug=? AND mode = 'parry-series' AND julianday(started_at) >= julianday(?)
)`, r.leagueSlug, since.UTC().Format(time.RFC3339)).Scan(&started)
	return started, err
}

type ParrySeriesPrefix struct {
	Prefix string `json:"prefix"`
	Name   string `json:"name"`
}

func (r *Repository) ListParrySeriesPrefixes(leagueSlug string) ([]ParrySeriesPrefix, error) {
	series, _, err := r.trackedParrySeries(leagueSlug)
	if err != nil {
		return nil, err
	}
	prefixes := make([]ParrySeriesPrefix, 0, len(series))
	for prefix, group := range series {
		prefixes = append(prefixes, ParrySeriesPrefix{Prefix: prefix, Name: group.query})
	}
	slices.SortFunc(prefixes, func(a, b ParrySeriesPrefix) int {
		return strings.Compare(a.Prefix, b.Prefix)
	})
	return prefixes, nil
}

func (r *Repository) parrySeriesHistory(leagueSlug string) (map[string]*parrySeries, map[string]bool, error) {
	rows, err := r.db.Query(`
SELECT t.url, COALESCE(t.name, ''), COALESCE(t.tournament_date, ''),
       COALESCE(p.selector, ''), COALESCE(p.import_enabled, 0)
FROM tournaments t
LEFT JOIN parry_event_bracket_preferences p ON p.event_id = t.braacket_id
WHERE t.league_slug = COALESCE(NULLIF(?, ''), (SELECT MAX(league_slug) FROM tournaments))
  AND t.braacket_id LIKE 'parry:%' AND t.last_imported_at IS NOT NULL
ORDER BY t.tournament_date DESC, t.id DESC`, strings.TrimSpace(leagueSlug))
	if err != nil {
		return nil, nil, err
	}
	defer rows.Close()

	series := map[string]*parrySeries{}
	imported := map[string]bool{}
	latestEvents := map[string]string{}
	for rows.Next() {
		var rawURL, name, date, selector string
		var enabled bool
		if err := rows.Scan(&rawURL, &name, &date, &selector, &enabled); err != nil {
			return nil, nil, err
		}
		tournament, event, _, err := ParseParryEventURL(rawURL)
		if err != nil {
			continue
		}
		root := "https://parry.gg/" + tournament + "/" + event
		imported[root] = true
		if date == "" {
			continue
		}
		key := parrySeriesKey(tournament)
		group := series[key]
		if group == nil {
			title, _, _ := strings.Cut(name, " - ")
			query := strings.TrimSpace(strings.TrimRight(parryEdition.ReplaceAllString(title, ""), "?"))
			if query == "" {
				continue
			}
			group = &parrySeries{query: query, events: map[string]map[string]bool{}, editions: map[string]bool{}}
			series[key] = group
		}
		group.firstDate = date
		group.editions[tournament] = true
		eventKey := key + "/" + event
		if _, ok := latestEvents[eventKey]; !ok {
			latestEvents[eventKey] = root
			group.events[event] = map[string]bool{}
		}
		if latestEvents[eventKey] == root && selector != "" {
			group.events[event][selector] = enabled
		}
	}
	return series, imported, rows.Err()
}

func parrySeriesSelectors(event ParryEvent, preferences map[string]bool) ([]string, error) {
	enabledPhases := map[string]bool{}
	for selector, enabled := range preferences {
		if enabled {
			phase, _, _ := strings.Cut(selector, "/")
			enabledPhases[phase] = true
		}
	}
	var selectors []string
	for _, phase := range event.PhasesList {
		for _, bracket := range phase.BracketsList {
			selector := parryBracketSelector(phase, bracket)
			enabled, configured := preferences[selector]
			if (configured && enabled) || (!configured && (len(preferences) == 0 || enabledPhases[phase.Slug])) {
				if bracket.State != parryCompleted {
					return nil, fmt.Errorf("Parry bracket %q is still incomplete", selector)
				}
				selectors = append(selectors, selector)
			}
		}
	}
	if len(selectors) == 0 {
		return nil, fmt.Errorf("no Parry brackets match the previous edition's selection")
	}
	return selectors, nil
}

// MissingParryEvents finds completed events at known organizers, including
// editions before the first import and events whose slug changed over time.
func (s *Service) MissingParryEvents(start string) ([]string, error) {
	if _, err := time.Parse(time.DateOnly, start); err != nil {
		return nil, err
	}
	series, imported, err := s.repo.trackedParrySeries(s.repo.leagueSlug)
	if err != nil {
		return nil, err
	}
	if s.repo.leagueSlug == "comelee" {
		if err := s.repo.loadDoublesImports(imported, false); err != nil {
			return nil, err
		}
	}
	var urls []string
	var problems []error
	for key, group := range series {
		group.firstDate = start
		tournaments, err := s.findParrySeries(key, group)
		if err != nil {
			problems = append(problems, fmt.Errorf("%s: %w", key, err))
			continue
		}
		for _, t := range tournaments {
			for _, e := range t.events {
				if e.state != parryCompleted || !parrySafeSlug.MatchString(e.slug) {
					continue
				}
				url := "https://parry.gg/" + t.slug + "/" + e.slug
				known := imported[url] || imported["parry:"+e.id]
				for _, alias := range t.aliases {
					known = known || imported["https://parry.gg/"+alias+"/"+e.slug]
				}
				if !known {
					urls = append(urls, url)
				}
			}
		}
	}
	slices.Sort(urls)
	return slices.Compact(urls), errors.Join(problems...)
}

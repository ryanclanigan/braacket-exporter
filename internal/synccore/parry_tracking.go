package synccore

import (
	"errors"
	"fmt"
	"net/url"
	"strings"
)

var ErrUnknownParryPrefix = errors.New("unknown Parry prefix. Add it using a Parry event URL")

func (r *Repository) trackedParrySeries(leagueSlug string) (map[string]*parrySeries, map[string]bool, error) {
	series, imported, err := r.parrySeriesHistory(leagueSlug)
	if err != nil {
		return nil, nil, err
	}
	rows, err := r.db.Query(`
SELECT prefix, enabled, seed_tournament, seed_event, search_name, seed_date
FROM parry_series_tracking
WHERE league_slug = COALESCE(NULLIF(?, ''), (SELECT MAX(league_slug) FROM tournaments))`, strings.TrimSpace(leagueSlug))
	if err != nil {
		return nil, nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var prefix, tournament, event, name, date string
		var enabled bool
		if err := rows.Scan(&prefix, &enabled, &tournament, &event, &name, &date); err != nil {
			return nil, nil, err
		}
		if !enabled {
			delete(series, prefix)
			continue
		}
		if tournament == "" {
			continue
		}
		group := series[prefix]
		if group == nil {
			group = &parrySeries{query: name, firstDate: date, events: map[string]map[string]bool{}, editions: map[string]bool{}}
			series[prefix] = group
		}
		group.firstDate = min(group.firstDate, date)
		group.editions[tournament] = true
		if _, exists := group.events[event]; !exists {
			group.events[event] = map[string]bool{}
		}
	}
	if err := rows.Err(); err != nil {
		return nil, nil, err
	}
	if err := r.loadParrySources(leagueSlug, imported); err != nil {
		return nil, nil, err
	}
	return series, imported, nil
}

// Backfilling an early edition can put previously imported Braacket events
// inside the nightly search window. Source links identify them without making
// those historical events new series seeds.
func (r *Repository) loadParrySources(league string, imported map[string]bool) error {
	var exists bool
	if err := r.db.QueryRow("SELECT EXISTS(SELECT 1 FROM sqlite_master WHERE name='braacket_event_sources')").Scan(&exists); err != nil || !exists {
		return err
	}
	rows, err := r.db.Query(`SELECT s.source_url FROM braacket_event_sources s
 JOIN tournaments t ON s.tournament_id=t.id
 WHERE t.league_slug=? AND t.last_imported_at IS NOT NULL`, league)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var raw string
		if err := rows.Scan(&raw); err != nil {
			return err
		}
		if tournament, event, _, err := ParseParryEventURL(raw); err == nil {
			imported["https://parry.gg/"+tournament+"/"+event] = true
		}
	}
	return rows.Err()
}

func (r *Repository) SetParrySeriesEnabled(prefix string, enabled bool) error {
	if len(prefix) > 160 || !parrySafeSlug.MatchString(prefix) {
		return fmt.Errorf("invalid Parry prefix")
	}
	history, _, err := r.parrySeriesHistory(r.leagueSlug)
	if err != nil {
		return err
	}
	if history[prefix] == nil {
		var known bool
		err := r.db.QueryRow(`SELECT EXISTS (
SELECT 1 FROM parry_series_tracking WHERE league_slug = ? AND prefix = ? AND seed_tournament != ''
)`, r.leagueSlug, prefix).Scan(&known)
		if err != nil {
			return err
		}
		if !known {
			return ErrUnknownParryPrefix
		}
	}
	_, err = r.db.Exec(`
INSERT INTO parry_series_tracking (league_slug, prefix, enabled) VALUES (?, ?, ?)
ON CONFLICT(league_slug, prefix) DO UPDATE SET enabled = excluded.enabled`, r.leagueSlug, prefix, enabled)
	return err
}

func (s *Service) TrackParryEvent(eventURL string) (string, error) {
	parsed, err := url.Parse(eventURL)
	if err != nil || parsed.Scheme != "https" || !strings.EqualFold(parsed.Host, "parry.gg") || parsed.User != nil {
		return "", fmt.Errorf("enter an HTTPS Parry event URL")
	}
	tournament, event, _, err := ParseParryEventURL(eventURL)
	if err != nil || !parrySafeSlug.MatchString(tournament) || !parrySafeSlug.MatchString(event) {
		return "", fmt.Errorf("enter a Parry URL with both a tournament and an event")
	}
	root := "https://parry.gg/" + tournament + "/" + event
	page := s.session.FetchHTML(root, "")
	if !page.OK || page.HTML == nil {
		return "", fetchOutcomeError(page, root)
	}
	details, err := ParseParryEventPage(*page.HTML)
	if err != nil {
		return "", err
	}
	prefix := parrySeriesKey(tournament)
	name := strings.TrimSpace(parryEdition.ReplaceAllString(details.TournamentName, ""))
	if len(prefix) > 160 || !parrySafeSlug.MatchString(prefix) || name == "" || details.TournamentDate == "" {
		return "", fmt.Errorf("the Parry event must have a tournament name and date")
	}
	_, err = s.repo.db.Exec(`
INSERT INTO parry_series_tracking
 (league_slug, prefix, enabled, seed_tournament, seed_event, search_name, seed_date)
VALUES (?, ?, 1, ?, ?, ?, ?)
ON CONFLICT(league_slug, prefix) DO UPDATE SET
 enabled = 1, seed_tournament = excluded.seed_tournament, seed_event = excluded.seed_event,
 search_name = excluded.search_name, seed_date = excluded.seed_date`,
		s.repo.leagueSlug, prefix, tournament, event, name, details.TournamentDate)
	return prefix, err
}

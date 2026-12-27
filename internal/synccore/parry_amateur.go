package synccore

import (
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
)

const amateurLeague = "comeleeammy"

var errAlreadyOnBraacket = errors.New("amateur edition already imported from Braacket")
var errNoAmateur = errors.New("no eligible amateur singles brackets")
var otherFormat = regexp.MustCompile(`(?i)\b(doubles?|dubs|teams?|crews?|tandems?|triples?|squads?|pairs?|[2-9]\s*v(?:s)?\s*[2-9]|ffa|free for all|randoms?|relay|volleyball|squad strike|ironman|tandem|2s|3s)\b`)

func amateurName(name string) bool {
	name = strings.ToLower(name)
	return strings.Contains(name, "ammy") || strings.Contains(name, "amateur")
}

func singlesLabel(name string) bool {
	return !otherFormat.MatchString(strings.ReplaceAll(name, "_", " "))
}

// Only explicitly enabled selectors may carry a neutral phase such as Bronze
// into a later edition. Never default a generic Singles event to all phases.
func amateurSelectors(event ParryEvent, prefs map[string]bool) ([]string, error) {
	if event.EntrantSize != 1 || !strings.EqualFold(event.Game.Name, "Super Smash Bros. Melee") || !singlesLabel(event.Name+" "+event.Slug) {
		return nil, errNoAmateur
	}
	var selected []string
	for _, phase := range event.PhasesList {
		if !singlesLabel(phase.Name + " " + phase.Slug) {
			continue
		}
		for _, bracket := range phase.BracketsList {
			key := parryBracketSelector(phase, bracket)
			enabled, configured := prefs[key]
			if configured && !enabled || !singlesLabel(bracket.Name+" "+bracket.Slug) {
				continue
			}
			if !enabled && !amateurName(event.Name) && !amateurName(phase.Name) {
				continue
			}
			if bracket.State != parryCompleted {
				return nil, fmt.Errorf("Parry bracket %q is still incomplete", key)
			}
			selected = append(selected, key)
		}
	}
	if len(selected) == 0 {
		return nil, errNoAmateur
	}
	return selected, nil
}

// Main event pages include sibling event names even when their URLs are
// opaque. Use them for discovery, then revalidate the live page before import.
func (r *Repository) amateurCandidates(imported map[string]bool) ([]string, error) {
	disabled := map[string]bool{}
	skipped, err := r.db.Query("SELECT prefix FROM parry_series_tracking WHERE league_slug=? AND enabled=0", amateurLeague)
	if err != nil {
		return nil, err
	}
	for skipped.Next() {
		var prefix string
		if err := skipped.Scan(&prefix); err != nil {
			skipped.Close()
			return nil, err
		}
		disabled[prefix] = true
	}
	skipped.Close()
	if err := skipped.Err(); err != nil {
		return nil, err
	}
	rows, err := r.db.Query(`SELECT s.url,s.html FROM source_pages s
 JOIN tournaments t ON t.id=s.tournament_id
 WHERE t.league_slug='comelee' AND t.queue_state='imported' AND s.page_type='parry-event'
 AND s.html IS NOT NULL AND s.id IN (SELECT MAX(id) FROM source_pages
 WHERE page_type='parry-event' AND http_status=200 GROUP BY tournament_id)`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	found := map[string]bool{}
	for rows.Next() {
		var url, html string
		if err := rows.Scan(&url, &html); err != nil {
			return nil, err
		}
		slug, _, root, err := ParseParryEventURL(url)
		if err != nil || disabled[parrySeriesKey(slug)] || !parrySafeSlug.MatchString(slug) {
			continue
		}
		event, err := ParseParryEventPage(html)
		if err != nil {
			continue
		}
		for _, phase := range event.PhasesList {
			if amateurName(phase.Name) || amateurName(event.Name) {
				found[root] = true
			}
		}
		for _, path := range event.Siblings {
			if path.Type == 1 && amateurName(path.Name) && singlesLabel(path.Name) && parrySafeSlug.MatchString(path.Slug) {
				found["https://parry.gg/"+slug+"/"+path.Slug] = true
			}
		}
	}
	var urls []string
	for url := range found {
		if !imported[url] {
			urls = append(urls, url)
		}
	}
	slices.Sort(urls)
	return urls, rows.Err()
}

// Braacket dates can be a day later than Parry and long names are truncated.
// Compare the tournament portion before the event label, not just the URL.
func (r *Repository) hasBraacketAmateurEdition(event ParryEvent) (bool, error) {
	rows, err := r.db.Query(`SELECT name FROM tournaments
 WHERE league_slug=? AND queue_state='imported' AND url LIKE 'https://braacket.com/%'
 AND ABS(julianday(tournament_date)-julianday(?))<=1 AND name IS NOT NULL`, amateurLeague, event.TournamentDate)
	if err != nil {
		return false, err
	}
	defer rows.Close()
	title := strings.ToLower(strings.Join(strings.Fields(event.TournamentName), " "))
	if title == "" {
		return false, nil
	}
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			return false, err
		}
		name = strings.ToLower(strings.Join(strings.Fields(name), " "))
		if name == title || strings.HasPrefix(name, title+" - ") || (strings.HasSuffix(name, "...") && strings.HasPrefix(title, strings.TrimSuffix(name, "..."))) {
			return true, nil
		}
	}
	return false, rows.Err()
}

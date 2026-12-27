package main

import (
	"strconv"
	"strings"
	"time"
)

type v1Event struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	Date string `json:"date"`
	URL  string `json:"url"`
}

type v1Set struct {
	ID          string     `json:"id"`
	Winner      []v1Player `json:"winner"`
	Loser       []v1Player `json:"loser"`
	WinnerScore *int       `json:"winnerScore"`
	LoserScore  *int       `json:"loserScore"`
}

func (r *v1Request) hasTable(name string) (bool, error) {
	var found bool
	err := r.db.QueryRowContext(r.Context(), "SELECT EXISTS (SELECT 1 FROM sqlite_master WHERE name=?)", name).Scan(&found)
	return found, err
}

func v1Events(r *v1Request) (any, error) {
	start, end := r.query.Get("startDate"), r.query.Get("endDate")
	if start == "" {
		start = "0001-01-01"
	}
	if end == "" {
		end = "9999-12-31"
	}
	for _, s := range []string{start, end} {
		if _, err := time.Parse(time.DateOnly, s); err != nil || start > end {
			return nil, v1Bad("Use YYYY-MM-DD dates with startDate on or before endDate.")
		}
	}
	format := r.query.Get("format")
	if format == "" {
		format = "singles"
	}
	events, err := r.events(format, start, end)
	if err != nil {
		return nil, err
	}
	page := v1Page(r, events)
	page["format"] = format
	return page, nil
}

func (r *v1Request) events(format, start, end string) ([]v1Event, error) {
	var query string
	args := []any{start, end}
	switch format {
	case "singles":
		source, err := r.hasTable("braacket_event_sources")
		if err != nil {
			return nil, err
		}
		query = `SELECT 'singles:'||t.id,coalesce(t.name,''),t.tournament_date,coalesce(t.url,'') FROM tournaments t`
		if source {
			query = `SELECT 'singles:'||t.id,coalesce(t.name,''),t.tournament_date,coalesce(nullif(s.source_url,''),t.url,'')
   FROM tournaments t LEFT JOIN braacket_event_sources s ON s.tournament_id=t.id`
		}
		query += ` WHERE t.tournament_date BETWEEN ? AND ? AND t.league_slug=? AND t.queue_state='imported' ORDER BY t.tournament_date DESC,t.id DESC`
		args = append(args, r.league)
	case "doubles":
		ok, err := r.hasTable("doubles_events")
		if err != nil {
			return nil, err
		}
		if !ok || r.league != "comelee" {
			return nil, v1Missing("Doubles unavailable for this league.")
		}
		query = `SELECT 'doubles:'||id,name,date,url FROM doubles_events WHERE date BETWEEN ? AND ? ORDER BY date DESC,id DESC`
	default:
		return nil, v1Bad("format must be singles or doubles.")
	}
	rows, err := r.db.QueryContext(r.Context(), query+" LIMIT ? OFFSET ?", append(args, r.limit+1, r.offset)...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	events := []v1Event{}
	for rows.Next() {
		var e v1Event
		if err = rows.Scan(&e.ID, &e.Name, &e.Date, &e.URL); err != nil {
			return nil, err
		}
		events = append(events, e)
	}
	return events, rows.Err()
}

// Only return public tags and canonical IDs, never account links or raw imports.
func v1Players(r *v1Request) (any, error) {
	players, err := r.players()
	if err != nil {
		return nil, err
	}
	return v1Page(r, players), nil
}

func (r *v1Request) players() ([]v1Player, error) {
	query := `SELECT p.id,p.name FROM players p WHERE instr(lower(p.name),lower(?))>0 AND
 (EXISTS (SELECT 1 FROM tournament_players tp JOIN tournaments t ON t.id=tp.tournament_id
 WHERE tp.canonical_player_id=p.id AND t.league_slug=? AND t.queue_state='imported')`
	if r.league == "comelee" {
		available, err := r.hasTable("doubles_resolved_members")
		if err != nil {
			return nil, err
		}
		if available {
			query += ` OR p.id IN (SELECT m.canonical_player_id FROM doubles_resolved_members m
   LEFT JOIN doubles_review r ON r.account=m.player_id
   WHERE coalesce(r.decision,m.method,'') NOT IN ('ignored','unassigned'))`
		}
	}
	rows, err := r.db.QueryContext(r.Context(), query+") ORDER BY p.id LIMIT ? OFFSET ?", strings.TrimSpace(r.query.Get("search")), r.league, r.limit+1, r.offset)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	players := []v1Player{}
	for rows.Next() {
		var p v1Player
		if err = rows.Scan(&p.ID, &p.Name); err != nil {
			return nil, err
		}
		players = append(players, p)
	}
	return players, rows.Err()
}

func v1Sets(r *v1Request) (any, error) {
	eventID := r.query.Get("eventId")
	kind, id, ok := strings.Cut(eventID, ":")
	if !ok || id == "" || (kind != "singles" && kind != "doubles") {
		return nil, v1Bad("Use the eventId returned by /api/v1/events.")
	}
	if kind == "doubles" {
		available, err := r.hasTable("doubles_resolved_members")
		if err != nil {
			return nil, err
		}
		if !available || r.league != "comelee" {
			return nil, v1Missing("Event not found.")
		}
	}
	tx := r.db
	var err error
	var exists bool
	var sets []v1Set
	if kind == "singles" {
		n, parseErr := strconv.Atoi(id)
		if parseErr != nil || n < 1 || strconv.Itoa(n) != id {
			return nil, v1Bad("Invalid singles eventId.")
		}
		err = tx.QueryRowContext(r.Context(), "SELECT EXISTS (SELECT 1 FROM tournaments WHERE id=? AND league_slug=? AND queue_state='imported')", n, r.league).Scan(&exists)
		if err == nil && exists {
			sets, err = v1SinglesSets(r, n)
		}
	} else {
		err = tx.QueryRowContext(r.Context(), "SELECT EXISTS (SELECT 1 FROM doubles_events WHERE id=?)", id).Scan(&exists)
		if err == nil && exists {
			sets, err = v1TeamSets(r, id)
		}
	}
	if err != nil {
		return nil, err
	}
	if !exists {
		return nil, v1Missing("Event not found.")
	}
	page := v1Page(r, sets)
	page["eventId"] = eventID
	return page, nil
}

func v1SinglesSets(r *v1Request, id int) ([]v1Set, error) {
	rows, err := r.db.QueryContext(r.Context(), `SELECT m.id,a.canonical_player_id,coalesce(p.name,a.name,''),b.canonical_player_id,coalesce(q.name,b.name,''),
 m.player1_score,m.player2_score,m.winner_tournament_player_id=a.id
 FROM matches m
 JOIN tournament_players a ON a.id=m.player1_tournament_player_id AND a.tournament_id=m.tournament_id
 JOIN tournament_players b ON b.id=m.player2_tournament_player_id AND b.tournament_id=m.tournament_id
 LEFT JOIN players p ON p.id=a.canonical_player_id LEFT JOIN players q ON q.id=b.canonical_player_id
 WHERE m.tournament_id=? AND m.winner_tournament_player_id IN (a.id,b.id)
 AND coalesce(m.player1_score,0)>=0 AND coalesce(m.player2_score,0)>=0
 AND a.id<>b.id AND (a.canonical_player_id IS NULL OR a.canonical_player_id IS NOT b.canonical_player_id)
 ORDER BY m.id LIMIT ? OFFSET ?`, id, r.limit+1, r.offset)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []v1Set{}
	for rows.Next() {
		var a, b v1Player
		var s v1Set
		var firstWon bool
		if err = rows.Scan(&s.ID, &a.ID, &a.Name, &b.ID, &b.Name, &s.WinnerScore, &s.LoserScore, &firstWon); err != nil {
			return nil, err
		}
		if !firstWon {
			a, b = b, a
			s.WinnerScore, s.LoserScore = s.LoserScore, s.WinnerScore
		}
		s.Winner, s.Loser = []v1Player{a}, []v1Player{b}
		out = append(out, s)
	}
	return out, rows.Err()
}

func v1TeamSets(r *v1Request, id string) ([]v1Set, error) {
	rows, err := r.db.QueryContext(r.Context(), `SELECT m.team_id,coalesce('player:'||m.canonical_player_id,m.player_id),coalesce(d.name,p.name,m.tag)
 FROM doubles_resolved_members m LEFT JOIN players p ON p.id=m.canonical_player_id
 LEFT JOIN doubles_display_names d ON d.player_id=m.canonical_player_id
 LEFT JOIN doubles_review r ON r.account=m.player_id
 WHERE m.event_id=? AND coalesce(r.decision,m.method,'') NOT IN ('ignored','unassigned')
 ORDER BY m.team_id,m.player_id`, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	teams := map[string][]v1Player{}
	keys := map[string][]string{}
	for rows.Next() {
		var team, key, name string
		if err = rows.Scan(&team, &key, &name); err != nil {
			return nil, err
		}
		teams[team] = append(teams[team], v1DoublesPlayer(key, strings.TrimSpace(name)))
		keys[team] = append(keys[team], key)
	}
	if err = rows.Err(); err != nil {
		return nil, err
	}
	// Filter before paging so an unresolved team cannot leave a hole in the feed.
	results, err := r.db.QueryContext(r.Context(), `SELECT set_id,winner,loser,winner_score,loser_score FROM doubles_sets WHERE event_id=? AND dq=0 ORDER BY set_id`, id)
	if err != nil {
		return nil, err
	}
	defer results.Close()
	out := []v1Set{}
	skip := r.offset
	for results.Next() {
		var s v1Set
		var w, l string
		if err = results.Scan(&s.ID, &w, &l, &s.WinnerScore, &s.LoserScore); err != nil {
			return nil, err
		}
		if !validDoublesSides(keys[w], keys[l]) {
			continue
		}
		if skip > 0 {
			skip--
			continue
		}
		s.Winner, s.Loser = teams[w], teams[l]
		out = append(out, s)
		if len(out) > r.limit {
			break
		}
	}
	return out, results.Err()
}

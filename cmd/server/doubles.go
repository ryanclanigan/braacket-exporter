package main

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
)

type doublesPair [2]string
type doublesTeam struct {
	Players     doublesPair `json:"players"`
	IDs         doublesPair `json:"ids"`
	Events      int         `json:"events"`
	Wins        int         `json:"wins"`
	Losses      int         `json:"losses"`
	Skill       float64     `json:"skill"`
	Partnership float64     `json:"partnership"`
	lastEvent   string
}
type doublesIndividual struct {
	ID        string  `json:"id"`
	Name      string  `json:"name"`
	Events    int     `json:"events"`
	Wins      int     `json:"wins"`
	Losses    int     `json:"losses"`
	Skill     float64 `json:"skill"`
	lastEvent string
}

const minActiveTeams = 3

// Imported titles use "Tournament - Event". Only classify the bracket label,
// so a side event in the same tournament cannot exclude standard doubles.
var alternateDoubles = regexp.MustCompile(`(?i)\b(tandems?|randoms?|ran(?:dom)?[ -]?dubs?|conjoined|ace[ -]?mod|crews?|draft|iron[ -]?man|1v1|3v3|4v4)\b`)

func standardDoubles(title string) bool {
	if _, event, ok := strings.Cut(title, " - "); ok {
		title = event
	}
	return !alternateDoubles.MatchString(title)
}

type doublesBoard struct {
	System         string               `json:"system,omitempty"`
	MinActiveTeams int                  `json:"minActiveTeams,omitempty"`
	Individuals    []*doublesIndividual `json:"individuals"`
	Teams          []*doublesTeam       `json:"teams"`
	Events         int                  `json:"events"`
	Sets           int                  `json:"sets"`
}

func (a *app) handleDoubles(w http.ResponseWriter, r *http.Request) {
	if a.league() != "comelee" {
		http.NotFound(w, r)
		return
	}
	q := r.URL.Query()
	start, end := q.Get("startDate"), q.Get("endDate")
	for _, date := range []string{start, end} {
		if _, err := time.Parse("2006-01-02", date); err != nil {
			writeError(w, 400, errors.New("Enter valid start and end dates."))
			return
		}
	}
	minEvents, err := strconv.Atoi(q.Get("minTournaments"))
	if err != nil || minEvents < 1 || end < start {
		writeError(w, 400, errors.New("Check the date range and minimum events."))
		return
	}
	system := firstNonEmpty(q.Get("system"), "colley")
	if system != "colley" && system != "trueskill" {
		writeError(w, 400, errors.New("Choose Colley or TrueSkill."))
		return
	}
	board, err := a.doublesForPeriod(r.Context(), start, end, strings.TrimSpace(q.Get("tournamentNameLike")), minEvents, system)
	if err != nil {
		writeError(w, 500, err)
		return
	}
	if board == nil {
		writeError(w, 503, errors.New("Doubles results have not been imported yet."))
		return
	}
	writeJSON(w, 200, board)
}

// Older installations and the amateur league may only have singles data.
func (a *app) doublesForPeriod(ctx context.Context, start, end, filter string, minimum int, system string) (*doublesBoard, error) {
	if a.league() != "comelee" {
		return nil, nil
	}
	db, err := openAppDB(a.dbPath)
	if err != nil {
		return nil, err
	}
	defer db.Close()
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	var available bool
	if err = tx.QueryRow("select exists(select 1 from sqlite_master where name='doubles_resolved_members')").Scan(&available); err != nil || !available {
		return nil, err
	}
	board, err := computeDoubles(tx, start, end, filter, minimum, system)
	return &board, err
}

func validDoublesSides(a, b []string) bool {
	return len(a) == 2 && len(b) == 2 && a[0] != a[1] && b[0] != b[1] &&
		a[0] != b[0] && a[0] != b[1] && a[1] != b[0] && a[1] != b[1]
}

type doublesEntry struct{ event, team string }
type doublesGame struct {
	event, title, date, url string
	winScore, lossScore     *int
	doublesResult
}

// Ratings and drill-downs must count exactly the same completed sets.
func ratedDoublesGames(tx *sql.Tx, start, end, filter string) ([]doublesGame, map[doublesEntry]string, error) {
	const period = " e.date between ? and ? and instr(lower(e.name),lower(?))>0 "

	teams := map[doublesEntry][]string{}
	names := map[doublesEntry]string{}
	rows, err := tx.Query(`select m.event_id,m.team_id,coalesce('player:'||m.canonical_player_id,m.player_id),
 coalesce(d.name,p.name,m.tag) from doubles_resolved_members m join doubles_events e on e.id=m.event_id
 left join players p on p.id=m.canonical_player_id
 left join doubles_display_names d on d.player_id=m.canonical_player_id
 left join doubles_review r on r.account=m.player_id
 where coalesce(r.decision,m.method,'') not in ('ignored','unassigned') and `+period+`
 order by e.date,e.id,m.player_id`, start, end, filter)
	if err != nil {
		return nil, nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var key doublesEntry
		var id, name string
		if err := rows.Scan(&key.event, &key.team, &id, &name); err != nil {
			return nil, nil, err
		}
		teams[key] = append(teams[key], id)
		names[doublesEntry{key.event, id}] = strings.TrimSpace(name)
	}
	if err := rows.Err(); err != nil {
		return nil, nil, err
	}
	// Match the offline ranking order. Set IDs are a stable proxy within a bracket.
	sets, err := tx.Query(`select e.id,e.name,e.date,e.url,s.winner,s.loser,s.winner_score,s.loser_score from doubles_sets s join doubles_events e on e.id=s.event_id
 where s.dq=0 and `+period+` order by e.date,e.id,cast(s.set_id as integer),s.set_id`, start, end, filter)
	if err != nil {
		return nil, nil, err
	}
	defer sets.Close()
	// Count distinct, resolved pairs after removing DQs and invalid sets.
	// Buffer results so even the first set is rated only if its bracket qualifies.
	var played []doublesGame
	active := map[string]map[doublesPair]bool{}
	for sets.Next() {
		var game doublesGame
		var w, l string
		if err := sets.Scan(&game.event, &game.title, &game.date, &game.url, &w, &l, &game.winScore, &game.lossScore); err != nil {
			return nil, nil, err
		}
		event := game.event
		if !standardDoubles(game.title) {
			continue
		}
		win, lose := teams[doublesEntry{event, w}], teams[doublesEntry{event, l}]
		if !validDoublesSides(win, lose) {
			continue
		}
		sort.Strings(win)
		sort.Strings(lose)
		a, b := doublesPair(win), doublesPair(lose)
		if active[event] == nil {
			active[event] = map[doublesPair]bool{}
		}
		active[event][a], active[event][b] = true, true
		game.doublesResult = doublesResult{a, b}
		played = append(played, game)
	}
	if err := sets.Err(); err != nil {
		return nil, nil, err
	}

	qualified := played[:0]
	for _, game := range played {
		if len(active[game.event]) >= minActiveTeams {
			qualified = append(qualified, game)
		}
	}
	return qualified, names, nil
}

func computeDoubles(tx *sql.Tx, start, end, filter string, minEvents int, system string) (doublesBoard, error) {
	board := doublesBoard{System: system, MinActiveTeams: minActiveTeams, Individuals: []*doublesIndividual{}, Teams: []*doublesTeam{}}
	played, names, err := ratedDoublesGames(tx, start, end, filter)
	if err != nil {
		return board, err
	}
	individuals := map[string]*doublesIndividual{}
	records := map[doublesPair]*doublesTeam{}
	var results []doublesResult
	last := ""
	for _, set := range played {
		event, a, b := set.event, set.winner, set.loser
		if event != last {
			board.Events++
			last = event
		}
		board.Sets++
		results = append(results, set.doublesResult)
		for _, pair := range []doublesPair{a, b} {
			if records[pair] == nil {
				records[pair] = &doublesTeam{IDs: pair}
				for _, id := range pair {
					if individuals[id] == nil {
						individuals[id] = &doublesIndividual{ID: id}
					}
				}
			}
			for _, id := range pair {
				player := individuals[id]
				player.Name = names[doublesEntry{event, id}]
				if player.lastEvent != event {
					player.Events++
					player.lastEvent = event
				}
				if pair == a {
					player.Wins++
				} else {
					player.Losses++
				}
			}
			rec := records[pair]
			if rec.lastEvent != event {
				rec.Events++
				rec.lastEvent = event
			}
		}
		records[a].Wins++
		records[b].Losses++
	}
	// Attendance limits visibility only. All opponents contribute to the ratings.
	for _, player := range individuals {
		if player.Events >= minEvents {
			board.Individuals = append(board.Individuals, player)
		}
	}
	for ids, team := range records {
		if team.Events < minEvents {
			continue
		}
		team.Players = doublesPair{individuals[ids[0]].Name, individuals[ids[1]].Name}
		board.Teams = append(board.Teams, team)
	}
	if system == "trueskill" {
		addDoublesTrueSkill(&board, results)
	} else if err := addDoublesColley(&board, results); err != nil {
		return board, err
	}
	sort.Slice(board.Individuals, func(i, j int) bool {
		a, b := board.Individuals[i], board.Individuals[j]
		if a.Skill == b.Skill {
			return a.ID < b.ID
		}
		return a.Skill > b.Skill
	})
	sort.Slice(board.Teams, func(i, j int) bool {
		a, b := board.Teams[i], board.Teams[j]
		if a.Skill != b.Skill {
			return a.Skill > b.Skill
		}
		if a.IDs[0] != b.IDs[0] {
			return a.IDs[0] < b.IDs[0]
		}
		return a.IDs[1] < b.IDs[1]
	})
	return board, nil
}

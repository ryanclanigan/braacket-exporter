package main

import (
	"context"
	"database/sql"
	"errors"
	"math"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"
)

type doublesPair [2]string
type doublesRating struct{ mean, variance float64 }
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
type doublesBoard struct {
	Individuals []*doublesIndividual `json:"individuals"`
	Teams       []*doublesTeam       `json:"teams"`
	Events      int                  `json:"events"`
	Sets        int                  `json:"sets"`
}

// Use the same no-draw Gaussian update for a 2v2 match and for two independent pairs.
func rateDoubles(sides ...*doublesRating) {
	const beta = 25.0 / 6
	const tau = 25.0 / 300
	total := float64(len(sides)) * beta * beta
	diff := 0.0
	for i, p := range sides {
		if p.variance == 0 {
			p.mean = 25
			p.variance = 625.0 / 9
		}
		p.variance += tau * tau
		total += p.variance
		if i < len(sides)/2 {
			diff += p.mean
		} else {
			diff -= p.mean
		}
	}
	scale := math.Sqrt(total)
	t := diff / scale
	v := math.Exp(-t*t/2) / math.Sqrt(2*math.Pi) / (.5 * math.Erfc(-t/math.Sqrt2))
	w := v * (v + t)
	for i, p := range sides {
		gain := p.variance / scale
		if i >= len(sides)/2 {
			gain = -gain
		}
		p.mean += gain * v
		p.variance = math.Max(1e-9, p.variance-gain*gain*w)
	}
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
	board, err := a.doublesForPeriod(r.Context(), start, end, strings.TrimSpace(q.Get("tournamentNameLike")), minEvents)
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
func (a *app) doublesForPeriod(ctx context.Context, start, end, filter string, minimum int) (*doublesBoard, error) {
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
	board, err := computeDoubles(tx, start, end, filter, minimum)
	return &board, err
}

func computeDoubles(tx *sql.Tx, start, end, filter string, minEvents int) (doublesBoard, error) {
	board := doublesBoard{Individuals: []*doublesIndividual{}, Teams: []*doublesTeam{}}
	const period = " e.date between ? and ? and instr(lower(e.name),lower(?))>0 "
	type entry struct{ event, team string }
	teams := map[entry][]string{}
	names := map[string]string{}
	rows, err := tx.Query(`select m.event_id,m.team_id,coalesce('player:'||m.canonical_player_id,m.player_id),
 coalesce(d.name,p.name,m.tag) from doubles_resolved_members m join doubles_events e on e.id=m.event_id
 left join players p on p.id=m.canonical_player_id
 left join doubles_display_names d on d.player_id=m.canonical_player_id
 left join doubles_review r on r.account=m.player_id
 where coalesce(r.decision,m.method,'') not in ('ignored','unassigned') and `+period+`
 order by e.date,e.id,m.player_id`, start, end, filter)
	if err != nil {
		return board, err
	}
	defer rows.Close()
	for rows.Next() {
		var key entry
		var id, name string
		if err := rows.Scan(&key.event, &key.team, &id, &name); err != nil {
			return board, err
		}
		teams[key] = append(teams[key], id)
		names[id] = strings.TrimSpace(name)
	}
	if err := rows.Err(); err != nil {
		return board, err
	}
	// Match the offline ranking order. Set IDs are a stable proxy within a bracket.
	sets, err := tx.Query(`select e.id,s.winner,s.loser from doubles_sets s join doubles_events e on e.id=s.event_id
 where s.dq=0 and `+period+` order by e.date,e.id,cast(s.set_id as integer),s.set_id`, start, end, filter)
	if err != nil {
		return board, err
	}
	defer sets.Close()
	players := map[string]*doublesRating{}
	individuals := map[string]*doublesIndividual{}
	pairs := map[doublesPair]*doublesRating{}
	records := map[doublesPair]*doublesTeam{}
	last := ""
	for sets.Next() {
		var event, w, l string
		if err := sets.Scan(&event, &w, &l); err != nil {
			return board, err
		}
		win, lose := teams[entry{event, w}], teams[entry{event, l}]
		if len(win) != 2 || len(lose) != 2 {
			continue
		}
		sort.Strings(win)
		sort.Strings(lose)
		a, b := doublesPair(win), doublesPair(lose)
		if a[0] == a[1] || b[0] == b[1] || a[0] == b[0] || a[0] == b[1] || a[1] == b[0] || a[1] == b[1] {
			continue
		}
		if event != last {
			board.Events++
			last = event
		}
		board.Sets++
		for _, pair := range []doublesPair{a, b} {
			if records[pair] == nil {
				records[pair] = &doublesTeam{IDs: pair, Players: doublesPair{names[pair[0]], names[pair[1]]}}
				pairs[pair] = &doublesRating{}
				for _, id := range pair {
					if players[id] == nil {
						players[id] = &doublesRating{}
						individuals[id] = &doublesIndividual{ID: id, Name: names[id]}
					}
				}
			}
			for _, id := range pair {
				player := individuals[id]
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
		rateDoubles(players[a[0]], players[a[1]], players[b[0]], players[b[1]])
		rateDoubles(pairs[a], pairs[b])
	}
	if err := sets.Err(); err != nil {
		return board, err
	}
	// Attendance limits visibility only. All opponents contribute to the ratings.
	for id, player := range individuals {
		if player.Events < minEvents {
			continue
		}
		rating := players[id]
		player.Skill = rating.mean - 3*math.Sqrt(rating.variance)
		board.Individuals = append(board.Individuals, player)
	}
	sort.Slice(board.Individuals, func(i, j int) bool {
		a, b := board.Individuals[i], board.Individuals[j]
		if a.Skill == b.Skill {
			return a.ID < b.ID
		}
		return a.Skill > b.Skill
	})
	for ids, team := range records {
		if team.Events < minEvents {
			continue
		}
		x, y, p := players[ids[0]], players[ids[1]], pairs[ids]
		team.Skill = x.mean + y.mean - 3*math.Sqrt(x.variance+y.variance)
		team.Partnership = p.mean - 3*math.Sqrt(p.variance)
		board.Teams = append(board.Teams, team)
	}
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

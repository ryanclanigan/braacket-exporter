package main

import (
	"cmp"
	"database/sql"
	"encoding/json"
	"errors"
	"math"
	"slices"
	"strconv"
	"strings"
)

// Explicit projections prevent new UI fields or importer IDs from silently
// becoming part of the public contract.
type v1Player struct {
	ID   *int64 `json:"id"`
	Name string `json:"name"`
}

type v1Standing struct {
	Rank    int        `json:"rank"`
	Players []v1Player `json:"players"`
	Score   float64    `json:"score"`
	Wins    int        `json:"wins"`
	Losses  int        `json:"losses"`
	Events  int        `json:"events"`
}

type publishedData struct {
	Variants    map[string]*publishedData
	GeneratedAt string
	Players     []struct {
		ID                              *int64 `json:"canonicalPlayerId"`
		Name                            string
		Rank, Wins, Losses, Tournaments int
		Score                           float64
	}
	Doubles               *doublesBoard
	DoublesMinTournaments int
}

func v1DoublesPlayer(id, name string) v1Player {
	p := v1Player{Name: name}
	if raw, ok := strings.CutPrefix(id, "player:"); ok {
		if n, err := strconv.ParseInt(raw, 10, 64); err == nil && n > 0 {
			p.ID = &n
		}
	}
	return p
}

func v1Rankings(r *v1Request) (any, error) {
	view := r.query.Get("view")
	if view == "" {
		view = "singles"
	}
	return r.standings(view)
}

func (r *v1Request) standings(view string) (map[string]any, error) {
	switch view {
	case "singles", "skill", "partnership", "individual":
	default:
		return nil, v1Bad("view must be singles, skill, partnership or individual.")
	}
	want := firstNonEmpty(r.query.Get("system"), "colley")
	if want != "colley" && want != "trueskill" {
		return nil, v1Bad("system must be colley or trueskill.")
	}
	var raw []byte
	var name, system, start, end, generated, filter string
	var minimum, id int
	// Read publication metadata and rows together, even during a refresh.
	err := r.db.QueryRowContext(r.Context(), `SELECT id,name,system,start_date,end_date,min_tournaments,tournament_name_like,generated_at,snapshot_json
 FROM saved_rankings WHERE league_slug=? AND is_default=1`, r.league).Scan(&id, &name, &system, &start, &end, &minimum, &filter, &generated, &raw)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, v1Missing("No published ranking for this league.")
	}
	if err != nil {
		return nil, err
	}
	var data publishedData
	if err = json.Unmarshal(raw, &data); err != nil {
		return nil, err
	}
	if want != system {
		variant := data.Variants[want]
		if variant == nil {
			return nil, v1Missing("No published ranking for this system.")
		}
		data = *variant
		generated = data.GeneratedAt
		system = want
	}
	rows := []v1Standing{}
	if view == "singles" {
		for _, p := range data.Players {
			rows = append(rows, v1Standing{Rank: p.Rank, Players: []v1Player{{ID: p.ID, Name: p.Name}}, Score: p.Score, Wins: p.Wins, Losses: p.Losses, Events: p.Tournaments})
		}
	} else {
		board := data.Doubles
		if r.league != "comelee" || board == nil || board.System != want {
			return nil, v1Missing("No published doubles ranking for this league.")
		}
		system = board.System
		if data.DoublesMinTournaments > 0 {
			minimum = data.DoublesMinTournaments
		}
		rows = v1DoublesRows(board, view)
	}
	page := v1Page(r, rows[min(len(rows), r.offset):])
	page["total"] = len(rows)
	page["view"] = view
	page["snapshot"] = map[string]any{"id": id, "name": name, "system": system, "startDate": start, "endDate": end, "minTournaments": minimum, "tournamentNameLike": filter, "generatedAt": generated}
	return page, nil
}

func v1DoublesRows(b *doublesBoard, view string) []v1Standing {
	// Mirror the UI's score ordering and ID tie breaks before paginating.
	type candidate struct {
		v1Standing
		ids doublesPair
	}
	var list []candidate
	if view == "individual" {
		for _, p := range b.Individuals {
			list = append(list, candidate{v1Standing{Players: []v1Player{v1DoublesPlayer(p.ID, p.Name)}, Score: p.Skill, Wins: p.Wins, Losses: p.Losses, Events: p.Events}, doublesPair{p.ID, ""}})
		}
	} else {
		for _, team := range b.Teams {
			score := team.Skill
			if view == "partnership" {
				score = team.Partnership
			}
			players := []v1Player{v1DoublesPlayer(team.IDs[0], team.Players[0]), v1DoublesPlayer(team.IDs[1], team.Players[1])}
			list = append(list, candidate{v1Standing{Players: players, Score: score, Wins: team.Wins, Losses: team.Losses, Events: team.Events}, team.IDs})
		}
	}
	slices.SortFunc(list, func(a, b candidate) int {
		if math.Abs(a.Score-b.Score) > 1e-12 {
			return cmp.Compare(b.Score, a.Score)
		}
		return slices.Compare(a.ids[:], b.ids[:])
	})
	rows := make([]v1Standing, len(list))
	for i, item := range list {
		rows[i] = item.v1Standing
		rows[i].Rank = i + 1
	}
	return rows
}

package main

import (
	"errors"
	"net/http"
	"strings"
	"time"
)

type doublesHistorySet struct {
	OpponentIDs doublesPair `json:"opponentIds"`
	Opponents   doublesPair `json:"opponents"`
	Partner     string      `json:"partner"`
	Won         bool        `json:"won"`
	Score       *int        `json:"score"`
	Against     *int        `json:"against"`
}

type doublesHistoryEvent struct {
	Name string              `json:"name"`
	Date string              `json:"date"`
	URL  string              `json:"url"`
	Sets []doublesHistorySet `json:"sets"`
}

func (a *app) handleDoublesHistory(w http.ResponseWriter, r *http.Request) {
	if a.league() != "comelee" {
		http.NotFound(w, r)
		return
	}
	q := r.URL.Query()
	start, end := q.Get("startDate"), q.Get("endDate")
	player, partner := q.Get("playerId"), q.Get("partnerId")
	_, startErr := time.Parse(time.DateOnly, start)
	_, endErr := time.Parse(time.DateOnly, end)
	if startErr != nil || endErr != nil || start > end || player == "" || player == partner || (q.Has("partnerId") && partner == "") {
		writeError(w, 400, errors.New("Check the date range and doubles player IDs."))
		return
	}
	db, err := openAppDB(a.dbPath)
	if err != nil {
		writeError(w, 500, err)
		return
	}
	defer db.Close()
	tx, err := db.BeginTx(r.Context(), nil)
	if err != nil {
		writeError(w, 500, err)
		return
	}
	defer tx.Rollback()
	games, names, err := ratedDoublesGames(tx, start, end, strings.TrimSpace(q.Get("tournamentNameLike")))
	if err != nil {
		writeError(w, 500, err)
		return
	}
	events := []doublesHistoryEvent{}
	last := ""
	for _, game := range games {
		side, other := game.winner, game.loser
		won := side[0] == player || side[1] == player
		score, against := game.winScore, game.lossScore
		if !won {
			side, other = other, side
			if side[0] != player && side[1] != player {
				continue
			}
			score, against = against, score
		}
		mate := side[0]
		if mate == player {
			mate = side[1]
		}
		if partner != "" && mate != partner {
			continue
		}
		if len(events) == 0 || game.event != last {
			events = append(events, doublesHistoryEvent{Name: game.title, Date: game.date, URL: game.url})
			last = game.event
		}
		name := func(id string) string { return names[doublesEntry{game.event, id}] }
		event := &events[len(events)-1]
		event.Sets = append(event.Sets, doublesHistorySet{
			OpponentIDs: other, Opponents: doublesPair{name(other[0]), name(other[1])},
			Partner: name(mate), Won: won, Score: score, Against: against,
		})
	}
	writeJSON(w, 200, map[string]any{"events": events})
}

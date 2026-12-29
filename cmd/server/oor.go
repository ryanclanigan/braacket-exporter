package main

import (
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"sync"
	"time"

	"github.com/mattn/go-sqlite3"
)

type oorMatch struct {
	Opponent string `json:"opponent"`
	Round    string `json:"round"`
	Won      bool   `json:"won"`
	Score    string `json:"score"`
}
type oorEvent struct {
	ID      int        `json:"id,omitempty"`
	Name    string     `json:"name"`
	URL     string     `json:"url"`
	Date    string     `json:"date"`
	Tag     string     `json:"tag,omitempty"`
	Matches []oorMatch `json:"matches,omitempty"`
}
type oorCredit struct {
	LocalPoints int        `json:"localPoints"`
	OOR         []oorEvent `json:"oor,omitempty"`
	OORPoints   int        `json:"oorPoints,omitempty"`
}

// Keep external matches entirely outside tournament_players and matches.
func addOOR(db *sql.DB, totals map[int]*attendanceTotal, league, start, end, filter string) error {
	pattern := buildTournamentNamePattern(filter)
	rows, err := db.Query(`SELECT player_id,id,event_date,name,url,tag,matches_json FROM oor_attendance
 WHERE league_slug=? AND event_date BETWEEN ? AND ? AND (? IS NULL OR name LIKE ?)
 ORDER BY event_date DESC,id DESC`, league, start, end, pattern, pattern)
	if err != nil {
		return err
	}
	defer rows.Close()
	for _, t := range totals {
		t.LocalPoints = t.Points
	}
	for rows.Next() {
		var id int
		var e oorEvent
		var raw []byte
		if err := rows.Scan(&id, &e.ID, &e.Date, &e.Name, &e.URL, &e.Tag, &raw); err != nil {
			return err
		}
		if err := json.Unmarshal(raw, &e.Matches); err != nil {
			return err
		}
		t := totals[id]
		if t == nil {
			t = &attendanceTotal{Series: map[string]int{}}
			totals[id] = t
		}
		t.OOR = append(t.OOR, e)
		t.Events++
		if t.LocalPoints >= 8 {
			t.OORPoints++
			t.Points++
		}
	}
	return rows.Err()
}

type oorEntrant struct {
	Tag     string     `json:"tag"`
	Matches []oorMatch `json:"matches"`
}
type oorPreview struct {
	oorEvent
	key      string
	Token    string                 `json:"token"`
	Entrants map[string]*oorEntrant `json:"entrants"`
	expires  time.Time
}

// Only accept matches from a recent server-side preview for this league.
type oorPreviews struct {
	sync.Mutex
	items []*oorPreview
}

const oorPreviewTTL = 15 * time.Minute

func (c *oorPreviews) remember(p *oorPreview) error {
	var nonce [16]byte
	if _, err := rand.Read(nonce[:]); err != nil {
		return err
	}
	p.Token = fmt.Sprintf("%x", nonce)
	p.expires = time.Now().Add(oorPreviewTTL)
	c.Lock()
	defer c.Unlock()
	c.items = append([]*oorPreview{p}, c.items[:min(len(c.items), 3)]...)
	return nil
}

// Reuse a complete event across players. Keep recently used events at the
// front so repeated previews do not evict unrelated events or their tokens.
func (c *oorPreviews) byURL(root string) *oorPreview {
	c.Lock()
	defer c.Unlock()
	now := time.Now()
	for i, p := range c.items {
		if p.URL == root && now.Before(p.expires) {
			copy(c.items[1:i+1], c.items[:i])
			c.items[0] = p
			p.expires = now.Add(oorPreviewTTL)
			return p
		}
	}
	return nil
}

func (c *oorPreviews) get(token string) *oorPreview {
	c.Lock()
	defer c.Unlock()
	for _, p := range c.items {
		if p.Token == token && time.Now().Before(p.expires) {
			return p
		}
	}
	return nil
}

func (a *app) handleOOR(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	var req struct {
		PlayerID, ID        int
		URL, Token, Entrant string
	}
	if r.Method == http.MethodGet {
		req.PlayerID = atoiSafe(r.URL.Query().Get("playerId"))
	} else if r.Method != http.MethodPost && r.Method != http.MethodDelete {
		writeError(w, 405, errors.New("method not allowed"))
		return
	} else if json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&req) != nil {
		writeError(w, 400, errors.New("invalid request"))
		return
	}
	if req.PlayerID < 1 {
		writeError(w, 400, errors.New("choose a player"))
		return
	}
	db, err := openAppDB(a.dbPath)
	if err != nil {
		writeError(w, 500, err)
		return
	}
	defer db.Close()
	league := a.league()
	switch r.Method {
	case http.MethodPost:
		var playerExists bool
		err := db.QueryRow(`SELECT EXISTS(SELECT 1 FROM tournament_players tp JOIN tournaments t ON tp.tournament_id=t.id
 WHERE tp.canonical_player_id=? AND t.league_slug=?)`, req.PlayerID, league).Scan(&playerExists)
		if err != nil {
			writeError(w, 500, err)
			return
		}
		if !playerExists {
			writeError(w, 404, errors.New("choose an existing player in this league"))
			return
		}
		if req.URL != "" {
			p, err := a.oor.preview(r.Context(), req.URL)
			if err != nil {
				writeError(w, 422, err)
				return
			}
			writeJSON(w, 200, p)
			return
		}
		p := a.oor.get(req.Token)
		if p == nil || p.Entrants[req.Entrant] == nil {
			writeError(w, 400, errors.New("preview the event again and select an entrant"))
			return
		}
		var local bool
		if err := db.QueryRow(`SELECT EXISTS(SELECT 1 FROM tournaments WHERE league_slug=? AND queue_state='imported'
 AND (url=? OR instr(url,?||'/')=1))`, league, p.URL, p.URL).Scan(&local); err != nil {
			writeError(w, 500, err)
			return
		}
		if local {
			writeError(w, 409, errors.New("this event is already imported in this league"))
			return
		}
		entry := p.Entrants[req.Entrant]
		raw, err := json.Marshal(entry.Matches)
		if err != nil {
			writeError(w, 500, err)
			return
		}
		res, err := db.Exec(`INSERT INTO oor_attendance(league_slug,player_id,event_key,event_date,name,url,entrant_id,tag,matches_json)
 SELECT ?,id,?,?,?,?,?,?,? FROM players WHERE id=?`, league, p.key, p.Date, p.Name, p.URL, req.Entrant, entry.Tag, string(raw), req.PlayerID)
		var sq sqlite3.Error
		if errors.As(err, &sq) && sq.ExtendedCode == sqlite3.ErrConstraintUnique {
			writeError(w, 409, errors.New("this player or entrant already has credit for this event"))
			return
		}
		if err != nil {
			writeError(w, 500, err)
			return
		}
		if n, _ := res.RowsAffected(); n == 0 {
			writeError(w, 404, errors.New("unknown player"))
			return
		}
	case http.MethodDelete:
		if _, err = db.Exec("DELETE FROM oor_attendance WHERE league_slug=? AND player_id=? AND id=?", league, req.PlayerID, req.ID); err != nil {
			writeError(w, 500, err)
			return
		}
	}
	rows, err := db.Query("SELECT id,event_date,name,url,tag FROM oor_attendance WHERE league_slug=? AND player_id=? ORDER BY event_date DESC", league, req.PlayerID)
	if err != nil {
		writeError(w, 500, err)
		return
	}
	defer rows.Close()
	events := []oorEvent{}
	for rows.Next() {
		var e oorEvent
		if err := rows.Scan(&e.ID, &e.Date, &e.Name, &e.URL, &e.Tag); err != nil {
			writeError(w, 500, err)
			return
		}
		events = append(events, e)
	}
	if err := rows.Err(); err != nil {
		writeError(w, 500, err)
		return
	}
	writeJSON(w, 200, events)
}

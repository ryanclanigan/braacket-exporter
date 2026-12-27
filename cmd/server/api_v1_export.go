package main

import (
	"archive/zip"
	"bytes"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"
)

const v1ExportPath = "/api/v1/export.zip"

// One immutable compressed archive per league. Concurrent misses share a build.
// Slow readers never hold the cache lock or a SQLite read transaction.
type v1ExportCache struct {
	mu      sync.Mutex
	expires time.Time
	body    []byte
	tag     string
}

func (c *v1ExportCache) serve(w http.ResponseWriter, r *v1Request, db *sql.DB) {
	body, tag, err := c.archive(r, db)
	if err != nil {
		v1Failure(w, err)
		return
	}
	name := "tourknee-" + r.league + ".zip"
	w.Header().Set("Content-Type", "application/zip")
	w.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename=%q", name))
	w.Header().Set("Cache-Control", "public, no-cache")
	w.Header().Set("ETag", tag)
	http.ServeContent(w, r.Request, name, time.Time{}, bytes.NewReader(body))
}

func (c *v1ExportCache) archive(r *v1Request, db *sql.DB) ([]byte, string, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if time.Now().Before(c.expires) {
		return c.body, c.tag, nil
	}
	tx, err := db.BeginTx(r.Context(), nil)
	if err != nil {
		return nil, "", err
	}
	defer tx.Rollback()
	r.db = tx
	// The paginated queries ask for one extra row. Use the same filters without a page cap.
	r.limit = math.MaxInt - 1
	body, err := r.exportZIP()
	if err != nil {
		return nil, "", err
	}
	c.body = body
	c.tag = fmt.Sprintf(`"%x"`, sha256.Sum256(body))
	c.expires = time.Now().Add(5 * time.Minute)
	return body, c.tag, nil
}

type exportEvent struct {
	v1Event
	Format string `json:"format"`
}

type exportSet struct {
	EventID string `json:"eventId"`
	v1Set
}

func (r *v1Request) exportZIP() ([]byte, error) {
	var buf bytes.Buffer
	z := zip.NewWriter(&buf)
	players, err := r.players()
	if err != nil {
		return nil, err
	}
	pw, err := z.Create("players.jsonl")
	if err != nil {
		return nil, err
	}
	enc := json.NewEncoder(pw)
	for _, p := range players {
		if err := enc.Encode(p); err != nil {
			return nil, err
		}
	}
	var events []exportEvent
	for _, format := range []string{"singles", "doubles"} {
		rows, err := r.events(format, "0001-01-01", "9999-12-31")
		if missingResource(err) {
			continue
		}
		if err != nil {
			return nil, err
		}
		for _, e := range rows {
			events = append(events, exportEvent{e, format})
		}
	}
	ew, err := z.Create("events.jsonl")
	if err != nil {
		return nil, err
	}
	enc = json.NewEncoder(ew)
	for _, e := range events {
		if err := enc.Encode(e); err != nil {
			return nil, err
		}
	}
	sw, err := z.Create("sets.jsonl")
	if err != nil {
		return nil, err
	}
	enc = json.NewEncoder(sw)
	count := 0
	for _, e := range events {
		_, id, _ := strings.Cut(e.ID, ":")
		var sets []v1Set
		if e.Format == "singles" {
			n, err := strconv.Atoi(id)
			if err != nil {
				return nil, err
			}
			rows, err := v1SinglesSets(r, n)
			if err != nil {
				return nil, err
			}
			sets = rows
		} else {
			sets, err = v1TeamSets(r, id)
			if err != nil {
				return nil, err
			}
		}
		for _, s := range sets {
			if err := enc.Encode(exportSet{e.ID, s}); err != nil {
				return nil, err
			}
			count++
		}
	}
	rankings := map[string]any{}
	for _, view := range []string{"singles", "skill", "partnership", "individual"} {
		page, err := r.standings(view)
		if missingResource(err) {
			continue
		}
		if err != nil {
			return nil, err
		}
		rankings[view] = map[string]any{"snapshot": page["snapshot"], "data": page["data"]}
	}
	rw, err := z.Create("rankings.json")
	if err != nil {
		return nil, err
	}
	if err := json.NewEncoder(rw).Encode(rankings); err != nil {
		return nil, err
	}
	mw, err := z.Create("manifest.json")
	if err != nil {
		return nil, err
	}
	if err := json.NewEncoder(mw).Encode(map[string]any{"version": 1, "league": r.league, "players": len(players), "events": len(events), "sets": count, "views": len(rankings)}); err != nil {
		return nil, err
	}
	if err := z.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

func missingResource(err error) bool {
	var e *v1Error
	return errors.As(err, &e) && e.Status == http.StatusNotFound
}

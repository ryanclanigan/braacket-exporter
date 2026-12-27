package main

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
)

func (a *app) showAttendancePoints(db *sql.DB) (bool, error) {
	var enabled bool
	err := db.QueryRow("SELECT show_attendance_points FROM league_settings WHERE league_slug=?", a.league()).Scan(&enabled)
	if errors.Is(err, sql.ErrNoRows) {
		return a.league() != "comeleeammy", nil
	}
	return enabled, err
}

func (a *app) handleLeagueSettings(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	db, err := openAppDB(a.dbPath)
	if err != nil {
		writeError(w, 500, err)
		return
	}
	defer db.Close()
	switch r.Method {
	case http.MethodGet:
	case http.MethodPost:
		var body struct {
			Show *bool `json:"showAttendancePoints"`
		}
		if r.Header.Get("Content-Type") != "application/json" || json.NewDecoder(http.MaxBytesReader(w, r.Body, 1024)).Decode(&body) != nil || body.Show == nil {
			writeError(w, 400, fmt.Errorf("showAttendancePoints must be a boolean"))
			return
		}
		_, err = db.Exec(`INSERT INTO league_settings(league_slug,show_attendance_points) VALUES (?,?)
 ON CONFLICT(league_slug) DO UPDATE SET show_attendance_points=excluded.show_attendance_points`, a.league(), *body.Show)
		if err != nil {
			writeError(w, 500, err)
			return
		}
	default:
		writeError(w, 405, fmt.Errorf("method not allowed"))
		return
	}
	enabled, err := a.showAttendancePoints(db)
	if err != nil {
		writeError(w, 500, err)
		return
	}
	writeJSON(w, 200, map[string]bool{"showAttendancePoints": enabled})
}

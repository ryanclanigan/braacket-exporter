package main

import (
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
)

// Only explicitly registered resources are public, including for signed-in callers.
// Do not use a prefix match here: the UI's admin endpoints must remain private.
var publicV1 = map[string]struct {
	params string
	load   func(*v1Request) (any, error)
}{
	v1ExportPath:       {},
	"/api/v1/rankings": {"view system", v1Rankings},
	"/api/v1/events":   {"format startDate endDate", v1Events},
	"/api/v1/players":  {"search", v1Players},
	"/api/v1/sets":     {"eventId", v1Sets},
}

type v1Request struct {
	*http.Request
	db            *sql.Tx
	league        string
	query         url.Values
	limit, offset int
}

type v1Error struct {
	Status  int    `json:"-"`
	Code    string `json:"code"`
	Message string `json:"message"`
}

func (e *v1Error) Error() string { return e.Message }
func v1Bad(msg string) error     { return &v1Error{400, "invalid_request", msg} }
func v1Missing(msg string) error { return &v1Error{404, "not_found", msg} }

func v1Failure(w http.ResponseWriter, err error) {
	var e *v1Error
	if !errors.As(err, &e) {
		log.Printf("public API: %v", err)
		e = &v1Error{500, "internal_error", "Could not load data."}
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, e.Status, map[string]any{"error": e})
}

func v1Headers(w http.ResponseWriter) {
	w.Header().Set("Access-Control-Allow-Origin", "*")
	w.Header().Set("Access-Control-Expose-Headers", "ETag")
}

// Apply pagination after ranking, or in SQL using limit + 1. A short final
// page and an exactly full final page both terminate with nextOffset=null.
func v1Page[T any](r *v1Request, items []T) map[string]any {
	var next *int
	if len(items) > r.limit {
		n := r.offset + r.limit
		next = &n
		items = items[:r.limit]
	}
	return map[string]any{"league": r.league, "limit": r.limit, "offset": r.offset, "nextOffset": next, "data": items}
}

func (a *app) handleV1(w http.ResponseWriter, r *http.Request) {
	v1Headers(w)
	endpoint := publicV1[r.URL.Path]
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD")
		v1Failure(w, &v1Error{405, "method_not_allowed", "Use GET or HEAD."})
		return
	}
	q, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil {
		v1Failure(w, v1Bad("Malformed query string."))
		return
	}
	allowed := strings.Fields("league limit offset " + endpoint.params)
	if r.URL.Path == v1ExportPath {
		allowed = []string{"league"}
	}
	for key, values := range q {
		if !slices.Contains(allowed, key) || len(values) != 1 || strings.TrimSpace(values[0]) == "" {
			v1Failure(w, v1Bad("Supply each supported parameter once, with a non-empty value. Supported parameters: "+strings.Join(allowed, ", ")+"."))
			return
		}
	}
	req := &v1Request{Request: r, league: a.league(), query: q, limit: 50}
	if q.Has("limit") {
		req.limit, err = strconv.Atoi(q.Get("limit"))
	}
	if err != nil || req.limit < 1 || req.limit > 200 {
		v1Failure(w, v1Bad("limit must be an integer from 1 to 200."))
		return
	}
	if q.Has("offset") {
		req.offset, err = strconv.Atoi(q.Get("offset"))
	}
	if err != nil || req.offset < 0 || req.offset > 2147483647 {
		v1Failure(w, v1Bad("offset must be an integer from 0 to 2147483647."))
		return
	}
	db, err := sql.Open("sqlite3", "file:"+a.dbPath+"?mode=ro&_busy_timeout=2000")
	if err != nil {
		v1Failure(w, err)
		return
	}
	defer db.Close()
	if r.URL.Path == v1ExportPath {
		a.exportCache.serve(w, req, db)
		return
	}
	req.db, err = db.BeginTx(r.Context(), nil)
	if err != nil {
		v1Failure(w, err)
		return
	}
	result, err := endpoint.load(req)
	req.db.Rollback()
	if err != nil {
		v1Failure(w, err)
		return
	}
	body, err := json.Marshal(result)
	if err != nil {
		v1Failure(w, err)
		return
	}
	tag := fmt.Sprintf(`"%x"`, sha256.Sum256(body))
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "public, max-age=60")
	w.Header().Set("ETag", tag)
	for _, candidate := range strings.Split(r.Header.Get("If-None-Match"), ",") {
		candidate = strings.TrimPrefix(strings.TrimSpace(candidate), "W/")
		if candidate == tag || candidate == "*" {
			w.WriteHeader(http.StatusNotModified)
			return
		}
	}
	w.Header().Set("Content-Length", strconv.Itoa(len(body)))
	if r.Method == http.MethodGet {
		_, _ = w.Write(body)
	}
}

func serveV1Docs(w http.ResponseWriter, r *http.Request) {
	if r.Method != "GET" && r.Method != "HEAD" {
		w.Header().Set("Allow", "GET, HEAD")
		w.WriteHeader(405)
		return
	}
	// Keep the proxy's deployment prefix in the browser.
	if r.URL.Path == "/api/v1/" {
		w.Header().Set("Location", "../v1")
		w.WriteHeader(http.StatusPermanentRedirect)
		return
	}
	file, kind := "web/api.html", "text/html; charset=utf-8"
	if r.URL.Path == "/api/v1/openapi.json" {
		file, kind = "web/openapi.json", "application/json; charset=utf-8"
		v1Headers(w)
	}
	body, err := embeddedFiles.ReadFile(file)
	if err != nil {
		v1Failure(w, err)
		return
	}
	w.Header().Set("Content-Type", kind)
	w.Header().Set("Cache-Control", "public, max-age=60")
	if r.Method == "GET" {
		_, _ = w.Write(body)
	}
}

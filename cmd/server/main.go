package main

import (
	"braacketreplacement/internal/colley"
	"braacketreplacement/internal/elo"
	"braacketreplacement/internal/reconcile"
	"braacketreplacement/internal/regions"
	"braacketreplacement/internal/savedrankings"
	"braacketreplacement/internal/synccore"
	"braacketreplacement/internal/trueskill"
	"context"
	"database/sql"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io/fs"
	"log"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	_ "github.com/mattn/go-sqlite3"
)

//go:embed all:web
var embeddedFiles embed.FS

type app struct {
	oor               oorPreviews
	exportCache       v1ExportCache
	dbPath            string
	addr              string
	leagueSlug        string
	cookieJarPath     string
	cache             rankingCache
	nightlyParry      bool
	syncMu            sync.Mutex
	sharedSync        *sync.Mutex
	syncRunnerFactory func() (syncRunner, error)
}

type syncRunner interface {
	Discover() (int, error)
	Run() error
	SyncEvent(idOrURL string, force bool) error
	ResetEvent(idOrURL string) error
	RequeueEvent(idOrURL string) error
}

type overviewResponse struct {
	LeagueSlug          string `json:"leagueSlug"`
	ImportedTournaments int    `json:"importedTournaments"`
	Players             int    `json:"players"`
	Matches             int    `json:"matches"`
	LatestTournament    string `json:"latestTournament"`
	LatestDate          string `json:"latestDate"`
}

type playerSearchResult struct {
	CanonicalPlayerID      int    `json:"canonicalPlayerId"`
	Name                   string `json:"name"`
	BraacketLeaguePlayerID string `json:"braacketLeaguePlayerId,omitempty"`
	RegionSlug             string `json:"regionSlug,omitempty"`
	RegionName             string `json:"regionName,omitempty"`
	Tournaments            int    `json:"tournaments"`
	Matches                int    `json:"matches"`
}

type regionResponse struct {
	Slug        string `json:"slug"`
	Name        string `json:"name"`
	PlayerCount int    `json:"playerCount"`
}

type rankingResponse struct {
	Doubles               json.RawMessage `json:"doubles,omitempty"`
	DoublesMinTournaments int             `json:"doublesMinTournaments,omitempty"`
	System                string          `json:"system"`
	Status                string          `json:"status"`
	Message               string          `json:"message,omitempty"`
	StartDate             string          `json:"startDate"`
	EndDate               string          `json:"endDate"`
	MinTournaments        int             `json:"minTournaments"`
	TournamentNameLike    string          `json:"tournamentNameLike,omitempty"`
	Limit                 int             `json:"limit,omitempty"`
	Offset                int             `json:"offset,omitempty"`
	ReturnedPlayers       int             `json:"returnedPlayers,omitempty"`
	TotalPlayers          int             `json:"totalPlayers,omitempty"`
	IncludeRecords        bool            `json:"includeRecords"`
	GeneratedAt           string          `json:"generatedAt"`
	Source                string          `json:"source,omitempty"`
	SavedRankingID        int             `json:"savedRankingId,omitempty"`
	SavedRankingName      string          `json:"savedRankingName,omitempty"`
	SavedAt               string          `json:"savedAt,omitempty"`
	Players               interface{}     `json:"players"`
}

type playerEventBracketResponse struct {
	TournamentID int    `json:"tournamentId"`
	BraacketID   string `json:"braacketId,omitempty"`
	Name         string `json:"name"`
	URL          string `json:"url,omitempty"`
	Entrants     int    `json:"entrants"`
}

type playerEventGroupResponse struct {
	EventDate    string                       `json:"eventDate"`
	EventName    string                       `json:"eventName"`
	BracketCount int                          `json:"bracketCount"`
	Brackets     []playerEventBracketResponse `json:"brackets"`
}

type playerEventsResponse struct {
	PlayerID            int                        `json:"playerId"`
	PlayerName          string                     `json:"playerName"`
	StartDate           string                     `json:"startDate"`
	EndDate             string                     `json:"endDate"`
	TournamentNameLike  string                     `json:"tournamentNameLike,omitempty"`
	TotalEvents         int                        `json:"totalEvents"`
	TotalBracketEntries int                        `json:"totalBracketEntries"`
	Events              []playerEventGroupResponse `json:"events"`
}

type rankingQuery struct {
	System             string
	StartDate          string
	EndDate            string
	MinTournaments     int
	TournamentNameLike string
	Limit              int
	Offset             int
	IncludeRecords     bool
}

type syncRunResponse struct {
	ID              int    `json:"id"`
	Mode            string `json:"mode"`
	Status          string `json:"status"`
	StartedAt       string `json:"startedAt"`
	FinishedAt      string `json:"finishedAt,omitempty"`
	DiscoveredCount int    `json:"discoveredCount"`
	ImportedCount   int    `json:"importedCount"`
	FailedCount     int    `json:"failedCount"`
	SkippedCount    int    `json:"skippedCount"`
	Summary         string `json:"summary,omitempty"`
}

type syncQueueStateCountResponse struct {
	State string `json:"state"`
	Count int    `json:"count"`
}

type syncTournamentResponse struct {
	ID               int    `json:"id"`
	BraacketID       string `json:"braacketId"`
	URL              string `json:"url"`
	LeagueSlug       string `json:"leagueSlug"`
	Name             string `json:"name,omitempty"`
	DateText         string `json:"dateText,omitempty"`
	TournamentDate   string `json:"tournamentDate,omitempty"`
	QueueState       string `json:"queueState"`
	RetryCount       int    `json:"retryCount"`
	NextRetryAt      string `json:"nextRetryAt,omitempty"`
	LastAttemptedAt  string `json:"lastAttemptedAt,omitempty"`
	LastImportedAt   string `json:"lastImportedAt,omitempty"`
	LastErrorClass   string `json:"lastErrorClass,omitempty"`
	LastErrorMessage string `json:"lastErrorMessage,omitempty"`
	CurrentAttemptID int    `json:"currentAttemptId,omitempty"`
	PlayerCount      int    `json:"playerCount"`
	MatchCount       int    `json:"matchCount"`
}

type syncAttemptResponse struct {
	ID           int    `json:"id"`
	RunID        int    `json:"runId"`
	Status       string `json:"status"`
	StartedAt    string `json:"startedAt"`
	FinishedAt   string `json:"finishedAt,omitempty"`
	ErrorClass   string `json:"errorClass,omitempty"`
	ErrorMessage string `json:"errorMessage,omitempty"`
	RetryCount   int    `json:"retryCount"`
	RequestCount int    `json:"requestCount"`
	PagesFetched int    `json:"pagesFetched"`
	HTTPStatuses string `json:"httpStatuses,omitempty"`
	DurationMS   int    `json:"durationMs"`
	Retryable    bool   `json:"retryable"`
}

type syncSourcePageResponse struct {
	ID           int    `json:"id"`
	RunID        int    `json:"runId"`
	TournamentID int    `json:"tournamentId"`
	AttemptID    int    `json:"attemptId,omitempty"`
	URL          string `json:"url"`
	PageType     string `json:"pageType"`
	HTTPStatus   int    `json:"httpStatus,omitempty"`
	ContentHash  string `json:"contentHash,omitempty"`
	FetchedAt    string `json:"fetchedAt"`
	AntiBotClass string `json:"antiBotClass,omitempty"`
	ErrorMessage string `json:"errorMessage,omitempty"`
}

type syncSourcePageDetailResponse struct {
	syncSourcePageResponse
	HTML        string `json:"html"`
	HTMLPreview string `json:"htmlPreview"`
}

type reconcileGroupResponse struct {
	NormalizedName string                           `json:"normalizedName"`
	Players        []reconcilePlayerSummaryResponse `json:"players"`
}

type reconcilePlayerSummaryResponse struct {
	CanonicalPlayerID      int    `json:"canonicalPlayerId"`
	CanonicalName          string `json:"canonicalName"`
	BraacketLeaguePlayerID string `json:"braacketLeaguePlayerId,omitempty"`
	Name                   string `json:"name"`
	Tournaments            int    `json:"tournaments"`
	Matches                int    `json:"matches"`
}

type reconcileRepairResultResponse struct {
	NormalizedName              string   `json:"normalizedName"`
	TargetCanonicalPlayerID     int      `json:"targetCanonicalPlayerID"`
	MergedCanonicalPlayerIDs    []int    `json:"mergedCanonicalPlayerIDs"`
	AliasValuesCreated          []string `json:"aliasValuesCreated"`
	TournamentPlayerRowsUpdated int      `json:"tournamentPlayerRowsUpdated"`
}

type rankingCache struct {
	mu    sync.RWMutex
	items map[string]cachedRankingResult
}

type cachedRankingResult struct {
	generatedAt time.Time
	players     []map[string]interface{}
}

func main() {
	wd, err := os.Getwd()
	if err != nil {
		log.Fatal(err)
	}

	dbPath := envOrDefault("BRAACKET_DB_PATH", filepath.Join(wd, "data", "braacket.sqlite"))
	auth, err := loadAdminAuth(envOrDefault("TOURKNEE_ADMIN_PASSWORD_FILE", filepath.Join(filepath.Dir(dbPath), "admin.htpasswd")))
	if err != nil {
		log.Fatal(err)
	}
	if !auth.configured {
		log.Print("Admin access disabled: no admin credentials configured")
	}
	primary := envOrDefault("BRAACKET_LEAGUE_SLUG", "comelee")
	var lock sync.Mutex
	handlers := map[string]http.Handler{}
	var nightly []*app
	for _, slug := range []string{primary, "comeleeammy"} {
		if handlers[slug] != nil {
			continue
		}
		server := &app{
			dbPath:     dbPath,
			addr:       envOrDefault("BRAACKET_SERVER_ADDR", ":8080"),
			leagueSlug: slug, sharedSync: &lock,
			nightlyParry:  os.Getenv("TOURKNEE_NIGHTLY_PARRY") == "1",
			cookieJarPath: envOrDefault("BRAACKET_COOKIE_JAR_PATH", filepath.Join(wd, "data", "braacket-cookies.json")),
			cache: rankingCache{
				items: map[string]cachedRankingResult{},
			},
		}

		// Complete migrations before concurrent requests or nightly jobs can start.
		if len(handlers) == 0 {
			repo, err := openSyncRepo(server.dbPath, slug)
			if err != nil {
				log.Fatal(err)
			}
			repo.Close()
			saved, err := openSavedRankingService(server.dbPath, slug)
			if err != nil {
				log.Fatal(err)
			}
			saved.Close()
		}
		if err := server.backfillRankingVariants(); err != nil {
			log.Printf("Backfill ranking variants (%s): %v", slug, err)
		}
		handlers[slug] = server.routes()
		if server.nightlyParry {
			nightly = append(nightly, server)
		}
	}
	if len(nightly) > 0 {
		mountainTime, err := time.LoadLocation("America/Denver")
		if err != nil {
			log.Fatal(err)
		}
		go runNightlyParry(mountainTime, nightly)
	}
	addr := envOrDefault("BRAACKET_SERVER_ADDR", ":8080")
	log.Printf("tourknee server listening on %s", addr)
	log.Fatal(http.ListenAndServe(addr, requestLogMiddleware(auth.protect(leagueRouter(primary, handlers)))))
}

func leagueRouter(primary string, handlers map[string]http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		slug := r.URL.Query().Get("league")
		if slug == "" {
			slug = primary
		}
		handler := handlers[slug]
		if handler == nil {
			if _, ok := publicV1[r.URL.Path]; ok {
				v1Headers(w)
				v1Failure(w, v1Missing("Unknown league."))
				return
			}
			http.Error(w, "Unknown league", http.StatusNotFound)
			return
		}
		handler.ServeHTTP(w, r)
	})
}

func (a *app) league() string {
	if a.leagueSlug == "" {
		return "comelee"
	}
	return a.leagueSlug
}

func (a *app) syncLock() *sync.Mutex {
	if a.sharedSync != nil {
		return a.sharedSync
	}
	return &a.syncMu
}

func (server *app) routes() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/api/v1", serveV1Docs)
	mux.HandleFunc("/api/v1/{$}", serveV1Docs)
	mux.HandleFunc("/api/v1/openapi.json", serveV1Docs)
	for path := range publicV1 {
		mux.HandleFunc(path, server.handleV1)
	}
	mux.HandleFunc("/api/health", server.handleHealth)
	mux.HandleFunc("/api/league-settings", server.handleLeagueSettings)
	mux.HandleFunc("/api/overview", server.handleOverview)
	mux.HandleFunc("/api/players", server.handlePlayers)
	mux.HandleFunc("/api/ranking-players", server.handleRankingPlayers)
	mux.HandleFunc("/api/regions", server.handleRegions)
	mux.HandleFunc("/api/regions/assign", server.handleAssignRegion)
	mux.HandleFunc("/api/regions/unassign", server.handleUnassignRegion)
	mux.HandleFunc("/api/regions/delete", server.handleDeleteRegion)
	mux.HandleFunc("/api/player-events", server.handlePlayerEvents)
	mux.HandleFunc("/api/matchup-events", server.handleMatchupEvents)
	mux.HandleFunc("/api/oor", server.handleOOR)
	mux.HandleFunc("/api/attendance", server.handleAttendance)
	mux.HandleFunc("/api/rankings", server.handleRankings)
	mux.HandleFunc("/api/doubles-rankings", server.handleDoubles)
	mux.HandleFunc("/api/doubles-history", server.handleDoublesHistory)
	mux.HandleFunc("/api/saved-rankings", server.handleSavedRankings)
	mux.HandleFunc("/api/saved-rankings/", server.handleSavedRankingByID)
	mux.HandleFunc("/api/sync/summary", server.handleSyncSummary)
	mux.HandleFunc("/api/sync/runs", server.handleSyncRuns)
	mux.HandleFunc("/api/sync/tournaments", server.handleSyncTournaments)
	mux.HandleFunc("/api/sync/tournament", server.handleSyncTournamentDetail)
	mux.HandleFunc("/api/sync/source-page", server.handleSyncSourcePageDetail)
	mux.HandleFunc("/api/sync/discover", server.handleSyncDiscover)
	mux.HandleFunc("/api/sync/parry-series", server.handleSyncParrySeries)
	mux.HandleFunc("/api/sync/parry-prefixes", server.handleParryPrefixes)
	mux.HandleFunc("/api/sync/run", server.handleSyncRun)
	mux.HandleFunc("/api/sync/discover-run", server.handleSyncDiscoverRun)
	mux.HandleFunc("/api/sync/requeue", server.handleSyncRequeue)
	mux.HandleFunc("/api/sync/reset", server.handleSyncReset)
	mux.HandleFunc("/api/sync/import", server.handleSyncImport)
	mux.HandleFunc("/api/reconcile/report", server.handleReconcileReport)
	mux.HandleFunc("/api/reconcile/fix-mixed-name-only", server.handleReconcileFixMixedNameOnly)
	mux.HandleFunc("/api/reconcile/fix-multiple-league-ids", server.handleReconcileFixMultipleLeagueIDs)
	mux.Handle("/", server.staticHandler())

	return mux
}

func (a *app) handleHealth(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]string{
		"status": "ok",
		"time":   time.Now().UTC().Format(time.RFC3339),
	})
}

func (a *app) handleOverview(w http.ResponseWriter, r *http.Request) {
	db, err := openAppDB(a.dbPath)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	defer db.Close()

	var response overviewResponse
	err = db.QueryRow(`
SELECT
  ?1 AS league_slug,
  COALESCE(SUM(CASE WHEN queue_state = 'imported' THEN 1 ELSE 0 END), 0) AS imported_tournaments,
  (SELECT COUNT(DISTINCT canonical_player_id) FROM tournament_players WHERE tournament_id IN (SELECT id FROM tournaments WHERE league_slug=?1)) AS players,
  (SELECT COUNT(*) FROM matches m JOIN tournament_players tp ON tp.id=m.player1_tournament_player_id JOIN tournaments t ON t.id=tp.tournament_id WHERE t.league_slug=?1) AS matches,
  COALESCE(
    (SELECT name
     FROM tournaments
     WHERE league_slug=?1 AND queue_state = 'imported'
     ORDER BY tournament_date DESC, id DESC
     LIMIT 1),
    ''
  ) AS latest_tournament,
  COALESCE(
    (SELECT tournament_date
     FROM tournaments
     WHERE league_slug=?1 AND queue_state = 'imported'
     ORDER BY tournament_date DESC, id DESC
     LIMIT 1),
    ''
  ) AS latest_date
FROM tournaments WHERE league_slug=?1`, a.league()).Scan(
		&response.LeagueSlug,
		&response.ImportedTournaments,
		&response.Players,
		&response.Matches,
		&response.LatestTournament,
		&response.LatestDate,
	)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, response)
}

// Public comparisons only need names, IDs and event counts for disambiguation.
func (a *app) handleRankingPlayers(w http.ResponseWriter, r *http.Request) {
	search := strings.TrimSpace(r.URL.Query().Get("search"))
	if search == "" {
		writeJSON(w, 200, map[string]any{"results": []any{}})
		return
	}
	db, err := openAppDB(a.dbPath)
	if err != nil {
		writeError(w, 500, err)
		return
	}
	defer db.Close()
	rows, err := db.Query(`SELECT p.id,p.name,count(distinct t.id)
 FROM players p JOIN tournament_players tp ON tp.canonical_player_id=p.id
 JOIN tournaments t ON t.id=tp.tournament_id AND t.league_slug=?
 WHERE instr(lower(p.name),lower(?))>0 GROUP BY p.id,p.name
 ORDER BY p.name=? COLLATE NOCASE DESC, instr(lower(p.name),lower(?))=1 DESC,3 DESC,p.name,p.id LIMIT 50`, a.league(), search, search, search)
	if err != nil {
		writeError(w, 500, err)
		return
	}
	defer rows.Close()
	type option struct {
		ID     int    `json:"canonicalPlayerId"`
		Name   string `json:"name"`
		Events int    `json:"tournaments"`
	}
	out := []option{}
	for rows.Next() {
		var p option
		if err := rows.Scan(&p.ID, &p.Name, &p.Events); err != nil {
			writeError(w, 500, err)
			return
		}
		out = append(out, p)
	}
	if err := rows.Err(); err != nil {
		writeError(w, 500, err)
		return
	}
	writeJSON(w, 200, map[string]any{"results": out})
}

func (a *app) handlePlayers(w http.ResponseWriter, r *http.Request) {
	limit := atoiSafe(r.URL.Query().Get("limit"))
	if limit < 1 || limit > 50 {
		limit = 15
	}

	search := strings.TrimSpace(r.URL.Query().Get("search"))
	searchPattern := "%"
	if search != "" {
		searchPattern = "%" + search + "%"
	}

	db, err := openAppDB(a.dbPath)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	defer db.Close()
	if err := regions.ApplySchema(db); err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}

	rows, err := db.Query(`SELECT
  p.id,
  p.name,
  p.braacket_league_player_id,
  r.slug,
  r.name,
  COUNT(DISTINCT tp.tournament_id) AS tournaments,
  COUNT(m.id) AS matches
FROM players p
JOIN tournament_players tp ON tp.canonical_player_id = p.id
JOIN tournaments t ON t.id=tp.tournament_id AND t.league_slug=?
LEFT JOIN player_region_assignments pra ON pra.canonical_player_id = p.id
LEFT JOIN regions r ON r.id = pra.region_id
LEFT JOIN matches m
  ON m.player1_tournament_player_id = tp.id
  OR m.player2_tournament_player_id = tp.id
WHERE p.name LIKE ?
GROUP BY p.id, p.name, p.braacket_league_player_id, r.slug, r.name
ORDER BY CASE WHEN p.name = ? COLLATE NOCASE THEN 0 WHEN p.name LIKE ? THEN 1 ELSE 2 END,
 tournaments DESC, matches DESC, p.name ASC
LIMIT ?`, a.league(), searchPattern, search, search+"%", limit)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	defer rows.Close()

	results := []playerSearchResult{}
	for rows.Next() {
		var result playerSearchResult
		var leagueID sql.NullString
		var regionSlug sql.NullString
		var regionName sql.NullString
		if err := rows.Scan(
			&result.CanonicalPlayerID,
			&result.Name,
			&leagueID,
			&regionSlug,
			&regionName,
			&result.Tournaments,
			&result.Matches,
		); err != nil {
			writeError(w, http.StatusInternalServerError, err)
			return
		}
		if leagueID.Valid {
			result.BraacketLeaguePlayerID = leagueID.String
		}
		if regionSlug.Valid {
			result.RegionSlug = regionSlug.String
		}
		if regionName.Valid {
			result.RegionName = regionName.String
		}
		results = append(results, result)
	}
	if err := rows.Err(); err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}

	writeJSON(w, http.StatusOK, map[string]interface{}{
		"search":  search,
		"results": results,
	})
}

func (a *app) handleRegions(w http.ResponseWriter, r *http.Request) {
	db, err := openAppDB(a.dbPath)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	defer db.Close()
	if err := regions.ApplySchema(db); err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}

	service := regions.NewService(db)
	regionSlug := strings.TrimSpace(r.URL.Query().Get("region"))
	search := strings.TrimSpace(r.URL.Query().Get("search"))
	limit := atoiSafe(r.URL.Query().Get("limit"))

	if regionSlug != "" {
		players, err := service.ListRegionPlayers(regionSlug, search, limit)
		if err != nil {
			writeError(w, http.StatusInternalServerError, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]interface{}{
			"region":  regionSlug,
			"search":  search,
			"players": players,
		})
		return
	}

	rows, err := service.ListRegions()
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	response := make([]regionResponse, 0, len(rows))
	for _, row := range rows {
		response = append(response, regionResponse{
			Slug:        row.Slug,
			Name:        row.Name,
			PlayerCount: row.PlayerCount,
		})
	}
	writeJSON(w, http.StatusOK, map[string]interface{}{
		"regions": response,
	})
}

func (a *app) handleAssignRegion(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeError(w, http.StatusMethodNotAllowed, fmt.Errorf("method not allowed"))
		return
	}
	var request struct {
		PlayerID int    `json:"playerId"`
		Region   string `json:"region"`
		Name     string `json:"name"`
		Note     string `json:"note"`
	}
	if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	db, err := openAppDB(a.dbPath)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	defer db.Close()
	if err := regions.ApplySchema(db); err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	service := regions.NewService(db)
	if err := service.AssignPlayerRegion(request.PlayerID, request.Region, request.Name, request.Note); err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"status":   "ok",
		"playerId": request.PlayerID,
		"region":   request.Region,
	})
}

func (a *app) handleUnassignRegion(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeError(w, http.StatusMethodNotAllowed, fmt.Errorf("method not allowed"))
		return
	}
	var request struct {
		PlayerID int `json:"playerId"`
	}
	if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	db, err := openAppDB(a.dbPath)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	defer db.Close()
	if err := regions.ApplySchema(db); err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	service := regions.NewService(db)
	if err := service.RemovePlayerRegion(request.PlayerID); err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"status":   "ok",
		"playerId": request.PlayerID,
	})
}

func (a *app) handleDeleteRegion(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeError(w, http.StatusMethodNotAllowed, fmt.Errorf("method not allowed"))
		return
	}
	var request struct {
		Region string `json:"region"`
	}
	if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	db, err := openAppDB(a.dbPath)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	defer db.Close()
	if err := regions.ApplySchema(db); err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	service := regions.NewService(db)
	if err := service.DeleteRegion(request.Region); err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"status": "ok",
		"region": request.Region,
	})
}

func (a *app) handleRankings(w http.ResponseWriter, r *http.Request) {
	query, err := parseRankingQuery(r.URL.Query(), false)
	if err != nil {
		writeJSON(w, http.StatusNotImplemented, rankingResponse{
			System:             firstNonEmpty(strings.ToLower(strings.TrimSpace(r.URL.Query().Get("system"))), "colley"),
			Status:             "planned",
			Message:            "Unsupported ranking system. Available systems today are Colley, Elo, and TrueSkill.",
			StartDate:          defaultDate(r.URL.Query().Get("startDate"), time.Now().AddDate(0, -6, 0)),
			EndDate:            defaultDate(r.URL.Query().Get("endDate"), time.Now()),
			MinTournaments:     defaultMinTournaments(r.URL.Query().Get("minTournaments")),
			TournamentNameLike: strings.TrimSpace(r.URL.Query().Get("tournamentNameLike")),
			Limit:              defaultLimit(r.URL.Query().Get("limit")),
			Offset:             defaultOffset(r.URL.Query().Get("offset")),
			IncludeRecords:     parseBoolFlag(r.URL.Query().Get("includeRecords")),
			GeneratedAt:        time.Now().UTC().Format(time.RFC3339),
			Players:            []interface{}{},
		})
		return
	}

	fullPlayers, generatedAt, err := a.getRankingPlayers(query.System, query.StartDate, query.EndDate, query.MinTournaments, query.TournamentNameLike)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	response := a.buildRankingResponse(query, fullPlayers, generatedAt, "live", 0, "", "")
	if a.filterRankingPage(w, r, &response, fullPlayers) {
		writeJSON(w, 200, response)
	}
}

func (a *app) handlePlayerEvents(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeError(w, http.StatusMethodNotAllowed, fmt.Errorf("method not allowed"))
		return
	}

	playerID := atoiSafe(r.URL.Query().Get("playerId"))
	if playerID < 1 {
		writeError(w, http.StatusBadRequest, fmt.Errorf("playerId must be a positive integer"))
		return
	}

	startDate := defaultDate(r.URL.Query().Get("startDate"), time.Now().AddDate(0, -6, 0))
	endDate := defaultDate(r.URL.Query().Get("endDate"), time.Now())
	if !isDateValue(startDate) || !isDateValue(endDate) {
		writeError(w, http.StatusBadRequest, fmt.Errorf("startDate and endDate must be in YYYY-MM-DD format"))
		return
	}
	if startDate > endDate {
		writeError(w, http.StatusBadRequest, fmt.Errorf("startDate must be on or before endDate"))
		return
	}

	db, err := openAppDB(a.dbPath)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	defer db.Close()

	response, err := loadPlayerEvents(db, a.league(), playerID, startDate, endDate, strings.TrimSpace(r.URL.Query().Get("tournamentNameLike")))
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			writeError(w, http.StatusNotFound, fmt.Errorf("player not found"))
			return
		}
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, response)
}

func (a *app) handleSavedRankings(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		service, err := openSavedRankingService(a.dbPath, a.league())
		if err != nil {
			writeError(w, http.StatusInternalServerError, err)
			return
		}
		defer service.Close()
		items, err := service.List()
		if err != nil {
			writeError(w, http.StatusInternalServerError, err)
			return
		}
		if guestRead(r) {
			published := []map[string]any{}
			for _, item := range items {
				if item.IsDefault {
					published = append(published, map[string]any{"id": item.ID, "name": item.Name, "isDefault": true, "minTournaments": item.MinTournaments})
				}
			}
			writeJSON(w, http.StatusOK, map[string]any{"savedRankings": published})
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"savedRankings": items, "nightlyParryEnabled": a.nightlyParry})
	case http.MethodPost:
		var request struct {
			Name string `json:"name"`
			rankingQuery
		}
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
			writeError(w, http.StatusBadRequest, err)
			return
		}
		if strings.TrimSpace(request.Name) == "" {
			writeError(w, http.StatusBadRequest, savedrankings.ErrInvalidName)
			return
		}
		query, err := normalizeRankingQuery(request.rankingQuery, true)
		if err != nil {
			writeError(w, http.StatusBadRequest, err)
			return
		}
		snapshot, err := a.computeSavedRankingSnapshot(query)
		if err != nil {
			writeError(w, http.StatusInternalServerError, err)
			return
		}
		service, err := openSavedRankingService(a.dbPath, a.league())
		if err != nil {
			writeError(w, http.StatusInternalServerError, err)
			return
		}
		defer service.Close()
		entry, err := service.Create(request.Name, savedrankings.Query{
			System:             query.System,
			StartDate:          query.StartDate,
			EndDate:            query.EndDate,
			MinTournaments:     query.MinTournaments,
			TournamentNameLike: query.TournamentNameLike,
		}, snapshot)
		if err != nil {
			status := http.StatusInternalServerError
			if errors.Is(err, savedrankings.ErrInvalidName) {
				status = http.StatusBadRequest
			}
			writeError(w, status, err)
			return
		}
		writeJSON(w, http.StatusCreated, map[string]any{
			"savedRanking": savedRankingResponse(entry),
			"snapshot":     a.savedSnapshotResponse(entry),
		})
	default:
		writeError(w, http.StatusMethodNotAllowed, fmt.Errorf("method not allowed"))
	}
}

func (a *app) handleSavedRankingByID(w http.ResponseWriter, r *http.Request) {
	service, err := openSavedRankingService(a.dbPath, a.league())
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	defer service.Close()

	path := strings.TrimPrefix(r.URL.Path, "/api/saved-rankings/")
	path = strings.Trim(path, "/")
	if path == "" {
		writeError(w, http.StatusNotFound, fmt.Errorf("saved ranking not found"))
		return
	}

	if strings.HasSuffix(path, "/auto-refresh") {
		if r.Method != http.MethodPost {
			writeError(w, 405, errors.New("method not allowed"))
			return
		}
		var request struct {
			Enabled *bool `json:"enabled"`
		}
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1024)).Decode(&request); err != nil || request.Enabled == nil {
			writeError(w, 400, errors.New("enabled must be a boolean"))
			return
		}
		if err := service.SetAutoRefresh(atoiSafe(strings.TrimSuffix(path, "/auto-refresh")), *request.Enabled); err != nil {
			a.writeSavedRankingError(w, err)
			return
		}
		writeJSON(w, 200, request)
		return
	}
	if strings.HasSuffix(path, "/refresh") {
		if r.Method != http.MethodPost {
			writeError(w, http.StatusMethodNotAllowed, fmt.Errorf("method not allowed"))
			return
		}
		id := atoiSafe(strings.TrimSuffix(path, "/refresh"))
		if id < 1 {
			writeError(w, http.StatusNotFound, fmt.Errorf("saved ranking not found"))
			return
		}
		entry, err := service.Get(id)
		if err != nil {
			a.writeSavedRankingError(w, err)
			return
		}
		snapshot, err := a.computeSavedRankingSnapshot(snapshotQuery(entry))
		if err != nil {
			writeError(w, http.StatusInternalServerError, err)
			return
		}
		if len(entry.Snapshot.Doubles) > 0 && len(snapshot.Doubles) == 0 {
			writeError(w, http.StatusServiceUnavailable, errors.New("Doubles data is unavailable. The saved snapshot has not changed."))
			return
		}
		updated, err := service.UpdateSnapshot(id, snapshot)
		if err != nil {
			a.writeSavedRankingError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"savedRanking": savedRankingResponse(updated),
			"snapshot":     a.savedSnapshotResponse(updated),
		})
		return
	}

	if strings.HasSuffix(path, "/default") {
		id := atoiSafe(strings.TrimSuffix(path, "/default"))
		if id < 1 {
			writeError(w, http.StatusNotFound, fmt.Errorf("saved ranking not found"))
			return
		}
		switch r.Method {
		case http.MethodPost:
			entry, err := service.SetDefault(id)
			if err != nil {
				a.writeSavedRankingError(w, err)
				return
			}
			writeJSON(w, http.StatusOK, map[string]any{
				"savedRanking": savedRankingResponse(entry),
			})
		case http.MethodDelete:
			entry, err := service.ClearDefault(id)
			if err != nil {
				a.writeSavedRankingError(w, err)
				return
			}
			writeJSON(w, http.StatusOK, map[string]any{
				"savedRanking": savedRankingResponse(entry),
			})
		default:
			writeError(w, http.StatusMethodNotAllowed, fmt.Errorf("method not allowed"))
		}
		return
	}

	id := atoiSafe(path)
	if id < 1 {
		writeError(w, http.StatusNotFound, fmt.Errorf("saved ranking not found"))
		return
	}

	switch r.Method {
	case http.MethodGet:
		entry, err := service.Get(id)
		if err != nil {
			a.writeSavedRankingError(w, err)
			return
		}
		if guestRead(r) && !entry.IsDefault {
			a.writeSavedRankingError(w, savedrankings.ErrNotFound)
			return
		}
		params := r.URL.Query()
		system := params.Get("system")
		if system == "" && guestRead(r) && entry.Snapshot.Variants["colley"] != nil {
			system = "colley"
		}
		if system != "" && system != entry.Query.System {
			variant := entry.Snapshot.Variants[system]
			if variant == nil {
				writeError(w, 404, errors.New("Ranking system unavailable for this snapshot."))
				return
			}
			entry.Snapshot = *variant
			entry.Query.System = system
		}
		snapshot := a.savedSnapshotResponse(entry)
		if params.Has("limit") || params.Has("offset") {
			snapshot.Limit = defaultLimit(params.Get("limit"))
			snapshot.Offset = defaultOffset(params.Get("offset"))
			snapshot.IncludeRecords = !params.Has("includeRecords") || parseBoolFlag(params.Get("includeRecords"))
			total := len(entry.Snapshot.Players)
			snapshot.Players = paginatePlayers(entry.Snapshot.Players, snapshot.Offset, snapshot.Limit, snapshot.IncludeRecords)
			snapshot.ReturnedPlayers = min(snapshot.Limit, max(0, total-snapshot.Offset))
			snapshot.TotalPlayers = total
		}
		if !a.filterRankingPage(w, r, &snapshot, entry.Snapshot.Players) {
			return
		}
		if guestRead(r) {
			writeJSON(w, 200, map[string]any{"snapshot": snapshot})
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"savedRanking": savedRankingResponse(entry),
			"snapshot":     snapshot,
		})
	case http.MethodDelete:
		err := service.Delete(id)
		if err != nil {
			a.writeSavedRankingError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"status": "ok", "id": id})
	default:
		writeError(w, http.StatusMethodNotAllowed, fmt.Errorf("method not allowed"))
	}
}

func (a *app) handleSyncSummary(w http.ResponseWriter, r *http.Request) {
	repo, err := openSyncRepo(a.dbPath, a.league())
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	defer repo.Close()

	counts, err := repo.ListQueueStateCounts()
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	runs, err := repo.ListRecentRuns(1)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}

	prefixes, err := repo.ListParrySeriesPrefixes(a.league())
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}

	responseCounts := make([]syncQueueStateCountResponse, 0, len(counts))
	total := 0
	for _, item := range counts {
		total += item.Count
		responseCounts = append(responseCounts, syncQueueStateCountResponse{
			State: item.State,
			Count: item.Count,
		})
	}

	response := map[string]any{
		"parrySeriesPrefixes": prefixes,
		"nightlyParryEnabled": a.nightlyParry,
		"queueStates":         responseCounts,
		"total":               total,
	}
	if len(runs) > 0 {
		response["latestRun"] = syncRunResponseFromRecord(runs[0])
	}
	writeJSON(w, http.StatusOK, response)
}

func (a *app) handleSyncRuns(w http.ResponseWriter, r *http.Request) {
	repo, err := openSyncRepo(a.dbPath, a.league())
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	defer repo.Close()

	limit := atoiSafe(r.URL.Query().Get("limit"))
	runs, err := repo.ListRecentRuns(limit)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}

	response := make([]syncRunResponse, 0, len(runs))
	for _, item := range runs {
		response = append(response, syncRunResponseFromRecord(item))
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"runs": response,
	})
}

func (a *app) handleSyncTournaments(w http.ResponseWriter, r *http.Request) {
	repo, err := openSyncRepo(a.dbPath, a.league())
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	defer repo.Close()

	state := strings.TrimSpace(r.URL.Query().Get("state"))
	search := strings.TrimSpace(r.URL.Query().Get("search"))
	limit := atoiSafe(r.URL.Query().Get("limit"))
	rows, err := repo.ListTournamentSummaries(state, search, limit)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}

	response := make([]syncTournamentResponse, 0, len(rows))
	for _, item := range rows {
		response = append(response, syncTournamentResponse{
			ID:               item.ID,
			BraacketID:       item.BraacketID,
			URL:              item.URL,
			LeagueSlug:       item.LeagueSlug,
			Name:             item.Name,
			DateText:         item.DateText,
			TournamentDate:   item.TournamentDate,
			QueueState:       item.QueueState,
			RetryCount:       item.RetryCount,
			NextRetryAt:      item.NextRetryAt,
			LastAttemptedAt:  item.LastAttemptedAt,
			LastImportedAt:   item.LastImportedAt,
			LastErrorClass:   item.LastErrorClass,
			LastErrorMessage: item.LastErrorMessage,
			CurrentAttemptID: item.CurrentAttemptID,
			PlayerCount:      item.PlayerCount,
			MatchCount:       item.MatchCount,
		})
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"state":       state,
		"search":      search,
		"tournaments": response,
	})
}

func (a *app) handleSyncTournamentDetail(w http.ResponseWriter, r *http.Request) {
	repo, err := openSyncRepo(a.dbPath, a.league())
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	defer repo.Close()

	braacketID := strings.TrimSpace(r.URL.Query().Get("braacketId"))
	if braacketID == "" {
		writeError(w, http.StatusBadRequest, fmt.Errorf("missing braacketId"))
		return
	}

	tournament, err := repo.GetTournamentSummaryByBraacketID(braacketID)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			writeError(w, http.StatusNotFound, err)
			return
		}
		writeError(w, http.StatusInternalServerError, err)
		return
	}

	attempts, err := repo.ListTournamentAttempts(tournament.ID, 10)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	sourcePages, err := repo.ListTournamentSourcePages(tournament.ID, 20)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}

	attemptResponse := make([]syncAttemptResponse, 0, len(attempts))
	for _, item := range attempts {
		attemptResponse = append(attemptResponse, syncAttemptResponse{
			ID:           item.ID,
			RunID:        item.RunID,
			Status:       item.Status,
			StartedAt:    item.StartedAt,
			FinishedAt:   item.FinishedAt,
			ErrorClass:   item.ErrorClass,
			ErrorMessage: item.ErrorMessage,
			RetryCount:   item.RetryCount,
			RequestCount: item.RequestCount,
			PagesFetched: item.PagesFetched,
			HTTPStatuses: item.HTTPStatuses,
			DurationMS:   item.DurationMS,
			Retryable:    item.Retryable,
		})
	}

	sourcePageResponse := make([]syncSourcePageResponse, 0, len(sourcePages))
	for _, item := range sourcePages {
		sourcePageResponse = append(sourcePageResponse, syncSourcePageResponse{
			ID:           item.ID,
			RunID:        item.RunID,
			TournamentID: item.TournamentID,
			AttemptID:    item.AttemptID,
			URL:          item.URL,
			PageType:     item.PageType,
			HTTPStatus:   item.HTTPStatus,
			ContentHash:  item.ContentHash,
			FetchedAt:    item.FetchedAt,
			AntiBotClass: item.AntiBotClass,
			ErrorMessage: item.ErrorMessage,
		})
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"tournament": syncTournamentResponse{
			ID:               tournament.ID,
			BraacketID:       tournament.BraacketID,
			URL:              tournament.URL,
			LeagueSlug:       tournament.LeagueSlug,
			Name:             tournament.Name,
			DateText:         tournament.DateText,
			TournamentDate:   tournament.TournamentDate,
			QueueState:       tournament.QueueState,
			RetryCount:       tournament.RetryCount,
			NextRetryAt:      tournament.NextRetryAt,
			LastAttemptedAt:  tournament.LastAttemptedAt,
			LastImportedAt:   tournament.LastImportedAt,
			LastErrorClass:   tournament.LastErrorClass,
			LastErrorMessage: tournament.LastErrorMessage,
			CurrentAttemptID: tournament.CurrentAttemptID,
			PlayerCount:      tournament.PlayerCount,
			MatchCount:       tournament.MatchCount,
		},
		"attempts":    attemptResponse,
		"sourcePages": sourcePageResponse,
	})
}

func (a *app) handleSyncSourcePageDetail(w http.ResponseWriter, r *http.Request) {
	repo, err := openSyncRepo(a.dbPath, a.league())
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	defer repo.Close()

	sourcePageID := atoiSafe(r.URL.Query().Get("id"))
	if sourcePageID < 1 {
		writeError(w, http.StatusBadRequest, fmt.Errorf("missing source page id"))
		return
	}

	sourcePage, err := repo.GetSourcePageDetail(sourcePageID)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			writeError(w, http.StatusNotFound, err)
			return
		}
		writeError(w, http.StatusInternalServerError, err)
		return
	}

	writeJSON(w, http.StatusOK, syncSourcePageDetailResponse{
		syncSourcePageResponse: syncSourcePageResponse{
			ID:           sourcePage.ID,
			RunID:        sourcePage.RunID,
			TournamentID: sourcePage.TournamentID,
			AttemptID:    sourcePage.AttemptID,
			URL:          sourcePage.URL,
			PageType:     sourcePage.PageType,
			HTTPStatus:   sourcePage.HTTPStatus,
			ContentHash:  sourcePage.ContentHash,
			FetchedAt:    sourcePage.FetchedAt,
			AntiBotClass: sourcePage.AntiBotClass,
			ErrorMessage: sourcePage.ErrorMessage,
		},
		HTML:        sourcePage.HTML,
		HTMLPreview: trimmedPreview(sourcePage.HTML, 4000),
	})
}

func (a *app) handleSyncRequeue(w http.ResponseWriter, r *http.Request) {
	a.handleSyncAction(w, r, "requeue", func(runner syncRunner, target string, force bool) error {
		return runner.RequeueEvent(target)
	})
}

func (a *app) handleSyncDiscover(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeError(w, http.StatusMethodNotAllowed, fmt.Errorf("method not allowed"))
		return
	}
	a.syncLock().Lock()
	defer a.syncLock().Unlock()
	runner, err := a.newSyncRunner()
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	discoveredCount, err := runner.Discover()
	if err != nil {
		writeError(w, http.StatusBadGateway, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"status":          "ok",
		"action":          "discover",
		"discoveredCount": discoveredCount,
		"summary":         fmt.Sprintf("Discovered %d tournament(s)", discoveredCount),
	})
}

func (a *app) handleParryPrefixes(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost && r.Method != http.MethodDelete {
		writeError(w, http.StatusMethodNotAllowed, fmt.Errorf("method not allowed"))
		return
	}
	var value string
	if r.Method == http.MethodPost {
		var request struct {
			Value string `json:"value"`
		}
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&request); err != nil {
			writeError(w, http.StatusBadRequest, fmt.Errorf("enter a Parry event URL or an existing prefix"))
			return
		}
		value = strings.TrimSpace(request.Value)
	} else {
		value = strings.ToLower(strings.TrimSpace(r.URL.Query().Get("prefix")))
	}
	if value == "" {
		writeError(w, http.StatusBadRequest, fmt.Errorf("enter a Parry event URL or an existing prefix"))
		return
	}

	a.syncLock().Lock()
	defer a.syncLock().Unlock()
	runner, err := a.newManagedSyncRunner()
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	defer runner.repo.Close()

	var prefix string
	if r.Method == http.MethodPost && strings.Contains(value, "/") {
		prefix, err = runner.service.TrackParryEvent(value)
	} else {
		prefix = strings.ToLower(value)
		err = runner.repo.SetParrySeriesEnabled(prefix, r.Method == http.MethodPost)
	}
	if err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	prefixes, err := runner.repo.ListParrySeriesPrefixes(a.league())
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"prefix": prefix, "parrySeriesPrefixes": prefixes})
}

func (a *app) handleSyncParrySeries(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeError(w, http.StatusMethodNotAllowed, fmt.Errorf("method not allowed"))
		return
	}
	a.syncLock().Lock()
	defer a.syncLock().Unlock()

	runner, err := a.newManagedSyncRunner()
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	defer runner.repo.Close()

	imported, importErr := a.importSeriesLocked(runner)
	refreshed, refreshErr := a.refreshRankingsLocked(false)
	if err := errors.Join(importErr, refreshErr); err != nil {
		writeError(w, http.StatusBadGateway, fmt.Errorf("Imported %d Parry event(s). Sync reported errors: %w", imported, err))
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"status":        "ok",
		"action":        "parry-series",
		"importedCount": imported,
		"summary":       fmt.Sprintf("Imported %d Parry event(s). Refreshed %d snapshot(s).", imported, refreshed),
	})
}

func (a *app) handleSyncRun(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeError(w, http.StatusMethodNotAllowed, fmt.Errorf("method not allowed"))
		return
	}
	a.syncLock().Lock()
	defer a.syncLock().Unlock()
	runner, err := a.newSyncRunner()
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	if err := runner.Run(); err != nil {
		writeError(w, http.StatusBadGateway, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"status":  "ok",
		"action":  "run",
		"summary": "Queue sync completed.",
	})
}

func (a *app) handleSyncDiscoverRun(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeError(w, http.StatusMethodNotAllowed, fmt.Errorf("method not allowed"))
		return
	}
	a.syncLock().Lock()
	defer a.syncLock().Unlock()
	runner, err := a.newSyncRunner()
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	discoveredCount, err := runner.Discover()
	if err != nil {
		writeError(w, http.StatusBadGateway, err)
		return
	}
	if err := runner.Run(); err != nil {
		writeError(w, http.StatusBadGateway, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"status":          "ok",
		"action":          "discover-run",
		"discoveredCount": discoveredCount,
		"summary":         fmt.Sprintf("Discovered %d tournament(s) and completed queue sync.", discoveredCount),
	})
}

func (a *app) handleSyncReset(w http.ResponseWriter, r *http.Request) {
	a.handleSyncAction(w, r, "reset", func(runner syncRunner, target string, force bool) error {
		return runner.ResetEvent(target)
	})
}

func (a *app) handleSyncImport(w http.ResponseWriter, r *http.Request) {
	a.handleSyncAction(w, r, "import", func(runner syncRunner, target string, force bool) error {
		return runner.SyncEvent(target, force)
	})
}

func (a *app) handleReconcileReport(w http.ResponseWriter, r *http.Request) {
	db, err := openReconcileDB(a.dbPath)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	defer db.Close()

	limit := atoiSafe(r.URL.Query().Get("limit"))
	if limit < 1 || limit > 200 {
		limit = 50
	}
	report, err := reconcile.NewService(db).BuildIdentityReport(limit)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"multipleLeagueIds":      reconcileGroupsResponse(report.MultipleLeagueIDs),
		"mixedLeagueAndNameOnly": reconcileGroupsResponse(report.MixedLeagueAndNameOnly),
	})
}

func (a *app) handleReconcileFixMixedNameOnly(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeError(w, http.StatusMethodNotAllowed, fmt.Errorf("method not allowed"))
		return
	}
	var request struct {
		Name               string `json:"name"`
		AllowPlayedMatches bool   `json:"allowPlayedMatches"`
	}
	if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	db, err := openReconcileDB(a.dbPath)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	defer db.Close()
	result, err := reconcile.NewService(db).FixMixedLeagueAndNameOnlyWithOptions(request.Name, reconcile.MixedNameOnlyOptions{AllowPlayedMatches: request.AllowPlayedMatches})
	if err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"status": "ok",
		"result": reconcileRepairResult(result),
	})
}

func (a *app) handleReconcileFixMultipleLeagueIDs(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeError(w, http.StatusMethodNotAllowed, fmt.Errorf("method not allowed"))
		return
	}
	var request struct {
		Name         string `json:"name"`
		KeepLeagueID string `json:"keepLeagueId"`
	}
	if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	db, err := openReconcileDB(a.dbPath)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	defer db.Close()
	result, err := reconcile.NewService(db).FixMultipleLeagueIDs(request.Name, request.KeepLeagueID)
	if err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"status": "ok",
		"result": reconcileRepairResult(result),
	})
}

func (a *app) getRankingPlayers(system string, startDate string, endDate string, minTournaments int, tournamentNameLike string) ([]map[string]interface{}, time.Time, error) {
	cacheKey := strings.Join([]string{
		system,
		startDate,
		endDate,
		strconv.Itoa(minTournaments),
		tournamentNameLike,
	}, "::")

	a.cache.mu.RLock()
	cached, ok := a.cache.items[cacheKey]
	a.cache.mu.RUnlock()
	if ok {
		return cached.players, cached.generatedAt, nil
	}

	players, generatedAt, err := a.computeRankingPlayers(system, startDate, endDate, minTournaments, tournamentNameLike)
	if err != nil {
		return nil, time.Time{}, err
	}
	a.cache.mu.Lock()
	a.cache.items[cacheKey] = cachedRankingResult{
		generatedAt: generatedAt,
		players:     players,
	}
	a.cache.mu.Unlock()
	return players, generatedAt, nil
}

func (a *app) computeRankingPlayers(system string, startDate string, endDate string, minTournaments int, tournamentNameLike string) ([]map[string]interface{}, time.Time, error) {

	var (
		players []map[string]interface{}
		err     error
	)
	switch system {
	case "colley":
		players, err = colley.ComputeExport(a.dbPath, a.league(), startDate, endDate, minTournaments, tournamentNameLike)
	case "elo":
		players, err = elo.ComputeExport(a.dbPath, a.league(), startDate, endDate, minTournaments, tournamentNameLike)
	case "trueskill":
		players, err = trueskill.ComputeExport(a.dbPath, a.league(), startDate, endDate, minTournaments, tournamentNameLike)
	default:
		return nil, time.Time{}, fmt.Errorf("unsupported ranking system: %s", system)
	}
	if err != nil {
		return nil, time.Time{}, err
	}
	generatedAt := time.Now().UTC()
	return players, generatedAt, nil
}

func snapshotQuery(entry savedrankings.Entry) rankingQuery {
	return rankingQuery{
		System:             entry.Query.System,
		StartDate:          entry.Query.StartDate,
		EndDate:            entry.Query.EndDate,
		MinTournaments:     entry.Query.MinTournaments,
		TournamentNameLike: entry.Query.TournamentNameLike,
		IncludeRecords:     true,
		Limit:              50,
	}
}

func (a *app) computeSavedRankingSnapshot(query rankingQuery) (savedrankings.Snapshot, error) {
	a.syncLock().Lock()
	defer a.syncLock().Unlock()
	return a.computeSavedRankingSnapshotLocked(query)
}

func (a *app) computeSavedRankingSnapshotLocked(query rankingQuery) (savedrankings.Snapshot, error) {
	primary, err := a.captureSystem(query)
	if err != nil {
		return savedrankings.Snapshot{}, err
	}
	_, err = a.fillRankingVariants(query, &primary)
	return primary, err
}

// Store the selected admin system at the root for compatibility with Elo saves.
func (a *app) fillRankingVariants(query rankingQuery, primary *savedrankings.Snapshot) (bool, error) {
	changed := false
	for _, system := range []string{"colley", "trueskill"} {
		if system == primary.System || primary.Variants[system] != nil {
			continue
		}
		query.System = system
		variant, err := a.captureSystem(query)
		if err != nil {
			return false, err
		}
		if len(primary.Doubles) > 0 && len(variant.Doubles) == 0 {
			return false, fmt.Errorf("doubles unavailable for %s", system)
		}
		if primary.Variants == nil {
			primary.Variants = map[string]*savedrankings.Snapshot{}
		}
		primary.Variants[system] = &variant
		changed = true
	}
	return changed, nil
}

func (a *app) backfillRankingVariants() error {
	service, err := openSavedRankingService(a.dbPath, a.league())
	if err != nil {
		return err
	}
	defer service.Close()
	items, err := service.List()
	if err != nil {
		return err
	}
	for _, item := range items {
		entry, err := service.Get(item.ID)
		if err != nil {
			return err
		}
		query := snapshotQuery(entry)
		// A season may still have been in progress when its original board froze.
		// Preserve its displayed period but exclude events after the capture date.
		if captured, parseErr := time.Parse(time.RFC3339, item.GeneratedAt); parseErr == nil {
			cutoff := captured.UTC().Format(time.DateOnly)
			if cutoff >= query.StartDate && cutoff < query.EndDate {
				query.EndDate = cutoff
			}
		}
		changed, err := a.fillRankingVariants(query, &entry.Snapshot)
		if err != nil {
			return fmt.Errorf("snapshot %d: %w", item.ID, err)
		}
		if changed {
			for _, variant := range entry.Snapshot.Variants {
				variant.EndDate = entry.Query.EndDate
			}
			if err = service.AddVariants(entry); err != nil {
				return err
			}
		}
	}
	return nil
}

func (a *app) captureSystem(query rankingQuery) (savedrankings.Snapshot, error) {
	minimum := query.MinTournaments
	if a.league() != "comelee" {
		minimum = 0
	}
	doublesSystem := "colley"
	if query.System == "trueskill" {
		doublesSystem = "trueskill"
	}
	board, err := a.doublesForPeriod(context.Background(), query.StartDate, query.EndDate, query.TournamentNameLike, minimum, doublesSystem)
	if err != nil {
		return savedrankings.Snapshot{}, err
	}
	var frozen json.RawMessage
	if board != nil {
		frozen, err = json.Marshal(board)
		if err != nil {
			return savedrankings.Snapshot{}, err
		}
	}
	fullPlayers, generatedAt, err := a.computeRankingPlayers(query.System, query.StartDate, query.EndDate, query.MinTournaments, query.TournamentNameLike)
	if err != nil {
		return savedrankings.Snapshot{}, err
	}
	cacheKey := strings.Join([]string{
		query.System,
		query.StartDate,
		query.EndDate,
		strconv.Itoa(query.MinTournaments),
		query.TournamentNameLike,
	}, "::")
	a.cache.mu.Lock()
	a.cache.items[cacheKey] = cachedRankingResult{
		generatedAt: generatedAt,
		players:     fullPlayers,
	}
	a.cache.mu.Unlock()
	fullPage := paginatePlayers(fullPlayers, 0, len(fullPlayers), true)
	return savedrankings.Snapshot{
		Doubles: frozen, DoublesMinTournaments: minimum,
		System:             query.System,
		Status:             "ready",
		StartDate:          query.StartDate,
		EndDate:            query.EndDate,
		MinTournaments:     query.MinTournaments,
		TournamentNameLike: query.TournamentNameLike,
		ReturnedPlayers:    len(fullPage),
		TotalPlayers:       len(fullPage),
		IncludeRecords:     true,
		GeneratedAt:        generatedAt.Format(time.RFC3339),
		Players:            fullPage,
	}, nil
}

func loadPlayerEvents(db *sql.DB, league string, playerID int, startDate string, endDate string, tournamentNameLike string) (playerEventsResponse, error) {
	var playerName string
	if err := db.QueryRow(`SELECT name FROM players WHERE id = ?`, playerID).Scan(&playerName); err != nil {
		return playerEventsResponse{}, err
	}

	namePattern := buildTournamentNamePattern(tournamentNameLike)
	rows, err := db.Query(`
SELECT DISTINCT
  t.id,
  t.braacket_id,
  t.url,
  t.name,
  t.tournament_date,
  (SELECT COUNT(DISTINCT COALESCE('player:' || ep.canonical_player_id, 'entry:' || ep.id))
   FROM tournament_players ep WHERE ep.tournament_id = t.id),
  NOT (`+notDisqualified+`)
FROM tournament_players tp
JOIN tournaments t ON t.id = tp.tournament_id
WHERE tp.canonical_player_id = ? AND t.league_slug = ?
  AND t.queue_state = 'imported'
  AND t.tournament_date IS NOT NULL
  AND t.tournament_date >= ?
  AND t.tournament_date <= ?
  AND (? IS NULL OR t.name LIKE ?)
ORDER BY t.tournament_date DESC, t.id DESC`, playerID, league, startDate, endDate, namePattern, namePattern)
	if err != nil {
		return playerEventsResponse{}, err
	}
	defer rows.Close()

	type bracketRow struct {
		tournamentID   int
		braacketID     sql.NullString
		url            sql.NullString
		name           string
		tournamentDate string
		entrants       int
		disqualified   bool
	}

	events := []playerEventGroupResponse{}
	indexByKey := map[string]int{}
	disqualifiedEvents := map[string]bool{}
	totalBracketEntries := 0
	for rows.Next() {
		var row bracketRow
		if err := rows.Scan(&row.tournamentID, &row.braacketID, &row.url, &row.name, &row.tournamentDate, &row.entrants, &row.disqualified); err != nil {
			return playerEventsResponse{}, err
		}
		totalBracketEntries += 1

		eventKey := buildTournamentEventKey(row.tournamentDate, row.name)
		if row.disqualified {
			disqualifiedEvents[eventKey] = true
		}
		eventIndex, ok := indexByKey[eventKey]
		if !ok {
			events = append(events, playerEventGroupResponse{
				EventDate: row.tournamentDate,
				EventName: displayTournamentEventName(row.name),
				Brackets:  []playerEventBracketResponse{},
			})
			eventIndex = len(events) - 1
			indexByKey[eventKey] = eventIndex
		}

		displayName := displayTournamentEventName(row.name)
		if events[eventIndex].EventName == "" || len(displayName) < len(events[eventIndex].EventName) {
			events[eventIndex].EventName = displayName
		}
		events[eventIndex].Brackets = append(events[eventIndex].Brackets, playerEventBracketResponse{
			TournamentID: row.tournamentID,
			BraacketID:   row.braacketID.String,
			Name:         row.name,
			URL:          row.url.String,
			Entrants:     row.entrants,
		})
		events[eventIndex].BracketCount = len(events[eventIndex].Brackets)
	}
	if err := rows.Err(); err != nil {
		return playerEventsResponse{}, err
	}

	attended := events[:0]
	for _, event := range events {
		if disqualifiedEvents[buildTournamentEventKey(event.EventDate, event.EventName)] {
			totalBracketEntries -= event.BracketCount
			continue
		}
		attended = append(attended, event)
	}
	events = attended
	return playerEventsResponse{
		PlayerID:            playerID,
		PlayerName:          playerName,
		StartDate:           startDate,
		EndDate:             endDate,
		TournamentNameLike:  tournamentNameLike,
		TotalEvents:         len(events),
		TotalBracketEntries: totalBracketEntries,
		Events:              events,
	}, nil
}

func (a *app) buildRankingResponse(query rankingQuery, fullPlayers []map[string]interface{}, generatedAt time.Time, source string, savedRankingID int, savedRankingName string, savedAt string) rankingResponse {
	page := paginatePlayers(fullPlayers, query.Offset, query.Limit, query.IncludeRecords)
	return rankingResponse{
		System:             query.System,
		Status:             "ready",
		StartDate:          query.StartDate,
		EndDate:            query.EndDate,
		MinTournaments:     query.MinTournaments,
		TournamentNameLike: query.TournamentNameLike,
		Limit:              query.Limit,
		Offset:             query.Offset,
		ReturnedPlayers:    len(page),
		TotalPlayers:       len(fullPlayers),
		IncludeRecords:     query.IncludeRecords,
		GeneratedAt:        generatedAt.Format(time.RFC3339),
		Source:             source,
		SavedRankingID:     savedRankingID,
		SavedRankingName:   savedRankingName,
		SavedAt:            savedAt,
		Players:            page,
	}
}

func buildTournamentEventKey(tournamentDate string, tournamentName string) string {
	return tournamentDate + "::" + normalizeTournamentEventStem(tournamentName)
}

func displayTournamentEventName(tournamentName string) string {
	stem := tournamentName
	if split := strings.SplitN(tournamentName, " - ", 2); len(split) > 0 {
		stem = split[0]
	}
	return trimTournamentEventSuffix(strings.TrimSpace(stem))
}

func normalizeTournamentEventStem(tournamentName string) string {
	return strings.ToLower(displayTournamentEventName(tournamentName))
}

func trimTournamentEventSuffix(value string) string {
	trimmed := strings.TrimSpace(value)
	lower := strings.ToLower(trimmed)
	switch {
	case strings.HasSuffix(lower, " final"):
		return strings.TrimSpace(trimmed[:len(trimmed)-len(" final")])
	case strings.HasSuffix(lower, " regen"):
		return strings.TrimSpace(trimmed[:len(trimmed)-len(" regen")])
	default:
		return trimmed
	}
}

func (a *app) savedSnapshotResponse(entry savedrankings.Entry) rankingResponse {
	return rankingResponse{
		Doubles: entry.Snapshot.Doubles, DoublesMinTournaments: entry.Snapshot.DoublesMinTournaments,
		System:             entry.Snapshot.System,
		Status:             entry.Snapshot.Status,
		StartDate:          entry.Query.StartDate,
		EndDate:            entry.Query.EndDate,
		MinTournaments:     entry.Query.MinTournaments,
		TournamentNameLike: entry.Query.TournamentNameLike,
		Limit:              len(entry.Snapshot.Players),
		Offset:             0,
		ReturnedPlayers:    entry.Snapshot.ReturnedPlayers,
		TotalPlayers:       entry.Snapshot.TotalPlayers,
		IncludeRecords:     true,
		GeneratedAt:        entry.Snapshot.GeneratedAt,
		Source:             "saved",
		SavedRankingID:     entry.ID,
		SavedRankingName:   entry.Name,
		SavedAt:            entry.SavedAt,
		Players:            entry.Snapshot.Players,
	}
}

func savedRankingResponse(entry savedrankings.Entry) map[string]any {
	return map[string]any{
		"id":                    entry.ID,
		"doublesMinTournaments": entry.Snapshot.DoublesMinTournaments,
		"name":                  entry.Name,
		"system":                entry.Query.System,
		"startDate":             entry.Query.StartDate,
		"endDate":               entry.Query.EndDate,
		"minTournaments":        entry.Query.MinTournaments,
		"tournamentNameLike":    entry.Query.TournamentNameLike,
		"savedAt":               entry.SavedAt,
		"generatedAt":           entry.Snapshot.GeneratedAt,
		"totalPlayers":          entry.Snapshot.TotalPlayers,
		"isDefault":             entry.IsDefault,
		"autoRefresh":           entry.AutoRefresh,
	}
}

func (a *app) writeSavedRankingError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, savedrankings.ErrNotFound):
		writeError(w, http.StatusNotFound, err)
	case errors.Is(err, savedrankings.ErrInvalidName):
		writeError(w, http.StatusBadRequest, err)
	default:
		writeError(w, http.StatusInternalServerError, err)
	}
}

func (a *app) staticHandler() http.Handler {
	webFiles, err := fs.Sub(embeddedFiles, "web")
	if err != nil {
		panic(err)
	}
	fileServer := http.FileServer(http.FS(webFiles))
	indexHTML, err := fs.ReadFile(webFiles, "index.html")
	if err != nil {
		panic(err)
	}
	rankingHTML, err := fs.ReadFile(webFiles, "ranking.html")
	if err != nil {
		panic(err)
	}

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/api/") {
			http.NotFound(w, r)
			return
		}
		path := r.URL.Path
		if path == "/" || path == "" {
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			_, _ = w.Write(indexHTML)
			return
		}
		if path == "/ranking" || path == "/ranking/" || path == "/ranking.html" {
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			w.Header().Set("Cache-Control", "no-cache")
			page := a.publicRankingHTML(rankingHTML)
			if path == "/ranking/" {
				page = []byte(strings.Replace(string(page), "<head>", `<head><base href="../">`, 1))
			}
			_, _ = w.Write(page)
			return
		}
		if strings.Contains(filepath.Base(path), ".") {
			r.URL.Path = path
			fileServer.ServeHTTP(w, r)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write(indexHTML)
	})
}

// Link preview crawlers need metadata in the initial HTML response, before JS runs.
func (a *app) publicRankingHTML(page []byte) []byte {
	showPoints := a.league() != "comeleeammy"
	title := "CO Melee"
	if a.league() == "comeleeammy" {
		title = "CO Melee Amateur"
	}
	description := "View the latest " + title + " rankings, player records, and tournament results."
	db, err := sql.Open("sqlite3", "file:"+a.dbPath+"?mode=ro&_busy_timeout=1000")
	if err == nil {
		defer db.Close()
		if enabled, err := a.showAttendancePoints(db); err == nil {
			showPoints = enabled
		}
		if entry, err := savedrankings.NewService(db, a.league()).GetDefault(); err == nil {
			description = fmt.Sprintf("%s rankings • %s to %s • %d players.", strings.ToUpper(entry.Query.System), entry.Query.StartDate, entry.Query.EndDate, entry.Snapshot.TotalPlayers)
			leaders := []string{}
			for i, player := range entry.Snapshot.Players {
				if i >= 3 {
					break
				}
				if name, ok := player["name"].(string); ok && name != "" {
					leaders = append(leaders, fmt.Sprintf("%d. %s", i+1, name))
				}
			}
			if len(leaders) > 0 {
				description += "\n" + strings.Join(leaders, "\n")
			}
		}
	}
	title, description = html.EscapeString(title), html.EscapeString(description)
	metadata := fmt.Sprintf(`<title>%s</title>
    <meta name="description" content="%s" />
    <meta property="og:type" content="website" />
    <meta property="og:site_name" content="CO Melee" />
    <meta property="og:title" content="%s" />
    <meta property="og:description" content="%s" />
    <meta name="twitter:card" content="summary" />
    <meta name="twitter:title" content="%s" />
    <meta name="twitter:description" content="%s" />`, title, description, title, description, title, description)
	result := strings.Replace(string(page), "<title>Tourknee Rankings</title>", metadata, 1)
	if !showPoints {
		result = strings.Replace(result, `<body class="public-ranking-page">`, `<body class="public-ranking-page" data-hide-points>`, 1)
	}
	return []byte(result)
}

func requestLogMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		next.ServeHTTP(w, r)
		log.Printf("%s %s %s", r.Method, r.URL.Path, time.Since(start).Truncate(time.Millisecond))
	})
}

func writeJSON(w http.ResponseWriter, status int, value interface{}) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	encoder := json.NewEncoder(w)
	encoder.SetIndent("", "  ")
	_ = encoder.Encode(value)
}

func writeError(w http.ResponseWriter, status int, err error) {
	writeJSON(w, status, map[string]string{
		"error": err.Error(),
	})
}

func (a *app) handleSyncAction(w http.ResponseWriter, r *http.Request, action string, execute func(runner syncRunner, target string, force bool) error) {
	if r.Method != http.MethodPost {
		writeError(w, http.StatusMethodNotAllowed, fmt.Errorf("method not allowed"))
		return
	}

	var request struct {
		Target     string `json:"target"`
		BraacketID string `json:"braacketId"`
		URL        string `json:"url"`
		Force      bool   `json:"force"`
	}
	if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}

	target := strings.TrimSpace(request.Target)
	if target == "" {
		target = strings.TrimSpace(request.BraacketID)
	}
	if target == "" {
		target = strings.TrimSpace(request.URL)
	}
	if target == "" {
		writeError(w, http.StatusBadRequest, fmt.Errorf("missing target"))
		return
	}

	a.syncLock().Lock()
	defer a.syncLock().Unlock()
	runner, err := a.newSyncRunner()
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	if err := execute(runner, target, request.Force); err != nil {
		writeError(w, http.StatusBadGateway, err)
		return
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"status": "ok",
		"action": action,
		"target": target,
		"force":  request.Force,
	})
}

func openSyncRepo(dbPath, league string) (*synccore.Repository, error) {
	repo, err := synccore.Open(dbPath, league)
	if err != nil {
		return nil, err
	}
	if err := synccore.ApplySchema(repo); err != nil {
		_ = repo.Close()
		return nil, err
	}
	return repo, nil
}

func openReconcileDB(dbPath string) (*sql.DB, error) {
	repo, err := synccore.Open(dbPath, "")
	if err != nil {
		return nil, err
	}
	if err := synccore.ApplySchema(repo); err != nil {
		_ = repo.Close()
		return nil, err
	}
	if err := repo.Close(); err != nil {
		return nil, err
	}
	return openAppDB(dbPath)
}

func (a *app) newSyncRunner() (syncRunner, error) {
	if a.syncRunnerFactory != nil {
		return a.syncRunnerFactory()
	}
	return a.newManagedSyncRunner()
}

func (a *app) newManagedSyncRunner() (*managedSyncRunner, error) {
	leagueSlug := a.league()
	repo, err := synccore.Open(a.dbPath, leagueSlug)
	if err != nil {
		return nil, err
	}
	if err := synccore.ApplySchema(repo); err != nil {
		_ = repo.Close()
		return nil, err
	}
	client := &http.Client{Timeout: 45 * time.Second}
	policy := synccore.DefaultRetryPolicy()
	session := synccore.NewBrowserSession(a.cookieJarPath, defaultHeaderProfile(), policy, client)
	if err := session.Init(); err != nil {
		_ = repo.Close()
		return nil, err
	}
	return &managedSyncRunner{
		repo: repo,
		service: synccore.NewService(repo, session, synccore.SyncConfig{
			ListingURL:         fmt.Sprintf("https://braacket.com/league/%s/tournament", leagueSlug),
			DiscoverPageSize:   100,
			DiscoverMaxPages:   500,
			CookieJarPath:      a.cookieJarPath,
			HeaderProfile:      defaultHeaderProfile(),
			RetryPolicy:        policy,
			MaxTournamentRetry: policy.MaxTournamentRetries,
		}),
	}, nil
}

func openAppDB(dbPath string) (*sql.DB, error) {
	query := url.Values{}
	query.Set("_busy_timeout", "10000")
	query.Set("_journal_mode", "WAL")
	query.Set("_foreign_keys", "on")
	db, err := sql.Open("sqlite3", "file:"+dbPath+"?"+query.Encode())
	if err != nil {
		return nil, err
	}
	return db, nil
}

func openSavedRankingService(dbPath string, leagues ...string) (*savedrankings.Service, error) {
	db, err := openAppDB(dbPath)
	if err != nil {
		return nil, err
	}
	if err := savedrankings.ApplySchema(db); err != nil {
		_ = db.Close()
		return nil, err
	}
	return savedrankings.NewService(db, leagues...), nil
}

func atoiSafe(value string) int {
	number, err := strconv.Atoi(strings.TrimSpace(value))
	if err != nil {
		return 0
	}
	return number
}

func parseBoolFlag(value string) bool {
	switch strings.ToLower(strings.TrimSpace(value)) {
	case "1", "true", "yes", "on":
		return true
	default:
		return false
	}
}

func buildTournamentNamePattern(tournamentNameLike string) sql.NullString {
	trimmed := strings.TrimSpace(tournamentNameLike)
	if trimmed == "" {
		return sql.NullString{}
	}
	return sql.NullString{
		String: "%" + trimmed + "%",
		Valid:  true,
	}
}

func parseRankingQuery(values url.Values, strict bool) (rankingQuery, error) {
	return normalizeRankingQuery(rankingQuery{
		System:             strings.ToLower(strings.TrimSpace(values.Get("system"))),
		StartDate:          values.Get("startDate"),
		EndDate:            values.Get("endDate"),
		MinTournaments:     atoiSafe(values.Get("minTournaments")),
		TournamentNameLike: strings.TrimSpace(values.Get("tournamentNameLike")),
		Limit:              atoiSafe(values.Get("limit")),
		Offset:             atoiSafe(values.Get("offset")),
		IncludeRecords:     parseBoolFlag(values.Get("includeRecords")),
	}, strict)
}

func normalizeRankingQuery(query rankingQuery, strict bool) (rankingQuery, error) {
	if query.System == "" {
		query.System = "colley"
	}
	query.System = strings.ToLower(strings.TrimSpace(query.System))
	if query.System != "colley" && query.System != "elo" && query.System != "trueskill" {
		return rankingQuery{}, fmt.Errorf("unsupported ranking system: %s", query.System)
	}

	if strict {
		if strings.TrimSpace(query.StartDate) == "" || !isDateValue(query.StartDate) {
			return rankingQuery{}, fmt.Errorf("startDate must be in YYYY-MM-DD format")
		}
		if strings.TrimSpace(query.EndDate) == "" || !isDateValue(query.EndDate) {
			return rankingQuery{}, fmt.Errorf("endDate must be in YYYY-MM-DD format")
		}
	} else {
		query.StartDate = defaultDate(query.StartDate, time.Now().AddDate(0, -6, 0))
		query.EndDate = defaultDate(query.EndDate, time.Now())
	}
	if strict {
		query.StartDate = strings.TrimSpace(query.StartDate)
		query.EndDate = strings.TrimSpace(query.EndDate)
	}
	if query.MinTournaments < 1 {
		if strict {
			return rankingQuery{}, fmt.Errorf("minTournaments must be at least 1")
		}
		query.MinTournaments = 3
	}
	if query.Limit < 1 || query.Limit > 100 {
		query.Limit = 50
	}
	if query.Offset < 0 {
		query.Offset = 0
	}
	return query, nil
}

func isDateValue(value string) bool {
	_, err := time.Parse("2006-01-02", strings.TrimSpace(value))
	return err == nil
}

func firstNonEmpty(value string, fallback string) string {
	if strings.TrimSpace(value) == "" {
		return fallback
	}
	return value
}

func defaultMinTournaments(value string) int {
	min := atoiSafe(value)
	if min < 1 {
		return 3
	}
	return min
}

func defaultLimit(value string) int {
	limit := atoiSafe(value)
	if limit < 1 || limit > 100 {
		return 50
	}
	return limit
}

func defaultOffset(value string) int {
	offset := atoiSafe(value)
	if offset < 0 {
		return 0
	}
	return offset
}

func paginatePlayers(players []map[string]interface{}, offset int, limit int, includeRecords bool) []map[string]interface{} {
	if offset >= len(players) {
		return []map[string]interface{}{}
	}
	end := offset + limit
	if end > len(players) {
		end = len(players)
	}

	page := make([]map[string]interface{}, 0, end-offset)
	for index := offset; index < end; index += 1 {
		page = append(page, rankedPlayer(players[index], index+1, includeRecords))
	}
	return page
}

func rankedPlayer(input map[string]any, rank int, includeRecords bool) map[string]any {
	player := cloneMap(input)
	player["rank"] = rank
	player["braacket_rank"] = rank
	if !includeRecords {
		delete(player, "records")
	}
	return player
}

func cloneMap(input map[string]interface{}) map[string]interface{} {
	cloned := make(map[string]interface{}, len(input))
	for key, value := range input {
		cloned[key] = value
	}
	return cloned
}

func trimmedPreview(value string, maxLen int) string {
	if maxLen < 1 || len(value) <= maxLen {
		return value
	}
	return value[:maxLen] + "\n...[truncated]"
}

type managedSyncRunner struct {
	repo    *synccore.Repository
	service *synccore.Service
}

func (r *managedSyncRunner) Discover() (int, error) {
	defer r.repo.Close()
	return r.service.Discover()
}

func (r *managedSyncRunner) Run() error {
	defer r.repo.Close()
	return r.service.Run()
}

func (r *managedSyncRunner) SyncEvent(idOrURL string, force bool) error {
	defer r.repo.Close()
	return r.service.SyncEvent(idOrURL, force)
}

func (r *managedSyncRunner) ResetEvent(idOrURL string) error {
	defer r.repo.Close()
	return r.service.ResetEvent(idOrURL)
}

func (r *managedSyncRunner) RequeueEvent(idOrURL string) error {
	defer r.repo.Close()
	return r.service.RequeueEvent(idOrURL)
}

func syncRunResponseFromRecord(item synccore.SyncRunSummary) syncRunResponse {
	return syncRunResponse{
		ID:              item.ID,
		Mode:            item.Mode,
		Status:          item.Status,
		StartedAt:       item.StartedAt,
		FinishedAt:      item.FinishedAt,
		DiscoveredCount: item.DiscoveredCount,
		ImportedCount:   item.ImportedCount,
		FailedCount:     item.FailedCount,
		SkippedCount:    item.SkippedCount,
		Summary:         item.Summary,
	}
}

func reconcileGroupsResponse(groups []reconcile.IdentityReconcileGroup) []reconcileGroupResponse {
	response := make([]reconcileGroupResponse, 0, len(groups))
	for _, group := range groups {
		players := make([]reconcilePlayerSummaryResponse, 0, len(group.Players))
		for _, player := range group.Players {
			players = append(players, reconcilePlayerSummaryResponse{
				CanonicalPlayerID:      player.CanonicalPlayerID,
				CanonicalName:          player.CanonicalName,
				BraacketLeaguePlayerID: player.BraacketLeaguePlayerID,
				Name:                   player.Name,
				Tournaments:            player.Tournaments,
				Matches:                player.Matches,
			})
		}
		response = append(response, reconcileGroupResponse{
			NormalizedName: group.NormalizedName,
			Players:        players,
		})
	}
	return response
}

func reconcileRepairResult(result reconcile.IdentityRepairResult) reconcileRepairResultResponse {
	return reconcileRepairResultResponse{
		NormalizedName:              result.NormalizedName,
		TargetCanonicalPlayerID:     result.TargetCanonicalPlayerID,
		MergedCanonicalPlayerIDs:    result.MergedCanonicalPlayerIDs,
		AliasValuesCreated:          result.AliasValuesCreated,
		TournamentPlayerRowsUpdated: result.TournamentPlayerRowsUpdated,
	}
}

func defaultDate(raw string, fallback time.Time) string {
	if raw != "" {
		if _, err := time.Parse("2006-01-02", raw); err == nil {
			return raw
		}
	}
	return fallback.Format("2006-01-02")
}

func defaultHeaderProfile() synccore.HeaderProfile {
	return synccore.HeaderProfile{
		UserAgent:       defaultUserAgent,
		SecCHUA:         `"Google Chrome";v="137", "Chromium";v="137", "Not/A)Brand";v="24"`,
		SecCHUAMobile:   "?0",
		SecCHUAPlatform: `"macOS"`,
		AcceptLanguage:  "en-US,en;q=0.9",
	}
}

const defaultUserAgent = "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/137.0.0.0 Safari/537.36"

func envOrDefault(name string, fallback string) string {
	value := strings.TrimSpace(os.Getenv(name))
	if value == "" {
		return fallback
	}
	return value
}

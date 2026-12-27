package synccore

import (
	"path/filepath"
	"testing"
)

func TestUpsertDiscoveredTournamentCreatesAndRefreshes(t *testing.T) {
	repo := openDiscoveryTestRepository(t)
	defer repo.Close()

	runID, err := repo.CreateRun("discover")
	if err != nil {
		t.Fatal(err)
	}

	name := "Weekly 1"
	record, err := repo.UpsertDiscoveredTournament(runID, DiscoveredTournament{
		BraacketID: "abc123",
		URL:        "https://braacket.com/tournament/abc123",
		Name:       &name,
	})
	if err != nil {
		t.Fatal(err)
	}
	if record.QueueState != "queued" {
		t.Fatalf("expected queued state, got %q", record.QueueState)
	}

	updatedName := "Weekly 1 Updated"
	record, err = repo.UpsertDiscoveredTournament(runID, DiscoveredTournament{
		BraacketID: "abc123",
		URL:        "https://braacket.com/tournament/abc123-new",
		Name:       &updatedName,
	})
	if err != nil {
		t.Fatal(err)
	}
	if record.URL != "https://braacket.com/tournament/abc123-new" {
		t.Fatalf("expected updated URL, got %q", record.URL)
	}
	if !record.Name.Valid || record.Name.String != "Weekly 1 Updated" {
		t.Fatalf("expected updated name, got %#v", record.Name)
	}
}

func TestResolveCanonicalPlayerMatchesUnambiguousParryName(t *testing.T) {
	repo := openDiscoveryTestRepository(t)
	defer repo.Close()
	mustExec(t, repo, `INSERT INTO players (id, canonical_name, name, first_seen_at, last_seen_at) VALUES (1, 'name:dial m', 'Dial M', '2026-01-01T00:00:00Z', '2026-01-01T00:00:00Z')`)
	tx, err := repo.db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	id, err := repo.resolveCanonicalPlayerIDTx(tx, "event", ParsedTournamentPlayer{Name: "Dial M", BraacketLeaguePlayerID: stringPointer("parry:user-1")})
	if err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	if id != 1 {
		t.Fatalf("expected existing player, got %d", id)
	}
	var aliasID int
	if err := repo.db.QueryRow(`SELECT canonical_player_id FROM player_identity_aliases WHERE alias_type='league_id' AND alias_value='parry:user-1'`).Scan(&aliasID); err != nil || aliasID != 1 {
		t.Fatalf("expected Parry alias on existing player: id=%d err=%v", aliasID, err)
	}
}

func TestQueueRecoveryHelpers(t *testing.T) {
	repo := openTestRepository(t)
	defer repo.Close()

	mustExec(t, repo, `INSERT INTO tournaments (
    id, braacket_id, url, league_slug, queue_state, first_seen_at, last_seen_at, retry_count, last_imported_at
  ) VALUES
    (1, 'imported-queued', 'u1', 'league', 'queued', '2026-01-01T00:00:00Z', '2026-01-01T00:00:00Z', 0, '2026-01-02T00:00:00Z'),
    (2, 'in-progress', 'u2', 'league', 'in_progress', '2026-01-01T00:00:00Z', '2026-01-01T00:00:00Z', 0, NULL),
    (3, 'retryable', 'u3', 'league', 'failed_retryable', '2026-01-01T00:00:00Z', '2026-01-01T00:00:00Z', 1, NULL)
  `)

	repaired, err := repo.RepairQueuedImportedState()
	if err != nil {
		t.Fatal(err)
	}
	if repaired != 1 {
		t.Fatalf("expected 1 repaired row, got %d", repaired)
	}

	requeued, err := repo.RequeueInProgress()
	if err != nil {
		t.Fatal(err)
	}
	if requeued != 1 {
		t.Fatalf("expected 1 requeued row, got %d", requeued)
	}

	ids, err := repo.ListPendingTournamentIDs("2026-01-03T00:00:00Z")
	if err != nil {
		t.Fatal(err)
	}
	if len(ids) != 2 {
		t.Fatalf("expected 2 pending ids, got %#v", ids)
	}
}

func TestQueueTournamentForceResetsRetryMetadata(t *testing.T) {
	repo := openTestRepository(t)
	defer repo.Close()

	mustExec(t, repo, `INSERT INTO tournaments (
    id, braacket_id, url, league_slug, queue_state, first_seen_at, last_seen_at, retry_count, next_retry_at, last_error_class, last_error_message
  ) VALUES
    (1, 't1', 'u1', 'league', 'failed_retryable', '2026-01-01T00:00:00Z', '2026-01-01T00:00:00Z', 3, '2026-01-05T00:00:00Z', 'import_error', 'boom')`)

	if err := repo.QueueTournament(1, true); err != nil {
		t.Fatal(err)
	}
	record, err := repo.GetTournamentByID(1)
	if err != nil {
		t.Fatal(err)
	}
	if record.QueueState != "queued" || record.RetryCount != 0 || record.NextRetryAt.Valid {
		t.Fatalf("expected force-queued reset record, got %#v", record)
	}
}

func openTestRepository(t *testing.T) *Repository {
	t.Helper()
	dbPath := filepath.Join(t.TempDir(), "sync.sqlite")
	repo, err := Open(dbPath, "league")
	if err != nil {
		t.Fatal(err)
	}
	mustExec(t, repo, `
CREATE TABLE sync_runs (
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  mode TEXT NOT NULL,
  status TEXT NOT NULL DEFAULT 'running',
  started_at TEXT NOT NULL,
  finished_at TEXT,
  discovered_count INTEGER NOT NULL DEFAULT 0,
  imported_count INTEGER NOT NULL DEFAULT 0,
  failed_count INTEGER NOT NULL DEFAULT 0,
  skipped_count INTEGER NOT NULL DEFAULT 0,
  summary TEXT
);
CREATE TABLE tournaments (
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  braacket_id TEXT NOT NULL UNIQUE,
  url TEXT NOT NULL,
  league_slug TEXT NOT NULL,
  name TEXT,
  date_text TEXT,
  tournament_date TEXT,
  queue_state TEXT NOT NULL,
  first_seen_at TEXT NOT NULL,
  last_seen_at TEXT NOT NULL,
  last_attempted_at TEXT,
  last_imported_at TEXT,
  first_seen_run_id INTEGER,
  retry_count INTEGER NOT NULL DEFAULT 0,
  last_error_class TEXT,
  last_error_message TEXT,
  next_retry_at TEXT,
  current_attempt_id INTEGER
);
`)
	return repo
}

func mustExec(t *testing.T, repo *Repository, query string) {
	t.Helper()
	if _, err := repo.db.Exec(query); err != nil {
		t.Fatal(err)
	}
}

func TestReviewedEntrantOverridesSharedLeagueIDOnlyForOneEvent(t *testing.T) {
	repo := openDiscoveryTestRepository(t)
	defer repo.Close()
	mustExec(t, repo, `INSERT INTO players(id,canonical_name,name,first_seen_at,last_seen_at) VALUES(1,'name:cheunk','Cheunk','now','now'),(2,'name:okayp.','OkayP.','now','now');
 INSERT INTO player_identity_aliases(alias_type,alias_value,canonical_player_id,created_at) VALUES('league_id','shared',2,'now'),('event_entrant','weekly/entrant',1,'now')`)
	tx, err := repo.db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	for _, tc := range []struct {
		event, entrant, name string
		want                 int
	}{
		{"weekly", "entrant", "Okay", 1}, {"weekly", "other", "OkayP.", 2}, {"different", "entrant", "OkayP.", 2},
	} {
		id, err := repo.resolveCanonicalPlayerIDTx(tx, tc.event, ParsedTournamentPlayer{Name: tc.name, BraacketPlayerID: stringPointer(tc.entrant), BraacketLeaguePlayerID: stringPointer("shared")})
		if err != nil || id != tc.want {
			t.Fatalf("%+v: got %d, %v", tc, id, err)
		}
	}
	var name string
	if err := tx.QueryRow("SELECT name FROM players WHERE id=1").Scan(&name); err != nil || name != "Cheunk" {
		t.Fatalf("name %q, %v", name, err)
	}
}

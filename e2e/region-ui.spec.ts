import { expect, test } from "@playwright/test";
import { execFileSync, spawn, type ChildProcessWithoutNullStreams } from "node:child_process";
import { randomBytes } from "node:crypto";
import { mkdtempSync, rmSync, writeFileSync } from "node:fs";
import os from "node:os";
import path from "node:path";

const adminKey = randomBytes(32).toString("hex");
const serverAddress = "127.0.0.1:8193";
const serverURL = `http://${serverAddress}`;
let tempDir = "";
let dbPath = "";
let server: ChildProcessWithoutNullStreams | null = null;

async function waitForServer(url: string, timeoutMs: number): Promise<void> {
  const started = Date.now();
  while (Date.now() - started < timeoutMs) {
    try {
      const response = await fetch(url);
      if (response.ok) {
        return;
      }
    } catch {}
    await new Promise((resolve) => setTimeout(resolve, 250));
  }
  throw new Error(`Timed out waiting for ${url}`);
}

function seedTestDB(targetPath: string): void {
  execFileSync("sqlite3", [targetPath, `
CREATE TABLE tournaments (
  id INTEGER PRIMARY KEY,
  braacket_id TEXT,
  url TEXT,
  league_slug TEXT,
  name TEXT,
  date_text TEXT,
  tournament_date TEXT,
  queue_state TEXT,
  first_seen_at TEXT,
  last_seen_at TEXT,
  last_attempted_at TEXT,
  last_imported_at TEXT,
  first_seen_run_id INTEGER,
  retry_count INTEGER NOT NULL DEFAULT 0,
  last_error_class TEXT,
  last_error_message TEXT,
  next_retry_at TEXT,
  current_attempt_id INTEGER
);
CREATE TABLE sync_runs (
  id INTEGER PRIMARY KEY,
  mode TEXT NOT NULL,
  status TEXT NOT NULL,
  started_at TEXT NOT NULL,
  finished_at TEXT,
  discovered_count INTEGER NOT NULL DEFAULT 0,
  imported_count INTEGER NOT NULL DEFAULT 0,
  failed_count INTEGER NOT NULL DEFAULT 0,
  skipped_count INTEGER NOT NULL DEFAULT 0,
  summary TEXT
);
CREATE TABLE tournament_import_attempts (
  id INTEGER PRIMARY KEY,
  tournament_id INTEGER NOT NULL,
  run_id INTEGER NOT NULL,
  status TEXT NOT NULL,
  started_at TEXT NOT NULL,
  finished_at TEXT,
  error_class TEXT,
  error_message TEXT,
  retry_count INTEGER NOT NULL DEFAULT 0,
  request_count INTEGER NOT NULL DEFAULT 0,
  pages_fetched INTEGER NOT NULL DEFAULT 0,
  http_statuses TEXT,
  duration_ms INTEGER,
  retryable INTEGER NOT NULL DEFAULT 0
);
CREATE TABLE source_pages (
  id INTEGER PRIMARY KEY,
  run_id INTEGER NOT NULL,
  tournament_id INTEGER,
  attempt_id INTEGER,
  url TEXT NOT NULL,
  page_type TEXT NOT NULL,
  http_status INTEGER,
  content_hash TEXT,
  fetched_at TEXT NOT NULL,
  anti_bot_class TEXT,
  error_message TEXT,
  html TEXT
);
CREATE TABLE players (
  id INTEGER PRIMARY KEY,
  canonical_name TEXT,
  braacket_league_player_id TEXT,
  braacket_player_id TEXT,
  name TEXT,
  first_seen_at TEXT,
  last_seen_at TEXT
);
CREATE TABLE tournament_players (
  id INTEGER PRIMARY KEY,
  tournament_id INTEGER,
  attempt_id INTEGER,
  canonical_player_id INTEGER,
  braacket_player_id TEXT,
  braacket_league_player_id TEXT,
  name TEXT
);
CREATE TABLE matches (
  id INTEGER PRIMARY KEY,
  tournament_id INTEGER,
  attempt_id INTEGER,
  match_key TEXT,
  player1_tournament_player_id INTEGER,
  player2_tournament_player_id INTEGER,
  winner_tournament_player_id INTEGER,
  player1_score INTEGER,
  player2_score INTEGER
);
INSERT INTO sync_runs (id, mode, status, started_at, finished_at, discovered_count, imported_count, failed_count, skipped_count, summary)
VALUES
  (1, 'discover', 'succeeded', '2026-06-19T01:00:00Z', '2026-06-19T01:02:00Z', 12, 0, 0, 0, 'Discovered 12 tournaments'),
  (2, 'run', 'running', '2026-06-20T01:00:00Z', NULL, 0, 1, 1, 0, 'Processing queue');
INSERT INTO tournaments (
  id, braacket_id, url, league_slug, name, date_text, tournament_date, queue_state,
  first_seen_at, last_seen_at, last_attempted_at, last_imported_at, first_seen_run_id,
  retry_count, last_error_class, last_error_message, next_retry_at, current_attempt_id
) VALUES
  (1, 'T-IMPORTED', 'https://braacket.com/tournament/T-IMPORTED', 'comelee', 'Weekly 12', 'June 10', '2026-06-10', 'imported',
   '2026-06-10T00:00:00Z', '2026-06-20T00:10:00Z', '2026-06-20T00:10:00Z', '2026-06-20T00:12:00Z', 1,
   0, NULL, NULL, NULL, NULL),
  (2, 'T-RETRY', 'https://braacket.com/tournament/T-RETRY', 'comelee', 'Arcadian Pools', 'June 11', '2026-06-11', 'failed_retryable',
   '2026-06-11T00:00:00Z', '2026-06-20T00:11:00Z', '2026-06-20T00:11:00Z', NULL, 2,
   2, 'rate_limit', 'HTTP 429', '2026-06-20T06:00:00Z', NULL),
  (3, 'FRW3-SINGLES', 'https://braacket.com/tournament/FRW3-SINGLES', 'comelee', 'Front Range Weekly #3 - Melee Singles', 'June 17', '2026-06-17', 'imported',
   '2026-06-17T00:00:00Z', '2026-06-20T00:12:00Z', '2026-06-20T00:12:00Z', '2026-06-20T00:13:00Z', 1,
   0, NULL, NULL, NULL, NULL),
  (4, 'FRW3-DOUBLES', 'https://braacket.com/tournament/FRW3-DOUBLES', 'comelee', 'Front Range Weekly #3 - Melee Doubles', 'June 17', '2026-06-17', 'imported',
   '2026-06-17T00:00:00Z', '2026-06-20T00:12:00Z', '2026-06-20T00:12:00Z', '2026-06-20T00:13:00Z', 1,
   0, NULL, NULL, NULL, NULL),
  (5, 'FRW4-FINAL', 'https://braacket.com/tournament/FRW4-FINAL', 'comelee', 'Front Range Weekly #4 Final', 'June 24', '2026-06-24', 'imported',
   '2026-06-24T00:00:00Z', '2026-06-24T00:12:00Z', '2026-06-24T00:12:00Z', '2026-06-24T00:13:00Z', 1,
   0, NULL, NULL, NULL, NULL);
INSERT INTO tournament_import_attempts (
  id, tournament_id, run_id, status, started_at, finished_at, error_class, error_message,
  retry_count, request_count, pages_fetched, http_statuses, duration_ms, retryable
)
VALUES
  (31, 2, 2, 'failed_retryable', '2026-06-20T00:11:00Z', '2026-06-20T00:12:00Z', 'rate_limit', 'HTTP 429',
   2, 3, 2, '[429,429,200]', 1500, 1);
INSERT INTO players (
  id, canonical_name, braacket_league_player_id, braacket_player_id, name, first_seen_at, last_seen_at
) VALUES
  (363, 'league:lp-dial', 'lp-dial', 'bp-dial', 'Dial M', '2026-01-01T00:00:00Z', '2026-01-01T00:00:00Z'),
  (2, 'league:lp-bob', 'lp-bob', 'bp-bob', 'Bob', '2026-01-01T00:00:00Z', '2026-01-01T00:00:00Z'),
  (1001, 'league:l1', 'l1', 'tp1', 'Soda cup', '2026-01-01T00:00:00Z', '2026-01-01T00:00:00Z'),
  (1002, 'league:l2', 'l2', 'tp2', 'Soda cup', '2026-01-01T00:00:00Z', '2026-01-01T00:00:00Z'),
  (1003, 'league:l3', 'l3', 'tp3', 'Dial N', '2026-01-01T00:00:00Z', '2026-01-01T00:00:00Z'),
  (1004, 'name:dial n', NULL, 'tp4', 'Dial N', '2026-01-01T00:00:00Z', '2026-01-01T00:00:00Z'),
  (1005, 'league:f1', 'f1', 'tp5', 'Fox', '2026-01-01T00:00:00Z', '2026-01-01T00:00:00Z'),
  (1006, 'league:f2', 'f2', 'tp6', 'Fox', '2026-01-01T00:00:00Z', '2026-01-01T00:00:00Z');
INSERT INTO tournament_players (id, tournament_id, attempt_id, canonical_player_id, braacket_league_player_id, name)
VALUES
  (11, 1, 1, 363, 'lp-dial', 'Dial M'),
  (12, 1, 1, 2, 'lp-bob', 'Bob'),
  (31, 3, 1, 363, 'lp-dial', 'Dial M'),
  (41, 4, 1, 363, 'lp-dial', 'Dial M'),
  (51, 5, 1, 363, 'lp-dial', 'Dial M'),
  (21, 1, 1, 1001, 'l1', 'Soda cup'),
  (22, 1, 1, 1002, 'l2', 'Soda cup'),
  (23, 1, 1, 1003, 'l3', 'Dial N'),
  (24, 1, 1, 1004, NULL, 'Dial N'),
  (25, 1, 1, 1005, 'f1', 'Fox'),
  (26, 1, 1, 1006, 'f2', 'Fox');
INSERT INTO matches (id, tournament_id, attempt_id, match_key, player1_tournament_player_id, player2_tournament_player_id, winner_tournament_player_id, player1_score, player2_score)
VALUES
  (101, 1, 1, 'm1', 11, 12, 11, 3, 0),
  (102, 1, 1, 'm2', 21, 22, 21, 3, 0),
      (103, 1, 1, 'm3', 23, 24, 23, 0, -1);
INSERT INTO source_pages (
  id, run_id, tournament_id, attempt_id, url, page_type, http_status, content_hash, fetched_at, anti_bot_class, error_message, html
)
VALUES
  (41, 2, 2, 31, 'https://braacket.com/tournament/T-RETRY/player?page=1', 'players', 429, 'abc123', '2026-06-20T00:11:30Z', 'rate_limit', 'HTTP 429', '<html></html>');
`]);
}

test.beforeAll(async () => {
  tempDir = mkdtempSync(path.join(os.tmpdir(), "braacket-region-ui-"));
  dbPath = path.join(tempDir, "test.sqlite");
  seedTestDB(dbPath);
  const credentials = execFileSync("htpasswd", ["-niB", "-C", "4", "owner"], { input: adminKey + "\n" });
  writeFileSync(path.join(tempDir, "admin.htpasswd"), credentials, {mode: 0o600});

  const executable = path.join(tempDir, "server");
  execFileSync("go", ["build", "-o", executable, "./cmd/server"], {
    env: { ...process.env, GOCACHE: path.join(process.cwd(), ".cache", "go-build") },
  });
  server = spawn(executable, [], {
    cwd: process.cwd(),
    env: {
      ...process.env,
      GOCACHE: path.join(process.cwd(), ".cache", "go-build"),
      BRAACKET_DB_PATH: dbPath,
      TOURKNEE_ADMIN_PASSWORD_FILE: path.join(tempDir, "admin.htpasswd"),
      BRAACKET_SERVER_ADDR: serverAddress,
    },
    stdio: "pipe",
  });

  let stderr = "";
  server.stderr.on("data", (chunk) => {
    stderr += chunk.toString();
  });

  try {
    await waitForServer(`${serverURL}/api/health`, 30_000);
  } catch (error) {
    server.kill("SIGINT");
    throw new Error(`Server failed to start. ${stderr}\n${String(error)}`);
  }
});

test.afterAll(() => {
  if (server && !server.killed) {
    server.kill("SIGINT");
  }
  if (tempDir) {
    rmSync(tempDir, { recursive: true, force: true });
  }
});

async function signIn(page: import("@playwright/test").Page) {
  await page.goto(serverURL);
  await page.getByLabel("Username").fill("owner");
  await page.getByLabel("Password").fill(adminKey);
  await page.getByRole("button", { name: "Sign in" }).click();
  await expect(page.locator(".sidebar")).toBeVisible();
}

test("admin login protects the dashboard and logout revokes access", async ({ page }) => {
  const initial = await page.request.get(serverURL);
  expect(await initial.text()).not.toContain("sync-discover");
  expect((await page.request.get(serverURL + "/api/sync/summary")).status()).toBe(401);
  await signIn(page);
  await expect(page.locator("#saved-ranking-list")).toBeAttached();
  await expect(page.locator("[name=doublesMinTournaments]")).toHaveCount(0);
  await page.getByRole("button", { name: "Sign out" }).click();
  await expect(page.getByLabel("Password")).toBeVisible();
  expect((await page.request.get(serverURL + "/api/sync/summary")).status()).toBe(401);
});

test("live doubles inherits the published singles minimum unless filtered", async ({ page }) => {
  await page.route("**/api/saved-rankings?*", route => route.fulfill({ json: {
    savedRankings: [{ id: 42, isDefault: true, minTournaments: 4 }],
  }}));
  await page.route("**/api/saved-rankings/42?*", route => route.fulfill({ json: {
    snapshot: { minTournaments: 4 },
  }}));
  await page.route("**/api/doubles-rankings?*", route => route.fulfill({ json: {
    teams: [], individuals: [], events: 0, sets: 0,
  }}));
  for (const [filters, expected] of [["", "4"], ["&startDate=2025-01-01", "4"], ["&minTournaments=2", "2"]]) {
    const request = page.waitForRequest("**/api/doubles-rankings?*");
    await page.goto(serverURL + "/ranking?format=doubles" + filters);
    expect(new URL((await request).url()).searchParams.get("minTournaments")).toBe(expected);
    await expect(page.locator("#doubles-filters [name=minTournaments]")).toHaveValue(expected);
  }
});

test("doubles deduplicates before search and switches to players on mobile", async ({ page }) => {
  await page.setViewportSize({width: 360, height: 760});
  await page.route("**/api/doubles-rankings?*", route => route.fulfill({json: {
    events: 10, sets: 40,
    teams: [["A","B"],["A","C"],["C","D"]].map((ids, i) => ({
      ids, players: ids, skill: 30-i, partnership: i===1 ? 30 : 20-i, wins: 2, losses: 1, events: 5
    })),
    individuals: [{name: "A", id: "A", events: 10, wins: 4, losses: 2, skill: 22}]
  }}));
  await page.goto(serverURL + "/ranking?format=doubles&minTournaments=5");
  const rows = page.locator("#doubles-rows tr");
  await expect(rows).toHaveCount(3);
  await page.locator("#unique-teams").check();
  await expect(rows).toHaveCount(2);
  await page.locator("#find-doubles").fill("C");
  await expect(rows.first().locator("td").first()).toHaveText("2");
  await page.locator("[data-model=partnership]").click();
  await expect(rows).toHaveCount(1);
  await expect(rows).toContainText("A / C");
  await page.locator("#find-doubles").clear();
  await page.locator("[data-model=individual]").click();
  await expect(page.locator("#unique-teams")).toBeHidden();
  await expect(rows).toContainText("4–2");
  await expect(page).toHaveURL(/unique=1/);
  expect(await page.evaluate(() => document.body.scrollWidth <= innerWidth)).toBe(true);
});

test("legacy doubles snapshots show live Colley for the saved period", async ({ page }) => {
  await page.route("**/api/saved-rankings/42?*", route => route.fulfill({ json: {
    snapshot: { startDate: "2026-01-01", endDate: "2026-06-30", minTournaments: 3, doubles: { teams: [] } }
  }}));
  await page.route("**/api/doubles-rankings?*", route => route.fulfill({ json: {
    system: "colley", events: 3, sets: 15, minActiveTeams: 3,
    teams: [{ ids: ["a","b"], players: ["A","B"], skill: .625, wins: 3, losses: 1, events: 3 }],
    individuals: []
  }}));
  const request = page.waitForRequest("**/api/doubles-rankings?*");
  await page.goto(serverURL + "/ranking?format=doubles&snapshot=42");
  expect(new URL((await request).url()).searchParams.get("startDate")).toBe("2026-01-01");
  await expect(page.locator("#doubles-source")).toContainText("Live Colley");
  await expect(page.locator("#doubles-rows")).toContainText("0.6250");
  await expect(page.locator("#doubles-explanation")).toContainText("3+ teams");
});

test("region admin UI assigns and unassigns a player region", async ({ page }) => {
  page.on("dialog", (dialog) => dialog.accept());

  await signIn(page);
  await expect(page.locator("#region-search-form")).toBeVisible();

  await page.locator('a[href="#regions"]').click();
  await page.locator('#regions .panel-toggle').click();
  await expect(page.locator('#regions .panel-body')).toBeHidden();
  await page.locator('a[href="#regions"]').click();
  await expect(page.locator('#regions .panel-body')).toBeVisible();
  await page.locator('#region-search-form input[name="search"]').fill("Dial");
  await page.locator("#region-search-form button").click();

  const searchCard = page.locator("#region-search-results .player-card").first();
  await expect(searchCard).toContainText("Dial M");
  await expect(searchCard).toContainText("Player ID 363");
  await expect(searchCard).toContainText("No region assigned");

  await searchCard.locator("button[data-player-id]").click();
  await page.locator('#region-assign-form input[name="region"]').fill("front-range-test");
  await page.locator('#region-assign-form input[name="name"]').fill("Front Range Test");
  await page.locator('#region-assign-form button[type="submit"]').click();

  await expect(page.locator("#region-feedback")).toContainText("Assigned player 363 to front-range-test.");
  await expect(page.locator("#region-list")).toContainText("front-range-test");
  await expect(page.locator("#region-list")).toContainText("1 mapped player");

  await page.locator('#region-search-form input[name="search"]').fill("Dial");
  await page.locator("#region-search-form button").click();
  await expect(searchCard).toContainText("Front Range Test");

  await searchCard.locator("button[data-unassign-player-id]").click();
  await expect(page.locator("#region-feedback")).toContainText("Removed region mapping for player 363.");
  await expect(page.locator("#region-list")).toContainText("front-range-test");
  await expect(page.locator("#region-list")).toContainText("0 mapped players");

  await page.locator('#region-search-form input[name="search"]').fill("Dial");
  await page.locator("#region-search-form button").click();
  await expect(searchCard).toContainText("No region assigned");

  await page.locator('button[data-delete-region="front-range-test"]').click();
  await expect(page.locator("#region-feedback")).toContainText("Deleted region front-range-test.");
  await expect(page.locator("#region-list")).not.toContainText("front-range-test");
});

test("sync diagnostics UI shows queue state and recent tournament failures", async ({ page }) => {
  await page.route("**/api/sync/parry-series?*", async (route) => {
    await route.fulfill({json: {status: "ok", summary: "Checked Parry series."}});
  });
  await page.route("**/api/sync/requeue?*", async (route) => {
    await route.fulfill({
      status: 200,
      contentType: "application/json",
      body: JSON.stringify({ status: "ok", action: "requeue", target: "T-RETRY", force: false }),
    });
  });
  await page.route("**/api/sync/reset?*", async (route) => {
    await route.fulfill({
      status: 200,
      contentType: "application/json",
      body: JSON.stringify({ status: "ok", action: "reset", target: "T-RETRY", force: false }),
    });
  });
  await page.route("**/api/sync/import?*", async (route) => {
    await route.fulfill({
      status: 200,
      contentType: "application/json",
      body: JSON.stringify({ status: "ok", action: "import", target: "T-RETRY", force: true }),
    });
  });
  page.on("dialog", (dialog) => dialog.accept());

  await signIn(page);
  await page.locator('a[href="#sync"]').click();
  await expect(page.locator(".sync-column.collapsible-block").first().locator(".collapsible-body")).toBeHidden();
  await page.locator(".sync-column.collapsible-block").first().locator('[data-toggle-block]').click();
  await expect(page.locator(".sync-column.collapsible-block").first().locator(".collapsible-body")).toBeVisible();

  await expect(page.locator("#sync-summary")).toContainText("Latest run:");
  await expect(page.locator("#sync-summary")).toContainText("run");
  await expect(page.locator("#sync-state-cards")).toContainText("Failed Retryable");
  await expect(page.locator("#sync-run-rows")).toContainText("Processing queue");

  await page.locator("#sync-parry-now").click();
  await expect(page.locator("#parry-sync-feedback")).toContainText("Checked Parry series.");

  await page.locator('#sync-filter-form select[name="state"]').selectOption("failed_retryable");
  await page.locator('#sync-filter-form input[name="search"]').fill("Arcadian");
  await page.locator('#sync-filter-form button[type="submit"]').click();

  const tournamentRows = page.locator("#sync-tournament-rows");
  await expect(tournamentRows).toContainText("Arcadian Pools");
  await expect(tournamentRows).toContainText("HTTP 429");
  await expect(tournamentRows).toContainText("Rate Limit");

  const firstRow = tournamentRows.locator("tr").first();
  await firstRow.locator('button[data-sync-detail="T-RETRY"]').click();
  await expect(page.locator("#sync-detail-meta")).toContainText("Arcadian Pools");
  await expect(page.locator("#sync-attempt-list")).toContainText("Attempt #31");
  await expect(page.locator("#sync-attempt-list")).toContainText("[429,429,200]");
  await expect(page.locator("#sync-source-page-list")).toContainText("players");
  await expect(page.locator("#sync-source-page-list")).toContainText("HTTP 429");
  await page.locator('button[data-source-page-id="41"]').click();
  await expect(page.locator("#sync-source-preview-meta")).toContainText("Players");
  await expect(page.locator("#sync-source-preview-code")).toContainText("<html></html>");
  await expect(page.locator("#sync-source-link")).toHaveAttribute("href", /T-RETRY\/player\?page=1/);

  await firstRow.locator('button[data-sync-action="requeue"]').click();
  await expect(page.locator("#sync-action-feedback")).toContainText("Requeued T-RETRY.");

  await firstRow.locator('button[data-sync-action="reset"]').click();
  await expect(page.locator("#sync-action-feedback")).toContainText("Reset T-RETRY.");

  await firstRow.locator('button[data-sync-action="import"]').click();
  await expect(page.locator("#sync-action-feedback")).toContainText("Imported T-RETRY.");
});

test("identity reconcile UI reports and repairs mixed and duplicate league identities", async ({ page }) => {
  page.on("dialog", (dialog) => dialog.accept());

  await signIn(page);
  await page.locator('a[href="#identity"]').click();

  await expect(page.locator("#reconcile-multiple-groups")).toContainText("Soda cup");
  await expect(page.locator("#reconcile-multiple-groups")).toContainText("league l1");
  await expect(page.locator("#reconcile-multiple-groups")).toContainText("league l2");
  await expect(page.locator("#reconcile-mixed-groups")).toContainText("Dial N");
  await expect(page.locator("#reconcile-mixed-groups")).toContainText("name-only fallback row");

  await page.locator('button[data-reconcile-action="fix-mixed-name-only"]').click();
  await expect(page.locator("#reconcile-feedback")).toContainText("Updated dial n");
  await expect(page.locator("#reconcile-mixed-groups")).toContainText("No groups found.");

  let reportRequestsAfterSelection = 0;
  let reconciliationRequests = 0;
  page.on("request", (request) => {
    if (request.url().includes("/api/reconcile/report")) {
      reportRequestsAfterSelection += 1;
    }
    if (request.url().includes("/api/reconcile/fix-multiple-league-ids")) {
      reconciliationRequests += 1;
    }
  });
  await page.locator('button[data-reconcile-action="select-keep-league-id"][data-keep-league-id="l1"]').click();
  await page.locator('button[data-reconcile-action="select-keep-league-id"][data-keep-league-id="f1"]').click();
  await expect(page.locator("#reconcile-feedback")).toContainText("Queued fox");
  await expect(page.locator("#apply-selected-reconciliations")).toHaveText("Apply Selected (2)");
  expect(reportRequestsAfterSelection).toBe(0);
  await page.locator("#apply-selected-reconciliations").click();
  await expect(page.locator("#reconcile-feedback")).toContainText("Reconciled 2 selected groups.");
  expect(reconciliationRequests).toBe(2);
  await expect(page.locator("#reconcile-multiple-groups")).toContainText("No groups found.");
});

test("public API reference downloads both league archives", async ({page}) => {
  await page.goto(serverURL + "/api/v1");
  for (const [name, league] of [["CO Melee ZIP", "comelee"], ["Amateur ZIP", "comeleeammy"]]) {
    const [file] = await Promise.all([
      page.waitForEvent("download"),
      page.getByRole("link", {name, exact: true}).click(),
    ]);
    expect(file.suggestedFilename()).toBe("tourknee-" + league + ".zip");
    expect(await file.failure()).toBeNull();
  }
});

test("public API examples load and another origin can revalidate public data", async ({page}) => {
  await page.goto(serverURL + "/api/v1");
  const examples = page.locator("#example");
  const count = await examples.locator("option").count();
  expect(count).toBeGreaterThan(0);
  for (let index = 0; index < count; index++) {
    await examples.selectOption({index});
    const request = new URL(await page.locator("#request").innerText());
    expect(request.pathname).toMatch(/^\/api\/v1\/(rankings|players|events)$/);
    await page.route(request.href, route => route.fulfill({json: {data: [{id: "singles:1"}]}}), {times: 1});
    await page.getByRole("button", {name: "Run request"}).click();
    await expect(page.locator("#status")).toHaveText("HTTP 200");
    await expect(page.locator("#output")).toContainText("singles:1");
  }

  // Run a second origin on loopback to exercise real CORS and conditional GETs.
  const {createServer} = await import("node:http");
  const consumer = createServer((_req, res) => {
    res.setHeader("Content-Type", "text/html");
    res.end("<title>External consumer</title>");
  });
  await new Promise<void>(resolve => consumer.listen(0, "127.0.0.1", resolve));
  try {
    const address = consumer.address();
    if (!address || typeof address === "string") throw new Error("No listener");
    await page.goto("http://127.0.0.1:" + address.port);
    const statuses = await page.evaluate(async url => {
      const result = await fetch(url);
      const etag = result.headers.get("ETag");
      if (!etag) throw new Error("Missing public ETag");
      const again = await fetch(url, {headers: {"If-None-Match": etag}});
      return [result.status, again.status];
    }, serverURL + "/api/v1/events?limit=1");
    expect(statuses).toEqual([200, 304]);
  } finally {
    consumer.close();
  }
});

test("public filters and keyboard matchup lookup share the selected period", async ({ page }) => {
  await page.setViewportSize({width: 390, height: 800});
  await page.route("**/api/saved-rankings?*", route => route.fulfill({json: {savedRankings: []}}));
  await page.route("**/api/rankings?*", route => route.fulfill({json: {
    status: "ready", system: "colley", minTournaments: 3, totalPlayers: 1,
    startDate: new URL(route.request().url()).searchParams.get("startDate") || "2026-01-01",
    endDate: "2026-06-30",
    players: [{rank: 1, canonicalPlayerId: 1, name: "Alice", score: .6, tournaments: 4, records: []}],
  }}));
  await page.route("**/api/ranking-players?*", route => route.fulfill({json: {results: [
    {canonicalPlayerId: 2, name: "Bob", tournaments: 4},
    {canonicalPlayerId: 3, name: "Bob", tournaments: 1},
  ]}}));
  await page.route("**/api/matchup-events?*", route => route.fulfill({json: {events: []}}));
  await page.goto(serverURL + "/ranking");
  const filters = page.getByRole("button", {name: "Filters", exact: true});
  const h2h = page.getByRole("button", {name: "Head to head"});
  await filters.click();
  await page.locator("#public-ranking-filters [name=startDate]").fill("2026-02-01");
  await page.getByRole("button", {name: "Apply filters"}).click();
  await expect(filters).toBeFocused();
  await filters.click();
  await h2h.click();
  await expect(page.locator("#filters")).toBeHidden();
  const player = page.locator("[name=playerSearch]");
  const opponent = page.locator("[name=opponentSearch]");
  await player.focus();
  await player.press("ArrowDown");
  await player.press("Enter");
  await expect(player).toHaveValue("Alice");
  await opponent.fill("Bob");
  await page.getByRole("option", {name: /Bob.*ID 3/}).click();
  const request = page.waitForRequest("**/api/matchup-events?*");
  await page.getByRole("button", {name: "Compare", exact: true}).click();
  const params = new URL((await request).url()).searchParams;
  expect(params.get("startDate")).toBe("2026-02-01");
  expect(params.get("playerId")).toBe("1");
  expect(params.get("opponentId")).toBe("3");
  await expect(page.locator(".matchup-picker-result")).toContainText("Alice and Bob");
  await player.focus();
  await player.press("Escape");
  await expect(player).toHaveAttribute("aria-expanded", "false");
  await player.press("Escape");
  await expect(h2h).toBeFocused();
  await expect(page.locator("#h2h")).toBeHidden();
  await page.locator(".player-toggle").press("Enter");
  await expect(page.locator(".ranking-detail-row")).toBeVisible();
});

test("attendance keeps a compact rank column on both league layouts", async ({page}) => {
  await page.route("**/api/saved-rankings?*", route => route.fulfill({json: {savedRankings: []}}));
  await page.route("**/api/rankings?*", route => route.fulfill({json: {
    status: "ready", system: "colley", minTournaments: 3, totalPlayers: 0,
    startDate: "2026-01-01", endDate: "2026-06-30", players: [],
  }}));
  await page.route("**/api/attendance?*", route => route.fulfill({json: {
    totalPlayers: 1, players: [{name: "A long player tag", events: 12, points: 16, series: 3}],
  }}));
  for (const league of ["comelee", "comeleeammy"]) {
    await page.goto(serverURL + "/ranking?league=" + league);
    await page.getByRole("button", {name: "Attendance", exact: true}).click();
    await expect(page.locator("#public-attendance-rows")).toContainText("A long player tag");
    for (const width of [320, 768, 1200]) {
      await page.setViewportSize({width, height: 760});
      const table = page.locator("#public-attendance-table .table-wrap");
      expect(await table.evaluate(el => el.scrollWidth <= el.clientWidth)).toBe(true);
      expect(await table.locator("th").first().evaluate(el => el.offsetWidth)).toBeLessThanOrEqual(48);
    }
  }
});

test("public ranking page shows the default ranking without admin controls", async ({ page }) => {
  let liveRankingRequests = 0;
  await page.route("**/api/saved-rankings?*", async (route) => {
    await route.fulfill({ json: { savedRankings: [{ id: 99, name: "Published Rankings", isDefault: true }] } });
  });
  await page.route("**/api/saved-rankings/99?*", async (route) => {
    await route.fulfill({
      json: {
        savedRanking: { id: 99, name: "Published Rankings" },
        snapshot: {
          savedRankingName: "Published Rankings",
          system: "elo",
          startDate: "2026-01-01",
          endDate: "2026-06-30",
          minTournaments: 3,
          players: [{ rank: 1, name: "Published Player", score: 1234, wins: 10, losses: 2, tournaments: 8, records: [
            { opponent: "Rival", wins: 2, losses: 1, opponentRank: 2 },
            { opponent: "Ahead", wins: 1, losses: 2, opponentRank: 3 },
            { opponent: "Even", wins: 1, losses: 1, opponentRank: 4 },
          ] }],
        },
      },
    });
  });
  page.on("request", (request) => {
    if (request.url().includes("/api/rankings")) {
      liveRankingRequests += 1;
    }
  });
  await page.goto(`${serverURL}/ranking`, { waitUntil: "domcontentloaded" });

  await expect(page).toHaveTitle("CO Melee");
  await expect(page.locator("#ranking-summary")).toContainText("Published Rankings");
  await expect(page.locator("#ranking-rows")).toContainText("Published Player");
  await expect(page.locator("#ranking-rows")).toContainText("10–2");
  await expect(page.locator("#ranking-rows")).toContainText("8");
  await page.locator(".public-ranking-row").click();
  await expect(page.locator(".ranking-detail-row")).toBeVisible();
  await expect(page.locator(".ranking-detail-row")).toContainText("Rival");
  const matchups = page.locator(".ranking-h2h-item");
  const colors = await matchups.evaluateAll(items => items.map(item => getComputedStyle(item).backgroundColor));
  const channels = colors.map(color => color.match(/\d+/g)!.map(Number));
  expect(channels[0][1]).toBeGreaterThan(channels[0][0]);
  expect(channels[1][0]).toBeGreaterThan(channels[1][1]);
  expect(Math.min(channels[2][0], channels[2][1])).toBeGreaterThan(channels[2][2]);
  await page.route("**/api/matchup-events?*", route => route.fulfill({ json: { events: [] } }));
  await matchups.nth(1).hover();
  await expect(matchups.nth(1)).toHaveCSS("background-color", colors[1]);
  await matchups.nth(1).click();
  await page.mouse.move(0, 0);
  await expect(matchups.nth(1)).toHaveAttribute("aria-expanded", "true");
  await expect(matchups.nth(1)).toHaveCSS("background-color", colors[1]);
  expect(liveRankingRequests).toBe(0);
  await expect(page.locator(".sidebar")).toHaveCount(0);
  await expect(page.locator("#sync")).toHaveCount(0);
});

test("rankings UI shows expandable head-to-head details", async ({ page }) => {
  await signIn(page);
  await page.locator('a[href="#rankings"]').click();
  await page.locator('#ranking-form input[name="startDate"]').fill("2026-06-01");
  await page.locator('#ranking-form input[name="endDate"]').fill("2026-06-30");
  await page.locator('#ranking-form input[name="minTournaments"]').fill("1");
  await page.locator('#ranking-form button[type="submit"]').click();

  await expect(page.locator("#ranking-rows")).toContainText("Dial M");
  const firstToggle = page.locator(".ranking-detail-toggle").first();
  await firstToggle.click();

  const detailRow = page.locator(".ranking-detail-row").first();
  await expect(detailRow).toBeVisible();
  await expect(detailRow).toContainText("Head To Head");
  await expect(detailRow.locator(".ranking-h2h-item").first()).toContainText("#");
  await expect(detailRow).toContainText("1 - 0");

  await detailRow.locator('[data-ranking-sort="record"]').click();
  await expect(detailRow).toContainText("Record");
});

test("rankings UI shows grouped entered events for a player", async ({ page }) => {
  await signIn(page);
  await page.locator('a[href="#rankings"]').click();
  await page.locator('#ranking-form input[name="startDate"]').fill("2026-06-01");
  await page.locator('#ranking-form input[name="endDate"]').fill("2026-06-30");
  await page.locator('#ranking-form input[name="minTournaments"]').fill("1");
  await page.locator('#ranking-form button[type="submit"]').click();

  await expect(page.locator("#ranking-rows")).toContainText("Dial M");

  const dialRow = page.locator("#ranking-rows tr.ranking-row", { hasText: "Dial M" }).first();
  await dialRow.locator(".ranking-events-toggle").click();

  await expect(page.locator("#player-events-panel")).toBeVisible();
  await expect(page.locator("#player-events-title")).toContainText("Dial M Entered Events");
  await expect(page.locator("#player-events-meta")).toContainText("3 grouped events");
  await expect(page.locator("#player-events-list")).toContainText("Front Range Weekly #3");
  await expect(page.locator("#player-events-list")).toContainText("2 brackets");
  await expect(page.locator("#player-events-list")).toContainText("Front Range Weekly #3 - Melee Singles");
  await expect(page.locator("#player-events-list")).toContainText("Front Range Weekly #3 - Melee Doubles");
  await expect(page.locator("#player-events-list")).toContainText("Front Range Weekly #4");
});

test("rankings UI saves, opens, refreshes, and deletes shared snapshots", async ({ page }) => {
  page.on("dialog", (dialog) => dialog.accept());

  await signIn(page);
  await page.locator('a[href="#rankings"]').click();
  await page.locator('#ranking-form select[name="system"]').selectOption("elo");
  await page.locator('#ranking-form input[name="startDate"]').fill("2026-06-01");
  await page.locator('#ranking-form input[name="endDate"]').fill("2026-06-30");
  await page.locator('#ranking-form input[name="minTournaments"]').fill("1");
  await page.locator('#ranking-form button[type="submit"]').click();

  await expect(page.locator("#ranking-rows")).toContainText("Dial M");

  await page.locator('#saved-ranking-form input[name="name"]').fill("Dial Snapshot");
  await page.locator('#saved-ranking-form button[type="submit"]').click();
  await expect(page.locator("#saved-ranking-feedback")).toContainText("Saved snapshot Dial Snapshot.");
  await expect(page.locator("#saved-ranking-list")).toContainText("Dial Snapshot");
  await expect(page.locator("#saved-ranking-list")).toContainText("ELO");
  await expect(page.locator("#saved-ranking-list")).toContainText("Make Default");

  await page.locator('button[data-saved-default="1"]').click();
  await expect(page.locator("#saved-ranking-feedback")).toContainText("Set default snapshot Dial Snapshot.");
  await expect(page.locator("#saved-ranking-list")).toContainText("Default");
  await expect(page.locator("#saved-ranking-list")).toContainText("Clear Default");

  await page.locator('button[data-saved-variant="1"][data-system="trueskill"]').click();
  await expect(page.locator('#ranking-form select[name="system"]')).toHaveValue("trueskill");
  await page.locator('button[data-saved-open="1"]').click();
  await expect(page.locator('#ranking-form select[name="system"]')).toHaveValue("colley");
  await expect(page.locator("#ranking-meta")).toContainText("Saved Snapshot:");
  await expect(page.locator("#ranking-meta")).toContainText("Dial Snapshot");
  await expect(page.locator("#ranking-rows")).toContainText("Dial M");

  await page.reload({ waitUntil: "domcontentloaded" });
  await page.locator('a[href="#rankings"]').click();
  await expect(page.locator("#saved-ranking-feedback")).toContainText("Loaded default snapshot Dial Snapshot.");
  await expect(page.locator("#ranking-meta")).toContainText("Saved Snapshot:");
  await expect(page.locator("#ranking-meta")).toContainText("Dial Snapshot");
  await expect(page.locator("#ranking-rows")).toContainText("Dial M");

  await page.locator('button[data-saved-refresh="1"]').click();
  await expect(page.locator("#saved-ranking-feedback")).toContainText("Refreshed snapshot Dial Snapshot.");
  await expect(page.locator("#ranking-meta")).toContainText("Saved Snapshot:");

  await page.locator('button[data-saved-delete="1"]').click();
  await expect(page.locator("#saved-ranking-feedback")).toContainText("Deleted saved snapshot Dial Snapshot.");
  await expect(page.locator("#saved-ranking-list")).not.toContainText("Dial Snapshot");
});

test("doubles details page teams, opponents, tournaments and scores independently", async ({page}) => {
  const teams = Array.from({length: 51}, (_, i) => ({
    ids: ["a", "b" + i], players: ["Alice", "Bob " + i], wins: 14, losses: 0,
    skill: 100 - i, partnership: 100 - i, events: 14
  }));
  await page.route("**/api/saved-rankings/42?*", route => route.fulfill({json: {snapshot: {
    savedRankingName: "H1", startDate: "2026-01-01", endDate: "2026-06-30",
    minTournaments: 3, tournamentNameLike: "Monthly",
    doubles: {system: "colley", events: 14, sets: 14, teams,
      individuals: [{id: "a", name: "Alice", wins: 14, losses: 0, events: 14, skill: 1}]}
  }}}));
  const queries: URLSearchParams[] = [];
  await page.route("**/api/doubles-history?*", route => {
    queries.push(new URL(route.request().url()).searchParams);
    const events = Array.from({length: 14}, (_, index) => {
      const i = Math.max(0, index - 5);
      return {name: "Monthly " + index, date: "2026-01-01", url: "https://example.org/" + index,
        sets: [{opponentIds: ["x", "y" + i], opponents: ["Another Player", "Opponent " + i],
          partner: "Bob 0", won: true, score: 3, against: 1}]};
    });
    return route.fulfill({json: {events}});
  });
  await page.goto(serverURL + "/ranking?format=doubles&snapshot=42");
  const entries = page.locator("#doubles-rows .doubles-entry");
  await expect(entries).toHaveCount(50);
  await page.locator("#doubles-pages").getByText("Next").click();
  await expect(entries).toHaveCount(1);
  await expect(entries.first()).toContainText("Bob 50");
  await page.locator("#doubles-pages").getByText("Previous").click();
  expect(queries).toHaveLength(0);
  const toggle = entries.first().getByRole("button");
  await toggle.press("Enter");
  const detail = page.locator("#doubles-rows .ranking-detail-row");
  const opponents = detail.locator(".ranking-matchup-toggle");
  await expect(opponents).toHaveCount(8);
  expect(queries[0].get("partnerId")).toBe("b0");
  expect(queries[0].get("tournamentNameLike")).toBe("Monthly");
  expect(queries[0].get("endDate")).toBe("2026-06-30");
  await opponents.first().click();
  const sets = detail.locator(".ranking-matchup-events").first();
  await expect(sets).toContainText("3–1");
  await sets.getByText("Next").click();
  await expect(sets.locator("li")).toHaveCount(1);
  await detail.getByRole("navigation", {name:"Opponent pages"}).getByText("Next").click();
  await expect(opponents).toHaveCount(1);
  const events = detail.locator(".ranking-events-panel");
  await expect(events.locator("a").first()).toHaveAttribute("href","https://example.org/13");
  await events.getByText("Next").click();
  await expect(events.locator("a").first()).toHaveText("Monthly 7");
  await toggle.click();
  await expect(detail).toBeHidden();
  await page.locator("[data-model=partnership]").click();
  await entries.first().locator("td").first().click();
  await expect(opponents).toHaveCount(8);
  expect(queries[1].get("partnerId")).toBe("b0");
  await page.setViewportSize({width: 360, height: 760});
  await page.locator("[data-model=individual]").click();
  await toggle.click();
  await expect(events).toContainText("With Bob 0");
  expect(queries[2].has("partnerId")).toBe(false);
  await opponents.first().click();
  await expect(sets).toContainText("With Bob 0");
  expect(await page.locator("#doubles-table").evaluate(el => el.scrollWidth <= el.clientWidth)).toBe(true);
  await toggle.click();
  await expect(detail).toBeHidden();
});

test("rating toggle keeps saved periods, leagues and doubles model", async ({page}) => {
  await page.route("**/api/saved-rankings?*", route => route.fulfill({json:{savedRankings:[{id:7,isDefault:true}]}}));
  await page.route("**/api/saved-rankings/7?*", route => {
    const params = new URL(route.request().url()).searchParams;
    const system = params.get("system");
    const score = system === "trueskill" ? 17.5 : 0.6;
    const team = {ids:["a","b"],players:["One","Two"],events:4,wins:6,losses:3,skill:score,partnership:score+1};
    return route.fulfill({json:{snapshot:{system,source:"saved",savedRankingId:7,savedRankingName:"Spring",
      startDate:"2026-01-01",endDate:"2026-06-30",minTournaments:3,
      players:[{name:"One",rank:1,score,wins:6,losses:3,tournaments:4}],
      doubles:{system,teams:[team],individuals:[{id:"a",name:"One",skill:score,wins:6,losses:3,events:4}],events:4,sets:9}}}});
  });
  const ts = page.locator("#rating-system [data-system=trueskill]");
  const colley = page.locator("#rating-system [data-system=colley]");
  for (const league of ["comelee","comeleeammy"]) {
    await page.goto(serverURL + "/ranking?league=" + league);
    await expect(page.locator("#ranking-rows")).toContainText("0.600");
    await ts.click();
    await expect(page.locator("#ranking-rows")).toContainText("17.500");
    await expect(page.locator("#ranking-summary")).toContainText("Spring");
    await expect(page).toHaveURL(/system=trueskill/);
    await colley.click();
    await expect(page.locator("#ranking-rows")).toContainText("0.600");
  }
  await page.setViewportSize({width:360,height:800});
  await page.goto(serverURL + "/ranking?format=doubles&model=partnership&unique=1");
  await page.locator("#find-doubles").fill("One");
  await expect(page.locator("#doubles-rows")).toContainText("1.6000");
  await ts.click();
  await expect(page.locator("#doubles-rows")).toContainText("18.5000");
  await expect(page.locator("#doubles-score")).toHaveText("TrueSkill");
  await expect(page.locator("#find-doubles")).toHaveValue("One");
  await expect(page.locator("#unique-teams")).toBeChecked();
  await page.locator("[data-model=individual]").click();
  await expect(page.locator("#doubles-rows")).toContainText("17.5000");
  await colley.click();
  await expect(page.locator("#doubles-rows")).toContainText("0.6000");
  expect(await page.evaluate(() => document.body.scrollWidth <= innerWidth)).toBe(true);
});

test("OOR preview requires confirmation and public sets open from either table", async ({ page }) => {
  expect((await page.request.get(serverURL + "/api/oor?playerId=2")).status()).toBe(401);
  await signIn(page);
  const panel = page.locator("#oor-admin");
  if (!await panel.isVisible()) await page.locator("#rankings [data-toggle-panel]").click();
  await panel.locator("summary").click();
  const local = panel.getByRole("combobox", {name:"Local player"});
  await local.fill("ob");
  await panel.getByRole("option", {name:/Bob · #2/}).click();
  await expect(panel.locator("#oor-player")).toBeVisible();
  const event = {name:"Away Open", date:"2026-02-05", url:"https://parry.gg/away/singles",
    tag:"Away Bob", matches:[{opponent:"Opponent", won:true, score:"2–1", round:"Pools"}]};
  let saved = false;
  await page.route("**/api/oor?*", route => {
    if (route.request().method() === "GET") return route.fulfill({json:[]});
    const body = route.request().postDataJSON();
    if (body.url) return route.fulfill({json:{...event,token:"token",entrants:{external:event,other:{...event,tag:"Someone Else"}}}});
    saved = body.playerId === 2 && body.token === "token" && body.entrant === "external";
    return route.fulfill({json:[event]});
  });
  await panel.getByLabel("Parry or start.gg singles event").fill(event.url);
  await panel.getByText("Preview matches").click();
  await expect(panel.getByText("Save attendance")).toBeDisabled();
  const tag = panel.getByRole("combobox", {name:"Bracket entrant"});
  await tag.fill("WAY b");
  await expect(panel.getByRole("option")).toHaveCount(1);
  await tag.press("ArrowDown");
  await tag.press("Enter");
  await expect(panel.locator("#oor-sets")).toContainText("2–1 vs Opponent");
  await tag.fill("nobody");
  await expect(panel.locator("#oor-sets")).toBeEmpty();
  await expect(panel.getByText("Save attendance")).toBeDisabled();
  await tag.fill("bob");
  await panel.getByRole("option", {name:/Away Bob/}).click();
  await expect(panel.locator("#oor-sets")).toContainText("2–1 vs Opponent");
  expect(saved).toBeFalsy();
  await panel.getByText("Save attendance for Bob").click();
  await expect(panel.locator("#oor-history")).toContainText("Away Open");
  expect(saved).toBeTruthy();
  await expect(panel.getByLabel("Parry or start.gg singles event")).toHaveValue(event.url);

  await page.route("**/api/saved-rankings?*", r => r.fulfill({json:{savedRankings:[]}}));
  await page.route("**/api/rankings?*", r => r.fulfill({json:{
    status:"ready",system:"colley",minTournaments:3,totalPlayers:1,startDate:"2026-01-01",endDate:"2026-06-30",
    players:[{rank:1,canonicalPlayerId:2,name:"Bob",score:.6,tournaments:8,records:[]}]
  }}));
  const total = {name:"Bob",events:9,points:9,localPoints:8,oorPoints:1,oor:[event]};
  await page.route("**/api/attendance?*", r => r.fulfill({json:new URL(r.request().url()).searchParams.has("sort")
    ? {totalPlayers:1,players:[{...total,series:3}]} : {2:{...total,series:{Weekly:8}}}}));
  await page.setViewportSize({width:360,height:740});
  await page.goto(serverURL + "/ranking");
  await expect(page.locator(".public-ranking-row .oor-link")).toHaveCount(0);
  await page.locator(".public-ranking-row .player-toggle").click();
  const oor = page.getByRole("region", {name:"Player events"}).getByRole("region", {name:"Out of region"});
  await expect(oor).toContainText("1 event");
  await expect(oor.getByRole("button")).toHaveText("View matches");
  for (const view of ["Rankings","Attendance"]) {
    if (view === "Attendance") await page.getByRole("button",{name:view,exact:true}).click();
    await page.getByRole("button",{name:"Out-of-region matches for Bob"}).click();
    const dialog = page.getByRole("dialog");
    await expect(dialog).toContainText("2–1");
    await expect(dialog.getByRole("link")).toHaveAttribute("href",event.url);
    await expect(dialog).toContainText("Opponent");
    await page.keyboard.press("Escape");
    await expect(dialog).toBeHidden();
  }
});

test("points filter preserves published ranks and attendance positions", async ({page}) => {
  await page.route("**/api/saved-rankings?*", r => r.fulfill({json:{savedRankings:[{id:42,isDefault:true}]}}));
  const query = (r: import("@playwright/test").Route) => new URL(r.request().url()).searchParams;
  const players = [
    {rank:1,canonicalPlayerId:1,name:"First",score:.7,tournaments:8,records:[]},
    {rank:2,canonicalPlayerId:2,name:"Second",score:.6,tournaments:9,records:[]}
  ];
  await page.route("**/api/saved-rankings/42?*", r => {
    const visible = query(r).get("minPoints")==="9" ? players.slice(1) : players;
    return r.fulfill({json:{snapshot:{savedRankingId:42,status:"ready",system:"colley",
      startDate:"2026-01-01",endDate:"2026-06-30",minTournaments:3,players:visible,totalPlayers:visible.length}}});
  });
  await page.route("**/api/attendance?*", r => r.fulfill({json:query(r).has("sort")
    ? {totalPlayers:1,players:[{rank:17,name:"Second",points:9,events:9,series:3}]}
    : {1:{points:8,events:8,series:{}},2:{points:9,events:9,series:{}}}}));
  await page.goto(serverURL+"/ranking");
  await page.getByRole("button",{name:"Filters",exact:true}).click();
  await page.getByLabel("Points at or above").fill("9");
  await page.getByRole("button",{name:"Apply filters"}).click();
  await expect(page.locator(".public-ranking-row")).toHaveCount(1);
  await expect(page.locator(".public-ranking-row td").first()).toHaveText("1 (2)");
  await expect(page.locator("#points-filter-status")).toContainText("Filtered rank (original rank)");
  const request=page.waitForRequest(r=>r.url().includes("/api/attendance?") && r.url().includes("sort="));
  await page.getByRole("button",{name:"Attendance",exact:true}).click();
  expect(new URL((await request).url()).searchParams.get("minPoints")).toBe("9");
  await expect(page.locator("#public-attendance-rows td").first()).toHaveText("1 (17)");
  await page.getByRole("button",{name:"Clear points filter"}).click();
  await page.locator('[data-ranking-view="rankings"]').click();
  await expect(page.locator(".public-ranking-row")).toHaveCount(2);
  await expect(page.locator(".public-ranking-row td:first-child")).toHaveText(["1", "2"]);
});

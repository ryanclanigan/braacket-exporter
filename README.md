# Tourknee

Tourknee is a tournament results and rankings app built for the Colorado Super Smash Bros. Melee community. It imports results from public Braacket leagues and Parry events, resolves player identities across tournaments, and turns those results into browsable rankings. A single Go server serves the public site, admin dashboard, and JSON API from a SQLite database.

| Surface | What you can do |
| --- | --- |
| Public rankings at `/ranking` | View the published ranking, inspect player records and event results, and compare any two players in the database. Matchup history groups sets by tournament and shows set scores and individual game scores where available. |
| Admin dashboard at `/` | Explore Colley, Elo, and TrueSkill rankings, save ranking snapshots, and choose which snapshot the public page displays. Search players, manage region mappings, and repair split player identities. |
| Imports and diagnostics | Discover a Braacket league, process its import queue, or import a single Braacket tournament or Parry event. Review run history, retry status, import attempts, and captured source pages in the dashboard. |

## Public API

Open [the interactive reference](http://127.0.0.1:8080/api/v1) on a running local server. The [OpenAPI specification](cmd/server/web/openapi.json) is served at `/api/v1/openapi.json`. When hosted under a prefix, include that prefix before `/api/v1`.

The API supports public GET and HEAD requests without a key. Browser clients can use cross-origin fetch without credentials. Published rankings use the current default snapshot. Events, players and sets read imported results, so they can reflect changes made after a snapshot was captured.

```sh
base=http://127.0.0.1:8080/api/v1
curl -fsS "$base/rankings?view=skill&limit=10"
curl -fsS "$base/rankings?view=individual&system=trueskill&limit=10"
curl -fsS "$base/players?search=Dial"
curl -fsS "$base/events?format=singles&league=comeleeammy&limit=5"
```

To fetch the latest doubles bracket and every page of its played sets with Python 3, run the following example against a local database with doubles imports.

```python
import json
from urllib.parse import urlencode
from urllib.request import urlopen

base = "http://127.0.0.1:8080/api/v1"

def get(resource, **params):
    with urlopen(f"{base}/{resource}?{urlencode(params)}", timeout=15) as response:
        return json.load(response)

for event in get("events", format="doubles", limit=1)["data"]:
    offset = 0
    while offset is not None:
        page = get("sets", eventId=event["id"], offset=offset)
        for result in page["data"]:
            winners = " / ".join(p["name"] for p in result["winner"])
            print(event["name"], winners, result["winnerScore"], result["loserScore"])
        offset = page["nextOffset"]
```

Treat event IDs as opaque and set IDs as unique only within an event. Use canonical player IDs to join results. A null ID indicates an unlinked competitor. Rankings include only qualified competitors. The event feed includes alternate formats and small brackets. Set results omit marked DQs, byes and invalid matchups.

### Bulk downloads

Download one league per request. Only the optional `league` parameter is supported.

```sh
curl -fsS "$base/export.zip?league=comelee" -o comelee.zip
curl -fsS "$base/export.zip?league=comeleeammy" -o amateur.zip
unzip -p comelee.zip manifest.json
```

Each ZIP comes from a single read transaction and can be reused for five minutes. Send the previous `ETag` in `If-None-Match` to skip unchanged downloads.

| File | Contents |
| --- | --- |
| `players.jsonl` | One public player per line |
| `events.jsonl` | All public events with a `format` of `singles` or `doubles` |
| `sets.jsonl` | Played sets with `eventId` linking to the event’s `id`. Use the pair of `eventId` and `id` as the key. |
| `rankings.json` | Published views keyed by name, each with `snapshot` and the full `data` array. Unavailable views are omitted. |
| `manifest.json` | Schema version 1, league and counts for players, events, sets and ranking views |

## Run locally

Use Go 1.23.0 or later and a C compiler with CGO enabled for the SQLite driver. The web assets are embedded in the Go binary.

From the repository root, import a league and start the server. The example uses the Colorado Melee league slug `comelee`.

```bash
export BRAACKET_LEAGUE_SLUG=comelee

go run ./cmd/sync discover
go run ./cmd/sync run
BRAACKET_SERVER_ADDR=127.0.0.1:8080 go run ./cmd/server
```

Open the dashboard at `http://127.0.0.1:8080/` and public rankings at `http://127.0.0.1:8080/ranking`. If you already have an imported database, set `BRAACKET_DB_PATH` to its path and start the server directly. Set a date range covering your imported tournaments in the dashboard's Rankings panel.

| Variable | Default | Purpose |
| --- | --- | --- |
| `BRAACKET_LEAGUE_SLUG` | Unset | Selects the league for discovery and imports. The sync CLI requires this variable or `--league`, which takes precedence. Server-side sync can infer the slug from an existing database. |
| `BRAACKET_DB_PATH` | `./data/braacket.sqlite` | Stores imported results, player identities and aliases, region mappings, import history, raw source pages, and ranking snapshots. |
| `BRAACKET_COOKIE_JAR_PATH` | `./data/braacket-cookies.json` | Persists HTTP session cookies between imports. |
| `TOURKNEE_ADMIN_PASSWORD_FILE` | `admin.htpasswd` beside the SQLite database | File containing a single username and bcrypt password hash. |
| `BRAACKET_SERVER_ADDR` | `:8080` | Sets the HTTP listen address. |

Use a separate SQLite file and cookie jar for each league.

## Admin sign-in

The dashboard and administrative API share one administrator account. When no credentials file exists the dashboard stays locked and public rankings remain available. Run the following as the service user, replacing `USERNAME` with your login. Apache’s `htpasswd` prompts for the password. Use at most 72 bytes for bcrypt.

```sh
mkdir -p data
(umask 077 && htpasswd -cB -C 12 data/admin.htpasswd USERNAME)
```

The command replaces the single account. Restart the server to load changes. Sessions expire after eight hours, on sign-out or on server restart. Keep the credentials file outside Git and separate from release archives.

Use HTTPS behind a reverse proxy that preserves the original Host header and proxies the entire application under one path. Plain HTTP sign-in is supported only on loopback. The browser sends the session cookie and a same-origin header on admin requests. API mutations also require `X-Tourknee-Admin: 1`. Guest access includes public ranking and attendance data, the published snapshot, event details, comparisons, and limited player search at `/api/ranking-players`. Other saved snapshots require sign-in.

## Calculate and publish rankings

The dashboard can compute Colley, Elo, and TrueSkill rankings using an inclusive date range, a minimum tournament count, and an optional tournament-name filter. The engines use imported, dated tournaments, group recognizable same-day bracket fragments for eligibility, and rate matches between eligible canonical players. Sets with negative scores are excluded as disqualifications.

Use **Save Snapshot** to store the ranking and its filters. Mark a snapshot as the default to publish it at `/ranking`. Use **Refresh Snapshot** to recompute it after new imports or identity repairs. With no default snapshot selected, the public page displays live Colley rankings using the last six months and a three-event minimum.

CO Melee doubles offers Team skill, Partnership and Players. A bracket needs at least three distinct teams that played a valid non-DQ set. Alternate formats such as Tandems, random teams, conjoined brackets and AceMod stay in the database and are excluded from ratings and attendance. Modified Colley rates each player against the difference between team averages, accounting for teammates and opponents across all qualifying doubles sets. Team skill averages both players’ ratings. Partnership applies ordinary Colley to each pair as a single competitor. Saving or refreshing uses the singles event minimum for all three doubles views. Teams must reach it together. Individual players can reach it across partners. **One team per player** walks the selected ranking from the top, keeping teams only when both players are still available. Search preserves those ranks. Snapshots that predate doubles Colley show live doubles results for the saved period.

The public page shows attendance points alongside ranking scores. Events with 8–31 entrants award one point, and events with 32 or more entrants award two points plus one for the winner. Events below eight entrants and appearances where the player was disqualified earn zero points. Each tournament series contributes up to eight points per player within the ranking period.

In **Rankings → Out-of-region attendance**, find the existing local player and paste a completed Parry or start.gg Melee singles event URL. Check the bracket tag and played sets before saving. To credit another player, select their local account and preview the retained link. Each league reuses up to four recent event previews for 15 minutes after the last preview request. Parry sets from different phases appear together when they share an account or entrant identity. Use **Remove** beside an entry to undo it. Expand a public ranking row and choose **Events → Out of region → View matches** for the saved sets and original bracket. The Attendance table also links to these matches through the OOR count. Changes appear on reload without regenerating rankings.

Each OOR event counts once toward attendance. Its one point becomes active when the player earns eight in-region points after series caps within the selected period and event filter. OOR events never affect ratings, ranking eligibility, or head-to-head records. Only the selected entrant’s results are saved.

All three engines are also available through `cmd/rank`. Use `--export` to write a JSON player array with rating fields and per-opponent records, and `--tournament-name-like` to narrow the event set.

```bash
go run ./cmd/rank colley --start-date 2026-01-01 --end-date 2026-06-30 \
  --min-tournaments 3 --export ./outputs/h1-2026-players.json
```

## Import and maintain data

### Braacket

`discover` scans a league's tournament listing, saves the source HTML, and adds new tournaments to the queue. `run` processes queued and retryable tournaments sequentially. Running it again recovers work left in progress by an interruption. Each import writes normalized results in a transaction.

| Sync command | Purpose |
| --- | --- |
| `go run ./cmd/sync discover --league <slug>` | Scan the league listing for new events. |
| `go run ./cmd/sync run --league <slug>` | Process the import queue. |
| `go run ./cmd/sync event <id-or-url>` | Import a single Braacket tournament. Add `--force` to reset and rebuild its normalized results from the source. |
| `go run ./cmd/sync reset-event <id-or-url>` | Clear one Braacket tournament's normalized results and return it to the queue. |

### Parry

Import public Parry results by event URL without an API key. For a multiphase event, preview the available brackets and pass one `--parry-bracket` flag per bracket you want to include. The CLI prompts for a selection in an interactive terminal, and automation requires explicit selectors.

```bash
go run ./cmd/sync parry-preview https://parry.gg/my-tournament/my-melee-singles
go run ./cmd/sync event https://parry.gg/my-tournament/my-melee-singles \
  --parry-bracket main/main
```

Selected brackets are combined into a single tournament record. The importer stores the selection in SQLite and uses it on subsequent imports unless you supply a new selection. Historical per-bracket records remain in their original format. See the [Parry migration follow-up](PARRY_MULTIPHASE_FOLLOWUP.md).

Set `TOURKNEE_NIGHTLY_PARRY=1` on the server to check imported Parry series at 11:55 p.m. Mountain Time. The job imports missing completed events from known organizers and follows the event slugs and bracket preferences in the league’s import history. The Sync Admin panel lists the tracked prefixes. For CO Melee, the series check also imports completed Melee doubles by team size across those editions. It links members using Parry account IDs and preserves reviewed links. Run the same check on demand with `go run ./cmd/sync parry-series --league comelee`.

Every saved ranking captures Colley and TrueSkill using the same dates, event filter and attendance minimum. The public standings and API default to Colley. Choose TrueSkill on the standings page or add `system=trueskill` to any rankings view. Team skill combines doubles player estimates, while partnership rates each pair independently. TrueSkill displays conservative scores (mean minus three standard deviations).

At startup the server fills missing variants from current imported results for the saved period through the original capture date. Later corrections to older events can affect a backfilled variant. The original snapshot and its publication timestamps stay intact. New captures and refreshes save the variants together.

After both nightly Parry passes finish, the server refreshes every saved snapshot whose league, date range and tournament filter match a newly imported event. This includes amateur and non-default rankings. Each snapshot refreshes once per batch, even when several events match. Successful imports count even if another series fails. A failed refresh preserves the previous snapshot and stays queued for retry. The admin Parry series sync also refreshes matching snapshots for its league. Standalone event imports and the standalone CLI leave snapshots unchanged.

In Saved Rankings, **Refresh nightly even without matching imports** additionally recalculates the default snapshot after a successful scheduled check with no matching events. Changing or clearing the default turns off this extra check.

### Player identities and regions

The reconciliation report identifies normalized display names shared by multiple Braacket league IDs or by league-backed and name-only player records. Review the underlying players before merging. A repair relinks tournament appearances to the retained player and records aliases for future imports. The dashboard supports batch repairs and an explicit opt-in for merging a name-only identity that has played sets.

```bash
go run ./cmd/reconcile identities --limit 20
go run ./cmd/reconcile fix-mixed-name-only --name "<display-name>"
go run ./cmd/reconcile fix-multiple-league-ids --name "<display-name>" --keep-league-id "<id>"
```

The dashboard's Mappings panel manages region assignments. The `cmd/regions` CLI supports listing regions, finding players, listing players in a region, and assigning or removing a player's mapping.

```bash
go run ./cmd/regions list
go run ./cmd/regions search-player --query "<display-name>"
go run ./cmd/regions players --region "<region-slug>"
```

## JSON API

| Area | Routes |
| --- | --- |
| Rankings | `GET /api/rankings` accepts `system`, `startDate`, `endDate`, `minTournaments`, `tournamentNameLike`, `limit`, `offset`, and `includeRecords`. |
| Players and results | `GET /api/players?search=<name>&limit=<n>`, `GET /api/player-events?playerId=<id>`, `GET /api/matchup-events?playerId=<id>&opponentId=<id>`, and `GET /api/attendance`. Event, matchup, and attendance queries accept the ranking date and tournament-name filters. |
| Snapshots | `GET` and `POST /api/saved-rankings`. Use `GET` or `DELETE /api/saved-rankings/{id}` for a snapshot, `POST` or `DELETE /api/saved-rankings/{id}/default` to set or clear the default, and `POST /api/saved-rankings/{id}/refresh` to recompute it. Set the extra nightly check with `POST /api/saved-rankings/{id}/auto-refresh` and `{"enabled":true}` or `{"enabled":false}` on the default. |
| Diagnostics and import controls | `GET /api/health`, `GET /api/overview`, and `GET /api/sync/{summary,runs,tournaments,tournament,source-page}`. Import actions use `POST /api/sync/{discover,run,discover-run,requeue,reset,import}`. |
| Regions and reconciliation | `GET /api/regions`, `POST /api/regions/{assign,unassign,delete}`, `GET /api/reconcile/report`, and `POST /api/reconcile/{fix-mixed-name-only,fix-multiple-league-ids}`. |

## Development

```bash
go test ./...
```

For the browser suite, install Node.js with `npm` and `npx`, and put the `sqlite3` CLI on your PATH. The Playwright spec seeds its own database and starts a local Go server.

```bash
npm install --no-save --package-lock=false @playwright/test
npx playwright install chromium
go run ./cmd/e2e
```

| Path | Responsibility |
| --- | --- |
| `cmd/server/` | HTTP handlers and embedded dashboard and public ranking pages. |
| `cmd/sync/`, `internal/synccore/` | Discovery, fetch and parsing, import queue, schema, and result storage. |
| `cmd/rank/`, `internal/{colley,elo,trueskill}/` | Ranking engines and command-line JSON exports. |
| `internal/{savedrankings,reconcile,regions}/` | Snapshots, identity repair, and region mappings shared by the applicable UI or CLI workflows. |
| `cmd/parity/`, `e2e/`, `test/fixtures/` | Compare samples of imported tournaments across two SQLite databases, run browser tests, and exercise parsers with source HTML fixtures. |

## Deployment and backups

Build the server with `go build -o tourknee-server ./cmd/server`. Run it with a persistent SQLite path and cookie jar, and use SQLite's `.backup` command for a consistent database snapshot. Configure the admin account on the host as described above. Do not serve the embedded dashboard files directly through a separate static server.

The Tourknee deployment uses local, Git-ignored systemd and nginx files under `ops/` and SSH helpers under `scripts/`. Where available, `deploy-tourknee.sh` deploys application code, and `sync-tourknee-prod.sh` runs imports remotely. The production database is the source of truth. Use `sync-tourknee-db.sh pull` to copy it locally. Restoring production from a local copy requires `sync-tourknee-db.sh push --force`. Both back up the destination and accept `--include-cookie-jar`. A push stops the service while replacing its database.

Tourknee is released under the [MIT License](LICENSE).

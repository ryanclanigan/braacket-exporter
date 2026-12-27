"""Export and transactionally append completed CO amateur brackets only."""
import argparse
import datetime as dt
import json
import os
import hashlib
import re
import sqlite3
from collections import Counter, defaultdict
from pathlib import Path
from urllib.parse import urlparse

LEAGUE = "comeleeammy"
EVENT = "braacket_id url name tournament_date date_text".split()
PLAYER = "braacket_player_id braacket_league_player_id name seed placement raw_json".split()
MATCH = "match_key stage_name round_name player1_name player2_name player1_score player2_score winner_name status raw_json".split()
LINKS = [p + "_tournament_player_id" for p in ("player1", "player2", "winner")]


def connect(path, mode):
    db = sqlite3.connect(Path(path).resolve().as_uri() + "?mode=" + mode, uri=True, timeout=30)
    db.row_factory = sqlite3.Row
    db.execute("PRAGMA foreign_keys=ON")
    return db


def fields(row, keys):
    return {k: row[k] for k in keys}


def export(paths):
    for path in paths:
        db = connect(path, "ro")
        db.execute("BEGIN")
        for row in db.execute("""SELECT * FROM tournaments WHERE league_slug=?
                AND queue_state='imported' ORDER BY id""", (LEAGUE,)):
            event = fields(row, EVENT)
            if event["url"].startswith("https://parry.gg/"):
                # Early staging imports predate league-specific Parry keys.
                event["braacket_id"] = "parry:" + event["url"][8:].replace("/", ":") + ":" + LEAGUE
                event["selectors"] = dict(db.execute(
                    "SELECT selector,import_enabled FROM parry_event_bracket_preferences WHERE event_id=?",
                    (row["braacket_id"],)))
            for table, cols in [("tournament_players", ["id"] + PLAYER), ("matches", LINKS + MATCH)]:
                event[table] = [fields(x, cols) for x in db.execute(
                    f"SELECT * FROM {table} WHERE tournament_id=? ORDER BY id",
                    (row["id"],))]
            yield event
        db.close()


def norm(s):
    return " ".join(s.lower().split())


def edition(name):
    m = re.search(r"(melee monday|foco(?: weekly wednesday)?|mines melee|touchdown tuesdays).*?\b(\d+)\b", norm(name))
    if m:
        return m[1].split()[0], int(m[2])
    return norm(name)


def insert(db, table, values):
    sql = f"INSERT INTO {table} ({','.join(values)}) VALUES ({','.join('?' for _ in values)})"
    return db.execute(sql, tuple(values.values())).lastrowid


def identity(db, player, now):
    key, name = player["braacket_league_player_id"], norm(player["name"])
    if not name:
        raise ValueError("missing player name")
    # Altitude Sickness 3 Bronze lists Current and [Cu] separately under
    # the same league ID. Keep the raw source ID but don't assign its alias
    # to Cu. Their matching main-event entries use the [Cu] identity.
    if key == "1BCA9589-67E0-41F2-AC30-F94A7220FF8C" and name in ("cu", "[cu]"):
        row = db.execute("""SELECT canonical_player_id FROM player_identity_aliases
            WHERE alias_type='normalized_name' AND alias_value='[cu]'""").fetchone()
        if not row:
            raise ValueError("missing verified [Cu] identity")
        return row[0]
    ids = {r[0] for r in db.execute("""SELECT id FROM players WHERE braacket_league_player_id=?
        UNION SELECT canonical_player_id FROM player_identity_aliases WHERE alias_type='league_id' AND alias_value=?
        UNION SELECT canonical_player_id FROM player_identity_aliases WHERE alias_type='normalized_name' AND alias_value=?""",
        (key, key, name))}
    if not ids:
        ids = {r[0] for r in db.execute("SELECT id FROM players WHERE lower(name)=?", (name,))}
    if len(ids) > 1:
        raise ValueError("ambiguous player " + name)
    if not ids:
        return insert(db, "players", dict(canonical_name="league:"+key if key else "name:"+name,
            first_seen_at=now, last_seen_at=now, **fields(player, PLAYER[:3])))
    pid = ids.pop()
    if key and not db.execute("""SELECT 1 FROM players WHERE braacket_league_player_id=?
            UNION SELECT 1 FROM player_identity_aliases WHERE alias_value=?""", (key, key)).fetchone():
        insert(db, "player_identity_aliases", dict(alias_type="league_id", alias_value=key,
               canonical_player_id=pid, created_at=now))
    return pid


def append(db, event, run, now):
    tid = insert(db, "tournaments", dict(**fields(event, EVENT), league_slug=LEAGUE,
        queue_state="imported", first_seen_at=now, last_seen_at=now, last_imported_at=now,
        last_attempted_at=now, first_seen_run_id=run))
    aid = insert(db, "tournament_import_attempts", dict(tournament_id=tid, run_id=run,
        status="succeeded", started_at=now, finished_at=now))
    refs = dict(tournament_id=tid, attempt_id=aid)
    mapping, seen = {}, set()
    for p in event["tournament_players"]:
        pid = identity(db, p, now)
        if pid in seen or p["id"] in mapping:
            raise ValueError("entrant collision: " + p["name"])
        seen.add(pid)
        mapping[p["id"]] = insert(db, "tournament_players", dict(**refs,
            canonical_player_id=pid, **fields(p, PLAYER)))
    for m in event["matches"]:
        a, b, winner = [mapping.get(m[k]) for k in LINKS]
        if not a or not b or a == b or winner not in (a, b):
            raise ValueError("unresolved match " + m["match_key"])
        insert(db, "matches", dict(**refs, **fields(m, MATCH), **dict(zip(LINKS, (a,b,winner)))))


def merge(db, events, apply=False):
    if "league_slug" not in {r[1] for r in db.execute("PRAGMA table_info(sync_runs)")}:
        raise RuntimeError("Initialize the multi-league schema before merging")
    now = dt.datetime.now(dt.timezone.utc).isoformat()
    report, counts = [], Counter()
    db.execute("BEGIN IMMEDIATE")
    try:
        existing = defaultdict(list)
        for row in db.execute("SELECT name,tournament_date,url FROM tournaments WHERE league_slug=?", (LEAGUE,)):
            if row["name"]:
                existing[edition(row["name"])].append(row)
        run = None
        for e in events:
            url = e["url"]
            if urlparse(url).hostname not in ("braacket.com","parry.gg") or not url.startswith("https://"):
                raise ValueError("invalid provider URL")
            if db.execute("SELECT 1 FROM tournaments WHERE braacket_id=? OR (url=? AND league_slug=?)",
                          (e["braacket_id"], url, LEAGUE)).fetchone():
                counts["existing"] += 1
                continue
            db.execute("SAVEPOINT bracket")
            try:
                date = dt.date.fromisoformat(e["tournament_date"] or "")
                if not e["name"] or not e["matches"]:
                    raise ValueError("missing name or matches")
                for other in existing[edition(e["name"])]:
                    if other["tournament_date"] and abs((date-dt.date.fromisoformat(other["tournament_date"])).days)<=1:
                        raise ValueError("possible overlap " + other["url"])
                current = run or insert(db, "sync_runs", dict(mode="merge", league_slug=LEAGUE,
                    started_at=now, finished_at=now, status="succeeded"))
                selectors = e.get("selectors", {})
                for other in db.execute("SELECT braacket_id FROM tournaments WHERE url=? AND league_slug<>?",
                                        (url, LEAGUE)):
                    prefs = dict(db.execute("SELECT selector,import_enabled FROM parry_event_bracket_preferences WHERE event_id=?",
                                            (other[0],)))
                    enabled = [s for s, active in selectors.items() if active]
                    if not enabled or any(prefs.get(s) != 0 for s in enabled):
                        raise ValueError("cannot confirm separate brackets for shared event")
                for selector, active in selectors.items():
                    insert(db, "parry_event_bracket_preferences", dict(event_id=e["braacket_id"],
                           selector=selector, import_enabled=active, updated_at=now))
                append(db, e, current, now)
            except (ValueError, sqlite3.IntegrityError) as err:
                db.execute("ROLLBACK TO bracket")
                report.append([url,str(err)])
            else:
                run = current
                existing[edition(e["name"])].append(e)
                counts["added"] += 1
                counts["matches"] += len(e["matches"])
            finally:
                db.execute("RELEASE bracket")
        if run:
            db.execute("UPDATE sync_runs SET imported_count=?,skipped_count=? WHERE id=?",
                       (counts["added"],counts["existing"]+len(report),run))
        if db.execute("PRAGMA foreign_key_check").fetchone():
            raise RuntimeError("foreign key check failed")
        if apply:
            db.commit()
        return dict(counts, review=report, applied=apply)
    finally:
        db.rollback()


if __name__ == "__main__":
    os.umask(0o077)
    parser = argparse.ArgumentParser(description=__doc__)
    sub = parser.add_subparsers(dest="command", required=True)
    sub.add_parser("export").add_argument("sources", nargs="+")
    merge_args = sub.add_parser("merge")
    merge_args.add_argument("destination")
    merge_args.add_argument("bundle")
    merge_args.add_argument("--apply", action="store_true")
    args = parser.parse_args()
    if args.command == "export":
        print(json.dumps(list(export(args.sources))))
    else:
        events = json.loads(Path(args.bundle).read_text())
        print("Bundle SHA256", hashlib.sha256(Path(args.bundle).read_bytes()).hexdigest())
        if not args.apply:
            # Preview on a private, disposable snapshot, even before server migration.
            source = connect(args.destination, "ro")
            db = sqlite3.connect("")
            source.backup(db)
            source.close()
            db.row_factory = sqlite3.Row
            db.execute("PRAGMA foreign_keys=ON")
            if "league_slug" not in {r[1] for r in db.execute("PRAGMA table_info(sync_runs)")}:
                print("Preview only. Deploy multi-league support before applying.")
                db.execute("ALTER TABLE sync_runs ADD COLUMN league_slug TEXT NOT NULL DEFAULT 'comelee'")
        else:
            db = connect(args.destination, "rw")
        if args.apply:
            backup = args.destination + ".before-ammy-" + dt.datetime.now(dt.timezone.utc).strftime("%Y%m%dT%H%M%S%f") + ".sqlite"
            with sqlite3.connect(backup) as dest:
                db.backup(dest)
            print("Backup", backup)
        print(json.dumps(merge(db, events, args.apply), indent=2))

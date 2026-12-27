"""Colorado doubles import. Run from repo root with Python 3.10+ and curl_cffi."""

import concurrent.futures
import hashlib
import json
import re
import sqlite3
import sys
import time
import zipfile
from pathlib import Path

CACHE = Path(".tmp/doubles")
API = "https://api.smash.gg/"
PARRY = "https://parry.gg/"
DB = "data/braacket.sqlite"


def fetch(url):
    path = CACHE / (hashlib.sha256(url.encode()).hexdigest() + ".json")
    if path.exists():
        return json.loads(path.read_text())
    if url.startswith(API):
        legacy = CACHE / ("start-" + url[len(API) :].split("?")[0].replace("/", "_"))
        if legacy.is_file():
            return json.loads(legacy.read_text())
    if "--offline" in sys.argv:
        raise FileNotFoundError(url)
    from curl_cffi import requests

    time.sleep(0.5)
    response = requests.get(url, timeout=25)
    response.raise_for_status()
    if url.startswith(PARRY):
        data = json.JSONDecoder().raw_decode(
            response.text.split("window.__remixContext = ", 1)[1]
        )[0]["state"]["loaderData"]
    else:
        data = response.json()["entities"]
    path.write_text(json.dumps(data))
    return data


def roots(db):
    for (
        tid,
        page,
    ) in db.execute("""SELECT t.id,p.html FROM tournaments t JOIN source_pages p
        ON t.id=p.tournament_id WHERE league_slug='comelee' AND page_type='tournament'"""):
        for link in re.findall(
            r"""href=['"](https?://(?:[\w.-]+\.)?(?:challonge\.com|start\.gg|smash\.gg|parry\.gg)/[^'"]+)""",
            page,
            re.I,
        ):
            db.execute(
                "INSERT OR IGNORE INTO tournament_sources VALUES (?,?)", (tid, link)
            )
    db.commit()
    urls = [
        row[0]
        for row in db.execute("""SELECT url FROM tournaments WHERE league_slug='comelee'
        UNION SELECT s.url FROM tournament_sources s JOIN tournaments t ON t.id=s.tournament_id
        WHERE t.league_slug='comelee'""")
    ]
    book = Path.home() / "Downloads/Melee_Attendance_History.xlsx"
    if book.exists():
        with zipfile.ZipFile(book) as archive:
            for name in archive.namelist():
                if name.endswith((".xml", ".rels")):
                    urls.append(archive.read(name).decode())
    for url in urls:
        for slug in re.findall(r"(?:start|smash)\.gg/tournament/([\w-]+)", url, re.I):
            yield API + "tournament/" + slug
        for slug in re.findall(r"parry\.gg/([\w-]+)", url, re.I):
            yield PARRY + slug


def loader(url, field):
    return next(v[field] for v in fetch(url).values() if v and field in v)


def parry(root):
    tournament = loader(root, "tournament")
    for preview in tournament["eventsList"]:
        if (
            preview["entrantSize"] != 2
            or preview["game"]["name"] != "Super Smash Bros. Melee"
        ):
            continue
        url = root + "/" + preview["slug"]
        event = loader(url, "event")
        if event["game"]["name"] != "Super Smash Bros. Melee" or event["state"] != 4:
            continue
        teams, matches = {}, {}
        for phase in event["phasesList"]:
            for bracket in phase["bracketsList"]:
                data = loader(
                    url + "/" + phase["slug"] + "/" + bracket["slug"], "bracketProto"
                )
                seeds = {}
                for seed in data["seedsList"]:
                    entrant = (seed.get("eventEntrant") or {}).get("entrant")
                    if not entrant:
                        continue
                    members = [(u["id"], u["gamerTag"]) for u in entrant["usersList"]]
                    teams[entrant["id"]] = [
                        ("parry:" + uid, tag) for uid, tag in members if uid
                    ]
                    seeds[seed["id"]] = entrant["id"]
                for m in data["matchesList"]:
                    if m["state"] != 4 or len(m["slotsList"]) != 2:
                        continue
                    a, b = sorted(m["slotsList"], key=lambda s: s["placement"])
                    if (
                        a["placement"] == b["placement"]
                        or not a["seedId"]
                        or not b["seedId"]
                    ):
                        continue
                    matches[m["id"]] = (
                        seeds[a["seedId"]],
                        seeds[b["seedId"]],
                        a["score"],
                        b["score"],
                        3 in (a["state"], b["state"]),
                    )
        yield (
            (
                "parry",
                event["id"],
                url,
                tournament["name"],
                event["name"],
                event["startDate"]["seconds"] or tournament["startDate"]["seconds"],
            ),
            teams,
            matches,
        )


def start(root):
    data = fetch(root + "?expand[]=event")
    for e in data["event"]:
        size = e.get("teamRosterSize") or {}
        if (
            e["videogameId"] != 1
            or size.get("minPlayers") != 2
            or size.get("maxPlayers") != 2
        ):
            continue
        detail = fetch(API + f"event/{e['id']}?expand[]=phase&expand[]=groups")
        teams, matches = {}, {}
        for group in detail.get("groups") or []:
            bracket = fetch(
                API
                + f"phase_group/{group['id']}?expand[]=sets&expand[]=seeds&expand[]=entrants"
            )
            for team in bracket.get("entrants") or []:
                members = []
                for pid in team["participantIds"]:
                    player = team["mutations"]["participants"][str(pid)]
                    members.append(
                        (
                            "startgg:player:" + str(player["playerId"])
                            if player.get("playerId")
                            else f"startgg:participant:{pid}",
                            player.get("gamerTag") or f"Participant {pid}",
                        )
                    )
                teams[team["id"]] = members
            for m in bracket.get("sets") or []:
                if m["state"] != 3 or not m.get("winnerId") or not m.get("loserId"):
                    continue
                scores = {m[f"entrant{i}Id"]: m.get(f"entrant{i}Score") for i in (1, 2)}
                w, l = m["winnerId"], m["loserId"]
                matches[m["id"]] = (w, l, scores[w], scores[l], -1 in scores.values())
        yield (
            (
                "startgg",
                e["id"],
                "https://www.start.gg/" + e["slug"],
                data["tournament"]["name"],
                e["name"],
                e.get("startAt") or data["tournament"]["startAt"],
            ),
            teams,
            matches,
        )


def save(db, meta, teams, matches):
    from datetime import datetime
    from zoneinfo import ZoneInfo

    site, ident, url, tournament, name, seconds = meta
    key = f"{site}:{ident}"
    if not seconds or not matches:
        print("EMPTY", url, flush=True)
        return
    date = (
        datetime.fromtimestamp(seconds, ZoneInfo("America/Denver")).date().isoformat()
    )
    for members in teams.values():
        if len(members) != 2 or len({pid for pid, _ in members if pid}) != 2:
            raise ValueError(f"incomplete team in {url}")
    for winner, loser, *_ in matches.values():
        if len({pid for pid, _ in teams[winner] + teams[loser]}) != 4:
            raise ValueError(f"overlapping teams in {url}")
    with db:
        if db.execute("SELECT 1 FROM doubles_events WHERE id=?", (key,)).fetchone():
            return
        db.execute(
            "INSERT INTO doubles_events VALUES(?,?,?,?)",
            (key, tournament + " - " + name.strip(), date, url),
        )
        db.executemany(
            "INSERT INTO doubles_members VALUES(?,?,?,?)",
            [(key, t, p, tag) for t, members in teams.items() for p, tag in members],
        )
        db.executemany(
            "INSERT INTO doubles_sets VALUES(?,?,?,?,?,?,?)",
            [(key, i, *row) for i, row in matches.items()],
        )


def collect(root):
    try:
        for event in parry(root) if root.startswith(PARRY) else start(root):
            yield event
    except Exception as error:
        print("ERROR", root, repr(error), flush=True)


def resolve_singles(db):
    # Parry exports link to the tournament. Only refine an unambiguous singles link.
    rows = db.execute("""SELECT s.tournament_id,s.url,t.name FROM tournament_sources s
        JOIN tournaments t ON t.id=s.tournament_id WHERE s.url LIKE 'https://parry.gg/%'
        AND t.league_slug='comelee' AND lower(t.name) LIKE '%singles%'""").fetchall()
    with db:
        for tid, root, title in rows:
            if root.count("/") != 3:
                continue
            try:
                events = loader(root, "tournament")["eventsList"]
            except (FileNotFoundError, StopIteration):
                continue
            candidates = [
                e
                for e in events
                if e["entrantSize"] == 1
                and e["game"]["name"] == "Super Smash Bros. Melee"
                and e["name"].lower().strip()
                in (
                    "singles",
                    "melee singles",
                    "ssbm singles",
                    title.split(" - ")[-1].strip().lower(),
                )
            ]
            if len(candidates) == 1:
                db.execute(
                    "INSERT OR IGNORE INTO tournament_sources VALUES (?,?)",
                    (tid, root + "/" + candidates[0]["slug"]),
                )


def main():
    CACHE.mkdir(exist_ok=True, parents=True)
    db = sqlite3.connect(DB, timeout=20)
    db.execute("PRAGMA foreign_keys=ON")
    db.executescript(Path(__file__).with_name("schema.sql").read_text())
    targets = sorted(set(roots(db)), reverse=True)
    if "--parry" in sys.argv:
        targets = [url for url in targets if url.startswith(PARRY)]
    print(len(targets), "tournaments", flush=True)
    with concurrent.futures.ThreadPoolExecutor(4) as pool:
        for events in pool.map(lambda root: list(collect(root)), targets):
            for event in events:
                try:
                    save(db, *event)
                except (ValueError, KeyError) as error:
                    print("INVALID", event[0][2], error, flush=True)

    resolve_singles(db)
    with db:
        db.execute("""INSERT OR IGNORE INTO braacket_event_sources(tournament_id,source_url)
            SELECT id,source_url FROM resolved_tournaments WHERE league_slug='comelee'
            AND url LIKE 'https://braacket.com/%' AND source_url<>url""")


if __name__ == "__main__":
    main()

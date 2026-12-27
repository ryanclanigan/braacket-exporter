"""Collect Colorado Melee doubles from cached source links and the attendance workbook."""

import argparse
import collections
import concurrent.futures
import csv
import json
import re
import sqlite3
import subprocess
import zipfile
from datetime import datetime
from pathlib import Path
from zoneinfo import ZoneInfo

import history

CACHE = Path(".tmp/doubles")
LINK = re.compile(
    r"(?<![\w-])(?:start|smash)\.gg/tournament/([\w-]+)(?:/events?/([\w-]+))?|(?<![\w-])parry\.gg/([\w-]+)(?:/([\w-]+))?",
    re.IGNORECASE,
)


def direct_parry_events():
    # Braacket records sometimes point only to a Challonge copy of singles.
    for url in Path(__file__).with_name("parry-events.txt").read_text().splitlines():
        match = re.fullmatch(r"https://parry\.gg/([\w-]+)/([\w-]+)", url.strip())
        if not match:
            raise ValueError(f"Invalid Parry event URL: {url}")
        yield match.groups()


def recover_parry_sources(db):
    # Preserve the intermediary link even if a later run refreshes Braacket.
    with Path(__file__).with_name("parry-source-links.csv").open() as f:
        mapping = {
            row["challonge"].split("/")[-1]: row["parry"] for row in csv.DictReader(f)
        }
    db.execute("""create table if not exists parry_source_history(
        tournament_id integer primary key references tournaments(id) on delete cascade,
        challonge_url text not null, parry_url text not null)""")
    for (
        tid,
        url,
    ) in db.execute("""select s.tournament_id,s.source_url from braacket_event_sources s
        join tournaments t on t.id=s.tournament_id where t.league_slug='comelee'
        and s.source_url like '%challonge.com/%'""").fetchall():
        target = mapping.get(url.rstrip("/").split("/")[-1])
        if target:
            db.execute(
                "insert or replace into parry_source_history values(?,?,?)",
                (tid, url, target),
            )
            db.execute(
                "update braacket_event_sources set source_url=? where tournament_id=?",
                (target, tid),
            )


def discover(db, workbook):
    roots = set()
    sources = {}
    rows = db.execute("""select t.id,t.url,s.html from tournaments t left join source_pages s
        on s.tournament_id=t.id and s.page_type='tournament' where t.league_slug='comelee'""")
    for ident, url, page in rows:
        links = set()
        for href in re.findall(r"""href=['"]([^'"]+)""", page) if page else [url]:
            links.update(LINK.findall(href))
        # Braacket repeats a truncated version of the link in its meta tags.
        for slug, event, parry, bracket in links:
            roots.add(("parry" if parry else "start", parry or slug))
        if page and links:
            paths = {
                (
                    "https://parry.gg/" + p + "/" + b
                    if p
                    else "https://www.start.gg/tournament/" + s + "/event/" + e
                )
                for s, e, p, b in links
                if e or b
            }
            if paths and all(max(paths, key=len).startswith(x) for x in paths):
                sources[ident] = max(paths, key=len)
    with zipfile.ZipFile(workbook) as book:
        for name in book.namelist():
            if name.endswith((".xml", ".rels")):
                for slug, _, parry, _ in LINK.findall(book.read(name).decode()):
                    roots.add(("parry" if parry else "start", parry or slug))
    return roots, sources


def fetch(site, path, *, refresh=False):
    key = CACHE / (site + "-" + path.replace("/", "_"))
    if key.exists() and not refresh:
        try:
            return json.loads(key.read_text())
        except json.JSONDecodeError:
            if offline:
                raise
    if offline:
        raise FileNotFoundError(str(key))
    if site == "start":
        expand = {
            "tournament": ["event"],
            "event": ["groups", "phase"],
            "phase_group": ["sets", "seeds", "entrants"],
        }[path.split("/")[0]]
        url = (
            "https://api.smash.gg/"
            + path
            + "?"
            + "&".join("expand%5B%5D=" + x for x in expand)
        )
    else:
        url = "https://parry.gg/" + path
    raw = subprocess.check_output(
        ["curl", "-fsSL", "--max-time", "30", "--retry", "2", url]
    ).decode()
    if site == "start":
        data = json.loads(raw)["entities"]
    else:
        loaders = json.JSONDecoder().raw_decode(
            raw.split("window.__remixContext = ")[1]
        )[0]["state"]["loaderData"]
        data = next(v for v in loaders.values() if v and "event" in v)
    if not refresh:
        key.write_text(json.dumps(data))
    return data


def is_pair(e):
    size = e.get("teamRosterSize") or {}
    return size.get("minPlayers") == size.get("maxPlayers") == 2


def crawl(root):
    site, slug = root
    if site == "start":
        events = fetch(site, "tournament/" + slug)["event"]
        for e in events:
            if e["videogameId"] == 1 and is_pair(e):
                detail = fetch(site, "event/" + str(e["id"]))
                for g in detail.get("groups", []):
                    fetch(site, "phase_group/" + str(g["id"]))
    else:
        for event in parry_events[slug]:
            path = slug + "/" + event
            data = fetch(site, path)
            for phase in data["event"]["phasesList"]:
                for bracket in phase["bracketsList"]:
                    if bracket["id"] != (data.get("bracketProto") or {}).get("id"):
                        fetch(site, path + "/" + phase["slug"] + "/" + bracket["slug"])


def attempt(root):
    try:
        crawl(root)
    except (
        OSError,
        LookupError,
        ValueError,
        TypeError,
        StopIteration,
        subprocess.SubprocessError,
    ) as error:
        print(root, error, flush=True)


def start_results(event):
    teams, matches = {}, {}
    detail = fetch("start", "event/" + str(event["id"]))
    if "groups" not in detail and event["state"] == 1:
        return teams, matches
    for group in detail["groups"]:
        data = fetch("start", "phase_group/" + str(group["id"]))
        if str(data["groups"]["id"]) != str(group["id"]):
            raise ValueError("wrong group")
        for team in data.get("entrants", []):
            members = []
            for pid in team["participantIds"]:
                user = team["mutations"]["participants"][str(pid)]
                key = (
                    "player:" + str(user["playerId"])
                    if user.get("playerId")
                    else "participant:" + str(pid)
                )
                members.append(("startgg:" + key, user.get("gamerTag") or key))
            teams[team["id"]] = members
        for match in data.get("sets", []):
            if (
                match["state"] != 3
                or not match.get("winnerId")
                or not match.get("loserId")
            ):
                continue
            scores = [match.get("entrant1Score"), match.get("entrant2Score")]
            if match["winnerId"] == match["entrant2Id"]:
                scores.reverse()
            matches[match["id"]] = (
                match["winnerId"],
                match["loserId"],
                *scores,
                -1 in scores,
            )
    return teams, matches


def parry_results(path, data):
    teams, matches = {}, {}
    for phase in data["event"]["phasesList"]:
        for preview in phase["bracketsList"]:
            b = data.get("bracketProto") or {}
            if preview["id"] != b.get("id"):
                b = fetch("parry", path + "/" + phase["slug"] + "/" + preview["slug"])[
                    "bracketProto"
                ]
            if b["id"] != preview["id"]:
                raise ValueError("wrong bracket")
            seeds = {}
            for seed in b["seedsList"]:
                entry = seed.get("eventEntrant")
                if not entry or not entry.get("entrant"):
                    continue
                seeds[seed["id"]] = entry["entrant"]["id"]
                teams[entry["entrant"]["id"]] = [
                    ("parry:" + u["id"], u["gamerTag"])
                    for u in entry["entrant"]["usersList"]
                    if u["id"]
                ]
            for match in b["matchesList"]:
                if match["state"] != 4 or len(match["slotsList"]) != 2:
                    continue
                w, l = sorted(match["slotsList"], key=lambda x: x["placement"])
                if (
                    w["placement"] == l["placement"]
                    or not w["seedId"]
                    or not l["seedId"]
                ):
                    continue
                matches[match["id"]] = (
                    seeds[w["seedId"]],
                    seeds[l["seedId"]],
                    w["score"],
                    l["score"],
                    3 in (w["state"], l["state"]),
                )
    return teams, matches


def save(db, key, name, seconds, url, teams, matches):
    date = (
        datetime.fromtimestamp(seconds, ZoneInfo("America/Denver")).date().isoformat()
    )
    if not matches:
        return
    if not seconds or any(
        len({p for p, _ in members}) != 2 or len(members) != 2
        for members in teams.values()
    ):
        raise ValueError("missing date or incomplete team")
    for w, l, *_ in matches.values():
        if len({p for p, _ in teams[w] + teams[l]}) != 4:
            raise ValueError("overlapping teams")
    with db:
        db.execute("delete from doubles_events where id=?", (key,))
        db.execute("insert into doubles_events values(?,?,?,?)", (key, name, date, url))
        db.executemany(
            "insert into doubles_members values(?,?,?,?)",
            [(key, t, p, tag) for t, members in teams.items() for p, tag in members],
        )
        db.executemany(
            "insert into doubles_sets values(?,?,?,?,?,?,?)",
            [(key, i, *row) for i, row in matches.items()],
        )


def tournament_root(url):
    match = LINK.search(url)
    if match:
        slug, _, parry, _ = match.groups()
        return ("parry", parry) if parry else ("start", slug)


def resolve_players(db):
    conflicts = set()
    if db.execute(
        "select 1 from sqlite_master where type='table' and name='startgg_identity_evidence'"
    ).fetchone():
        conflicts = {
            row[0]
            for row in db.execute(
                "select account from startgg_identity_evidence where decision='conflict'"
            )
        }
    ids = collections.defaultdict(set)
    names = collections.defaultdict(set)
    rosters = collections.defaultdict(set)
    for pid, account, tag in db.execute(
        "select id,braacket_league_player_id,name from players"
    ):
        ids[account].add(pid)
        names[tag.strip().casefold()].add(pid)
    for kind, value, pid in db.execute(
        "select alias_type,alias_value,canonical_player_id from player_identity_aliases"
    ):
        if kind == "league_id":
            ids[value].add(pid)
        elif kind == "normalized_name":
            names[value.strip().casefold()].add(pid)
    for (
        pid,
        account,
        tag,
        url,
    ) in db.execute("""select tp.canonical_player_id,tp.braacket_league_player_id,tp.name,coalesce(s.source_url,t.url)
        from tournament_players tp join tournaments t on t.id=tp.tournament_id
        left join braacket_event_sources s on s.tournament_id=t.id
        where tp.canonical_player_id is not null and t.league_slug='comelee'"""):
        ids[account].add(pid)
        root = tournament_root(url)
        if root:
            rosters[root, tag.strip().casefold()].add(pid)
    candidates = collections.defaultdict(set)
    seen = collections.defaultdict(set)
    for (
        account,
        tag,
        url,
        event,
    ) in db.execute("""select player_id,tag,url,event_id from doubles_members
        join doubles_events on id=event_id"""):
        seen[account].add(event)
        tag = tag.strip().casefold()
        if tag not in ("", "unknown", "deleted user", "anonymous", "guest", "bye"):
            candidates[account].update(rosters[tournament_root(url), tag] or names[tag])
    links = {}
    for account in seen:
        if account in conflicts and not ids[account]:
            continue
        options = ids[account] or candidates[account]
        if len(options) == 1:
            links[account] = (next(iter(options)), "account" if ids[account] else "tag")
    for account, pid, decision in db.execute(
        "select account,player_id,decision from doubles_review"
    ):
        if decision == "ignored":
            links.pop(account, None)
        else:
            links[account] = (pid, decision)
    # A shared tag cannot establish identity if both accounts played the same event.
    occupied = collections.defaultdict(set)
    for account, (pid, _) in links.items():
        for event in seen[account]:
            occupied[event, pid].add(account)
    with db:
        db.execute("delete from doubles_player_links")
        db.executemany(
            "insert into doubles_player_links values(?,?,?)",
            [
                (account, pid, method)
                for account, (pid, method) in links.items()
                if method == "account"
                or all(len(occupied[event, pid]) == 1 for event in seen[account])
            ],
        )

        history.match(db, tournament_root)
        apply_review(db)


def apply_review(db):
    db.execute(
        "delete from doubles_player_links where player_id in (select account from doubles_review)"
    )
    db.execute("""insert into doubles_player_links select account,player_id,decision from doubles_review
        where decision!='ignored'""")
    if db.execute("""select 1 from doubles_resolved_members where canonical_player_id is not null
            group by event_id,canonical_player_id having count(distinct player_id)>1 limit 1""").fetchone():
        raise ValueError("Review would assign two accounts to one player in one event")


def ingest(db, roots, sources):
    db.execute("pragma foreign_keys=on")
    db.executescript(Path(__file__).with_suffix(".sql").read_text())
    with db:
        db.executemany(
            "insert or replace into braacket_event_sources values(?,?)", sources.items()
        )
        recover_parry_sources(db)
    for site, slug in sorted(roots):
        try:
            if site == "start":
                data = fetch(site, "tournament/" + slug)
                for e in data["event"]:
                    url = "https://www.start.gg/" + e["slug"]
                    if e["videogameId"] == 1 and is_pair(e):
                        save(
                            db,
                            "startgg:" + str(e["id"]),
                            data["tournament"]["name"] + " - " + e["name"],
                            e.get("startAt") or data["tournament"]["startAt"],
                            url,
                            *start_results(e),
                        )
            else:
                for event in parry_events[slug]:
                    path = slug + "/" + event
                    data = fetch(site, path)
                    e = data["event"]
                    if (
                        e["entrantSize"] == 2
                        and e["game"]["name"] == "Super Smash Bros. Melee"
                    ):
                        t = data["tournament"]
                        save(
                            db,
                            "parry:" + e["id"],
                            t["name"] + " - " + e["name"],
                            e["startDate"]["seconds"] or t["startDate"]["seconds"],
                            "https://parry.gg/" + path,
                            *parry_results(path, data),
                        )
        except sqlite3.Error:
            raise
        except (
            OSError,
            LookupError,
            ValueError,
            TypeError,
            StopIteration,
            subprocess.SubprocessError,
        ) as err:
            print("Skipped", slug, repr(err))


def export_reports(db):
    history.reports(db, CACHE)
    reports = {
        "rankings": "select * from doubles_rankings order by rank,tag",
        "identities": """select m.player_id as source_account, m.tag as event_tag, m.canonical_player_id,p.name as canonical_name,coalesce(m.method,(select decision from doubles_review where account=m.player_id),'unlinked') as method,
            count(distinct event_id) events from doubles_resolved_members m
            left join players p on p.id=m.canonical_player_id
            group by m.player_id,m.tag,m.method order by m.method,events desc""",
        "teams": """select e.date,e.name,e.url,m.team_id,m.tag,m.player_id,m.canonical_player_id,
            m.method from doubles_events e join doubles_resolved_members m on e.id=m.event_id
             order by e.date,e.id,m.team_id""",
    }
    for name, sql in reports.items():
        with (CACHE / (name + ".csv")).open("w", newline="") as output:
            rows = db.execute(sql)
            writer = csv.writer(output)
            writer.writerow([col[0] for col in rows.description])
            for row in rows:
                writer.writerow(
                    [
                        "'" + v
                        if isinstance(v, str) and v.startswith(("=", "+", "-", "@"))
                        else v
                        for v in row
                    ]
                )


offline = False
parry_events = collections.defaultdict(set)
if __name__ == "__main__":
    CACHE.mkdir(parents=True, exist_ok=True)
    db = sqlite3.connect("data/braacket.sqlite")
    roots, sources = discover(
        db, Path.home() / "Downloads/Melee_Attendance_History.xlsx"
    )
    for slug, event in direct_parry_events():
        roots.add(("parry", slug))
        parry_events[slug].add(event)
    for url, page in db.execute(
        "select url,html from source_pages where page_type='parry-event'"
    ):
        slug = url.split("/")[3]
        for group in re.findall(r'"siblingPathsList":(\[.*?\])', page):
            for e in json.loads(group):
                if e["type"] == 1 and re.search(
                    "doub|dub|2v2|tandem", e["name"], re.IGNORECASE
                ):
                    parry_events[slug].add(e["slug"])
    print(len(roots), len(sources), len(parry_events), flush=True)
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument(
        "--import",
        dest="ingest",
        action="store_true",
        help="Import cached results offline",
    )
    parser.add_argument("--parry-only", action="store_true")
    args = parser.parse_args()
    if args.parry_only:
        roots = {r for r in roots if r[0] == "parry"}
    if args.ingest:
        offline = True
        ingest(db, roots, sources)
        resolve_players(db)
        export_reports(db)
        raise SystemExit
    with concurrent.futures.ThreadPoolExecutor(4) as pool:
        list(
            pool.map(
                attempt,
                sorted(
                    roots,
                    key=lambda r: not (CACHE / ("start-tournament_" + r[1])).exists(),
                ),
            )
        )

"""Refresh current start.gg names for doubles leaderboard candidates."""

import argparse
import concurrent.futures
import json
import sqlite3
import subprocess
from pathlib import Path

import doubles


def current(account):
    number = account.removeprefix("startgg:player:")
    if not number.isdecimal():
        raise ValueError(account)
    try:
        raw = subprocess.check_output(
            [
                "curl",
                "-fsSL",
                "--max-time",
                "20",
                "--retry",
                "2",
                "https://api.smash.gg/player/" + number,
            ]
        )
        player = json.loads(raw)["entities"]["player"]
        if str(player["id"]) == number:
            return account, player["gamerTag"]
    except (subprocess.SubprocessError, ValueError, LookupError, TypeError) as exc:
        print(account, exc, flush=True)
    return account, None


def users(node):
    if isinstance(node, dict):
        for user in node.get("usersList") or []:
            if user.get("id") and "gamerTag" in user:
                yield (
                    "parry:" + user["id"],
                    None if user.get("isAnonymous") else user["gamerTag"],
                )
        for value in node.values():
            yield from users(value)
    elif isinstance(node, list):
        for value in node:
            yield from users(value)


def parry(url):
    path = url.removeprefix("https://parry.gg/")
    try:
        data = doubles.fetch("parry", path, refresh=True)
        found = dict(users(data))
        if not found:
            for phase in data["event"]["phasesList"]:
                for bracket in phase["bracketsList"]:
                    detail = doubles.fetch(
                        "parry",
                        path + "/" + phase["slug"] + "/" + bracket["slug"],
                        refresh=True,
                    )
                    found.update(users(detail))
        return found
    except (
        subprocess.SubprocessError,
        ValueError,
        LookupError,
        TypeError,
        StopIteration,
    ) as exc:
        print(path, exc, flush=True)
        return {}


def refresh_parry(db):
    urls = [
        r[0]
        for r in db.execute(
            "select distinct url from doubles_events where id like 'parry:%' order by date"
        )
    ]
    found = {}
    with concurrent.futures.ThreadPoolExecutor(4) as pool:
        for group in pool.map(parry, urls):
            found.update(group)
    print("Parry", len(found), flush=True)
    with db:
        db.execute("delete from doubles_profiles where account like 'parry:%'")
        db.executemany(
            "insert into doubles_profiles(account,tag) values(?,?)", found.items()
        )


if __name__ == "__main__":
    db = sqlite3.connect("data/braacket.sqlite")
    db.executescript(Path(doubles.__file__).with_suffix(".sql").read_text())
    parser = argparse.ArgumentParser()
    parser.add_argument("--parry-only", action="store_true")
    args = parser.parse_args()
    refresh_parry(db)
    if args.parry_only:
        doubles.export_reports(db)
        raise SystemExit
    accounts = [
        row[0]
        for row in db.execute("""select distinct m.player_id from doubles_members m
      left join doubles_player_links l using(player_id)
      join doubles_records r on r.player_id=coalesce('player:'||l.canonical_player_id,m.player_id)
      where r.events>=5 and m.player_id like 'startgg:player:%'""")
    ]
    print(len(accounts), flush=True)
    with concurrent.futures.ThreadPoolExecutor(5) as pool:
        for account, tag in pool.map(current, accounts):
            with db:
                db.execute(
                    "insert or replace into doubles_profiles(account,tag) values(?,?)",
                    (account, tag),
                )

    doubles.export_reports(db)

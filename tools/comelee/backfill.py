"""Backfill Colorado league_id aliases from original singles results."""

import concurrent.futures
import sqlite3
import subprocess

import doubles


def sources(db):
    for tid, url in db.execute(
        """select t.id,s.source_url from tournaments t join braacket_event_sources s on t.id=s.tournament_id where t.league_slug='comelee'"""
    ):
        m = doubles.LINK.search(url)
        if m and m[1] and m[2]:
            yield tid, m[1], m[2]


def singles(row):
    _tid, slug, event = row
    data = doubles.fetch("start", "tournament/" + slug)
    # The original URL can redirect after a tournament slug changes.
    path = data["tournament"]["slug"] + "/event/" + event
    matches = [
        e
        for e in data["event"]
        if e["slug"] == path and e["videogameId"] == 1 and e["type"] == 1
    ]
    if len(matches) != 1:
        raise ValueError("no exact Melee singles event")
    eid = matches[0]["id"]
    detail = doubles.fetch("start", "event/" + str(eid))
    groups = []
    for g in detail["groups"]:
        data = doubles.fetch("start", "phase_group/" + str(g["id"]))
        if data["groups"]["id"] != g["id"] or any(
            e["eventId"] != eid for e in data.get("entrants", [])
        ):
            raise ValueError("group mismatch")
        groups.append(data)
    return groups


def download(row):
    try:
        singles(row)
    except (ValueError, LookupError, OSError, subprocess.SubprocessError) as exc:
        print(row, exc, flush=True)


if __name__ == "__main__":
    db = sqlite3.connect("data/braacket.sqlite")
    rows = list(sources(db))
    print(len(rows), flush=True)
    with concurrent.futures.ThreadPoolExecutor(5) as pool:
        list(pool.map(download, rows))

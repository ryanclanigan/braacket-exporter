"""Provisional player Elo. Each day's sets use the same pre-day ratings."""

import argparse
import csv
import itertools
import sqlite3
import sys
from collections import defaultdict


def rankings(db, start, end, minimum):
    ratings = defaultdict(lambda: 1500.0)
    tags, events, wins, losses = (
        {},
        defaultdict(set),
        defaultdict(int),
        defaultdict(int),
    )
    teams = defaultdict(list)
    for eid, tid, pid, tag in db.execute("SELECT * FROM doubles_members"):
        teams[eid, tid].append((pid, tag))
    rows = db.execute(
        """SELECT e.date,e.id,s.winner,s.loser FROM doubles_events e
        JOIN doubles_sets s ON s.event_id=e.id WHERE s.dq=0 AND e.date BETWEEN ? AND ?
        AND lower(e.name) NOT LIKE '%conjoin%' AND lower(e.name) NOT LIKE '%tandem%'
        AND lower(e.name) NOT LIKE '%random%' AND lower(e.name) NOT LIKE '%acemod%' AND lower(e.name) NOT LIKE '%doubles grand finals%' ORDER BY e.date,e.id,s.set_id""",
        (start, end),
    )
    for _, day in itertools.groupby(rows, key=lambda row: row[0]):
        changes = defaultdict(float)
        for _, eid, w, l in day:
            a, b = teams[eid, w], teams[eid, l]
            if len(a) != 2 or len(b) != 2 or len({p for p, _ in a + b}) != 4:
                raise ValueError("Invalid roster: " + eid)
            gap = (sum(ratings[p] for p, _ in a) - sum(ratings[p] for p, _ in b)) / 2
            delta = 24 / (1 + 10 ** (gap / 400))
            for roster, change, count in [(a, delta, wins), (b, -delta, losses)]:
                for pid, tag in roster:
                    changes[pid] += change
                    count[pid] += 1
                    events[pid].add(eid)
                    tags[pid] = tag
        for pid, change in changes.items():
            ratings[pid] += change
    return sorted(
        [
            (round(r, 2), tags[p], len(events[p]), wins[p], losses[p], p)
            for p, r in ratings.items()
            if len(events[p]) >= minimum
        ],
        reverse=True,
    )


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--start", default="0001-01-01")
    parser.add_argument("--end", default="9999-12-31")
    parser.add_argument("--minimum", type=int, default=3)
    args = parser.parse_args()
    writer = csv.writer(sys.stdout)
    writer.writerow(["rating", "tag", "events", "wins", "losses", "player_id"])
    writer.writerows(
        rankings(
            sqlite3.connect("data/braacket.sqlite"), args.start, args.end, args.minimum
        )
    )

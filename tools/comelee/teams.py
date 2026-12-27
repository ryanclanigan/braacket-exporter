"""Rate actual partnerships from local doubles results. Run from repository root."""

import argparse
import csv
import math
import sqlite3
from collections import Counter, defaultdict
from pathlib import Path

MU = 25.0
VAR = (MU / 3) ** 2
BETA = MU / 6
TAU = MU / 300


def update(ratings, winners, losers):
    """No-draw TrueSkill update for equally weighted sides."""
    people = winners + losers
    if len(set(people)) != len(people):
        raise ValueError("Overlapping sides")
    old = {p: ratings.get(p, (MU, VAR)) for p in people}
    variance = {p: old[p][1] + TAU**2 for p in people}
    scale = math.sqrt(len(people) * BETA**2 + sum(variance.values()))
    t = (sum(old[p][0] for p in winners) - sum(old[p][0] for p in losers)) / scale
    v = (
        math.exp(-t * t / 2)
        / math.sqrt(2 * math.pi)
        / (0.5 * math.erfc(-t / math.sqrt(2)))
    )
    w = v * (v + t)
    for p in people:
        gain = variance[p] / scale
        ratings[p] = (
            old[p][0] + (1 if p in winners else -1) * gain * v,
            max(1e-9, variance[p] - gain * gain * w),
        )


def calculate(db, start, end):
    players, partners, names = {}, {}, {}
    teams = defaultdict(list)
    invalid = set()
    for eid, tid, key, tag, decision in db.execute(
        """
      select m.event_id,m.team_id,coalesce('player:'||m.canonical_player_id,m.player_id),
      coalesce(d.name,p.name,m.tag),coalesce(r.decision,m.method)
      from doubles_resolved_members m join doubles_events e on e.id=m.event_id
      left join players p on p.id=m.canonical_player_id
      left join doubles_display_names d on d.player_id=m.canonical_player_id
      left join doubles_review r on r.account=m.player_id
      where e.date between ? and ? order by e.date,e.id,m.player_id""",
        (start, end),
    ):
        teams[eid, tid].append(key)
        names[key] = tag.strip()
        if decision in ("ignored", "unassigned"):
            invalid.add((eid, tid))
    wins, losses, skips = Counter(), Counter(), Counter()
    events = defaultdict(set)
    opponents = defaultdict(set)
    last = {}
    # Source set IDs are not completion times. Use stable within-event ordering.
    for date, eid, w, l, dq in db.execute(
        """
        select e.date,e.id,s.winner,s.loser,s.dq from doubles_sets s
        join doubles_events e on e.id=s.event_id where e.date between ? and ?
        order by e.date,e.id,cast(s.set_id as integer),s.set_id""",
        (start, end),
    ):
        a, b = tuple(sorted(teams[eid, w])), tuple(sorted(teams[eid, l]))
        if dq:
            skips["DQ"] += 1
            continue
        if (eid, w) in invalid or (eid, l) in invalid:
            skips["excluded"] += 1
            continue
        if len(a) != 2 or len(b) != 2 or len(set(a + b)) != 4:
            skips["invalid"] += 1
            continue
        update(players, a, b)
        update(partners, (a,), (b,))
        wins[a] += 1
        losses[b] += 1
        for side, other in ((a, b), (b, a)):
            events[side].add(eid)
            opponents[side].add(other)
            last[side] = date
    rows = []
    for team, played in events.items():
        mean = sum(players[p][0] for p in team)
        sd = math.sqrt(sum(players[p][1] for p in team))
        pm, pv = partners[team]
        rows.append(
            {
                "player_1": names[team[0]],
                "player_2": names[team[1]],
                "events": len(played),
                "wins": wins[team],
                "losses": losses[team],
                "opponents": len(opponents[team]),
                "last_played": last[team],
                "score": mean - 3 * sd,
                "mean": mean,
                "uncertainty": sd,
                "pair_only_score": pm - 3 * math.sqrt(pv),
                "id_1": team[0],
                "id_2": team[1],
            }
        )
    print(
        "Events",
        len(set().union(*events.values())),
        "sets",
        sum(wins.values()),
        "skipped",
        dict(skips),
        "pairs",
        len(rows),
    )
    return rows


def export(rows, path, minimum):
    selected = [r.copy() for r in rows if r["events"] >= minimum]
    for rank, r in enumerate(sorted(selected, key=lambda x: -x["pair_only_score"]), 1):
        r["pair_only_rank"] = rank
    selected.sort(key=lambda x: -x["score"])
    if not selected:
        raise ValueError("No qualifying pairs")
    with path.open("w", newline="") as out:
        writer = csv.DictWriter(out, fieldnames=["rank", *selected[0]])
        writer.writeheader()
        for rank, r in enumerate(selected, 1):
            r["rank"] = rank
            writer.writerow(
                {
                    k: round(v, 3)
                    if isinstance(v, float)
                    else "'" + v
                    if isinstance(v, str) and v.startswith(("=", "+", "-", "@"))
                    else v
                    for k, v in r.items()
                }
            )
    print(path, len(selected))


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--start", default="2024-12-26")
    parser.add_argument("--end", default="2026-12-26")
    args = parser.parse_args()
    folder = Path(".tmp/doubles")
    folder.mkdir(exist_ok=True, parents=True)
    results = calculate(
        sqlite3.connect("file:data/braacket.sqlite?mode=ro", uri=True),
        args.start,
        args.end,
    )
    export(results, folder / "teams-trueskill.csv", 3)
    export(results, folder / "teams-trueskill-all.csv", 1)
    with (folder / "teams-trueskill.csv").open(newline="") as source:
        pairs = sorted(csv.DictReader(source), key=lambda r: int(r["pair_only_rank"]))
    with (folder / "pair-only.csv").open("w", newline="") as output:
        writer = csv.DictWriter(
            output,
            fieldnames=[
                "pair_only_rank",
                "player_1",
                "player_2",
                "events",
                "wins",
                "losses",
                "pair_only_score",
                "rank",
                "opponents",
                "last_played",
                "id_1",
                "id_2",
            ],
            extrasaction="ignore",
        )
        writer.writeheader()
        writer.writerows(pairs)

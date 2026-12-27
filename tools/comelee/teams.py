"""Rate actual partnerships from local doubles results. Run from repository root."""

import argparse
import csv
import re
import sqlite3
from collections import Counter, defaultdict
from pathlib import Path

# Keep eligibility in sync with cmd/server/doubles.go.
MIN_ACTIVE_TEAMS = 3
ALTERNATE_DOUBLES = re.compile(r"(?i)\b(tandems?|randoms?|ran(?:dom)?[ -]?dubs?|conjoined|ace[ -]?mod|crews?|draft|iron[ -]?man|1v1|3v3|4v4)\b")


def colley(matches):
    """Solve the centered Colley equations for pairs or players, as in doubles_colley.go."""
    matches = list(matches)
    rhs = Counter()
    for winners, losers in matches:
        if not winners or len(winners) != len(losers) or len(set(winners + losers)) != 2 * len(winners):
            raise ValueError("Expected two disjoint sides of equal size")
        rhs.update(winners)
        rhs.subtract(losers)
    x = dict.fromkeys(rhs, 0.0)
    residual = {k: v / 2 for k, v in rhs.items()}
    direction = residual.copy()
    norm = sum(v * v for v in residual.values())
    for _ in range(2 * len(x) + 32):
        if norm < 1e-24:
            return {k: v + 0.5 for k, v in x.items()}
        product = {k: 2 * v for k, v in direction.items()}
        for winners, losers in matches:
            diff = sum(direction[a] - direction[b] for a, b in zip(winners, losers)) / len(winners)
            for a, b in zip(winners, losers):
                product[a] += diff
                product[b] -= diff
        step = norm / sum(direction[k] * product[k] for k in x)
        for k in x:
            x[k] += step * direction[k]
            residual[k] -= step * product[k]
        new_norm = sum(v * v for v in residual.values())
        for k in x:
            direction[k] = residual[k] + (new_norm / norm) * direction[k]
        norm = new_norm
    raise ArithmeticError("Colley solver did not converge")


def calculate(db, start, end):
    matches, names = [], {}
    teams = defaultdict(list)
    event_names = {}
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
        event_names[eid, key] = tag.strip()
        if decision in ("ignored", "unassigned"):
            invalid.add((eid, tid))
    wins, losses, skips = Counter(), Counter(), Counter()
    events = defaultdict(set)
    opponents = defaultdict(set)
    last = {}
    # Source set IDs are not completion times. Use stable within-event ordering.
    valid = []
    active = defaultdict(set)
    for date, eid, title, w, l, dq in db.execute(
        """
        select e.date,e.id,e.name,s.winner,s.loser,s.dq from doubles_sets s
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
        if ALTERNATE_DOUBLES.search(title.split(" - ", 1)[-1]):
            skips["alternate format"] += 1
            continue
        valid.append((date, eid, a, b))
        active[eid].update((a, b))
    for date, eid, a, b in valid:
        if len(active[eid]) < MIN_ACTIVE_TEAMS:
            skips["small bracket"] += 1
            continue
        for key in a + b:
            names[key] = event_names[eid, key]
        matches.append((a, b))
        wins[a] += 1
        losses[b] += 1
        for side, other in ((a, b), (b, a)):
            events[side].add(eid)
            opponents[side].add(other)
            last[side] = date
    players = colley(matches)
    partners = colley(((a,), (b,)) for a, b in matches)
    rows = []
    for team, played in events.items():
        rows.append(
            {
                "player_1": names[team[0]],
                "player_2": names[team[1]],
                "events": len(played),
                "wins": wins[team],
                "losses": losses[team],
                "opponents": len(opponents[team]),
                "last_played": last[team],
                "score": sum(players[p] for p in team) / 2,
                "pair_only_score": partners[team],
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
                    k: round(v, 4)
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
    export(results, folder / "teams-colley.csv", 3)
    export(results, folder / "teams-colley-all.csv", 1)
    with (folder / "teams-colley.csv").open(newline="") as source:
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

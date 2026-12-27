"""Audit cached singles results and optionally add unambiguous league aliases."""

import argparse
import collections
import csv
import sqlite3
from datetime import UTC, datetime

import backfill
import doubles
import profiles


def tag(value):
    return value.rsplit("|", 1)[-1].strip().casefold()


def outcomes(rows):
    result = collections.defaultdict(set)
    for left, right, winner in rows:
        if left and right and winner in (left, right):
            result[left].add((right, winner == left))
            result[right].add((left, winner == right))
    return result


def evidence(db, row):
    tid, _, _ = row
    entrants = {}
    sets = {}
    for group in backfill.singles(row):
        for e in group.get("entrants", []):
            entrants[e["id"]] = e
        for m in group.get("sets", []):
            if m["state"] == 3:
                sets[m["id"]] = (
                    m.get("entrant1Id"),
                    m.get("entrant2Id"),
                    m.get("winnerId"),
                )
    original = outcomes(sets.values())
    imported = outcomes(
        db.execute(
            """select player1_tournament_player_id,player2_tournament_player_id,winner_tournament_player_id from matches where tournament_id=?""",
            (tid,),
        )
    )
    roster = collections.defaultdict(list)
    for local, pid, name, place in db.execute(
        "select id,canonical_player_id,name,placement from tournament_players where tournament_id=?",
        (tid,),
    ):
        roster[tag(name)].append((local, pid, place))
    counts = collections.Counter(tag(e["name"]) for e in entrants.values())
    paired = {}
    for key, e in entrants.items():
        name = tag(e["name"])
        if counts[name] == len(roster[name]) == 1 and name not in (
            "",
            "bye",
            "unknown",
            "anonymous",
            "deleted user",
            "guest",
        ):
            paired[key] = roster[name][0]
    for key, (local, pid, place) in paired.items():
        e = entrants[key]
        if not pid or len(e["participantIds"]) != 1:
            continue
        user = e["mutations"]["participants"][str(e["participantIds"][0])]
        if not user.get("playerId"):
            continue
        results = {(paired[opp][0], won) for opp, won in original[key] if opp in paired}
        common = results & imported[local]
        if place and e.get("finalPlacement") and place != e["finalPlacement"]:
            continue
        if common and not any(
            (opp, not won) in imported[local] and (opp, won) not in imported[local]
            for opp, won in results
        ):
            yield (
                "startgg:player:" + str(user["playerId"]),
                pid,
                f"singles:{tid}:{len(common)}",
            )


def known_ids(db):
    known = collections.defaultdict(set)
    for account, pid in db.execute("""select braacket_league_player_id,id from players
        union select alias_value,canonical_player_id from player_identity_aliases where alias_type='league_id'
        union select braacket_league_player_id,canonical_player_id from tournament_players where canonical_player_id is not null"""):
        if account and account.startswith(("startgg:player:", "parry:")):
            known[account].add(pid)
    return known


def plan(db):
    known = known_ids(db)
    votes = collections.defaultdict(lambda: collections.defaultdict(set))
    skipped = []
    for row in backfill.sources(db):
        try:
            records = list(evidence(db, row))
        except (ValueError, LookupError, OSError) as error:
            skipped.append((row[0], str(error)))
            continue
        for account, pid, detail in records:
            votes[account][pid].add(detail)
    bridges = collections.defaultdict(set)
    for parry, uid, _ in set(profiles.links(db)):
        path = doubles.CACHE / ("profile-" + uid)
        if path.exists():
            account = path.read_text()
            bridges[parry].add(account)
            for pid in known[parry]:
                votes[account][pid].add("parry-link:" + parry)
        else:
            skipped.append((uid, "missing linked profile"))
    rejected = {}
    for account, options in votes.items():
        preferred = corroborated(options)
        if (
            preferred is not None
            and len(options) > 1
            and not (known[account] - {preferred})
        ):
            rejected[account] = {
                pid: proof for pid, proof in options.items() if pid != preferred
            }
            votes[account] = {preferred: options[preferred]}
    # A recurring doubles tag pointing elsewhere can veto a one-off match.
    names = collections.defaultdict(set)
    for pid, name in db.execute("select id,name from players"):
        names[tag(name)].add(pid)
    for account, name, n in db.execute("""select player_id,tag,count(distinct event_id)
        from doubles_members group by player_id,lower(tag) having count(distinct event_id)>=3"""):
        options = votes.get(account, {})
        if len(options) == 1 and not known[account]:
            pid, proof = next(iter(options.items()))
            if (
                len(proof) == 1
                and next(iter(proof)).startswith("singles:")
                and names[tag(name)]
                and pid not in names[tag(name)]
            ):
                for other in names[tag(name)]:
                    options[other].add(f"doubles-tag:{n}")
    for parry, accounts in bridges.items():
        if len(accounts) == 1:
            account = next(iter(accounts))
            for pid in set(votes.get(account, {})) | known[account]:
                votes[parry][pid].add("start-link:" + account)
    print("Skipped sources", len(skipped), skipped[:4])
    if skipped and db.in_transaction:
        raise ValueError("Incomplete cache. Resolve skipped sources before applying.")
    collisions = simultaneous_accounts(db, known, votes)
    for account, options in sorted(votes.items()):
        ids = set(options) | known[account]
        decision = (
            "conflict"
            if len(ids) != 1 or account in collisions
            else "existing"
            if known[account]
            else "add"
        )
        for pid, details in rejected.get(account, {}).items():
            yield account, pid, "alternate", " ".join(sorted(details))
        for pid in sorted(ids):
            yield account, pid, decision, " ".join(sorted(options[pid]))


def corroborated(options):
    linked = [
        pid
        for pid, details in options.items()
        if any(d.startswith("parry-link:") for d in details)
    ]
    if len(linked) == 1:
        pid = linked[0]
        if sum(d.startswith("singles:") for d in options[pid]) >= 2:
            return pid
    return None


def simultaneous_accounts(db, known, votes):
    occupied = collections.defaultdict(set)
    for event, account in db.execute("select event_id,player_id from doubles_members"):
        ids = known[account] or set(votes.get(account, {}))
        if len(ids) == 1:
            occupied[event, next(iter(ids))].add(account)
    return {a for accounts in occupied.values() if len(accounts) > 1 for a in accounts}


def run(db, apply):
    doubles.offline = True
    db.execute("pragma foreign_keys=on")
    if apply and not db.in_transaction:
        db.execute("begin immediate")
    rows = list(plan(db))
    names = dict(db.execute("select id,name from players"))
    report = "alias-audit.csv" if apply else "alias-preview.csv"
    with (doubles.CACHE / report).open("w", newline="") as file:
        writer = csv.writer(file)
        writer.writerow(
            ["account", "canonical_player_id", "decision", "evidence", "canonical_name"]
        )
        for account, pid, action, proof in rows:
            name = names[pid]
            writer.writerow(
                (
                    account,
                    pid,
                    action,
                    proof,
                    "'" + name if name.startswith(("=", "+", "-", "@")) else name,
                )
            )
    print(collections.Counter(action for _, _, action, _ in rows))
    if apply:
        now = datetime.now(UTC).isoformat()
        with db:
            db.executemany(
                """insert into player_identity_aliases(alias_type,alias_value,canonical_player_id,created_at)
                values('league_id',?,?,?)""",
                [
                    (account, pid, now)
                    for account, pid, decision, _ in rows
                    if decision == "add"
                ],
            )
            db.execute("""create table if not exists startgg_identity_evidence(
                account text, player_id integer, decision text, evidence text,
                primary key(account,player_id))""")
            db.executemany(
                "insert or replace into startgg_identity_evidence values(?,?,?,?)", rows
            )
            doubles.resolve_players(db)
        doubles.export_reports(db)


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--apply", action="store_true")
    run(sqlite3.connect("data/braacket.sqlite"), parser.parse_args().apply)

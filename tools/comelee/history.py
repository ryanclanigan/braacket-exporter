"""Provisional doubles links from historical tags and independent singles evidence."""

import collections
import csv
import re


def clean(name):
    tag = (name or "").rsplit("|", 1)[-1].strip().casefold()
    if tag in {
        "guest",
        "unknown",
        "null",
        "anonymous",
        "bye",
        "deleted account",
        "n/a",
        "tbd",
    } or tag.startswith("deleted user"):
        return ""
    return tag


def strongest(counts, minimum):
    top = counts.most_common(2)
    if top and top[0][1] >= minimum and (len(top) == 1 or top[0][1] >= 3 * top[1][1]):
        return top[0][0]
    return None


def match(db, root):
    if not db.execute(
        "select 1 from sqlite_master where name='startgg_identity_evidence'"
    ).fetchone():
        return
    singles = collections.defaultdict(collections.Counter)
    explicit = collections.defaultdict(set)
    for account, pid, proof in db.execute(
        "select account,player_id,evidence from startgg_identity_evidence"
    ):
        singles[account][pid] = len(set(re.findall(r"singles:(\d+):", proof)))
        if "parry-link:" in proof or "start-link:" in proof:
            explicit[account].add(pid)
    names = collections.defaultdict(set)
    canonical = collections.defaultdict(set)
    for pid, name in db.execute("select id,name from players"):
        canonical[clean(name)].add(pid)
    roster = collections.defaultdict(set)
    for pid, name in db.execute("""select id,name from players union all
       select canonical_player_id,alias_value from player_identity_aliases where alias_type='normalized_name'"""):
        names[clean(name)].add(pid)
    for (
        pid,
        tag,
        url,
    ) in db.execute("""select tp.canonical_player_id,tp.name,coalesce(s.source_url,t.url)
      from tournament_players tp join tournaments t on t.id=tp.tournament_id
      left join braacket_event_sources s on s.tournament_id=t.id
      where tp.canonical_player_id is not null and t.league_slug='comelee'"""):
        names[clean(tag)].add(pid)
        if root(url):
            roster[root(url), clean(tag)].add(pid)
    occupied = set()
    tags = collections.defaultdict(set)
    events = collections.defaultdict(set)
    overlaps = collections.defaultdict(lambda: collections.defaultdict(set))
    profiles = dict(db.execute("select account,tag from doubles_profiles"))
    for (
        account,
        tag,
        event,
        url,
        pid,
    ) in db.execute("""select m.player_id,m.tag,m.event_id,e.url,l.canonical_player_id
      from doubles_members m join doubles_events e on e.id=m.event_id left join doubles_player_links l using(player_id)"""):
        if pid:
            occupied.add((event, pid))
            continue
        events[account].add(event)
        key = clean(tag)
        if key:
            tags[account].add(key)
            matched = roster[root(url), key]
            if len(matched) == 1:
                overlaps[account][next(iter(matched))].add(root(url))
    proposals = {}
    seats = collections.Counter()
    for account, played in events.items():
        if account in profiles and not clean(profiles[account]):
            continue
        historical = tags[account]
        possible = {p for key in historical for p in names[key]}
        current = (
            canonical[clean(profiles.get(account))]
            or names[clean(profiles.get(account))]
            if clean(profiles.get(account))
            else set()
        )
        counts = collections.Counter({p: len(v) for p, v in overlaps[account].items()})
        primary = strongest(singles[account], 3)
        same = strongest(counts, 2)
        pid = primary or same
        if (
            not pid
            or pid not in possible | current
            or (same and primary and same != primary)
        ):
            continue
        if explicit[account] - {pid} or (current and pid not in current):
            continue
        if (
            not primary
            and sum(singles[account].values())
            and not (
                same == pid
                and counts[pid] >= 3
                and pid in current
                and max(singles[account].values()) <= 1
            )
        ):
            continue
        if any((event, pid) in occupied for event in played):
            continue
        proposals[account] = (pid, singles[account][pid], counts[pid])
        seats.update((event, pid) for event in played)
    db.execute("""create table if not exists doubles_history_matches(
        account text primary key,player_id integer,singles_events integer,shared_tournaments integer)""")
    db.execute("delete from doubles_history_matches")
    for account, (pid, n, k) in proposals.items():
        if all(seats[event, pid] == 1 for event in events[account]):
            db.execute(
                "insert into doubles_player_links values(?,?,'historical')",
                (account, pid),
            )
            db.execute(
                "insert into doubles_history_matches values(?,?,?,?)",
                (account, pid, n, k),
            )


def reports(db, folder):
    if not db.execute(
        "select 1 from sqlite_master where name='doubles_history_matches'"
    ).fetchone():
        return
    candidates = collections.defaultdict(list)
    for (
        account,
        pid,
        name,
    ) in db.execute("""select e.account,e.player_id,p.name from startgg_identity_evidence e
        left join players p on p.id=e.player_id where decision='conflict' order by e.player_id"""):
        candidates[account].append(f"{name} [{pid}]")
    ranked = {r[0] for r in db.execute("select player_id from doubles_rankings")}
    groups = collections.defaultdict(list)
    for row in db.execute("""select m.player_id,m.tag,e.date,e.url,p.tag,p.checked_at,h.player_id,c.name,h.singles_events,h.shared_tournaments
        from doubles_members m join doubles_events e on e.id=m.event_id
        left join doubles_profiles p on p.account=m.player_id left join doubles_player_links l on l.player_id=m.player_id
        left join doubles_history_matches h on h.account=m.player_id left join players c on c.id=h.player_id
        where (l.player_id is null or l.method='historical') and not exists (select 1 from doubles_review where account=m.player_id and decision='ignored') order by e.date desc"""):
        groups[row[0]].append(row)
    remaining = []
    matched = []
    for account, rows in sorted(groups.items(), key=lambda x: -len(x[1])):
        _, _, date, url, profile, checked, pid, name, n, k = rows[0]
        tags = " / ".join(dict.fromkeys(row[1] for row in rows))
        base = [account, profile, tags, len(rows)]
        if pid:
            matched.append(base + [pid, name, n, k])
        else:
            status = (
                "unchecked"
                if not checked
                else "deleted"
                if (profile or "").lower().startswith("deleted")
                else "named"
                if clean(profile)
                else "anonymous or unavailable"
            )
            remaining.append(
                base
                + [
                    status,
                    "yes" if account in ranked else "no",
                    " | ".join(candidates[account]),
                    date,
                    url,
                ]
            )
    prefix = ["source_account", "profile_tag", "historical_tags", "events"]
    header = prefix + [
        "profile_status",
        "ranked",
        "candidate_players_and_ids",
        "latest_event",
        "event_url",
    ]
    for filename, columns, data in [
        (
            "historical-matches",
            prefix
            + [
                "canonical_player_id",
                "canonical_name",
                "verified_singles_events",
                "same_tournament_tag_matches",
            ],
            matched,
        ),
        ("unmatched", header, remaining),
        ("unmatched-ranked", header, [r for r in remaining if r[5] == "yes"]),
        ("unmatched-conflicts", header, [r for r in remaining if r[6]]),
    ]:
        with (folder / (filename + ".csv")).open("w", newline="") as file:
            writer = csv.writer(file)
            writer.writerow(columns)
            for row in data:
                writer.writerow(
                    [
                        "'" + v
                        if isinstance(v, str) and v.startswith(("=", "+", "-", "@"))
                        else v
                        for v in row
                    ]
                )

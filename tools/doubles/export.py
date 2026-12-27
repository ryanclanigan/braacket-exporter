"""Export a consistent snapshot from the local Colorado database."""

import csv
import sqlite3
from pathlib import Path

from rank import rankings


def export():
    folder = Path("outputs/co-doubles")
    folder.mkdir(exist_ok=True, parents=True)
    db = sqlite3.connect("data/braacket.sqlite")
    db.execute("BEGIN")
    queries = {
        "rosters": """SELECT e.date,e.name,e.url,m.* FROM doubles_members m
            JOIN doubles_events e ON e.id=m.event_id ORDER BY e.date,e.id,m.team_id""",
        "sets": "SELECT * FROM doubles_sets ORDER BY event_id,set_id",
        "sources": """SELECT id,name,url,source_url FROM resolved_tournaments
            WHERE league_slug='comelee' AND url LIKE 'https://braacket.com/%' ORDER BY id""",
        "events": """SELECT e.*, (SELECT count(*) FROM doubles_members WHERE event_id=e.id)/2 teams,
            (SELECT count(*) FROM doubles_sets WHERE event_id=e.id) sets
            FROM doubles_events e ORDER BY date,id""",
    }
    for name, query in queries.items():
        rows = db.execute(query)
        with (folder / (name + ".csv")).open("w", newline="") as file:
            writer = csv.writer(file)
            writer.writerow([col[0] for col in rows.description])
            writer.writerows(rows)
    with (folder / "ratings.csv").open("w", newline="") as file:
        writer = csv.writer(file)
        writer.writerow(["rating", "tag", "events", "wins", "losses", "player_id"])
        writer.writerows(rankings(db, "0001-01-01", "9999-12-31", 3))


if __name__ == "__main__":
    export()

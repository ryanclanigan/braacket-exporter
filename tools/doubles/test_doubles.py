import sqlite3
import unittest
from pathlib import Path
from unittest.mock import patch

import importer
import rank


class DoublesTest(unittest.TestCase):
    def setUp(self):
        self.db = sqlite3.connect(":memory:")
        self.db.execute("CREATE TABLE tournaments(id INTEGER PRIMARY KEY,url TEXT)")
        self.db.executescript(
            Path(importer.__file__).with_name("schema.sql").read_text()
        )
        self.event = ("startgg", 1, "url", "Weekly", "Doubles", 1700000000)
        self.teams = {1: [("a", "A"), ("b", "B")], 2: [("c", "C"), ("d", "D")]}
        self.matches = {1: (1, 2, 2, 0, False), 2: (2, 1, 0, -1, True)}

    def test_repeat_import_and_dq(self):
        for _ in range(2):
            importer.save(self.db, self.event, self.teams, self.matches)
        result = rank.rankings(self.db, "2020", "2025", 1)
        self.assertEqual([row[0] for row in result], [1512, 1512, 1488, 1488])
        self.assertEqual(result[0][2:5], (1, 1, 0))
        self.assertFalse(rank.rankings(self.db, "2020", "2025", 2))

    def test_invalid_roster(self):
        for team in [[("a", "A")], [("a", "A"), ("c", "C")]]:
            self.teams[2] = team
            with self.assertRaises(ValueError):
                importer.save(self.db, self.event, self.teams, self.matches)
        self.assertEqual(
            self.db.execute("SELECT count(*) FROM doubles_events").fetchone()[0], 0
        )

    def test_parry_blank_entry_id(self):
        game = {"name": "Super Smash Bros. Melee"}
        event = dict(
            entrantSize=2,
            game=game,
            state=4,
            id="e",
            slug="dubs",
            name="Doubles",
            startDate={"seconds": 0},
            phasesList=[dict(slug="p", bracketsList=[dict(slug="b")])],
        )
        tournament = dict(
            name="Weekly", eventsList=[event], startDate={"seconds": 1700000000}
        )
        seeds = [
            dict(
                id=str(t),
                eventEntrant=dict(
                    id="",
                    entrant=dict(
                        id=str(t),
                        usersList=[dict(id=p, gamerTag=tag) for p, tag in players],
                    ),
                ),
            )
            for t, players in self.teams.items()
        ]
        slots = [
            dict(seedId=str(t), placement=t - 1, score=2 - t, state=2)
            for t in self.teams
        ]
        bracket = dict(
            seedsList=seeds, matchesList=[dict(id="s", state=4, slotsList=slots)]
        )
        with patch.object(importer, "loader", side_effect=[tournament, event, bracket]):
            data = list(importer.parry("https://parry.gg/weekly"))
        importer.save(self.db, *data[0])
        self.assertEqual(
            self.db.execute("SELECT count(*) FROM doubles_members").fetchone()[0], 4
        )

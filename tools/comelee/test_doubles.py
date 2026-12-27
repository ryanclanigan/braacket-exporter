import sqlite3
import unittest
from pathlib import Path

from doubles import is_pair, resolve_players, save


class DoublesTest(unittest.TestCase):
    def setUp(self):
        self.db = sqlite3.connect(":memory:")
        self.db.executescript("""
            pragma foreign_keys=on;
            create table tournaments(id integer primary key,url,league_slug);
            create table players(id integer primary key,name,braacket_league_player_id);
            create table player_identity_aliases(alias_type,alias_value,canonical_player_id);
            create table tournament_players(tournament_id,canonical_player_id,braacket_league_player_id,name);
            insert into players values(1,'New','parry:a'),(2,'Same',null),(3,'same',null),(4,'Old',null);
            insert into player_identity_aliases values('normalized_name','alias',4);
        """)
        self.db.executescript(Path(__file__).with_name("doubles.sql").read_text())
        self.teams = {
            1: [("parry:a", "Old"), ("b", "Same")],
            2: [("c", "Alias"), ("d", "Guest")],
        }
        self.sets = {1: (1, 2, 2, 1, False), 2: (2, 1, 0, -1, True)}

    def store(self):
        save(
            self.db,
            "event",
            "Test",
            1700000000,
            "https://parry.gg/test/doubles",
            self.teams,
            self.sets,
        )

    def test_repeat_and_identity(self):
        self.store()
        self.store()
        resolve_players(self.db)
        self.assertEqual(
            dict(
                self.db.execute(
                    "select player_id,canonical_player_id from doubles_player_links"
                )
            ),
            {"parry:a": 1, "c": 4},
        )
        self.assertEqual(
            self.db.execute(
                "select count(*),sum(wins),sum(losses) from doubles_records"
            ).fetchone(),
            (4, 2, 2),
        )

    def test_invalid_replacement(self):
        self.store()
        self.teams[1].pop()
        with self.assertRaises(ValueError):
            self.store()
        self.assertEqual(
            self.db.execute("select count(*) from doubles_members").fetchone()[0], 4
        )

    def test_pair(self):
        self.assertFalse(
            is_pair({"teamRosterSize": {"minPlayers": 2, "maxPlayers": 5}})
        )
        self.assertTrue(is_pair({"teamRosterSize": {"minPlayers": 2, "maxPlayers": 2}}))

    def test_rank_current_profiles_before_numbering(self):
        for i in range(5):
            save(
                self.db,
                str(i),
                "Event",
                1700000000,
                "https://parry.gg/test/doubles",
                self.teams,
                self.sets,
            )
        resolve_players(self.db)
        self.db.executemany(
            "insert into doubles_profiles(account,tag) values(?,?)",
            [
                ("parry:a", "Deleted user"),
                ("b", "Deleted user (startgg:player:23)"),
                ("c", "UnknownBak"),
            ],
        )
        self.assertEqual(
            self.db.execute("select rank,tag,losses from doubles_rankings").fetchall(),
            [(1, "UnknownBak", 5)],
        )
        self.assertEqual(
            self.db.execute("select count(*) from doubles_records").fetchone()[0], 4
        )

    def test_history_requires_dominant_evidence(self):
        import collections

        import history

        self.assertEqual(history.clean("CO | RINZLER"), "rinzler")
        self.assertFalse(history.clean("Deleted user (123)"))
        self.assertIsNone(history.strongest(collections.Counter({1: 5, 2: 3}), 3))
        self.assertEqual(history.strongest(collections.Counter({1: 9, 2: 3}), 3), 1)

    def test_review_survives_reimport(self):
        self.store()
        self.db.executescript("""
            insert into doubles_review values('b',2,'confirmed','Known account');
            insert into doubles_review values('c',null,'ignored','Joke entrant');
        """)
        resolve_players(self.db)
        resolve_players(self.db)
        self.assertEqual(
            self.db.execute(
                "select canonical_player_id from doubles_player_links where player_id='b'"
            ).fetchone(),
            (2,),
        )
        self.assertEqual(
            self.db.execute("select count(*) from doubles_records").fetchone()[0], 3
        )
        self.assertEqual(
            self.db.execute("select count(*) from doubles_members").fetchone()[0], 4
        )

    def test_overlapping_accounts_require_event_exception(self):
        from doubles import apply_review

        self.store()
        self.db.executemany(
            "insert into doubles_review values(?,1,'confirmed','test')",
            [("parry:a",), ("b",)],
        )
        with self.assertRaises(ValueError):
            apply_review(self.db)
        self.db.execute(
            "insert into doubles_unassigned values('event','b','Same','different entrant')"
        )
        apply_review(self.db)
        self.assertEqual(
            self.db.execute(
                "select wins from doubles_records where player_id='player:1'"
            ).fetchone(),
            (1,),
        )
        self.assertEqual(
            self.db.execute("select count(*) from doubles_members").fetchone()[0], 4
        )

    def test_display_name_requires_active_profile(self):
        for i in range(5):
            save(self.db, str(i), "Test", 1700000000, "url", self.teams, self.sets)
        resolve_players(self.db)
        self.db.execute("insert into doubles_display_names values(1,'Preferred')")
        self.db.execute(
            "insert into doubles_profiles(account,tag) values('parry:a','Latest')"
        )
        self.assertEqual(
            self.db.execute("select tag from doubles_rankings").fetchone(),
            ("Preferred",),
        )
        self.db.execute("update doubles_profiles set tag='Deleted user'")
        self.assertIsNone(
            self.db.execute("select tag from doubles_rankings").fetchone()
        )

    def test_parry_event_without_singles_link(self):
        from doubles import direct_parry_events

        events = list(direct_parry_events())
        self.assertEqual(len(events), len(set(events)))
        self.assertIn(
            (
                "batteries-not-included-4-dying-mall-edition-150-pot-bonus-019b9074",
                "melee-doubles",
            ),
            events,
        )

    def test_challonge_copy_keeps_original_link(self):
        from doubles import recover_parry_sources

        self.db.execute("insert into tournaments values(1,'test','comelee')")
        url = "http://www.challonge.com/e2iilg6k"
        self.db.execute("insert into braacket_event_sources values(1,?)", (url,))
        recover_parry_sources(self.db)
        recover_parry_sources(self.db)
        old, new = self.db.execute(
            "select challonge_url,parry_url from parry_source_history"
        ).fetchone()
        self.assertEqual(old, url)
        self.assertIn("mines-melee-51-", new)
        self.assertEqual(
            self.db.execute("select source_url from braacket_event_sources").fetchone()[
                0
            ],
            new,
        )

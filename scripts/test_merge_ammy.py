import runpy
import sqlite3
import unittest
from pathlib import Path

root = Path(__file__).resolve().parents[1]
tool = runpy.run_path(str(root / "scripts/merge-ammy.py"))
merge = tool["merge"]


class MergeTest(unittest.TestCase):
    def setUp(self):
        self.db = sqlite3.connect(":memory:")
        self.addCleanup(self.db.close)
        self.db.row_factory = sqlite3.Row
        schema = (root / "internal/synccore/schema.go").read_text().split("repo.db.Exec(`")[1].split("`")[0]
        self.db.executescript(schema + """
            ALTER TABLE sync_runs ADD COLUMN league_slug TEXT NOT NULL DEFAULT 'comelee';
            PRAGMA foreign_keys=ON;
            INSERT INTO players(id,canonical_name,name,first_seen_at,last_seen_at)
            VALUES(45,'name:patcake','Patcake','before','before');
            INSERT INTO player_identity_aliases(alias_type,alias_value,canonical_player_id,created_at)
            VALUES ('normalized_name','pat',45,'before');
        """)
        players = [dict.fromkeys(tool['PLAYER'], None) for _ in range(2)]
        players[0].update(id=1, name="Pat", braacket_league_player_id="a")
        players[1].update(id=45, name="Bob", braacket_league_player_id="b")
        match = dict.fromkeys(tool['MATCH'], None)
        match.update(match_key="final", player1_tournament_player_id=1,
                     player2_tournament_player_id=45, winner_tournament_player_id=1)
        self.event = dict(name="Weekly", tournament_date="2026-01-01", date_text=None,
                          braacket_id="a", url="https://braacket.com/tournament/a",
                          matches=[match], tournament_players=players)

    def test_repeat_and_preview_preserve_destination(self):
        db = self.db
        self.assertEqual(merge(db, [self.event])["added"], 1)
        self.assertEqual(db.execute("select count(*) from tournaments").fetchone()[0], 0)
        merge(db, [self.event], True)
        before = list(db.iterdump())
        self.assertEqual(merge(db, [self.event], True)["existing"], 1)
        self.assertEqual(list(db.iterdump()), before)
        winner = db.execute("""SELECT p.id,p.name,p.last_seen_at FROM matches m
            JOIN tournament_players tp ON tp.id=m.winner_tournament_player_id
            JOIN players p ON p.id=tp.canonical_player_id""").fetchone()
        self.assertEqual(tuple(winner), (45, "Patcake", "before"))
        duplicate = dict(self.event, braacket_id="other", url="https://parry.gg/test/ammy",
                         tournament_date="2026-01-02")
        self.assertTrue(merge(db, [duplicate], True)["review"])
        self.assertEqual(list(db.iterdump()), before)

    def test_conflicting_aliases_require_review(self):
        self.db.executescript("""
            INSERT INTO players(id,canonical_name,name,first_seen_at,last_seen_at)
            VALUES(99,'name:other','Other','before','before');
            INSERT INTO player_identity_aliases(alias_type,alias_value,canonical_player_id,created_at)
            VALUES ('league_id','a',99,'before');
        """)
        self.assertTrue(merge(self.db, [self.event], True)["review"])

    def test_shared_braacket_id_preserves_distinct_entrants(self):
        self.db.executescript("""
            INSERT INTO players(id,canonical_name,name,first_seen_at,last_seen_at)
            VALUES(99,'name:current','Current','before','before');
            INSERT INTO player_identity_aliases(alias_type,alias_value,canonical_player_id,created_at)
            VALUES ('normalized_name','[cu]',45,'before'),
                   ('league_id','1BCA9589-67E0-41F2-AC30-F94A7220FF8C',99,'before');
        """)
        for p, tag in zip(self.event["tournament_players"], ["Cu", "Current"]):
            p.update(name=tag, braacket_league_player_id="1BCA9589-67E0-41F2-AC30-F94A7220FF8C")
        self.assertEqual(merge(self.db, [self.event], True)["added"], 1)
        self.assertEqual(dict(self.db.execute("SELECT name,canonical_player_id FROM tournament_players")),
                         {"Cu":45, "Current":99})

    def test_invalid_match_rolls_back_entrant_and_alias(self):
        before = list(self.db.iterdump())
        self.event["matches"][0]["winner_tournament_player_id"] = None
        self.assertTrue(merge(self.db, [self.event], True)["review"])
        self.assertEqual(list(self.db.iterdump()), before)


if __name__ == "__main__":
    unittest.main()

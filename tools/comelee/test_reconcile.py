import sqlite3
import unittest
from unittest.mock import patch

import profiles
import reconcile


class IdentityTests(unittest.TestCase):
    def test_linked_user_is_not_player(self):
        html = '<script id="__NEXT_DATA__" type="application/json">{"props":{"pageProps":{"user":{"id":123,"player":{"id":456}}}}}</script>'
        self.assertEqual(profiles.profile(html, "123"), "startgg:player:456")
        with self.assertRaises(ValueError):
            profiles.profile(html, "456")

    def test_roster_requires_matching_outcome(self):
        db = sqlite3.connect(":memory:")
        db.executescript("""
        create table matches(tournament_id,player1_tournament_player_id,player2_tournament_player_id,winner_tournament_player_id);
        create table tournament_players(tournament_id,id,canonical_player_id,name,placement);
        insert into tournament_players values(5,11,80,'CO | Player',1),(5,12,81,'Other',2);
        insert into matches values(5,11,12,11);
        """)
        entrants = [
            {
                "id": i,
                "name": name,
                "participantIds": [i],
                "mutations": {"participants": {str(i): {"playerId": i + 90}}},
            }
            for i, name in [(1, "Player"), (2, "Other")]
        ]
        match = {"state": 3, "entrant1Id": 1, "entrant2Id": 2, "winnerId": 1, "id": 9}
        with patch(
            "backfill.singles", return_value=[{"entrants": entrants, "sets": [match]}]
        ):
            row = (5, "test", "singles")
            self.assertEqual(len(list(reconcile.evidence(db, row))), 2)
            match["winnerId"] = 2
            self.assertEqual(list(reconcile.evidence(db, row)), [])
            match["winnerId"] = 1
            entrants[0]["finalPlacement"] = 2
            self.assertEqual(len(list(reconcile.evidence(db, row))), 1)

    def test_simultaneous_accounts(self):
        db = sqlite3.connect(":memory:")
        db.executescript("""
        create table doubles_members(event_id, player_id);
        insert into doubles_members values(1,'a'),(1,'b'),(2,'c');
        """)
        known = {"a": {1}, "b": set(), "c": set()}
        votes = {"b": {1}, "c": {1}}
        self.assertEqual(reconcile.simultaneous_accounts(db, known, votes), {"a", "b"})

    def test_bridge_requires_repeated_singles_and_one_link(self):
        options = {1: {"parry-link:a", "singles:1:2"}, 2: {"singles:3:1"}}
        self.assertIsNone(reconcile.corroborated(options))
        options[1].add("singles:2:3")
        self.assertEqual(reconcile.corroborated(options), 1)
        options[2].add("parry-link:b")
        self.assertIsNone(reconcile.corroborated(options))

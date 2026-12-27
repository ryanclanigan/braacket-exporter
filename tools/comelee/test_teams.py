import unittest

from teams import colley


class TeamTests(unittest.TestCase):
    def test_players_across_partners(self):
        ratings = colley([(("a", "b"), ("c", "d")), (("a", "c"), ("b", "d"))])
        self.assertEqual(ratings, {"a": .75, "b": .5, "c": .5, "d": .25})

    def test_shared_member(self):
        with self.assertRaises(ValueError):
            colley([(("a", "b"), ("a", "c"))])

    def test_fixed_partners(self):
        a, b = ("a", "b"), ("c", "d")
        pairs = colley([((a,), (b,))] * 2)
        players = colley([(a, b)] * 2)
        self.assertAlmostEqual(pairs[a], 2 / 3)
        self.assertAlmostEqual(players["a"], pairs[a])

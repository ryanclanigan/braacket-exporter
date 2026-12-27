import unittest

from teams import MU, VAR, update


class TeamTests(unittest.TestCase):
    def test_balanced(self):
        ratings = {}
        update(ratings, ("a", "b"), ("c", "d"))
        self.assertEqual(ratings["a"], ratings["b"])
        self.assertGreater(ratings["a"][0], MU)
        self.assertLess(ratings["a"][1], VAR)
        self.assertAlmostEqual(sum(v[0] for v in ratings.values()), 4 * MU)

    def test_shared_member(self):
        with self.assertRaises(ValueError):
            update({}, ("a", "b"), ("a", "c"))

    def test_upset(self):
        ratings = {"a": (35, VAR), "b": (15, VAR)}
        upset = ratings.copy()
        update(ratings, ("a",), ("b",))
        update(upset, ("b",), ("a",))
        self.assertGreater(upset["b"][0] - 15, ratings["a"][0] - 35)

import unittest
from unittest.mock import Mock

from cluster97 import Cluster


class TestElection(unittest.TestCase):
    def test_votes(self):
        c = Cluster()
        c.addr = {"r1": "a", "r2": "b", "r3": "c"}
        for votes, expected in [("abc", None), ("aab", None), ("bbc", "r2"), ("cac", "r3")]:
            with self.subTest(votes=votes):
                c.redis = Mock(side_effect=[ip + "\n6379" for ip in votes])
                self.assertEqual(c.voted(), expected)

    def test_no_online_primary(self):
        c = Cluster()
        c.sql = Mock(return_value="0")
        self.assertIsNone(c.primary())

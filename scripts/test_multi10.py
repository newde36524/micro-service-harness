import unittest
from unittest.mock import Mock

from multi10 import LoadOnly, Multi


class ExerciseTests(unittest.TestCase):
    def test_full_order(self):
        cluster = Multi()
        calls = Mock()
        cluster.partition = calls.partition
        cluster.partition.return_value = ("m3","r2")
        cluster.recover = calls.recover
        cluster.rejoin = calls.rejoin
        cluster.exercise("app","env")
        self.assertEqual([c[0] for c in calls.mock_calls],["partition","recover","rejoin"])
        calls.recover.assert_called_once_with("app","env","m3","r2")
        calls.rejoin.assert_called_once_with("m3","r2")

    def test_isolated_load(self):
        cluster = LoadOnly()
        cluster.partition = Mock(side_effect=AssertionError("unexpected partition"))
        cluster.load = Mock()
        cluster.exercise("app","env")
        cluster.load.assert_called_once_with("m1")

    def test_bounded_volume_only_for_soak(self):
        from unittest.mock import patch
        from multi10 import FastLoad
        from cluster97 import Cluster
        env = {"H102_SECONDS":"300"}
        cluster = FastLoad()
        with patch.dict("os.environ",env),patch.object(Cluster,"start") as launch:
            cluster.start("m2","--tmpfs","/var/lib/mysql","mysql:8.0")
            args=launch.call_args.args
            self.assertIn("--memory=896m",args)
            self.assertNotIn("--tmpfs",args)
            self.assertEqual(args[args.index("-v")+1],"/var/lib/mysql")
            self.assertEqual(cluster.report["storage"],"temporary-volume")
        with patch.dict("os.environ",{"H102_SECONDS":"0"}),patch.object(Cluster,"start") as launch:
            cluster.start("m2","--tmpfs","/var/lib/mysql","mysql:8.0")
            self.assertIn("--tmpfs",launch.call_args.args)

    def test_ack_windows(self):
        from multi10 import ack_windows
        self.assertEqual(ack_windows([1,1,15_000_001,30_000_001],30),
                         ({0:2,1:1,2:1},15_000_000))
        with self.assertRaises(RuntimeError):
            ack_windows([1,30_000_001],30)
        with self.assertRaises(RuntimeError):
            ack_windows([1,15_000_001],30)

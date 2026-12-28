import copy
import unittest

from compare101 import compare


class ReportComparison(unittest.TestCase):
    def setUp(self):
        worker = dict(completed=256, duplicates=1, stale_rejected=2)
        self.base = dict(mode="load-only", source_sha256="fixture",
                         multi=dict(requests=1024, replicas=3, balance=524800,
                                    workers=[worker.copy() for _ in range(4)],
                                    rate=100, seconds=10.24, max_ack_gap_ms=50,
                                    enqueue_to_ack_ms={"50":10,"95":15,"99":20,"100":25}))
        self.batch = copy.deepcopy(self.base)
        for worker in self.batch["multi"]["workers"]:
            worker.update(batches=16)
        self.batch["multi"].update(rate=200, seconds=5.12)

    def test_change(self):
        delta = compare(self.base,self.batch)
        self.assertEqual(delta["rate"]["change_pct"],100)
        self.assertEqual(delta["seconds"]["change_pct"],-50)

    def test_mismatches(self):
        for field, value in (("mode","codex"),("source_sha256","other")):
            with self.assertRaises(ValueError):
                compare(self.base,dict(self.batch,**{field:value}))
        for field in ("requests","balance","replicas"):
            bad=copy.deepcopy(self.batch)
            bad["multi"][field]+=1
            with self.assertRaises(ValueError):
                compare(self.base,bad)
        with self.assertRaises(ValueError):
            compare(self.batch,self.base)

    def test_fast_recovery(self):
        new = dict(self.batch, release_ms=120,
                   locks=dict(deadlock=1213, timeout=1205, recovered=2, values=[3,3]))
        self.assertEqual(compare(self.batch,new)["rate"]["change_pct"],0)
        with self.assertRaises(ValueError):
            compare(self.batch,dict(new,soak={"seconds":300}))
        with self.assertRaises(ValueError):
            compare(self.base,new)
        new["locks"]["values"]=[3,4]
        with self.assertRaises(ValueError):
            compare(self.batch,new)

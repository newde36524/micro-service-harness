import unittest

from report103 import resources
from soak103 import mib


class FleetEvidence(unittest.TestCase):
    def test_units(self):
        self.assertEqual(mib("1GiB"),1024)
        self.assertEqual(mib("512KiB"),0.5)
        with self.assertRaises(ValueError):
            mib("1MB")

    def test_report(self):
        sample=dict(at=15,count=60,host_mib=1,linux_mib=2,mysql_mib=3,
                    host_cpu=1,linux_cpu=2,mysql_cpu=3,free_gib=8)
        stream=dict(Count=2,Buckets=[1,1]+[0]*8,MaxUS=1500)
        run=dict(run="test",samples=[sample],streams=[stream]*32,requests=64,
                 elapsed=17,seconds=16,retries=0,rate=3.76)
        self.assertEqual(resources(run)["latency_upper_ms"][99],2)
        with self.assertRaises(ValueError):
            resources(dict(run,seconds=7200))
        with self.assertRaises(ValueError):
            resources(dict(run,requests=65))
        with self.assertRaises(ValueError):
            resources(dict(run,samples=[sample,sample]))

"""Four killed consumers and four competing replacements on a disposable cluster."""
import json
import os
import signal
import subprocess
import tempfile
import time
from pathlib import Path

from cluster97 import eventually, require
from continuity98 import run98
from durable99 import Durable


def ack_windows(stamps, seconds):
    """Aggregate sorted DB timestamps without a MySQL window temporary table."""
    slots = {}
    previous = stamps[0]
    gap = 0
    for stamp in stamps:
        slot = (stamp-stamps[0])//15_000_000
        slots[slot] = slots.get(slot,0)+1
        gap = max(gap,stamp-previous)
        previous = stamp
    require(all(slots.get(i,0)>0 for i in range((seconds+14)//15)), "empty load window")
    require(stamps[-1]-stamps[0] >= seconds*1_000_000, "short observation")
    return slots,gap


class Multi(Durable):
    batch = False
    fast = False

    def __init__(self):
        super().__init__()
        self.net = self.net.replace("99-", "102-" if self.fast else "101-" if self.batch else "10-")
        self.report["run"] = self.net

    def rejoin(self, m, r):
        super().rejoin(m, r)
        self.load(m)

    def load(self,m):
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp)
            soak=int(os.getenv("H102_SECONDS","0")) if self.fast else 0
            require(0<=soak<=1800,"H102_SECONDS outside 0..1800")
            env = dict(self.env,H102_SECONDS=str(soak),H102_FAST="1" if self.fast else "0", H10_DB=self.endpoint("sbackup",6446), H10_PW=self.pw,
                       H10_BATCH="1" if self.batch else "0", H10_DIR=tmp, GOWORK="off", GOPROXY="off", GOTOOLCHAIN="local")
            exe = root/"consumer"
            src = Path(__file__).resolve().parents[1]/"testdata/m10/consumer_test.go"
            target = self.app/"harness10_test.go"
            helper=self.app/"harness101_test.go"
            with target.open("xb") as f:
                f.write(src.read_bytes())
            locktest=self.app/"harness102_test.go"
            lockcreated=False
            created=False
            try:
                with helper.open("xb") as f:
                    created=True
                    f.write((src.parents[1]/"m101/batch_test.go").read_bytes())
                if self.fast:
                    with locktest.open("xb") as f:
                        lockcreated=True
                        f.write((src.parents[1]/"m102/locks_test.go").read_bytes())
                subprocess.run(["go","test","-mod=readonly","-c","-o",exe,"."],
                               cwd=self.app,env=env,check=True,timeout=120)
            finally:
                target.unlink()
                if lockcreated:
                    locktest.unlink()
                if created:
                    helper.unlink()
            cmd = [exe,"-test.run=^TestMulti10$",f"-test.timeout={300+soak}s"]
            def launch(role):
                return subprocess.Popen(cmd, cwd=root, env=dict(env,H10_ROLE=role))
            def barrier(group, prefix):
                eventually(lambda: any(p.poll() is not None for p in group) or
                           all((root/(prefix+str(i))).exists() for i in range(4)), prefix, 35)
                require(all(p.poll() is None for p in group),prefix+" early exit")
            children = []
            try:
                subprocess.run(cmd,cwd=root,env=dict(env,H10_ROLE="seed"),check=True,timeout=45)
                for i in range(4):
                    children.append(launch("old"+str(i)))
                barrier(children,"old")
                start = time.monotonic()
                for p in children:
                    p.kill()
                require(all(p.wait(timeout=5)==-signal.SIGKILL for p in children),"missing SIGKILL")
                killed_ms = round((time.monotonic()-start)*1000,2)
                snapshot = self.sql(m,"USE h97; SELECT COUNT(*),COUNT(DISTINCT owner),SUM(until_at>NOW(6)),(SELECT COUNT(*) FROM ledger10) FROM q10 WHERE token=1")
                require(snapshot=="8\t4\t8\t4","bad crash snapshot "+snapshot)
                print("four crashes verified",snapshot,flush=True)
                if self.fast:
                    # This isolated schema is unique to the run. No owner name is reused.
                    changed=self.sql(m,"""USE h97; UPDATE q10 SET owner=NULL,until_at='2000-01-01'
                        WHERE owner IN ('old0','old1','old2','old3') AND token=1 AND done=0
                        AND until_at>NOW(6); SELECT ROW_COUNT()""")
                    require(changed=="8","revocation lost its precondition")
                    self.report["release_ms"]=round((time.monotonic()-start)*1000,2)
                for i in range(4):
                    children.append(launch("new"+str(i)))
                children.append(launch("producer"))
                barrier(children[4:8],"new")
                start = time.monotonic()
                (root/"go").touch()
                for p in children[4:]:
                    require(p.wait(timeout=max(1,280+soak-(time.monotonic()-start)))==0,"load failed")
                elapsed = time.monotonic()-start
            finally:
                for p in children:
                    if p.poll() is None:
                        p.kill()
                    p.wait()
            if self.fast:
                subprocess.run([exe,"-test.run=^TestLocks102$","-test.timeout=45s"],cwd=root,env=env,check=True,timeout=50)
                self.report["locks"]=json.loads((root/"locks").read_text())
            stats = [json.loads((root/("stats"+str(i))).read_text()) for i in range(4)]
            n = int((root/"count").read_text())
            require(sum(x["completed"] for x in stats)==n and min(x["completed"] for x in stats)>0,
                    "unbalanced ownership or missing tasks")
            require(sum(x["duplicates"] for x in stats)==4,"missing committed replays")
            require(sum(x["stale_rejected"] for x in stats)==8,"missing stale probes")
            require(min(x["peak"] for x in stats)>=8,"insufficient concurrency")
            query = """USE h97; SELECT COUNT(*),MIN(q.id),MAX(q.id),SUM(q.done=1),
            SUM(q.token=2),SUM(q.token>2),COUNT(DISTINCT q.owner),
            SUM(l.amount=q.id), (SELECT COUNT(*) FROM ledger10),
            (SELECT SUM(total) FROM accounts10),
            (SELECT 64-COUNT(*) FROM accounts10 a JOIN
             (SELECT MOD(id,64) AS acct,SUM(amount) AS amt FROM ledger10 GROUP BY MOD(id,64)) sums
             ON a.id=sums.acct AND a.total=sums.amt)
            FROM q10 q LEFT JOIN ledger10 l ON l.id=q.id"""
            expected = "\t".join(map(str,[n,1,n,n,8,0,4,n,n,n*(n+1)//2,0]))
            for node in ("m1","m2","m3"):
                eventually(lambda:self.sql(node,query,timeout=60)==expected,"replica divergence "+node,90)
            if self.fast:
                t=self.sql(m,"SELECT MAX(TIMESTAMPDIFF(MICROSECOND,created,acked)) FROM h97.q10 WHERE token=2")
                self.report["reclaimed_max_ms"]=int(t)/1000
            if soak:
                stamps = sorted(t for x in stats for t in x.pop("ack_us"))
                require(len(stamps)==n,"missing ack timestamps")
                slots,gap_us = ack_windows(stamps,soak)
                initial=int((root/"initial").read_text())
                overlap=int(self.sql(m,"SELECT COUNT(*) FROM h97.q10 WHERE id>%d AND created>(SELECT MIN(acked) FROM h97.q10)" % initial,timeout=60))
                self.report["soak"]=dict(seconds=soak,ack_per_15s=slots)
            else:
                timing = self.sql(m,"""SELECT MAX(TIMESTAMPDIFF(MICROSECOND,prev,acked)),
                    SUM(id>%d AND created>first_ack)
                    FROM (SELECT id,created,acked,LAG(acked) OVER (ORDER BY acked,id) AS prev,
                    MIN(acked) OVER () AS first_ack FROM h97.q10) t""" % (n*4//5),timeout=60)
                gap_us, overlap = map(int,timing.split())
            require(overlap>0,"no live enqueue during recovery")
            samples = sorted(t for x in stats for t in x.pop("latency_us"))
            require(len(samples)==n,"missing latency observations")
            self.report["multi"] = dict(killed=4,kill_window_ms=killed_ms, recovered=8, replicas=3,
                max_ack_gap_ms=gap_us/1000, live_after_first_ack=overlap,
                workers=stats, requests=n, balance=n*(n+1)//2, seconds=round(elapsed,3),
                rate=round(n/elapsed,2), enqueue_to_ack_ms={str(p):round(samples[(n*p-1)//100]/1000,2)
                for p in (50,95,99,100)})


def run10(*args):
    run98(*args, factory=Multi, version="m10")


class LoadOnly(Multi):
    def exercise(self,app,env):
        self.load("m1")


class Batch(Multi):
    batch = True


class BatchLoad(LoadOnly):
    batch = True


def run101(*args):
    run98(*args, factory=Batch, version="m101")


class SoakStorage:
    fast = True

    def start(self,k,*args):
        if k.startswith("m") and int(os.getenv("H102_SECONDS","0"))>0:
            require(args[:2]==("--tmpfs","/var/lib/mysql"),"unexpected database mount")
            # Anonymous volume is removed by Cluster.close (docker rm -v).
            args=("--memory=896m","--memory-swap=1024m","-v","/var/lib/mysql",
                  *args[2:],"--max-binlog-size=33554432","--binlog-expire-logs-seconds=180",
                  "--loose-group-replication-message-cache-size=134217728")
            self.report["storage"]="temporary-volume"
        super().start(k,*args)


class Fast(SoakStorage,Batch):
    pass


class FastLoad(SoakStorage,BatchLoad):
    pass


def run102(*args):
    run98(*args, factory=Fast, version="m102")


def load_only(app,env,batch=False,fast=False):
    if fast:
        return run98(app,env,"load-only",factory=FastLoad,version="m102")
    run98(app,env,"load-only",factory=BatchLoad if batch else LoadOnly,version="m101" if batch else "m10")

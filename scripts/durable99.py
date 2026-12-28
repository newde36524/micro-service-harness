"""Crash a compiled Go application and its active Router in a disposable cluster."""
import json
import signal
import subprocess
import tempfile
from pathlib import Path

from continuity98 import Stream, run98
from cluster97 import docker, eventually, require


class Durable(Stream):
    def __init__(self):
        super().__init__()
        self.net = self.net.replace("98-", "99-")
        self.report["run"] = self.net

    def start(self, k, *args):
        if k in ("srouter","sbackup"):
            # Keep names resolvable while Docker removes the old primary's DNS entry.
            args = ("--add-host", self.net+"m1:"+self.addr["m1"], *args)
        super().start(k, *args)

    def init(self):
        super().init()
        self.router("sbackup")

    def rejoin(self, m, r):
        super().rejoin(m, r)
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp)
            env = dict(self.env, H99_DIR=tmp, H99_PW=self.pw,
                       H99_A=self.endpoint("srouter", 6446),
                       H99_B=self.endpoint("sbackup", 6446),
                       GOWORK="off", GOPROXY="off", GOTOOLCHAIN="local")
            exe = root/"worker"
            sources = Path(__file__).resolve().parents[1]/"testdata"
            created = []
            try:
                for src in ("m98/stream_test.go", "m99/durable_test.go"):
                    target = self.app/("harness_"+Path(src).name)
                    with target.open("xb") as out:
                        created.append(target)
                        out.write((sources/src).read_bytes())
                subprocess.run(["go","test","-mod=readonly","-c","-o",exe,"."],
                               cwd=self.app, env=env, check=True, timeout=120)
            finally:
                for target in created:
                    target.unlink()

            cmd = [exe,"-test.run=^TestDurable99$","-test.timeout=110s","-test.v"]
            with subprocess.Popen(cmd, cwd=root, env=dict(env,H99_PHASE="seed")) as app:
                try:
                    eventually(lambda: app.poll() is not None or (root/"crash").exists(), "crash barrier")
                    require(app.poll() is None, "seed exited early")
                    app.kill()
                    require(app.wait(timeout=10)==-signal.SIGKILL,"missing SIGKILL")
                finally:
                    if app.poll() is None:
                        app.kill()
            snapshot = self.sql(m,"USE h97; SELECT COUNT(*), SUM(done), SUM(done=0 AND r.id IS NOT NULL) FROM inbox99 i LEFT JOIN requests98 r USING(id)")
            require(snapshot=="512\t31\t1","unconfirmed commit missing: "+snapshot)
            print("SIGKILL verified", snapshot, flush=True)
            with subprocess.Popen(cmd, cwd=root, env=dict(env,H99_PHASE="resume")) as app:
                try:
                    eventually(lambda: app.poll() is not None or int(self.sql(m,"SELECT SUM(done) FROM h97.inbox99"))>40,"restart")
                    require(app.poll() is None,"restart exited early")
                    docker("kill", self.nodes["srouter"])
                    require(docker("inspect","--format","{{.State.Running}}",self.nodes["srouter"])=="false","Router A alive")
                    require(app.wait(timeout=110)==0,"resume failed")
                finally:
                    if app.poll() is None:
                        app.kill()
            data = json.loads((root/"result").read_text())
            query = """USE h97;
            SELECT COUNT(*),MIN(id),MAX(id),SUM(amount<>id),SUM(amount),
            (SELECT total FROM account98 WHERE id=1),
            (SELECT COUNT(*) FROM inbox99 WHERE id BETWEEN 41 AND 680 AND amount=id AND done=1),
            (SELECT COUNT(*) FROM inbox99) FROM requests98"""
            for node in ("m1","m2","m3"):
                eventually(lambda: self.sql(node,query)=="680\t1\t680\t0\t231540\t231540\t640\t640",
                           "ledger or inbox mismatch "+node, 25)
            self.report["durable"] = dict(data, sigkill=True, router_a_down=True,
                                          confirmed=640, pending=0, members=3, balance=231540)


def run99(*args):
    run98(*args, factory=Durable, version="m99")

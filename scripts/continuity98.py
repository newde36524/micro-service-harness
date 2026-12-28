"""Steady clients across a real InnoDB Cluster / Sentinel election."""
import hashlib
import json
import subprocess
import tempfile
from pathlib import Path

from cluster97 import Cluster, docker, eventually, require, _run97
import fcntl

RPM = Path.home()/".cache/harness98/router.rpm"
SHA = "0dff76d279ed11791e023c1734816aca661f4946702fc6016e89701c0d205e52"


class Stream(Cluster):
    def __init__(self):
        super().__init__()
        self.net = self.net.replace("97-", "98-")
        self.report["run"] = self.net

    def start(self, k, *args):
        if k in ("s1", "s2", "s3"):
            args = ("-p", "127.0.0.1::26379", *args)
        super().start(k, *args)

    def endpoint(self, k, port):
        value = docker("port", self.nodes[k], f"{port}/tcp")
        require(value.startswith("127.0.0.1:"), "nonlocal mapping")
        return value

    def init(self):
        require(hashlib.sha256(RPM.read_bytes()).hexdigest() == SHA, "Router RPM digest")
        super().init()
        self.router("srouter")

    def router(self, key):
        self.start(key, "-p", "127.0.0.1::6446", "--entrypoint", "sleep", "mysql:8.0", "900")
        cid = self.nodes[key]
        docker("cp", str(RPM), cid+":/tmp/router.rpm")
        docker("exec", cid, "rpm", "-i", "/tmp/router.rpm")
        res = subprocess.run(["docker", "exec", "-i", cid, "mysqlrouter", "--bootstrap",
                              "root@"+self.net+"m1:3306", "--directory=/tmp/router", "--user=root",
                              "--report-host="+self.net+key],
                             input=self.pw+"\n", text=True, capture_output=True, timeout=60)
        require(res.returncode == 0, (res.stdout+res.stderr).replace(self.pw,"***")[-800:])
        docker("exec", "-d", cid, "mysqlrouter", "--user=root", "-c", "/tmp/router/mysqlrouter.conf")
        eventually(lambda: self.sql("m2","SELECT 1")=="1" and
                   docker("exec","-e","MYSQL_PWD="+self.pw,cid,"mysql","-h127.0.0.1","-P6446","-uprobe","-NBe","SELECT @@server_id")=="1",
                   "Router not ready", 25)
        print("router ready", flush=True)

    def disconnected(self):
        (self.work/"cut").touch()

    def partition(self):
        self.sql("m1","USE h97; CREATE TABLE requests98(id INT PRIMARY KEY,amount INT NOT NULL); CREATE TABLE account98(id INT PRIMARY KEY,total INT NOT NULL); INSERT INTO account98 VALUES(1,0)")
        mapping = {}
        sent = []
        for key in ("s1","s2","s3","r1","r2","r3"):
            port = 26379 if key.startswith("s") else 6379
            addr = f"{self.addr[key]}:{port}"
            mapping[addr] = self.endpoint(key,port)
            if port == 26379:
                sent.append(addr)
        test = self.app/"harness98_test.go"
        src = Path(__file__).resolve().parents[1]/"testdata/m98/stream_test.go"
        with test.open("xb") as f:
            f.write(src.read_bytes())
        try:
            with tempfile.TemporaryDirectory() as tmp:
                self.work = Path(tmp)
                env = dict(self.env, H98_BACKUP=self.endpoint("sbackup",6446) if "sbackup" in self.nodes else "", H98_PW=self.pw,H98_MAP=json.dumps(mapping),H98_DIR=tmp,
                           H98_SENT=",".join(sent),H98_ROUTER=self.endpoint("srouter",6446),
                           GOPROXY="off",GOWORK="off",GOTOOLCHAIN="local")
                with subprocess.Popen(["go","test","-mod=readonly","-count=1","-timeout=150s","-v","-run","^TestContinuity98$","."],
                                      env=env,cwd=self.app) as proc:
                    try:
                        eventually(lambda: proc.poll() is not None or (self.work/"ready").exists(),"client startup",60)
                        require(proc.poll() is None,"client failed before partition")
                        require(self.redis("r1","get","stream98")=="3","initial Redis route")
                        m,r = super().partition()
                        require(proc.wait(timeout=115)==0,"client recovery failed")
                        data = json.loads((self.work/"result").read_text())
                        require(str(data["server"])==m[1:] and self.redis(r,"get","stream98")=="40","wrong route")
                        self.report["continuity"] = data
                        return m,r
                    finally:
                        if proc.poll() is None:
                            proc.terminate()
        finally:
            test.unlink()

    def rejoin(self,m,r):
        super().rejoin(m,r)
        for key in ("m1","m2","m3"):
            require(self.sql(key,"SELECT COUNT(*),SUM(amount),(SELECT total FROM h97.account98) FROM h97.requests98")=="40\t820\t820","ledger mismatch")
        require(self.redis("r1","get","stream98")=="40","old Redis stale")
        self.report["converged"] = True


def run98(app,env,mode,stops=None,thread=None,*,factory=Stream,version="m98"):
    folder=Path.home()/".micro-service-harness/reports"/version
    folder.mkdir(mode=0o700,parents=True,exist_ok=True)
    lockdir=folder.parent/"m97"
    lockdir.mkdir(mode=0o700,exist_ok=True)
    with (lockdir/".cluster.lock").open("a") as lock:
        fcntl.flock(lock,fcntl.LOCK_EX)
        c=factory()
        c.app,c.env=app,env
        _run97(app,env,mode,stops,thread,folder,c)

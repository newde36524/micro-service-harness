"""Local-only InnoDB Cluster and Sentinel regression."""
import fcntl
import os, secrets, subprocess, time, json, tempfile, hashlib
from concurrent.futures import ThreadPoolExecutor
from pathlib import Path
from failover96 import docker, eventually


def require(condition, message):
    if not condition:
        raise RuntimeError(message)


class Cluster:
    def __init__(self):
        self.net = "harness97-" + secrets.token_hex(5)
        self.pw = secrets.token_hex(14)
        self.nodes = {}
        self.addr = {}
        self.created = False
        self.report = {"run": self.net}

    def start(self, k, *args):
        name = self.net+k
        opts = [] if k.startswith("s") else ["-p","127.0.0.1::"+("3306" if k.startswith("m") else "6379")]
        cid=docker("run","-d","--pull=never","--network",self.net,"--name",name,"--hostname",name,*opts,*args)
        self.nodes[k]=cid
        self.addr[k]=docker("inspect","--format","{{range .NetworkSettings.Networks}}{{.IPAddress}}{{end}}",cid)

    def port(self,k):
        addr=docker("port",self.nodes[k],"3306/tcp" if k.startswith("m") else "6379/tcp")
        require(addr.startswith("127.0.0.1:"),"unexpected port")
        return addr

    def sql(self,k,query,timeout=12):
        return docker("exec","-e","MYSQL_PWD="+self.pw,self.nodes[k],"mysql","-uroot","-NBe",query,timeout=timeout)

    def shell(self,k,code):
        p=subprocess.run(["docker","exec",self.nodes[k],
            "mysqlsh","--js","--mysql","--uri",f"root:{self.pw}@{self.net+k}:3306","-e",code],
            capture_output=True,text=True,timeout=100)
        if p.returncode:
            raise RuntimeError((p.stdout+p.stderr).replace(self.pw,"***")[-2600:])

    def mysql(self,k):
        self.start(k,"--tmpfs","/var/lib/mysql","-e","MYSQL_ROOT_PASSWORD="+self.pw,
            "-e","MYSQL_INITDB_SKIP_TZINFO=1","-e","MYSQL_ROOT_HOST=%","-e","MYSQL_DATABASE=h97","-e","MYSQL_USER=probe","-e","MYSQL_PASSWORD="+self.pw,
            "mysql:8.0","--server-id="+k[1],"--gtid-mode=ON","--enforce-gtid-consistency=ON","--binlog-transaction-dependency-tracking=WRITESET",
            "--innodb-buffer-pool-size=64M","--max-connections=55","--report-host="+self.net+k)
        eventually(lambda:self.sql(k,"SELECT @@port")=="3306","mysql startup",80)

    def redis(self,k,*args):
        return docker("exec","-e","REDISCLI_AUTH="+self.pw,self.nodes[k],"redis-cli","--raw","-p",
                      "26379" if k.startswith("s") else "6379",*args,timeout=8)

    def init(self):
        require((os.getenv("DOCKER_HOST") or docker("context","inspect","--format","{{.Endpoints.docker.Host}}")).startswith("unix:///"),"local socket required")
        docker("network","create","--subnet","10.239."+str(secrets.randbelow(250))+".0/24",self.net)
        self.created = True
        with ThreadPoolExecutor(3) as pool:
            list(pool.map(self.mysql,["m1","m2","m3"]))
        # These three empty disposable servers have identical bootstrap accounts.
        for node in ("m1","m2","m3"):
            self.sql(node,"RESET MASTER")
        print("mysql ready",flush=True)
        self.shell("m1","var c=dba.createCluster('drill97',{gtidSetIsComplete:true,exitStateAction:'READ_ONLY',autoRejoinTries:0,expelTimeout:2,consistency:'BEFORE_ON_PRIMARY_FAILOVER'});"+
                   "".join("c.addInstance('root@"+self.net+k+":3306',{recoveryMethod:'incremental',autoRejoinTries:0});" for k in ["m2","m3"]))
        for k in ("m1","m2","m3"):
            self.sql(k,"SET GLOBAL group_replication_unreachable_majority_timeout=5")
        print("cluster online",flush=True)
        for k in ("r1","r2","r3"):
            replica=[] if k=="r1" else ["--replicaof",self.addr["r1"],"6379"]
            self.start(k,"redis:7.2.1","redis-server","--requirepass",self.pw,"--masterauth",self.pw,
                "--repl-diskless-sync-delay","0","--min-replicas-to-write","1","--min-replicas-max-lag","2",*replica)
        for k in ("s1","s2","s3"):
            cfg=f"""port 26379
requirepass {self.pw}
sentinel monitor events {self.addr['r1']} 6379 2
sentinel auth-pass events {self.pw}
sentinel down-after-milliseconds events 4500
sentinel failover-timeout events 12000
"""
            self.start(k,"redis:7.2.1","sh","-c","cat >/data/s.conf <<'EOF'\n"+cfg+"EOF\nexec redis-server /data/s.conf --sentinel")
        eventually(lambda:all(self.redis(k,"sentinel","ckquorum","events").startswith("OK 3") for k in ("s1","s2","s3")),"sentinel quorum")
        eventually(lambda:self.redis("r1","set","baseline","1")=="OK" and all(self.redis(k,"get","baseline")=="1" for k in ("r2","r3")),"redis sync")
        print("sentinels ready",flush=True)

    def close(self):
        with ThreadPoolExecutor(5) as pool:
            list(pool.map(lambda cid:docker("rm","-fv",cid),self.nodes.values()))
        if self.created:
            docker("network","rm",self.net)

    def primary(self):
        for k in ("m2","m3"):
            if self.sql(k,"SELECT COUNT(*) FROM performance_schema.replication_group_members WHERE member_state='ONLINE' AND member_role='PRIMARY' AND member_id=@@server_uuid")=="1":
                return k
        return None

    def voted(self):
        votes=[self.redis(k,"sentinel","get-master-addr-by-name","events").splitlines()[0] for k in ("s1","s2","s3")]
        return next((k for k in ("r2","r3") if votes.count(self.addr[k])>=2),None)

    def partition(self):
        self.sql("m1","USE h97; CREATE TABLE lease_jobs(job_key VARCHAR(96) PRIMARY KEY,token BIGINT NOT NULL,valid_until DATETIME(6) NOT NULL,result BIGINT NOT NULL); CREATE TABLE outbox(id VARCHAR(64) PRIMARY KEY,sent INT NOT NULL); CREATE TABLE receipts(id VARCHAR(64) PRIMARY KEY); CREATE TABLE balance(id INT PRIMARY KEY,amount INT NOT NULL); INSERT INTO balance VALUES(1,0); START TRANSACTION; INSERT INTO lease_jobs VALUES('order',1,NOW(6),17); INSERT INTO outbox VALUES('event17',0); COMMIT")
        eventually(lambda:all(self.sql(k,"SELECT COUNT(*) FROM h97.outbox")=="1" for k in ("m2","m3")),"durable intent")
        # Explicit negative control: allow an isolated Redis primary to acknowledge
        # an unsafe write, then reinstate the replica-count guard.
        require(self.redis("r1","config","set","min-replicas-to-write","0")=="OK","negative control")
        start=time.monotonic()
        for k in ("r1","m1"):
            docker("network","disconnect",self.net,self.nodes[k])
        self.disconnected()
        require(self.redis("r1","mset","delivery:event17","17","orphan97","isolated")=="OK","negative write")
        require(self.redis("r1","config","set","min-replicas-to-write","1")=="OK","restore guard")
        eventually(lambda:self.voted() and self.primary(),"automatic election",75)
        m,r=self.primary(),self.voted()
        require(m and r, "unstable election")
        self.report.update(mysql=m,redis=r,election_ms=round((time.monotonic()-start)*1000))
        print("elected",self.report,flush=True)
        eventually(lambda:self.sql("m1","SELECT @@super_read_only")=="1","minority not fenced",35)
        try:
            self.sql("m1","UPDATE h97.balance SET amount=99")
        except RuntimeError as exc:
            require("1290" in str(exc),"unexpected minority error")
        else:
            raise RuntimeError("minority accepted SQL")
        require("NOREPLICAS" in self.redis("r1","set","late","1"),"isolated Redis accepted write")
        require(self.redis(r,"get","delivery:event17")=="","expected lost marker")
        eventually(lambda:self.redis(r,"set","probe97","1")=="OK","majority Redis unavailable")
        self.report.update(sql_minority_rejected=True,redis_guard_rejected=True,unreplicated_marker_lost=True)
        return m,r

    def exercise(self,app,env):
        m,r=self.partition()
        self.recover(app,env,m,r)
        self.rejoin(m,r)

    def disconnected(self):
        pass

    def recover(self,app,env,m,r):
        with tempfile.TemporaryDirectory() as d:
            target=app/"harness97_test.go"
            source=Path(__file__).resolve().parents[1]/"testdata/m97/recovery_test.go"
            with target.open("xb") as f:
                f.write(source.read_bytes())
            try:
                params=dict(env,GOPROXY="off",GOWORK="off",GOTOOLCHAIN="local",H96_DIR=d,
                            H96_PASSWORD=self.pw,H96_M2=self.port(m),H96_R2=self.port(r))
                subprocess.run(["go","test","-mod=readonly","-count=1","-timeout=45s","-run","^TestRecovery97$","-v","."],
                               cwd=app,env=params,timeout=100,check=True)
                data=json.loads((Path(d)/"verified").read_text())
                require(data==dict(reconstructed=True,stale_rejected=True,deliveries=2,receipts=1,amount=17,pending=0),"bad evidence")
                self.report.update(data)
            finally:
                target.unlink()

    def rejoin(self,m,r):
        # Clear the expelled member’s local GR state before AdminAPI reconfigures it.
        self.sql("m1","STOP GROUP_REPLICATION; SET GLOBAL super_read_only=ON",timeout=45)
        for k in ("m1","r1"):
            docker("network","connect","--ip",self.addr[k],self.net,self.nodes[k])
        self.shell(m,"dba.getCluster().rejoinInstance('root@"+self.net+"m1:3306')")
        eventually(lambda:self.sql("m1","SELECT COUNT(*) FROM performance_schema.replication_group_members WHERE member_state='ONLINE'")=="3","SQL rejoin")
        require(self.sql("m1","SELECT @@super_read_only")=="1","SQL writable after rejoin")
        eventually(lambda:self.redis("r1","info","replication").find("master_host:"+self.addr[r])>=0 and "master_link_status:up" in self.redis("r1","info","replication"),"Redis rejoin",90)
        self.sql(m,"INSERT INTO h97.balance VALUES(2,23)")
        require(self.redis(r,"set","rejoined","1")=="OK","Redis probe")
        eventually(lambda:self.sql("m1","SELECT SUM(amount) FROM h97.balance")=="40" and
                   self.redis("r1","get","rejoined")=="1" and self.redis("r1","get","delivery:event17")=="17","rejoin data")
        require("READONLY" in self.redis("r1","set","late","1"),"former Redis primary writable")
        require(self.redis("r1","exists","orphan97")=="0","divergent Redis state survived")
        require(self.sql("m1","SELECT member_role FROM performance_schema.replication_group_members WHERE member_id=@@server_uuid")=="SECONDARY","old SQL role")
        self.report.update(mysql_rejoined=True,redis_rejoined=True,orphan_discarded=True)

def run97(app,env,mode,stops=None,thread=None):
    folder=Path.home()/".micro-service-harness/reports/m97"
    folder.mkdir(mode=0o700,parents=True,exist_ok=True)
    with (folder/".cluster.lock").open("a") as lock:
        fcntl.flock(lock,fcntl.LOCK_EX)
        _run97(app,env,mode,stops,thread,folder)


def _run97(app,env,mode,stops,thread,folder,c=None):
    c=c or Cluster()
    digest=hashlib.sha256((app/"dispatch.go").read_bytes()).hexdigest()
    try:
        c.init()
        c.exercise(app,env)
        require(hashlib.sha256((app/"dispatch.go").read_bytes()).hexdigest()==digest,"source drift")
    finally:
        c.close()
    c.report.update(mode=mode,stops=stops,thread=thread,source_sha256=digest)
    with tempfile.NamedTemporaryFile("w",dir=folder,delete=False) as f:
        json.dump(c.report,f,indent=2)
    target=folder/(c.net+".json")
    os.replace(f.name,target)
    print("PASS", "M10.3" if folder.name=="m103" else "M10.2" if folder.name=="m102" else "M10.1" if folder.name=="m101" else "M10" if folder.name=="m10" else "M9."+folder.name[-1],target,c.report)

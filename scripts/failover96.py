"""Disposable replication drill for trusted template clones only."""
import json
import os
from pathlib import Path
import secrets
import subprocess
import tempfile
import hashlib
import time
from concurrent.futures import ThreadPoolExecutor


def docker(*args, timeout=40):
    p = subprocess.run(["docker", *args], capture_output=True, text=True, timeout=timeout)
    if p.returncode:
        raise RuntimeError(f"Docker {args[0]} failed: {p.stderr[:240]}")
    return p.stdout.strip()


def eventually(predicate, label, timeout=60):
    end = time.monotonic() + timeout
    while time.monotonic() < end:
        try:
            if predicate():
                return
        except RuntimeError:
            pass
        time.sleep(.4)
    raise RuntimeError(label)


def save_report(report):
    """Keep bounded metadata separate from live task statistics."""
    folder = Path.home()/".micro-service-harness"/"reports"/"m96"
    folder.mkdir(parents=True, exist_ok=True, mode=0o700)
    target = folder/(report["run"]+".json")
    with tempfile.NamedTemporaryFile(mode="w", dir=folder, delete=False) as f:
        json.dump(report, f, sort_keys=True, indent=2)
    os.replace(f.name, target)
    print("M96 report", target, flush=True)


def drill(app, goenv, *, mode="drill-only", stops=None):
    if not (os.getenv("DOCKER_HOST") or docker("context","inspect","--format","{{.Endpoints.docker.Host}}")).startswith("unix:///"):
        raise RuntimeError("local Docker required")
    prefix = "harness96-" + secrets.token_hex(6)
    pw = secrets.token_hex(16)
    nodes = {}
    def boot(k):
        sql = k[0]=="m"
        port = "3306" if sql else "6379"
        opts = ["--tmpfs","/var/lib/mysql","-e","MYSQL_ROOT_PASSWORD="+pw,
                "-e","MYSQL_DATABASE=h96","-e","MYSQL_USER=probe","-e","MYSQL_PASSWORD="+pw,
                "mysql:8.0","--server-id="+k[1],"--innodb-buffer-pool-size=64M",
                "--performance-schema=OFF","--max-connections=40"] if sql else [
                "redis:7.2.1","redis-server","--requirepass",pw,"--masterauth",pw,
                "--save","","--appendonly","no","--repl-diskless-sync-delay","0","--repl-timeout","5","--repl-ping-replica-period","1"]
        cid=docker("run","-d","--pull=never","--name",prefix+k,"-p","127.0.0.1::"+port,*opts)
        nodes[k]=cid
        docker("network","connect",prefix,cid)
        addr=docker("port",cid,port+"/tcp")
        if not addr.startswith("127.0.0.1:"):
            raise RuntimeError("nonlocal port")
        return addr
    def sql(k,stmt):
        return docker("exec","-e","MYSQL_PWD="+pw,nodes[k],"mysql","-uroot","-NBe",stmt,timeout=8)
    def redis(k,*args):
        return docker("exec","-e","REDISCLI_AUTH="+pw,nodes[k],"redis-cli","--raw",*args,timeout=8)
    def ip(k):
        return json.loads(docker("inspect","--format","{{json .NetworkSettings.Networks}}",nodes[k]))[prefix]["IPAddress"]
    def link(k):
        return "master_link_status:up" in redis(k,"info","replication")
    source=app/"dispatch.go"
    digest=hashlib.sha256(source.read_bytes()).hexdigest()
    start=time.monotonic()
    report={"run":prefix,"mode":mode,"stops":stops,"source_sha256":digest,"started":int(time.time())}
    docker("network","create","--internal",prefix)
    try:
        keys=["m1","m2","r1","r2"]
        with ThreadPoolExecutor(4) as pool:
            addr=dict(zip(keys,pool.map(boot,keys)))
        for k in keys[:2]:
            eventually(lambda:sql(k,"SELECT @@server_id")==k[1] and sql(k,"SELECT @@port")=="3306","mysql startup")
        sql("m1",f"CREATE USER 'sync96'@'%' IDENTIFIED BY '{pw}'; GRANT REPLICATION SLAVE ON *.* TO 'sync96'@'%'")
        log,pos=sql("m1","SHOW MASTER STATUS").split()[:2]
        sql("m2",f"CHANGE REPLICATION SOURCE TO SOURCE_HOST='{ip('m1')}', SOURCE_USER='sync96', SOURCE_PASSWORD='{pw}', GET_SOURCE_PUBLIC_KEY=1, SOURCE_CONNECT_RETRY=1, SOURCE_LOG_FILE='{log}', SOURCE_LOG_POS={pos}; START REPLICA; SET GLOBAL super_read_only=ON")
        redis("r2","replicaof",ip("r1"),"6379")
        sql("m1","CREATE TABLE h96.barrier(id INT PRIMARY KEY);INSERT INTO h96.barrier VALUES(1)")
        eventually(lambda:sql("m2","SELECT MAX(id) FROM h96.barrier")=="1" and link("r2"),"initial sync")
        print("M96 replicas ready",flush=True)
        # Detach only the replication NIC. Client ports stay on the original network.
        for k in keys[1::2]:
            docker("network","disconnect",prefix,nodes[k])
        sql("m1","INSERT INTO h96.barrier VALUES(2)")
        redis("r1","set","partition","2")
        time.sleep(1)
        if sql("m2","SELECT MAX(id) FROM h96.barrier")!="1" or redis("r2","get","partition")!="":
            raise RuntimeError("partition not established")
        report["stale_promotion_blocked"]=True
        for k in keys[1::2]:
            docker("network","connect",prefix,nodes[k])
        # An existing TCP stream can outlive a detached NIC. Reconnect the
        # receiver explicitly without resetting its persisted relay position.
        sql("m2","STOP REPLICA IO_THREAD; START REPLICA IO_THREAD")
        eventually(lambda:sql("m2","SELECT MAX(id) FROM h96.barrier")=="2" and redis("r2","get","partition")=="2","catch-up")
        print("M96 partition and catch-up passed",flush=True)
        with tempfile.TemporaryDirectory() as tmp:
            control=Path(tmp)
            params=dict(goenv,GOWORK="off",GOPROXY="off",GOTOOLCHAIN="local",H96_DIR=tmp,H96_PASSWORD=pw,**{"H96_"+k.upper():v for k,v in addr.items()})
            fixture=Path(__file__).resolve().parents[1]/"testdata/m96/combined_test.go"
            testfile=app/"harness96_test.go"
            with testfile.open("xb") as f:
                f.write(fixture.read_bytes())
            with subprocess.Popen(["go","test","-mod=readonly","-count=1","-timeout=100s","-run","^TestCombined96$","-v","."],cwd=app,env=params) as proc:
                def wait(name):
                    def ready():
                        if proc.poll() is not None:
                            raise ValueError("test exited before "+name)
                        return (control/name).exists()
                    eventually(ready,name,80)
                try:
                    wait("committed")
                    # Freeze SQL before the final replication watermark. Redis marker follows enqueue.
                    sql("m1","SET GLOBAL super_read_only=ON")
                    log,pos=sql("m1","SHOW MASTER STATUS").split()[:2]
                    result=sql("m2",f"SELECT SOURCE_POS_WAIT('{log}',{pos},10)")
                    if not result.isdigit():
                        raise RuntimeError("missing SQL watermark")
                    redis("r1","set","watermark",prefix)
                    eventually(lambda:redis("r2","get","watermark")==prefix,"missing Redis watermark")
                    report["watermarks"]=True
                    report["mysql_position"]=int(pos)
                    failed_at=time.monotonic()
                    for k in ("r1","m1"):
                        docker("kill",nodes[k])
                    wait("cancelled")
                    for k in ("r1","m1"):
                        if docker("inspect","--format","{{.State.Running}}",nodes[k])!="false":
                            raise RuntimeError("old primary still running")
                    sql("m2","STOP REPLICA; SET GLOBAL super_read_only=OFF; SET GLOBAL read_only=OFF")
                    if redis("r2","replicaof","no","one")!="OK" or sql("m2","SELECT @@read_only")!="0":
                        raise RuntimeError("promotion failed")
                    if "role:master" not in redis("r2","info","replication"):
                        raise RuntimeError("Redis role mismatch")
                    report["promotion_ms"]=round((time.monotonic()-failed_at)*1000)
                    (control/"promoted").touch()
                    if proc.wait(timeout=50)!=0 or not (control/"verified").exists():
                        raise RuntimeError("business recovery failed")
                    outcome=json.loads((control/"verified").read_text())
                    if outcome!={"both_down":True,"stale_rejected":True,"deliveries":2,"receipts":1,"amount":17,"pending":0}:
                        raise RuntimeError("invalid recovery evidence")
                    if hashlib.sha256(source.read_bytes()).hexdigest()!=digest:
                        raise RuntimeError("implementation changed during drill")
                    report.update(outcome)
                finally:
                    if proc.poll() is None:
                        proc.kill()
                    testfile.unlink()
    finally:
        failures=[]
        for cid in nodes.values():
            try:
                docker("rm","-fv",cid)
            except (RuntimeError, subprocess.TimeoutExpired):
                failures.append(cid[:12])
        try:
            docker("network","rm",prefix)
        except (RuntimeError, subprocess.TimeoutExpired):
            failures.append(prefix)
        if failures:
            raise RuntimeError("check disposable resources: "+",".join(failures))
    report["duration_ms"]=round((time.monotonic()-start)*1000)
    save_report(report)
    print(json.dumps(report,sort_keys=True),flush=True)
    return report

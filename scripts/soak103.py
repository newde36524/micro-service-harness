"""Bounded, fixed-state MySQL workload across macOS and the Docker Linux VM."""
import json
import os
from pathlib import Path
import secrets
import shutil
import subprocess
import tempfile
import time

from cluster97 import Cluster, require, docker, eventually


def mib(value):
    for unit,scale in (("GiB",1024),("MiB",1),("KiB",1/1024),("B",1/1048576)):
        if value.endswith(unit):
            return round(float(value[:-len(unit)])*scale,2)
    raise ValueError(value)


class Rig(Cluster):
    def __init__(self):
        super().__init__()
        self.net="harness103-"+secrets.token_hex(5)
        self.report={"run":self.net,"topology":"host+docker-linux-vm"}

    def init(self):
        require((os.getenv("DOCKER_HOST") or docker("context","inspect","--format","{{.Endpoints.docker.Host}}")).startswith("unix:///"),"local Docker required")
        docker("network","create",self.net)
        self.created=True
        self.start("m1","--memory=768m","--memory-swap=896m","-v","/var/lib/mysql",
                   "-e","MYSQL_ROOT_PASSWORD="+self.pw,"-e","MYSQL_DATABASE=h97","-e","MYSQL_USER=probe",
                   "-e","MYSQL_PASSWORD="+self.pw,"-e","MYSQL_INITDB_SKIP_TZINFO=1","mysql:8.0",
                   "--skip-log-bin","--innodb-buffer-pool-size=64M","--max-connections=64")
        eventually(lambda:self.sql("m1","SELECT @@port")=="3306","database startup",100)
        self.sql("m1","USE h97; CREATE TABLE streams103(id INT PRIMARY KEY,seq BIGINT DEFAULT 0,total BIGINT DEFAULT 0,stamp DATETIME(6)); INSERT INTO streams103(id) VALUES"+",".join(f"({i})" for i in range(32)))

    def run(self,root,seconds,progress):
        src=Path(__file__).resolve().parents[1]/"testdata/m103/node.go"
        arch=docker("image","inspect","golang:1.27-alpine","--format","{{.Architecture}}")
        for target,opts in (("host",{}),("vm",dict(GOOS="linux",GOARCH=arch))):
            subprocess.run(["go","build","-mod=readonly","-o",root/target,src],
                           env=dict(os.environ,CGO_ENABLED="0",GOWORK="off",GOPROXY="off",**opts),check=True,timeout=240)
        self.init()
        self.start("sapp","--memory=128m","-e","H103_ADDR="+self.net+"m1:3306",
                   "-e","H103_PW="+self.pw,"-e","H103_BASE=16","-e","H103_SECONDS="+str(seconds),
                   "--entrypoint","sleep","golang:1.27-alpine",str(seconds+300))
        docker("cp",str(root/"vm"),self.nodes["sapp"]+":/node")
        start=time.monotonic()
        samples=[]
        children=[]
        try:
            children.append(subprocess.Popen([root/"host"],stdout=subprocess.PIPE,text=True,
                env=dict(os.environ,H103_PW=self.pw,H103_ADDR=self.port("m1"),H103_SECONDS=str(seconds),H103_BASE="0")))
            children.append(subprocess.Popen(["docker","exec",self.nodes["sapp"],"/node"],stdout=subprocess.PIPE,text=True))
            last=[0]*32
            while True:
                left=seconds-(time.monotonic()-start)
                if left<5:break
                time.sleep(min(30 if samples else 5,max(1,left-3)))
                require(all(p.poll() is None for p in children),"worker exited prematurely")
                rows=self.sql("m1","SELECT seq FROM h97.streams103 ORDER BY id")
                counts=list(map(int,rows.splitlines()))
                require(len(counts)==32 and all(a>b for a,b in zip(counts,last)),"stalled stream")
                last=counts
                values=docker("stats","--no-stream","--format","{{.CPUPerc}} {{.MemUsage}}",self.nodes["m1"],self.nodes["sapp"],timeout=20)
                sample={"at":round(time.monotonic()-start,2),"count":sum(counts)}
                for k,line in zip(("mysql","linux"),values.splitlines()):
                    cpu,ram=line.split()[:2]
                    sample[k+"_cpu"]=float(cpu.rstrip("%"))
                    sample[k+"_mib"]=mib(ram)
                ps=subprocess.run(["ps","-o","rss=,%cpu=","-p",str(children[0].pid)],capture_output=True,text=True)
                if ps.returncode==0:
                    rss,cpu=ps.stdout.split()
                    sample.update(host_mib=round(int(rss)/1024,2),host_cpu=float(cpu))
                sample["free_gib"]=round(shutil.disk_usage(root).free/2**30,2)
                require(sample["free_gib"]>3,"low disk space")
                samples.append(sample)
                print(json.dumps(sample),file=progress,flush=True)
            stats=[]
            for p in children:
                output,_=p.communicate(timeout=35)
                require(p.returncode==0,"worker failure")
                stats.extend(json.loads(output))
            elapsed=time.monotonic()-start
            rows=self.sql("m1","SELECT seq,total FROM h97.streams103 ORDER BY id").splitlines()
            require(len(rows)==len(stats)==32 and elapsed>=seconds,"incomplete duration")
            for row,st in zip(rows,stats):
                n,total=map(int,row.split())
                require(n==st["Count"]==sum(st["Buckets"]) and total==n*(n+1)//2,"balance divergence")
            n=sum(st["Count"] for st in stats)
            self.report.update(seconds=seconds,elapsed=round(elapsed,3),requests=n,rate=round(n/elapsed,2),
                               streams=stats,samples=samples,retries=sum(st["Retry"] for st in stats))
        finally:
            for p in children:
                if p.poll() is None:
                    p.kill()
                p.wait()


if __name__=="__main__":
    rig=Rig()
    duration=int(os.getenv("H103_SECONDS","7200"))
    require(15<=duration<=86400,"duration must be 15..86400")
    folder=Path.home()/".micro-service-harness/reports/m103"
    folder.mkdir(mode=0o700,parents=True,exist_ok=True)
    print(rig.net,flush=True)
    try:
        with tempfile.TemporaryDirectory() as d, (folder/(rig.net+".jsonl")).open("x") as log:
            rig.run(Path(d),duration,log)
    finally:
        rig.close()
    out=folder/(rig.net+".json")
    out.write_text(json.dumps(rig.report,indent=2))
    print("PASS",out)

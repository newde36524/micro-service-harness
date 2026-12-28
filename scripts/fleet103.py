"""Partition a live Linux lease holder from MySQL and Redis; macOS takes over."""
import os
from pathlib import Path
import re
import subprocess
import tempfile
import time

from cluster97 import docker, eventually, require
from continuity98 import run98
from multi10 import Fast
from soak103 import Rig


def probe(c, app, env, m, r):
    with tempfile.TemporaryDirectory() as d:
        root=Path(d)
        src=Path(__file__).resolve().parents[1]/"testdata/m103/partition_test.go"
        target=app/"harness103_test.go"
        arch=docker("image","inspect","golang:1.27-alpine","--format","{{.Architecture}}")
        with target.open("xb") as out:
            out.write(src.read_bytes())
        try:
            for name,extra in (("host",{}),("linux",dict(GOOS="linux",GOARCH=arch))):
                subprocess.run(["go","test","-mod=readonly","-c","-o",root/name,"dispatch.go",target.name],cwd=app,
                               env=dict(env,CGO_ENABLED="0",GOPROXY="off",GOWORK="off",GOTOOLCHAIN="local",**extra),
                               timeout=240,check=True)
        finally:
            target.unlink()
        c.sql(m,"USE h97; CREATE TABLE IF NOT EXISTS lease_jobs(job_key VARCHAR(96) PRIMARY KEY, token BIGINT NOT NULL, valid_until DATETIME(6) NOT NULL,result BIGINT NOT NULL); INSERT INTO lease_jobs VALUES('partition103',0,NOW(6),0)")
        c.start("sowner","--memory=160m","-e","H103_ROLE=linux","-e","H103_PW="+c.pw,
                "-e","H103_ADDR="+c.addr[m]+":3306","-e","H103_REDIS="+c.addr[r]+":6379",
                "--entrypoint","sleep","golang:1.27-alpine","180")
        cid=c.nodes["sowner"]
        docker("cp",str(root/"linux"),cid+":/owner")
        args=["-test.run=^TestPartition103$","-test.timeout=70s","-test.v"]
        release=root/"release"
        hostenv=dict(env,H103_ROLE="host",H103_RELEASE=str(release),H103_PW=c.pw,
                     H103_ADDR=c.port(m),H103_REDIS=c.port(r))
        children=[]
        def wait_for(proc,name,marker,timeout):
            path=root/name
            eventually(lambda:marker in path.read_text() or proc.poll() is not None,marker,timeout)
            require(marker in path.read_text(),path.read_text()[-700:])
        try:
            with (root/"owner").open("w") as out:
                old=subprocess.Popen(["docker","exec",cid,"/owner",*args],stdout=out,stderr=out)
            children.append(old)
            wait_for(old,"owner","OWNER_READY",15)
            query="SELECT TIMESTAMPDIFF(MICROSECOND,'2000-01-01',valid_until) FROM h97.lease_jobs WHERE job_key='partition103' AND token=1"
            initial=int(c.sql(m,query))
            eventually(lambda:int(c.sql(m,query))>initial,"initial renewal",8)
            cut=time.monotonic()
            docker("network","disconnect",c.net,cid)
            with (root/"hostlog").open("w") as out:
                host=subprocess.Popen([root/"host",*args],env=hostenv,cwd=root,stdout=out,stderr=out)
            children.append(host)
            wait_for(host,"hostlog","TAKEN ",28)
            elapsed=round((time.monotonic()-cut)*1000,2)
            wait_for(old,"owner","ISOLATED_CANCELLED",20)
            require(old.poll() is None,"old holder exited")
            attempts,remaining=map(int,re.search(r"TAKEN (\d+) (\d+)",(root/"hostlog").read_text()).groups())
            docker("network","connect",c.net,cid)
            require(old.wait(timeout=20)==0 and "STALE_REJECTED" in (root/"owner").read_text(),
                    (root/"owner").read_text()[-700:])
            release.touch()
            require(host.wait(timeout=12)==0,(root/"hostlog").read_text()[-700:])
            require(c.sql(m,"SELECT token,result FROM h97.lease_jobs WHERE job_key='partition103'")=="2\t18","final lease mismatch")
            c.report["partition"]=dict(topology="host+docker-linux-vm",renewed=True,isolated_cancelled=True,
                denied=attempts,remaining_ms=remaining/1000,takeover_ms=elapsed,stale_rejected=True,
                successor_lock_intact=True,token=2,result=18)
            print("partition verified",c.report["partition"],flush=True)
        finally:
            for child in children:
                if child.poll() is None:
                    child.kill()
                child.wait()


class Fleet(Fast):
    def __init__(self):
        super().__init__()
        self.net=self.net.replace("102-","103-")
        self.report["run"]=self.net

    def rejoin(self,m,r):
        super().rejoin(m,r)
        probe(self,self.app,self.env,m,r)


class Smoke(Rig):
    def exercise(self,app,env):
        self.start("r1","redis:7.2.1","redis-server","--requirepass",self.pw)
        probe(self,app,env,"m1","r1")


def run103(app,env,mode,stops=None,thread=None):
    run98(app,env,mode,stops,thread,factory=Smoke if mode=="drill-only" else Fleet,version="m103")

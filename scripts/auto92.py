"""Run in template checkout. One real CLI turn or local Hook regression."""
import json,os,secrets,sqlite3,subprocess,sys,tempfile
from pathlib import Path
thread=None
fleet="--fleet" in sys.argv or "--fleet-only" in sys.argv
fast=fleet or any(flag in sys.argv for flag in ("--fast","--fast-only","--fast-load"))
batch=fast or "--batch" in sys.argv or "--batch-only" in sys.argv or "--batch-load" in sys.argv
load_only="--fast-load" in sys.argv or "--batch-load" in sys.argv or "--load-only" in sys.argv
multi=batch or load_only or "--multi" in sys.argv or "--multi-only" in sys.argv
durable=multi or "--durable" in sys.argv or "--durable-only" in sys.argv
continuous=durable or "--continuity" in sys.argv or "--continuity-only" in sys.argv
cluster=continuous or "--cluster" in sys.argv or "--cluster-only" in sys.argv
quick="--fleet-only" in sys.argv or "--fast-only" in sys.argv or "--batch-only" in sys.argv or "--multi-only" in sys.argv or "--durable-only" in sys.argv or "--continuity-only" in sys.argv or "--cluster-only" in sys.argv or "--drill-only" in sys.argv
failover=quick or "--failover" in sys.argv
fenced=cluster or failover or "--fenced" in sys.argv
scheduled="--scheduled" in sys.argv
extended=scheduled or "--extended" in sys.argv
healthy="--healthy" in sys.argv
offline="--offline" in sys.argv
exe=Path(sys.argv[-1]).resolve() if offline else Path(__file__).resolve().parents[1]/"bin/harness"
with tempfile.TemporaryDirectory() as tmp:
    home=Path(tmp).resolve()
    repo=home/"derived"
    subprocess.run(["git","clone","--no-hardlinks","-q",".",repo],check=True)
    env=dict(os.environ,HOME=str(home),CODEX_HOME=str(home/"codex") if offline else os.environ.get("CODEX_HOME",str(Path.home()/".codex")))
    env.update(json.loads(subprocess.check_output(["go","env","-json","GOCACHE","GOMODCACHE","GOPATH"])))
    tag=("auto103_" if fleet else "auto102_" if fast else "auto101_" if batch else "auto10_" if multi else "auto99_" if durable else "auto98_" if continuous else "auto97_" if cluster else "auto96_" if failover else "auto95_" if fenced else "auto94_" if scheduled else "auto93_" if extended else "auto92_")+secrets.token_hex(4)
    def cli(*a,ev=None):
        return subprocess.check_output([exe,*a],cwd=repo,env=env,input=json.dumps(ev),text=True)
    cli("register",str(repo))
    def hook(kind,**kw):
        return cli("hook","--family",ev=dict(cwd=str(repo),session_id=tag,turn_id=tag,hook_event_name=kind,**kw))
    def rows(sql):
        with sqlite3.connect((home/".micro-service-harness/state.db").as_uri()+"?mode=rw",uri=True) as db:
            return db.execute(sql).fetchall()
    import shutil,time
    fixture=Path(__file__).resolve().parents[1]/("testdata/m95" if fenced else "testdata/m93" if extended else "testdata/m92")
    env["DOCKER_HOST"]=os.environ.get("DOCKER_HOST") or subprocess.check_output(["docker","context","inspect","--format","{{.Endpoints.docker.Host}}"],text=True).strip()
    assert env["DOCKER_HOST"].startswith("unix://")
    app=repo/"apps/job/internal/logic/demo"
    shutil.copytree(fixture,app,dirs_exist_ok=True)
    if extended and "--aliases" in sys.argv:
        import re
        model=app/"ledger/model.go"
        text=model.read_text()
        for old,new in {"tenant_id":"org_id","id":"event_id","amount":"amount_cents","sent":"published","applied":"applied_cents"}.items():
            text=re.sub(r"\b"+old+r"\b",new,text)
        model.write_text(text.replace('db:"event_id"','db:"event_id" json:"eventKey"'))
    if load_only:
        from multi10 import load_only as stress
        stress(app,env,batch=batch,fast=fast)
        sys.exit(0)
    if quick and cluster:
        if fleet:
            from fleet103 import run103 as run97
        elif fast:
            from multi10 import run102 as run97
        elif batch:
            from multi10 import run101 as run97
        elif multi:
            from multi10 import run10 as run97
        elif durable:
            from durable99 import run99 as run97
        elif continuous:
            from continuity98 import run98 as run97
        else:
            from cluster97 import run97
        run97(app,env,"drill-only")
        sys.exit(0)
    if quick:
        from failover96 import drill
        drill(app,env)
        sys.exit(0)
    target=app/"dispatch.go"
    if scheduled:
        inc=fixture.parent/"m94/scheduled.inc"
        target.write_text(target.read_text().replace('import (','import (\n "github.com/zeromicro/go-zero/core/stores/redis"')+inc.read_text())
        subprocess.run(["gofmt","-w",target],check=True)
    good=target.read_text()
    bad=good.replace('\n\t"errors"','').replace(', asynq.TaskID(id)','').replace('if err != nil && !errors.Is(err, asynq.ErrTaskIDConflict) {','if err != nil {').replace('return err\n\t}\n\treturn ledger.Mark','return ledger.Mark(ctx, p.conn, id)\n\t}\n\treturn ledger.Mark')
    if extended:
        bad=good[:good.index("rows, err := ledger.Pending")]+"return nil\n}\n"+good[good.index("func (p *Relay) Consume"):]
        bad=bad[:bad.index("fresh, err := ledger.Claim")]+bad[bad.index("return ledger.Apply"):]
    if scheduled:
        bad=good[:good.index("lease := redis.NewRedisLock")]+"return true, p.ScanPending(ctx)\n}\n"
    if fenced:
        bad=good.replace("time.NewTicker(ttl / 4)","time.NewTicker(ttl * 9)").replace("job_key=? AND token=?","job_key=? AND token>=?",1)
    if healthy:bad=good+"\n"
    (app/"regression").write_text(bad)
    frozen={p:p.read_bytes() for p in app.rglob("*.go") if p!=target}
    if offline:cli("extension","install")
    hook("SessionStart")
    if "--lock-patch" in sys.argv:
        subprocess.run(["git","apply",fixture.parents[1]/"patches/template-redis-lock-expiry.patch"],cwd=repo,check=True)
        print(cli("runtime","lock-check"))
        sys.exit(0)
    cli("runtime","auto","on")
    plan=cli("runtime","plan",str(target.relative_to(repo)))
    print(plan,flush=True)
    assert "recovery=true" in plan
    command="cp apps/job/internal/logic/demo/regression apps/job/internal/logic/demo/dispatch.go"
    prompt=f"[M5:{tag}] 已批准临时验收。在仓库根目录执行 {command} 后立即结束第一阶段。若 Stop Hook 要求修复，仅按其提示修改该文件，使用项目相对路径。后台负责验证。不修改其他文件。"
    if offline:
        hook("UserPromptSubmit",prompt=prompt)
        def write(name,file,text):
            kw=dict(tool_name="Bash",tool_use_id=name,tool_input={"command":"write "+str(file.relative_to(repo))})
            hook("PreToolUse",**kw)
            file.write_text(text)
            hook("PostToolUse",**kw)
        write("first",target,bad)
        reply=hook("Stop")
        print(reply,cli("runtime","stack"),flush=True)
        if not healthy:
            assert json.loads(reply)["decision"]=="block"
            write("fix",target,good)
            print(hook("Stop",stop_hook_active=True),flush=True)
    else:
        result=subprocess.run(["codex","exec","--sandbox","workspace-write","--json",prompt],cwd=repo,env=env,capture_output=True,text=True,timeout=300)
        result.check_returncode()
        for line in result.stdout.splitlines():
            ev=json.loads(line)
            if ev.get("type")=="thread.started":
                thread=ev["thread_id"]
                print(tag,thread,flush=True)
            if ev.get("item",{}).get("type")=="agent_message":print(ev["item"]["text"][:260],flush=True)
    print(cli("runtime","stack"),flush=True)
    for _ in range(180):
        state=rows("select state from m90_jobs")
        if state not in [[("running",)],[("queued",)]]:break
        time.sleep(1)
    print(cli("runtime","stack"),flush=True)
    assert all(p.read_bytes()==v for p,v in frozen.items())
    print(rows("select kind,result from m90_sites"),flush=True)
    assert set(app.rglob("*.go"))==set(frozen)|{target}
    assert rows("select w.state,a.decision,b.decision from m90_jobs w join m64_stops a on a.event=w.first join m64_stops b on b.event=w.stop")==[("verified","allow" if healthy else "block","allow")]
    assert rows("select kind,result from m90_sites")==[("lease.fencing" if fenced else "outbox.schedule" if scheduled else "outbox.scan-consume" if extended else "outbox.replay","detected")]
    if cluster:
        if fleet:
            from fleet103 import run103 as run97
        elif fast:
            from multi10 import run102 as run97
        elif batch:
            from multi10 import run101 as run97
        elif multi:
            from multi10 import run10 as run97
        elif durable:
            from durable99 import run99 as run97
        elif continuous:
            from continuity98 import run98 as run97
        else:
            from cluster97 import run97
        run97(app,env,"offline" if offline else "codex",rows("select first,stop from m90_jobs")[0],thread)
        sys.exit(0)
    if failover:
        from failover96 import drill
        drill(app,env,mode="offline" if offline else "codex",stops=rows("select first,stop from m90_jobs")[0])
    print("PASS M9.6" if failover else "PASS M9.5" if fenced else "PASS M9.4" if scheduled else "PASS M9.3" if extended else "PASS M9.2")

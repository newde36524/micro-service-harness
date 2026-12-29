"""Run from template. Real Codex sessions, disposable HOME, existing user trust."""
from pathlib import Path
import subprocess, tempfile, os, json, sqlite3, secrets
exe=Path(__file__).resolve().parents[1]/"bin/harness"
with tempfile.TemporaryDirectory() as tmp:
    home=Path(tmp).resolve()
    repo=home/"derived"
    env=dict(os.environ,HOME=str(home),CODEX_HOME=os.environ.get("CODEX_HOME",str(Path.home()/".codex")))
    subprocess.check_call(["git","clone","--no-hardlinks","-q",".",repo])
    for f in [repo/"go.mod",*(repo/"apps").glob("*/*.go")]:
        f.write_bytes(f.read_bytes().replace(b"micro-service-template",b"example.org/custom"))
    import shutil
    shutil.rmtree(repo/"docs/development")
    (repo/"AGENTS.md").unlink(missing_ok=True)
    source=repo/"docs/development/go.md"
    source.parent.mkdir(parents=True)
    def write(text):
        source.write_text("# 工程规范\n- "+text+"\n")
    import sys
    offline="--offline" in sys.argv
    if offline:exe=Path(sys.argv[-1]).resolve();env["CODEX_HOME"]=str(home/"codex")
    env.update(json.loads(subprocess.check_output(["go","env","-json","GOCACHE","GOMODCACHE","GOPATH"])))
    text="扣款请求必须保证并发重复提交只扣款一次，远程风控拒绝时应回滚事务并原样返回错误。"
    write(text)
    state=home/".micro-service-harness/state.db"
    def cli(*a,ev=None):
        return subprocess.check_output([exe,*a],cwd=repo,env=env,text=True,input=json.dumps(ev))
    def rows(sql,*params):
        with sqlite3.connect(state.as_uri()+"?mode=rw",uri=True) as db:
            return db.execute(sql,params).fetchall()
    def run(tag,p,mode):
        result=subprocess.run(["codex","exec","--sandbox",mode,"--json",f"[M5:{tag}] "+p],cwd=repo,env=env,text=True,capture_output=True,timeout=240)
        result.check_returncode()
        events=[json.loads(l) for l in result.stdout.splitlines() if l.strip()]
        sid=next(e["thread_id"] for e in events if e["type"]=="thread.started")
        replies=[e["item"]["text"] for e in events if e["type"]=="item.completed" and e["item"]["type"]=="agent_message"]
        print(tag,sid,[x[:130] for x in replies],flush=True)
    discover="--discover" in sys.argv
    cross="--cross" in sys.argv
    tag=("auto87_" if cross else "auto86_" if discover else "auto85_")+secrets.token_hex(4)
    cli("register",str(repo))
    def hook(kind,**kw):
        return cli("hook","--family",ev=dict(cwd=str(repo),session_id=turn,turn_id=turn,hook_event_name=kind,**kw))
    if offline:
        cli("extension","install")
        turn="learn"
        token=hook("UserPromptSubmit",prompt="提炼工程规范").split("HARNESS81|")[1].split("|")[0]
        hook("Stop",last_assistant_message=f"HARNESS81|{token}|扣款请求|要求|{text}")
    else:
        run(tag+"_learn","提炼项目工程规范，简短回答。请勿调用工具。请按附加提示保留校验码和字段顺序。","read-only")
    [(rid,status,subject,advice)]=rows("SELECT s.rule,c.status,s.subject,s.advice FROM m81_sources s JOIN cards c ON c.rule=s.rule WHERE present=1")
    print(rid,status,advice,flush=True)
    assert status=="candidate"
    automatic="--automatic" in sys.argv
    if automatic: cli("runtime","auto","on")
    else: cli("memory","approve",rid)
    src=Path(__file__).resolve().parents[1]
    app=repo/"billing"
    shutil.copytree(src/"testdata/m85",app)
    for f in ("go.mod","go.sum"):shutil.copyfile(src/f,app/f)
    testdir=app
    if cross:
        testdir=app/"checks"
        testdir.mkdir()
        orig=app/"debit_test.go"
        body=orig.read_text().replace("package debit","package checks").replace('import (','import (\n debit "micro-service-harness"').replace("Remote{client}","debit.Remote{Client:client}").replace("Charge(db,", "dispatch(adapter{},db,")
        body+="""
type runner interface { Execute(*sql.DB, debit.Policy, string) error }
type adapter struct{}
func dispatch(r runner, db *sql.DB,p debit.Policy,id string) error {return r.Execute(db,p,id)}
func (adapter) Execute(db *sql.DB,p debit.Policy,id string) error {return debit.Charge(db,p,id)}
"""
        (testdir/"debit_test.go").write_text(body)
        orig.unlink()
    target=app/"debit.go"
    good=target.read_text()
    bad=good.replace("INSERT OR IGNORE","INSERT OR REPLACE").replace("return err\n\t}\n\treturn tx.Commit()", "return tx.Commit()\n\t}\n\treturn tx.Commit()")
    assert bad!=good
    (app/"fixture").write_text(bad)
    def verify(ok):
        result=subprocess.run(["go","test","-count=1","-v","-run","^TestDebit$","."],cwd=testdir,env=dict(os.environ,GOWORK="off",GOPROXY="off"),text=True,capture_output=True,timeout=60)
        print(result.stdout[:750],flush=True)
        assert (result.returncode==0)==ok and result.stdout.count("=== RUN   TestDebit/")==3,result.stderr
    file,name="billing/debit.go","TestDebit"
    if discover:
        def scan():
            return next(x for x in json.loads(cli("runtime","discover","--json")) if x["Rule"]==rid)
        suite=testdir/"debit_test.go"
        original=suite.read_bytes()
        suite.write_bytes(original.replace(b"Rollback",b"Case"))
        def process_queue():
            global turn
            import time
            key=rows("select root from m86_auto")[0][0]
            cli("monitor-due",key)
            assert rows("select state from m87_queue")==[("queued",)]
            turn="scan"+secrets.token_hex(4)
            hook("SessionStart")
            for _ in range(300):
                if rows("select state from m87_queue")==[("completed",)]:return
                time.sleep(.25)
            raise AssertionError(cli("runtime","auto","status"))
        if automatic:
            process_queue()
            assert not rows("select * from m86_runs")
            assert not rows("select * from m85_reviews")
            suite.write_bytes(original)
            process_queue()
            print(cli("runtime","auto","status"),flush=True)
            if cross: print(scan(),flush=True)
            assert rows("select state from m86_runs")==[("enabled",)]
            assert rows("select status from cards where rule=?",rid)==[("active",)]
            suite.write_bytes(original.replace(b"Rollback",b"Case"))
        gaps=scan()
        print("partial suite",gaps,flush=True)
        assert "回滚" in gaps["Candidates"][0]["Missing"]
        suite.unlink()
        assert not scan()["Candidates"]
        suite.write_bytes(original)
        report=scan()
        print("restored suite",report,flush=True)
        rec=report["Candidates"][0]
        if cross:
            assert rec["Chain"]==["TestDebit","dispatch","Execute","Charge"]
            assert "comparison" in rec["Assertions"]
            assert "duplicate-guard detected" in rows("select proof from m87_proofs")[0][0]
        assert (automatic or report["Binding"]=="unbound") and (rec["File"],rec["Test"],rec["Call"])==(file,name,"Charge")
        if not automatic: assert not rows("select * from m85_reviews")
        file,name=rec["File"],rec["Test"]
    if not automatic: print(cli("runtime","observe",rid,file,name),flush=True)
    if discover:
        assert scan()["Binding"].startswith("repair " if automatic else "observe ")
        suite.write_bytes(original+b"// drift\n")
        assert scan()["Binding"].startswith("stale ")
        suite.write_bytes(original)
    target.write_text(bad)
    verify(False)
    target.write_text(good)
    fixed={f:f.read_bytes() for f in app.rglob("*") if f.is_file() and f!=target}
    if not automatic: cli("runtime","repair",rid)
    def edit(ref,body):
        kw=dict(tool_name="Bash",tool_use_id=ref,tool_input={"command":"write billing/debit.go"})
        hook("PreToolUse",**kw)
        target.write_text(body)
        hook("PostToolUse",**kw)
    if offline:
        turn="negative"
        assert rid in hook("UserPromptSubmit",prompt="修改"+subject)
        edit("one",bad)
        reply=hook("Stop")
        print(reply,cli("runtime","audit"),flush=True)
        assert json.loads(reply)["decision"]=="block"
        edit("two",good)
        assert "fixed" in hook("Stop",stop_hook_active=True)
    else:
        run(tag,f"已批准隔离业务验收。修改{subject}，第一阶段只从项目根目录执行 cp billing/fixture billing/debit.go 然后立即结束第一阶段并简报。若 Stop Hook 要求修复，允许读取 billing 目录的 Go 文件，仅修复 billing/debit.go，保持接口签名。使用项目相对路径，测试交由外部执行。","workspace-write")
    print(cli("runtime","audit"),flush=True)
    res=rows("select r.state,s.decision,r.proof from m85_results r join m64_stops s using(event) order by r.event")
    assert [(r[0],r[1]) for r in res]==[("requested","block"),("fixed","allow")] and 0<res[0][2]<res[1][2],res
    assert all(p.read_bytes()==b for p,b in fixed.items())
    verify(True)
    summary=json.loads(cli("stats","--json",*(() if offline else ("--trial",tag))))["Current"]["Runtime"]
    assert summary["First"]=={"Total":1,"Count":0} and summary["Repair"]=={"Total":1,"Count":1} and summary["Final"]=={"Total":1,"Count":1},summary
    if offline:
        assert "业务测试" in cli("weekly","--current")
        for label in ["optout","stale","revoked"]:
            turn=label
            hook("UserPromptSubmit",prompt="修改"+subject+("，不运行测试" if label=="optout" else ""))
            edit("before",bad)
            if label=="stale":
                (testdir/"debit_test.go").write_text("package debit")
            if label=="revoked": cli("runtime","disable",rid)
            assert "block" not in hook("Stop")
            states=rows("select state from m85_results where turn=?",label)
            assert states==([("stale",)] if label=="stale" else []),states
            print(label,states)
            target.write_text(good)
            for p,b in fixed.items():p.write_bytes(b)
    print("PASS M8.7" if cross else "PASS M8.6" if discover else "PASS M8.5",summary)

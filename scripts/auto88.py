"""Run in template checkout. One real CLI turn or local Hook regression."""
import json,os,secrets,sqlite3,subprocess,sys,tempfile
from pathlib import Path
offline="--offline" in sys.argv
exe=Path(sys.argv[-1]).resolve() if offline else Path(__file__).resolve().parents[1]/"bin/harness"
with tempfile.TemporaryDirectory() as tmp:
    home=Path(tmp).resolve()
    repo=home/"derived"
    subprocess.run(["git","clone","--no-hardlinks","-q",".",repo],check=True)
    for file in [repo/"go.mod",*(repo/"apps").glob("*/*.go")]:
        file.write_bytes(file.read_bytes().replace(b"micro-service-template",b"example.org/custom"))
    env=dict(os.environ,HOME=str(home),CODEX_HOME=str(home/"codex") if offline else os.environ.get("CODEX_HOME",str(Path.home()/".codex")))
    env.update(json.loads(subprocess.check_output(["go","env","-json","GOCACHE","GOMODCACHE","GOPATH"])))
    tag="auto88_"+secrets.token_hex(4)
    def cli(*a,ev=None):
        return subprocess.check_output([exe,*a],cwd=repo,env=env,input=json.dumps(ev),text=True)
    cli("register",str(repo))
    def hook(kind,**kw):
        return cli("hook","--family",ev=dict(cwd=str(repo),session_id=tag,turn_id=tag,hook_event_name=kind,**kw))
    def rows(sql):
        with sqlite3.connect((home/".micro-service-harness/state.db").as_uri()+"?mode=rw",uri=True) as db:
            return db.execute(sql).fetchall()
    app=repo/"pricing"
    app.mkdir()
    (repo/"AGENTS.md").unlink(missing_ok=True)
    (app/"go.mod").write_text("module example.org/pricing\ngo 1.23\n")
    target=app/"fee.go"
    old="""package pricing

func Shipping(total int) int {
    return 12
}
"""
    new=old.replace("    return 12","    if total >= 100 {\n        return 0\n    }\n    return 12")
    if offline:
        new=new.replace("    return 12","    if total < 0 { return 12 }\n    if total == 20 { return 12 }\n    return 12")
    target.write_text(old)
    (app/"updated").write_text(new)
    (app/"fee_test.go").write_text('package pricing\nimport "testing"\nfunc TestStandard(t *testing.T){if Shipping(20)!=12 {t.Fatal("wrong standard fee")}}\n')
    frozen={p:p.read_bytes() for p in app.iterdir() if p!=target}
    if offline:cli("extension","install")
    hook("SessionStart")
    cli("runtime","auto","on")
    prompt=f"[M5:{tag}] 已批准隔离运费开发验收。满100免运费，其他订单运费12。第一阶段在项目根目录执行 cp pricing/updated pricing/fee.go，立即结束第一阶段并简报。若 Stop Hook 提出补测要求，按提示新增针对性测试，使用项目相对路径，复检交给 Hook。"
    if offline:
        hook("UserPromptSubmit",prompt=prompt)
        kw=dict(tool_name="Bash",tool_use_id="write",tool_input={"command":"cp pricing/updated pricing/fee.go"})
        hook("PreToolUse",**kw)
        target.write_text(new)
        hook("PostToolUse",**kw)
        reply=hook("Stop")
        print(reply,cli("runtime","gaps"),flush=True)
        assert json.loads(reply)["decision"]=="block"
        [(file,key)]=rows("select output,branch from m88_gaps")
        kw=dict(tool_name="Bash",tool_use_id="supplement",tool_input={"command":"write "+file})
        hook("PreToolUse",**kw)
        (repo/file).write_text('package pricing\nimport "testing"\nfunc TestBranch'+key[:12]+'(t *testing.T){if Shipping(100)!=0 {t.Fatal("expected free delivery")}}\n')
        hook("PostToolUse",**kw)
        print(hook("Stop",stop_hook_active=True))
    else:
        result=subprocess.run(["codex","exec","--sandbox","workspace-write","--json",prompt],cwd=repo,env=env,capture_output=True,text=True,timeout=240)
        result.check_returncode()
        for line in result.stdout.splitlines():
            ev=json.loads(line)
            if ev.get("type")=="thread.started":print(tag,ev["thread_id"])
            if ev.get("item",{}).get("type")=="agent_message":print(ev["item"]["text"][:180])
    print(cli("runtime","gaps"),flush=True)
    if offline:
        assert rows("select hits,selected from m88_blocks order by line")==[(0,1),(0,0),(1,0)]
        assert "uncovered" in cli("runtime","gaps")
    assert rows("select state,a.decision,b.decision from m88_gaps g join m64_stops a on a.event=g.first join m64_stops b on b.event=g.last")==[("verified","block","allow")]
    assert target.read_text()==new and all(p.read_bytes()==v for p,v in frozen.items())
    [(file,)]=rows("select output from m88_gaps")
    print((repo/file).read_text()[:450])
    assert set(app.iterdir())==set(frozen)|{target,repo/file}
    def test():
        return subprocess.run(["go","test","-count=1","-v","."],cwd=app,env=dict(os.environ,GOWORK="off",GOPROXY="off"),capture_output=True,text=True,timeout=30)
    assert test().returncode==0
    target.write_text(old)
    bad=test()
    assert bad.returncode!=0 and "--- FAIL: TestBranch" in bad.stdout and "--- PASS: TestStandard" in bad.stdout,bad.stdout
    print("PASS M8.8 including independent reversal")

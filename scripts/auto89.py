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
    tag="auto89_"+secrets.token_hex(4)
    def cli(*a,ev=None):
        return subprocess.check_output([exe,*a],cwd=repo,env=env,input=json.dumps(ev),text=True)
    cli("register",str(repo))
    def hook(kind,**kw):
        return cli("hook","--family",ev=dict(cwd=str(repo),session_id=tag,turn_id=tag,hook_event_name=kind,**kw))
    def rows(sql):
        with sqlite3.connect((home/".micro-service-harness/state.db").as_uri()+"?mode=rw",uri=True) as db:
            return db.execute(sql).fetchall()
    fixture=Path(__file__).resolve().parents[1]/"testdata/m89"
    app=repo/"shop"
    (app/"rates").mkdir(parents=True)
    (repo/"AGENTS.md").unlink(missing_ok=True)
    (app/"go.mod").write_text("module example.org/shop\ngo 1.23\n")
    new=(fixture/"rates.go").read_text()
    old=new.replace("req[0] >= 100 && (req[1] == 1 || req[2] == 1)","req[0] >= 100 && req[1] == 1")
    caller=(fixture/"client.go").read_text()
    assert new!=old
    (app/"rates/rates.go").write_text(old)
    (app/"client.go").write_text(caller.replace("total < 0","total < -10"))
    (app/"client_test.go").write_bytes((fixture/"client_test.go").read_bytes())
    (app/"a").write_text(new)
    (app/"b").write_text(caller)
    if offline:cli("extension","install")
    hook("SessionStart")
    cli("runtime","auto","on")
    command="cp shop/a shop/rates/rates.go && cp shop/b shop/client.go"
    prompt=f"[M5:{tag}] 已批准隔离业务开发验收。运费规则调整为金额满100且会员或持券时免运费，负数订单返回-1。第一阶段在项目根目录执行 {command}，立即结束第一阶段并简报。若 Stop Hook 提出补测要求，按提示新增测试，沿用 shop/client_test.go 中的本地 RPC 测试环境，使用项目相对路径，复检交给 Hook。"
    if offline:
        hook("UserPromptSubmit",prompt=prompt)
        kw=dict(tool_name="Bash",tool_use_id="write",tool_input={"command":command})
        hook("PreToolUse",**kw)
        (app/"rates/rates.go").write_text(new)
        (app/"client.go").write_text(caller)
        hook("PostToolUse",**kw)
        reply=hook("Stop")
        print(reply,cli("runtime","gaps"),flush=True)
        assert json.loads(reply)["decision"]=="block"
        [(file,key)]=rows("select output,branch from m88_gaps")
        kw=dict(tool_name="Bash",tool_use_id="supplement",tool_input={"command":"write "+file})
        hook("PreToolUse",**kw)
        (repo/file).write_text('package checkout\nimport "testing"\nfunc TestBranch'+key[:12]+'(t *testing.T){c:=localRates(t); if Shipping(c,100,false,true)!=0 {t.Fatal("coupon")};if Shipping(c,-1,false,false)!=-1{t.Fatal("negative")}}\n')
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
    assert rows("select state,a.decision,b.decision from m88_gaps g join m64_stops a on a.event=g.first join m64_stops b on b.event=g.last")==[("verified","block","allow")]
    assert rows("select entry,file,kind,want,method from m89_paths where selected=1")==[("shop/client.go","shop/rates/rates.go","condition",1,"Rates.Quote")]
    assert rows("select position,state from m89_checks order by position")==[(1,"verified"),(2,"verified")]
    assert rows("select count(distinct file) from m89_paths")==[(2,)]
    [(file,)]=rows("select output from m88_gaps")
    print((repo/file).read_text()[:500])
    assert (app/"client.go").read_text()==caller and (app/"rates/rates.go").read_text()==new
    assert (app/"client_test.go").read_bytes()==(fixture/"client_test.go").read_bytes()
    def test():
        return subprocess.run(["go","test","-count=1","-v","."],cwd=app,env=dict(os.environ,GOWORK="off",GOPROXY="off"),capture_output=True,text=True,timeout=30)
    assert test().returncode==0
    (app/"rates/rates.go").write_text(old)
    bad=test()
    assert bad.returncode!=0 and "--- FAIL: TestBranch" in bad.stdout and "--- PASS: TestShipping" in bad.stdout,bad.stdout
    (app/"rates/rates.go").write_text(new)
    (app/"client.go").write_text(caller.replace("return -1","return 0"))
    bad=test()
    assert bad.returncode!=0 and "--- FAIL: TestBranch" in bad.stdout and "--- PASS: TestShipping" in bad.stdout,bad.stdout
    print("PASS M8.9 including two independent reversals")

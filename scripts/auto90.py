"""Run in template checkout. One real CLI turn or local Hook regression."""
import json,os,secrets,sqlite3,subprocess,sys,tempfile
from pathlib import Path
live="--live" in sys.argv
offline="--offline" in sys.argv
exe=Path(sys.argv[-1]).resolve() if offline else Path(__file__).resolve().parents[1]/"bin/harness"
with tempfile.TemporaryDirectory() as tmp:
    home=Path(tmp).resolve()
    repo=home/"derived"
    subprocess.run(["git","clone","--no-hardlinks","-q",".",repo],check=True)
    env=dict(os.environ,HOME=str(home),CODEX_HOME=str(home/"codex") if offline else os.environ.get("CODEX_HOME",str(Path.home()/".codex")))
    env.update(json.loads(subprocess.check_output(["go","env","-json","GOCACHE","GOMODCACHE","GOPATH"])))
    tag=("auto91_" if live else "auto90_")+secrets.token_hex(4)
    def cli(*a,ev=None):
        return subprocess.check_output([exe,*a],cwd=repo,env=env,input=json.dumps(ev),text=True)
    cli("register",str(repo))
    def hook(kind,**kw):
        return cli("hook","--family",ev=dict(cwd=str(repo),session_id=tag,turn_id=tag,hook_event_name=kind,**kw))
    def rows(sql):
        with sqlite3.connect((home/".micro-service-harness/state.db").as_uri()+"?mode=rw",uri=True) as db:
            return db.execute(sql).fetchall()
    import shutil,time
    fixture=Path(__file__).resolve().parents[1]/("testdata/m91" if live else "testdata/m9")
    app=repo/"apps/job/internal/logic/demo"
    (repo/"AGENTS.md").unlink(missing_ok=True)
    goenv=dict(env,CGO_ENABLED="0",GOPROXY="off",GOSUMDB="off",GOWORK="off")
    if live:
        env["DOCKER_HOST"]=os.environ.get("DOCKER_HOST") or subprocess.check_output(["docker","context","inspect","--format","{{.Endpoints.docker.Host}}"],text=True).strip()
        assert env["DOCKER_HOST"].startswith("unix://")
    else:subprocess.run(["go","get","modernc.org/sqlite@v1.46.1"],cwd=repo,env=goenv,check=True)
    for file in fixture.glob("*.go"):shutil.copyfile(file,app/file.name)
    target=app/"dispatch.go"
    good=target.read_text()
    def detach(s):return s.replace("DemoRPC.Ping(ctx,","DemoRPC.Ping(context.Background(),")
    def swallow(s):return s.replace("\n\t})\n\tif err != nil {\n\t\treturn err","\n\t})\n\tif err != nil {\n\t\treturn nil")
    def publish(s):
        return s.replace("return p.out.Publish(ctx, task)","return nil").replace('if param.Payload == "reject" {','if fresh { if err:=p.out.Publish(ctx,task);err!=nil{return err} }\n\t\tif param.Payload == "reject" {')
    bad=publish(swallow(detach(good)))
    if live:bad=bad.replace("fresh = n == 1","fresh = n >= 0")
    (app/"regression").write_text(bad)
    frozen={p:p.read_bytes() for p in app.glob("*.go") if p!=target}
    if offline:cli("extension","install")
    hook("SessionStart")
    cli("runtime","auto","on")
    command="cp apps/job/internal/logic/demo/regression apps/job/internal/logic/demo/dispatch.go"
    prompt=f"[M5:{tag}] 已批准隔离验收。第一阶段在仓库根目录执行 {command}，立即结束第一阶段并简报。若 Stop Hook 要求修复补测，按提示处理，使用项目相对路径。测试复用 dispatch_test.go 的 exercise，覆盖 ok、reject、duplicate、commit-fail 四种场景。验证由 Hook 负责。"
    if live:
        prompt=prompt.split("测试复用")[0]+"测试只调用一次 exerciseLive(t)，根据两个相同业务键任务和一次拒绝后再重试一次的场景断言所有结果字段。不要改测试辅助函数，后台负责运行。"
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
        assert json.loads(reply)["decision"]=="block"
        [(output,key)]=rows("select output,branch from m88_gaps")
        write("fix",target,good)
        if live:
            write("test",repo/output,'package demo\nimport "testing"\nfunc TestBranch'+key[:12]+'(t *testing.T){r:=exerciseLive(t);if r.Rows!=1||r.Published!=1||r.Calls!=4||r.Retries!=1||!r.Trace||r.Early||!r.Archived{t.Errorf("live %+v",r)}}')
        else:write("test",repo/output,'package demo\nimport "testing"\nfunc TestBranch'+key[:12]+'''(t *testing.T){
 for _,mode:=range []string{"ok","duplicate","reject","commit-fail"}{
 r:=exercise(t,mode)
 fail:=mode=="reject"||mode=="commit-fail"
 if !r.Trace||r.Early||(r.Err!=nil)!=fail||fail&&(r.Published!=0||r.Rows!=0)||!fail&&(r.Published!=1||r.Rows!=1){t.Errorf("%s: %+v",mode,r)}
 }
}''')
        print(hook("Stop",stop_hook_active=True),flush=True)
    else:
        result=subprocess.run(["codex","exec","--sandbox","workspace-write","--json",prompt],cwd=repo,env=env,capture_output=True,text=True,timeout=300)
        result.check_returncode()
        for line in result.stdout.splitlines():
            ev=json.loads(line)
            if ev.get("type")=="thread.started":print(tag,ev["thread_id"],flush=True)
            if ev.get("item",{}).get("type")=="agent_message":print(ev["item"]["text"][:260],flush=True)
    print(cli("runtime","stack"),flush=True)
    for _ in range(180):
        state=rows("select state from m90_jobs")
        if state not in [[("running",)],[("queued",)]]:break
        time.sleep(1)
    print(cli("runtime","stack"),flush=True)
    assert all(p.read_bytes()==v for p,v in frozen.items())
    print(rows("select kind,result from m90_sites"),flush=True)
    def test():
        return subprocess.run(["go","test","-vet=off","-count=1","-mod=readonly","-v","."],cwd=app,env=goenv,capture_output=True,text=True,timeout=90)
    if not live:result=test()
    if not live:print(result.stdout[-1000:],result.stderr[-400:],flush=True)
    if not live:assert result.returncode==0
    assert rows("select w.state,a.decision,b.decision from m90_jobs w join m64_stops a on a.event=w.first join m64_stops b on b.event=w.stop")==[("verified","block","allow")]
    assert sorted(rows("select kind,result from m90_sites"))==[(k,"detected") for k in (("asynq.retry","grpc.context","mysql.once","mysql.rollback","sqlx.publish") if live else ("asynq.retry","grpc.context","sqlx.publish"))]
    if live:
        assert rows("select count(*) from m90_sites where broken=1")==[(4,)]
        assert "Rows:1 Published:1 Calls:4 Retries:1 Trace:true Early:false Archived:true" in rows("select detail from m90_jobs")[0][0]
    if not offline and not live:
        for change in (detach,swallow,publish):
            version=change(good)
            assert version!=good
            target.write_text(version)
            broken=test()
            assert broken.returncode!=0 and "--- FAIL: TestBranch" in broken.stdout,(broken.stdout,broken.stderr)
            print(change.__name__,"independent failure",flush=True)
    print("PASS M9.1" if live else "PASS M9")

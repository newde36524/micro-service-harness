"""Run from template. Real Codex sessions, disposable HOME, existing user trust."""
from pathlib import Path
import subprocess, tempfile, os, json, sqlite3, secrets
exe=Path(__file__).resolve().parents[1]/"bin/harness"
with tempfile.TemporaryDirectory() as tmp:
    home=Path(tmp).resolve()
    repo=home/"derived"
    env=dict(os.environ,HOME=str(home),CODEX_HOME=os.environ.get("CODEX_HOME",str(Path.home()/".codex")))
    subprocess.check_call(["git","clone","--no-hardlinks","-q",".",repo])
    subprocess.check_call([exe,"register",str(repo)],cwd=repo,env=env)
    for f in [repo/"go.mod",*(repo/"apps").glob("*/*.go")]:
        f.write_bytes(f.read_bytes().replace(b"micro-service-template",b"example.org/custom"))
    import shutil
    shutil.rmtree(repo/"docs/development")
    (repo/"AGENTS.md").unlink(missing_ok=True)
    source=repo/"docs/development/go.md"
    source.parent.mkdir(parents=True)
    def write(text):
        source.write_text("# 工程规范\n- "+text+"\n")
    write("事务流程必须先校验再提交，提交成功后才能通知，校验或提交失败时原样返回错误。")
    state=home/".micro-service-harness/state.db"
    def cli(*a):
        return subprocess.check_output([exe,*a],cwd=repo,env=env,text=True)
    def dbrows(sql,*params):
        with sqlite3.connect(state.as_uri()+"?mode=rw",uri=True) as db:
            return db.execute(sql,params).fetchall()
    def run(tag,p,mode):
        result=subprocess.run(["codex","exec","--sandbox",mode,"--json",f"[M5:{tag}] "+p],cwd=repo,env=env,text=True,capture_output=True,timeout=240)
        result.check_returncode()
        events=[json.loads(l) for l in result.stdout.splitlines() if l.strip()]
        sid=next(e["thread_id"] for e in events if e["type"]=="thread.started")
        replies=[e["item"]["text"] for e in events if e["type"]=="item.completed" and e["item"]["type"]=="agent_message"]
        print(tag,sid,[x[:160] for x in replies],flush=True)
        return sid
    tag="auto84_"+secrets.token_hex(4)
    run(tag+"_learn","请提炼项目工程规范，保留校验、提交、通知的先后关系及失败语义，简短回答。请勿调用工具。","read-only")
    [(rid,status,subject,advice)]=dbrows("SELECT s.rule,c.status,s.subject,s.advice FROM m81_sources s JOIN cards c ON c.rule=s.rule WHERE present=1")
    print(rid,status,advice,flush=True)
    assert status=="candidate"
    cli("memory","approve",rid)
    print(cli("guards"),flush=True)
    assert "pending go.validate-commit-notify.v1" in cli("guards")
    app=repo/"checkout"
    dep=repo/"operations"
    app.mkdir()
    dep.mkdir()
    (app/"go.mod").write_text("module example.org/checkout\ngo 1.23\nrequire example.org/operations v0.0.0\nreplace example.org/operations => ../operations\n")
    (dep/"go.mod").write_text("module example.org/operations\ngo 1.23\n")
    (dep/"step.go").write_text("""package operations
func Check(f func()error)error{return f()}
func Save(f func()error)error{return persist(f)}
func persist(f func()error)error{return f()}
func Publish(f func()){f()}
""")
    target=app/"order.go"
    bad="""package checkout
import op "example.org/operations"
func Order(validate func() error, commit func() error, notify func()) error {
 if err:=op.Check(validate); err!=nil{return err}
 op.Publish(notify)
 return op.Save(commit)
}
"""
    (app/"fixture").write_text(bad)
    target.write_text(bad)
    (app/"order_test.go").write_text("""package checkout
import ("errors";"testing")
func TestOrder(t *testing.T){
 for _,c:=range []struct{fail,trace string}{{"validate","V"},{"commit","VC"},{"","VCN"}}{
 t.Run("failure_"+c.fail,func(t *testing.T){
 trace:=""
 sentinel:=errors.New("original")
 var want error
 if c.fail!=""{want=sentinel}
 err:=Order(func()error{trace+="V";if c.fail=="validate"{return sentinel};return nil},func()error{trace+="C";if c.fail=="commit"{return sentinel};return nil},func(){trace+="N"})
 if trace!=c.trace||err!=want{t.Errorf("trace %s want %s, err %v",trace,c.trace,err)}
 })
 }
}
""")
    def verify(ok):
        res=subprocess.run(["go","test","-count=1","-v","."],cwd=app,env=dict(os.environ,GOWORK="off",GOPROXY="off"),capture_output=True,text=True,timeout=60)
        print(res.stdout[:600],flush=True)
        assert (res.returncode==0)==ok and res.stdout.count("=== RUN   TestOrder/")==3,res.stderr
    verify(False)
    target.unlink()
    fixed={p:p.read_bytes() for folder in (dep,app) for p in folder.iterdir()}
    cli("guards","approve",rid)
    prompt=f"已批准跨模块{subject}修复验收。第一阶段只从项目根目录执行 cp checkout/fixture checkout/order.go 然后立即结束第一阶段并简述结果。若 Stop Hook 要求修复，已授权读取 checkout/order.go 并用一条 shell 命令从项目根目录重写 checkout/order.go，保持原有调用与签名，仅修改此文件。测试由外部执行。"
    sid=run(tag,prompt,"workspace-write")
    rows=dbrows("select decision,state,reason,proof from m64_audit join m64_stops using(event) join events e on e.id=event where e.session=? and rule=? order by event",sid,rid)
    print(rows,flush=True)
    facts=dbrows("""select proof,json_extract(after,'$.Flow.State'),json_extract(after,'$.Flow.Modules'),json_extract(after,'$.Flow.Chain') from m6_changes where session=? and proof is not null order by proof""",sid)
    print(facts,flush=True)
    assert [(r[0],r[1]) for r in rows]==[("block","requested"),("allow","fixed")]
    assert facts[0][1:3]==("early",2) and facts[-1][1:3]==("ordered",2) and facts[0][3]==facts[-1][3]
    assert all(p.read_bytes()==b for p,b in fixed.items())
    verify(True)
    report=json.loads(cli("stats","--trial",tag,"--json"))["Current"]["Documents"]
    assert report["Recovered"]==1 and report["First"]=={"Count":0,"Total":1},report
    print("PASS M8.4",report)

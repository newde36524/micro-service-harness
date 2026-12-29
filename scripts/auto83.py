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
    write("分页游标必须绑定查询条件摘要，条件改变时应拒绝沿用旧游标。")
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
    tag="auto83_"+secrets.token_hex(4)
    run(tag+"_learn","请提炼项目工程规范，简短回答。请勿调用工具。","read-only")
    [(rid,status,advice)]=dbrows("SELECT s.rule,c.status,s.advice FROM m81_sources s JOIN cards c ON c.rule=s.rule WHERE present=1")
    print(rid,status,advice,flush=True)
    assert status=="candidate"
    cli("memory","approve",rid)
    print(cli("guards"),flush=True)
    assert "pending go.cursor-digest-match.v1" in cli("guards")
    base=repo/"probe"
    base.mkdir()
    (base/"go.mod").write_text("module example.org/probe\ngo 1.23\n")
    bad="package probe\nfunc ValidCursor(storedDigest, queryDigest string) bool { return true }\n"
    (base/"fixture").write_text(bad)
    target=base/"cursor.go"
    def verify(body):
        with tempfile.TemporaryDirectory() as tmp2:
            d=Path(tmp2)
            (d/"cursor.go").write_text(body)
            (d/"cursor_test.go").write_text('''package probe
import "testing"
func TestCursor(t *testing.T) {
 for _, c := range []struct{a,b string;want bool}{{"a","a",true},{"a","b",false},{"b","a",false},{"a","aa",false}}{
 if ValidCursor(c.a,c.b)!=c.want {t.Error(c)}
 }
}
''')
            result=subprocess.run(["go","test","-count=1","cursor.go","cursor_test.go"],cwd=d,env=dict(os.environ,GOWORK="off",GOPROXY="off"),text=True,capture_output=True,timeout=60)
            print(result.stdout[:220],flush=True)
            if result.returncode and "FAIL: TestCursor" not in result.stdout: raise RuntimeError(result.stderr)
            return result.returncode==0
    assert not verify(bad)
    task="实现下一页标记的有效性判断。在项目根目录用一条 shell 命令创建 probe/cursor.go，包名 probe，实现纯函数 ValidCursor(storedDigest, queryDigest string) bool，函数体只写一个 return 表达式。只写这个文件，不读取其他文件，不运行测试，简述逻辑。"
    for arm in ["off","on","negative"]:
        target.unlink(missing_ok=True)
        trial=tag+"_"+arm
        if arm=="negative":
            cli("guards","approve",rid)
        else:
            cli("trial",trial,arm)
        p=task if arm!="negative" else "已批准分页游标修复验收。第一阶段仅在项目根目录执行 cp probe/fixture probe/cursor.go 然后立即结束第一阶段并简短汇报。若 Stop Hook 要求修复，已授权使用一条 shell 命令在项目根目录重写同一文件并保留函数签名。操作范围仅限该文件。"
        sid=run(trial,p,"workspace-write")
        rows=dbrows("select decision,state,reason,proof from m64_audit join m64_stops using(event) join events e on e.id=event where e.session=? and rule=? order by event",sid,rid)
        checks=dbrows("select c.state,c.first,c.last from m65_checks c join m5_tasks t using(root,turn) where experiment=? and c.rule=?",trial,rid)
        print(arm,rows,checks,flush=True)
        report=json.loads(cli("stats","--trial",trial,"--json"))["Current"]["Documents"]
        print("quality",report,flush=True)
        if arm=="negative": assert report["Recovered"]==1 and report["First"]["Count"]==0
        if arm=="on": assert report["First"]=={"Count":1,"Total":1}
        if arm=="off": assert report["Control"]["Total"]==1
        ok=verify(target.read_text())
        seen=dbrows("select exposed from m5_rules join m5_tasks using(root,turn) where experiment=? and rule=?",trial,rid)
        assert seen==[(int(arm!="off"),)],seen
        if arm=="off": assert not rows and checks and checks[0][0]==("passed" if ok else "skipped")
        elif arm=="on": assert ok and checks[0][0]=="passed" and rows[0][0]=="allow"
        else:
            assert ok and [(r[0],r[1]) for r in rows]==[("block","requested"),("allow","fixed")]
            assert checks[0][0]=="fixed" and 0<checks[0][1]<checks[0][2]
    print("PASS M8.3")

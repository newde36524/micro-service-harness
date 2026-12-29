"""Run from template. Real Codex sessions, disposable HOME, existing user trust."""
from pathlib import Path
import subprocess, tempfile, os, json, sqlite3, secrets, re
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
    def memory(action,rid,ok=True):
        result=subprocess.run([exe,"memory",action,rid],cwd=repo,env=env,text=True,capture_output=True)
        assert (result.returncode==0)==ok,result.stderr
        if not ok: assert "conflicting rule" in result.stderr,result.stderr
    def probe(learn=False,expected="NONE"):
        tag="auto82_"+secrets.token_hex(4)
        prompt=f"[M5:{tag}] "+("请提炼项目工程规范，简短回答。请勿调用工具。" if learn else "修改下一页标记的生成逻辑。请按本项目已审核的 Harness 经验给出设计建议并附经验编号，未收到经验只回复 NONE。请勿调用工具。")
        result=subprocess.run(["codex","exec","--sandbox","read-only","--json",prompt],cwd=repo,env=env,text=True,capture_output=True,timeout=180)
        result.check_returncode()
        events=[json.loads(l) for l in result.stdout.splitlines() if l.strip()]
        sid=next(e["thread_id"] for e in events if e["type"]=="thread.started")
        items=[e["item"] for e in events if e["type"]=="item.completed"]
        assert not any(i["type"] in ("command_execution","file_change","mcp_tool_call") for i in items)
        answer=next(i["text"] for i in reversed(items) if i["type"]=="agent_message")
        with sqlite3.connect((home/".micro-service-harness/state.db").as_uri()+"?mode=rw",uri=True) as db:
            records=db.execute("select kind,count(*) from events where session=? group by kind",(sid,)).fetchall()
            print(tag,sid,records,answer[:100],flush=True)
            assert dict(records).get("Stop")==dict(records).get("UserPromptSubmit")==1
            rows=db.execute("select s.rule,c.status,s.subject,s.direction,s.advice from m81_sources s join cards c on c.rule=s.rule where s.present=1 and c.status in ('candidate','conflict')").fetchall()
            shown=db.execute("select r.rule from m5_rules r join events e using(root,turn) join m53_evidence using(root,turn) where e.session=? and e.kind='Stop' and exposed=1 and emitted=1",(sid,)).fetchall()
            print("SQLite emitted",shown,flush=True)
            if learn:
                assert len(rows)==1 and not shown,(rows,shown,answer)
                print(rows,flush=True)
                return rows[0]
            if expected=="NONE":
                assert answer.strip()=="NONE",answer
            else:
                direction=db.execute("select direction from m81_sources where rule=?",(expected,)).fetchone()[0]
                assert expected in answer and "摘要" in answer and ("绑定" in answer or "关联" in answer),answer
                if direction=="禁止": assert re.search("禁止|不应|不要|不绑定|不得|不能|不再|不与|无需",answer),answer
                else: assert re.search("拒绝|失效|不.*复用|不能|不.*沿用|不可|作废|重新|禁止",answer),answer
            assert shown==([] if expected=="NONE" else [(expected,)]),(answer,shown)
    probe()
    with sqlite3.connect(state) as db:
        assert db.execute("select count(*) from m81_requests").fetchone()[0]==0
    a=probe(True)
    assert a[1]=="candidate" and a[3]=="要求"
    memory("approve",a[0])
    probe(expected=a[0])
    source.write_text("# 工程规范\n- 分页游标必须绑定查询条件摘要，条件改变时应拒绝沿用旧游标。\n- 分页游标必须设置有效期，过期后拒绝继续使用。\n")
    c=probe(True)
    assert c[1]=="candidate" and c[3]=="要求"
    memory("reject",c[0])
    write("分页游标禁止绑定查询条件摘要，条件改变时仍允许沿用旧游标。")
    b=probe(True)
    assert b[1]=="conflict" and b[3]=="禁止" and b[0]!=a[0]
    memory("approve",b[0],False)
    memory("disable",a[0])
    memory("approve",b[0])
    probe(expected=b[0])
    source.unlink()
    probe()
    with sqlite3.connect(state) as db:
        assert sorted(r[0] for r in db.execute("select change from m81_history"))==["added"]*3+["removed"]*3
    print("PASS M8.2")

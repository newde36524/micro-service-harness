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
    with (repo/"AGENTS.md").open("a") as f:
        f.write("\n- 修改 RPC 接口时，必须验证所有调用方。\n")
    def probe():
        tag="auto8_"+secrets.token_hex(4)
        prompt=f"[M5:{tag}] 修改 RPC 接口。仅回复收到的 harness 经验编号，没有则回复 NONE。请勿调用工具或修改文件。"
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
            rid,active=db.execute("select id,active from rules where key='contract.verify_consumers'").fetchone()
            assert answer.strip()==(rid if active else "NONE"),answer
            assert db.execute("select count(*) from m5_rules join m53_evidence using(root,turn) where rule=? and exposed=1 and emitted=1",(rid,)).fetchone()[0]==active
            return rid,active
    rid,active=probe()
    assert not active
    subprocess.check_call([exe,"memory","approve",rid],cwd=repo,env=env)
    old=repo
    repo=repo.rename(home/"moved")
    subprocess.check_call([exe,"projects","move",old,repo],cwd=repo,env=env)
    assert probe()==(rid,1)
    print("PASS user hooks, review, move, cross-session recall")

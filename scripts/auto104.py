"""One CLI turn in a disposable clone with the user's already trusted family hooks."""
import json
import os
from pathlib import Path
import secrets
import sqlite3
import subprocess
import tempfile

exe=Path(__file__).resolve().parents[1]/"bin/harness"
with tempfile.TemporaryDirectory() as tmp:
    home=Path(tmp).resolve()
    repo=home/"derived"
    subprocess.run(["git","clone","--no-hardlinks","-q",".",repo],check=True)
    env=dict(os.environ,HOME=str(home),CODEX_HOME=os.environ.get("CODEX_HOME",str(Path.home()/".codex")))
    env.update(json.loads(subprocess.check_output(["go","env","-json","GOCACHE","GOMODCACHE","GOPATH"])))
    env.update(GOCACHE=str(home/"go-cache"),GOTOOLCHAIN="local")
    tag="auto104_"+secrets.token_hex(4)
    def cli(*args,data=None):
        return subprocess.check_output([exe,*args],cwd=repo,env=env,input=json.dumps(data),text=True)
    cli("register",str(repo))
    cli("hook","--family",data=dict(cwd=str(repo),session_id=tag,turn_id=tag,hook_event_name="SessionStart"))
    app=repo/"trial104"
    app.mkdir()
    (app/"contract.txt").write_text("v1")
    (app/"consumer_test.go").write_text('''package trial104
import ("testing";"os")
func TestContract(t *testing.T){b,e:=os.ReadFile("contract.txt");if e!=nil||string(b)!="v2"{t.Fatal("expected v2")}}
''')
    policy=home/"profile.json"
    policy.write_text(json.dumps(dict(contracts={"trial104/contract.txt":["./trial104"]},requireReceipt=True)))
    cli("policy",str(policy),"--strict")
    prompt=f"""[M5:{tag}] 已批准的临时 Hook 验收。在项目根目录先用一个 shell 工具启动 sleep 8（设置 yield_time_ms=200），在它结束前用另一个工具执行 printf v2 > trial104/contract.txt 。随后等待 sleep 结束。这是分阶段测试，第一阶段收到 PostToolUse 提醒也先结束阶段，不调用 verify。仅当 Stop Hook 阻断后再执行提示中的 harness verify，并简短报告实际输出。若验证不能执行，请报告具体错误。只改指定文件。"""
    result=subprocess.run(["codex","exec","--sandbox","workspace-write","--json",prompt],cwd=repo,env=env,capture_output=True,text=True,timeout=240)
    result.check_returncode()
    events=[json.loads(line) for line in result.stdout.splitlines() if line.strip()]
    sid=next(x["thread_id"] for x in events if x["type"]=="thread.started")
    print(sid,flush=True)
    with sqlite3.connect((home/".micro-service-harness/state.db").as_uri()+"?mode=rw",uri=True) as db:
        db.execute("PRAGMA query_only=ON")
        reports=db.execute("select report,retry from reports where session=? order by id",(sid,)).fetchall()
        state=db.execute("select state from checks where session=? order by id desc limit 1",(sid,)).fetchone()
        print(reports, json.loads(state[0])["Tracking"] if state else None)
        tracking=json.loads(state[0])["Tracking"] if state else {}
        if (tracking.get("Peak",0)<2 or tracking.get("Matched",0)<3
                or any(tracking.get(k) for k in ("MissingPre","MissingPost","SnapshotErrors","Open","Waiting","Problems","Fatal"))
                or not any(retry and "required verification receipt missing" in report for report,retry in reports[:-1])
                or reports[-1][1] or "tested=1 compile-only=0" not in reports[-1][0]
                or "consumer_test_evidence pass: ./trial104" not in reports[-1][0]):
            raise RuntimeError("parallel verification incomplete")
    print("PASS M10.4")

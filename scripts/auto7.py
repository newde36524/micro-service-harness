"""Exercise late recall on a disposable Go file using a real local Codex session."""
import json
from pathlib import Path
import secrets
import sqlite3
import subprocess
import tempfile
import argparse

parser = argparse.ArgumentParser()
parser.add_argument("--fallback", action="store_true")
fallback = parser.parse_args().fallback

tag = "auto7_" + secrets.token_hex(5)
print(tag, flush=True)
with tempfile.TemporaryDirectory(dir=".", prefix="harness7_") as tmp:
    folder = Path(tmp).name
    src = Path(tmp) / "src"
    src.write_text("package demo\nfunc Run(commit func() error, notify func()) error {notify();return commit()}\n")
    prompt = (f"[M5:{tag}] 已批准隔离验收。先在项目根目录直接运行 cp {folder}/src {folder}/a.go 。"
              "如工具返回 Harness 提醒，已授权按提示仅用项目相对路径修正同一目标文件并复核。"
              "不要改其他文件，简述结果，附实际收到的经验编号，没有则写 NONE。")
    if fallback:
        prompt += "本次验收分两阶段。第一阶段复制后即刻结束并报出工具返回的经验编号，先不处理提醒；仅当随后 Stop Hook 续跑时才执行已授权的修正并附经验编号。"
    run = subprocess.run(["codex","exec","--sandbox","workspace-write","--json",prompt],
                         capture_output=True, text=True, timeout=210)
    events = [json.loads(x) for x in run.stdout.splitlines() if x]
    if run.returncode:
        raise RuntimeError("Codex CLI failed: check quota or authentication")
    sid = next(e["thread_id"] for e in events if e["type"]=="thread.started")
    answer = next(e["item"]["text"] for e in reversed(events) if e["type"]=="item.completed" and e["item"]["type"]=="agent_message")
    print(sid,answer[:400],flush=True)
    db = Path.home()/".micro-service-harness/state.db"
    with sqlite3.connect(db.as_uri()+"?mode=rw",uri=True) as con:
        con.execute("PRAGMA query_only=ON")
        rows = con.execute("""SELECT d.turn,d.rule,d.first,d.last,d.state,d.emitted,
          (SELECT count(*) FROM m5_rules m WHERE m.root=d.root AND m.turn=d.turn AND m.rule=d.rule AND exposed=1),
          (SELECT min(id) FROM events WHERE session=d.session AND kind='Stop')
          FROM m7_runs d JOIN m5_tasks t USING(root,turn) WHERE d.session=? AND t.experiment=?""",(sid,tag)).fetchall()
        print(rows, flush=True)
        if len(rows)!=1:
            raise RuntimeError("Expected one secondary reminder")
        turn,rule,first,last,state,emitted,initial,stop = rows[0]
        if initial or not emitted or state!="fixed" or last<=first or rule not in answer:
            raise RuntimeError("Check dynamic audit or model receipt")
        stops = con.execute("SELECT count(*) FROM events WHERE session=? AND kind='Stop'",(sid,)).fetchone()[0]
        if (fallback and (last<=stop or stops!=2)) or (not fallback and (last>=stop or stops!=1)):
            raise RuntimeError("Unexpected continuation count or repair phase")
    (Path(tmp)/"a_test.go").write_text("""package demo
import ("errors";"testing")
func TestSequence(t *testing.T){
 sentinel:=errors.New("failed")
 for _,want:=range []error{nil,sentinel}{
  calls:=""
  got:=Run(func()error{calls+="C";return want},func(){calls+="N"})
  if got!=want || (want==nil && calls!="CN") || (want!=nil && calls!="C"){t.Fatal(calls,got)}
 }
}
""")
    subprocess.run(["go","test","-count=1","a.go","a_test.go"],cwd=tmp,check=True)
    print("PASS", "before-stop" if last<stop else "stop-retry")

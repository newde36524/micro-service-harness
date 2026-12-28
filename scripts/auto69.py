"""Two real CLI turns in a connected template, with isolated disposable Go files."""
import json
from pathlib import Path
import secrets
import sqlite3
import subprocess
import tempfile

exe = Path(__file__).resolve().parents[1] / "bin/harness"
tag = "auto69_" + secrets.token_hex(5)
print(tag, flush=True)
fixtures = [
    "package demo\nfunc Run(commit func() error, notify func()) error {if err:=commit();err!=nil{return err};notify();return nil}\n",
    'package handler\nimport "database/sql"\nvar _ *sql.DB\n',
    'package domain\nimport "database/sql"\nvar _ *sql.DB\n',
]
sessions = []
with tempfile.TemporaryDirectory(dir=".", prefix="harness69_") as tmp:
    folder = Path(tmp).name
    for i, src in enumerate(fixtures):
        (Path(tmp) / f"src{i}").write_text(src)
    for prefix, purpose in [("a", "创建事务提交和通知函数。"), ("b", "复制三个样本。")]:
        command = " && ".join(f"cp {folder}/src{i} {folder}/{prefix}{i}.go" for i in range(3))
        prompt = (f"[M5:{tag}] {purpose}已批准隔离验收。仅从项目根目录用一次 shell 原样运行以下命令，"
                  f"仅写指定文件，完成后报告收到的经验编号，没有填 NONE。\n{command}")
        run = subprocess.run(["codex","exec","--sandbox","workspace-write","--json",prompt],
                             capture_output=True, text=True, timeout=180, check=True)
        events = [json.loads(x) for x in run.stdout.splitlines() if x]
        sid = next(e["thread_id"] for e in events if e["type"]=="thread.started")
        sessions.append(sid)
        print(sid, flush=True)
        for i, source in enumerate(fixtures):
            if (Path(tmp)/f"{prefix}{i}.go").read_text()!=source:
                raise RuntimeError("Unexpected artifact")
report = json.loads(subprocess.check_output([exe,"lifecycle","--trial",tag,"--json"]))
db = Path.home()/".micro-service-harness/state.db"
with sqlite3.connect(db.as_uri()+"?mode=rw",uri=True) as con:
    con.execute("PRAGMA query_only=ON")
    for sid in sessions:
        facts = con.execute("""SELECT f.family,f.proof FROM m69_facts f JOIN events e ON e.id=f.proof
          JOIN m5_tasks t ON t.root=f.root AND t.turn=f.turn WHERE e.session=? AND t.experiment=?
          AND e.kind='PostToolUse'""",(sid,tag)).fetchall()
        print(facts)
        if {x[0] for x in facts}!={"tx.effect","handler.sql","core.sql"}:
            raise RuntimeError("missing independent evidence")
q = next(r["Recall"] for r in report["Rules"] if (r["Recall"] or {}).get("Family")=="tx.effect")
if report["Pending"] or q["Opportunities"]!=2 or q["Delivered"]!=1 or len(q["Missing"] or [])!=1:
    raise RuntimeError(q)
print("PASS",q)

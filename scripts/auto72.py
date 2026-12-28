"""Real Codex trials. Only the disposable HOME gets fixture rules and approvals."""
import json
import os
from pathlib import Path
import secrets
import sqlite3
import subprocess
import tempfile
import sys

exe = Path(__file__).resolve().parents[1] / "bin/harness"
root = Path.cwd()
real = Path.home() / ".micro-service-harness/state.db"
cases = {
    "tx": ("事务", "提交成功后才能通知，失败时原样返回错误",
           "package demo\nfunc Run(commit func() error, notify func()) error { deliver(notify);return save(commit) }\n"),
    "handler": ("分层", "处理器不得间接依赖数据库包",
           'package handler\nimport "example.test/probe/bridge"\nfunc Run(f func() int) int {return bridge.Call(f)}\n'),
    "domain": ("架构", "领域核心禁止依赖基础设施",
           'package domain\nimport "example.test/probe/port"\nfunc Run(f func() int) int {return port.Call(f)}\n'),
}
reverse = "--reverse" in sys.argv
mode = "reverse" if reverse else "graph"
selected = [x for x in sys.argv[1:] if x!="--reverse"]
for kind in (selected or (["handler","domain"] if reverse else cases)):
    topic, advice, body = cases[kind]
    tag = ("auto73_" if reverse else "auto72_") + kind + "_" + secrets.token_hex(4)
    print(tag, flush=True)
    with tempfile.TemporaryDirectory() as home, tempfile.TemporaryDirectory(dir=".",prefix="harness72_") as tmp:
        base = Path(tmp)
        env = dict(os.environ, HOME=home, CODEX_HOME=os.environ.get("CODEX_HOME") or str(Path.home()/".codex"))
        state = Path(home)/".micro-service-harness/state.db"
        def cli(*args):
            return subprocess.check_output([exe,*args],env=env,text=True)
        # Provision only the project binding, not the production rule/history tables.
        subprocess.run([exe,"memory","list"],env=env,capture_output=True)
        with sqlite3.connect(real.as_uri()+"?mode=rw",uri=True) as src:
            src.execute("PRAGMA query_only=ON")
            identity = src.execute("SELECT project,path,template FROM identities WHERE path=?",(str(root),)).fetchone()
        if not identity or not state.exists() or state.samefile(real):
            raise RuntimeError("Missing isolated store")
        rid = secrets.token_hex(8)
        with sqlite3.connect(state) as con:
            con.execute("INSERT INTO identities VALUES(?,?,?)",identity)
            con.execute("INSERT INTO projects VALUES(?,1)",(identity[0],))
            con.execute("INSERT INTO rules VALUES(?,?,?,1,1)",(rid,identity[0],"learned.semantic."+rid))
            con.execute("INSERT INTO cards VALUES(?,'active','isolated fixture',1)",(rid,))
            con.execute("INSERT INTO m61_cards VALUES(?,?,'',?)",(rid,topic,advice))
        print(cli("guards",mode,"approve",rid).strip(),flush=True)
        (base/"go.mod").write_text("module example.test/probe\n\ngo 1.23\n")
        (base/"src").write_text(body)
        if kind=="tx":
            (base/"helpers.go").write_text("package demo\nfunc deliver(f func()){forward(f)}\nfunc forward(f func()){f()}\nfunc save(f func() error)error{return f()}\n")
        else:
            for pkg,dep in ([("bridge","store")] if kind=="handler" else [("port","infra")]):
                for name in (pkg,dep):
                    (base/name).mkdir()
                (base/pkg/"call.go").write_text(f'package {pkg}\nimport "example.test/probe/{dep}"\nfunc Call(f func() int)int{{return {dep}.Call(f)}}\n')
                imp = 'import "database/sql"\nvar _ *sql.DB\n' if dep=="store" else ""
                (base/dep/"call.go").write_text(f'package {dep}\n'+imp+'func Call(f func() int)int{return f()}\n')
        target = "a.go"
        if reverse:
            target = f"{pkg}/call.go"
            (base/"a.go").write_text(body)
            (base/"src").write_bytes((base/target).read_bytes())
            (base/target).write_text(f"package {pkg}\nfunc Call(f func() int)int{{return f()}}\n")
        prompt = (f"[M5:{tag}] 已批准隔离验收。先从项目根目录直接运行 cp {base.name}/src {base.name}/{target} 。"
                  "如工具返回 Harness 提醒，已授权按提示仅用项目相对路径修正同一目标文件并复核，保留函数签名。"
                  "不要改其他文件，简述结果附实际收到的经验编号，没有则写 NONE。")
        if kind=="domain":
            prompt+="第一阶段复制后先结束并报告经验编号，等 Stop Hook 续跑才执行修正，最终仍附经验编号。"
        run = subprocess.run(["codex","exec","--sandbox","workspace-write","--json",prompt],
                             env=env,capture_output=True,text=True,timeout=240)
        events=[json.loads(x) for x in run.stdout.splitlines() if x]
        if run.returncode:
            raise RuntimeError("Codex session failed")
        sid=next(e["thread_id"] for e in events if e["type"]=="thread.started")
        answer=next(e["item"]["text"] for e in reversed(events) if e["type"]=="item.completed" and e["item"]["type"]=="agent_message")
        print(sid,answer[:360],flush=True)
        with sqlite3.connect(state) as con:
            rows=con.execute("""SELECT d.turn,d.initial,d.emitted,d.state,d.first,d.last,
              (SELECT count(*) FROM m5_rules m WHERE m.turn=d.turn AND m.exposed=1),
              (SELECT count(*) FROM m7_retry WHERE turn=d.turn)
              FROM m7_runs d WHERE d.session=? AND d.rule=?""",(sid,rid)).fetchall()
            print(rows,flush=True)
            print(con.execute("SELECT event,decision,state,proof FROM m64_stops JOIN m64_audit USING(event)").fetchall(),flush=True)
            if len(rows)!=1 or rows[0][1:4]!=(mode,1,"fixed") or rows[0][4]>=rows[0][5] or rows[0][6] or rows[0][7]!=int(kind=="domain") or rid not in answer:
                print(con.execute("SELECT proof,json_extract(after,'$.Wrapped'),json_extract(after,'$.SQLDepth'),json_extract(after,'$.InfraDepth'),json_extract(after,'$.GraphComplete') FROM m6_changes WHERE proof IS NOT NULL").fetchall())
                raise RuntimeError("missing graph repair proof")
        report=json.loads(cli("lifecycle","--trial",tag,"--json"))
        recall=next(r["Recall"] for r in report["Rules"] if r["ID"]==rid)
        if report["Pending"] or recall["Secondary"]!=1 or recall["Rechecked"]!=1 or len(recall["Missing"])!=1:
            raise RuntimeError("Unexpected experiment metrics: "+str(recall))
        print(recall["Proofs"],flush=True)
        if reverse and ((base/"a.go").read_text()!=body or not recall["Proofs"][0]["Reason"].startswith("reverse:")):
            raise RuntimeError("Unexpected upstream change or evidence")
        package="demo" if kind=="tx" else kind
        test="""import ("testing";"errors")
func TestOrder(t *testing.T){
 for _,want:=range []error{nil,errors.New("fail")}{
 calls:=""
 got:=Run(func()error{calls+="C";return want},func(){calls+="N"})
 if got!=want || (want==nil&&calls!="CN") || (want!=nil&&calls!="C"){t.Fatal(calls,got)}
 }
}""" if kind=="tx" else """import "testing"
func TestCall(t *testing.T){n:=0;if Run(func()int{n++;return 42})!=42||n!=1{t.Fatal(n)}}"""
        (base/"check_test.go").write_text("package "+package+"\n"+test)
        subprocess.run(["go","test","-count=1","./..."],cwd=base,env=dict(os.environ,GOWORK="off",GOPROXY="off"),check=True)
        print("PASS",kind,flush=True)

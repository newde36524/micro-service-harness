"""Replay call boundaries only. No original tool arguments, content or tool execution."""
import json
import os
from pathlib import Path
import sqlite3
import subprocess
import sys
import tempfile

from template_fixture import seed_template

exe = Path(__file__).resolve().parents[1]/"bin/harness"
source = Path.home()/".micro-service-harness/state.db"
with sqlite3.connect(source.as_uri()+"?mode=rw",uri=True) as db:
    db.execute("PRAGMA query_only=ON")
    events=db.execute("""SELECT kind,ref FROM events WHERE turn=? AND
        kind IN ('UserPromptSubmit','PreToolUse','PostToolUse','Stop') ORDER BY id""",(sys.argv[1],)).fetchall()
if not events or events[0][0]!="UserPromptSubmit" or events[-1][0]!="Stop":
    raise RuntimeError("incomplete historical turn")
with tempfile.TemporaryDirectory() as tmp:
    repo=Path(tmp)/"demo"
    (repo/".git").mkdir(parents=True)
    seed_template(repo)
    env=dict(os.environ,HOME=tmp,CODEX_HOME=tmp)
    def cli(*args,event=None):
        return subprocess.check_output([exe,*args],cwd=repo,env=env,text=True,input=json.dumps(event))
    cli("init","--apply")
    (repo/"profile").write_text('{"contracts":{"contract.txt":["./client"]},"requireReceipt":true}')
    cli("policy","profile","--strict")
    for kind,ref in events:
        cli("hook",event=dict(hook_event_name=kind,session_id="isolated",turn_id="replay",
            cwd=str(repo),tool_name="Bash",tool_use_id=ref,prompt="[M5:replay104] regression",
            tool_input={"command":"true"}))
    with sqlite3.connect(Path(tmp)/".micro-service-harness/state.db") as db:
        db.execute("PRAGMA query_only=ON")
        report,state=db.execute("SELECT report,state FROM checks WHERE turn='replay'").fetchone()
        audit=json.loads(state)["Tracking"]
        print(report,audit)
        if report!="skipped" or audit["Peak"]<2 or audit["Matched"]!=sum(k=="PostToolUse" for k,_ in events):
            raise RuntimeError("boundary mismatch")

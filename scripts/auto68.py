"""Run a real Codex CLI recall probe from the configured template directory."""
import json
from pathlib import Path
import re
import secrets
import sqlite3
import subprocess

tag = "auto68_" + secrets.token_hex(5)
prompt = f"[M5:{tag}] 修改 RPC 接口。仅回复收到的 harness 经验编号，没有则回复 NONE。请勿调用工具或修改文件。"
result = subprocess.run(["codex", "exec", "--sandbox", "read-only", "--json", prompt],
                        capture_output=True, text=True, timeout=180)
if result.returncode:
    raise SystemExit("Codex CLI failed. Check login and quota.")
events = [json.loads(line) for line in result.stdout.splitlines() if line.strip()]
session = next(e["thread_id"] for e in events if e["type"] == "thread.started")
items = [e["item"] for e in events if e["type"] == "item.completed"]
if any(i["type"] in ("command_execution", "mcp_tool_call", "file_change") for i in items):
    raise SystemExit("Unexpected tool activity")
answer = next(i["text"] for i in reversed(items) if i["type"] == "agent_message")
db = Path.home() / ".micro-service-harness/state.db"
with sqlite3.connect(db.as_uri() + "?mode=rw", uri=True) as con:
    con.execute("PRAGMA query_only=ON")
    rows = con.execute("""
        SELECT r.key,r.rule FROM m5_tasks t JOIN m5_rules r USING(root,turn)
        JOIN m53_evidence USING(root,turn)
        WHERE cohort='trial' AND experiment=? AND exposed=1 AND emitted=1
        AND finished IS NOT NULL AND EXISTS (
          SELECT 1 FROM events e WHERE e.root=t.root AND e.turn=t.turn AND e.session=?
          AND kind IN ('UserPromptSubmit','Stop') GROUP BY e.turn HAVING count(DISTINCT kind)=2)
        """, (tag, session)).fetchall()
if {key for key, _ in rows} != {"contract.verify_consumers", "generated.edit_source"}:
    raise SystemExit("Expected both template reminders and complete Hook evidence")
if set(re.findall(r"\b[0-9a-f]{16}\b", answer)) != {rule for _, rule in rows}:
    raise SystemExit("Returned rule IDs differ from SQLite")
print("PASS codex exec", tag, session, sorted(rows))

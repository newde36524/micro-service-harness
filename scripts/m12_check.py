"""Run Skill and Hooks on copied sources in a disposable home. No model calls."""
import hashlib
import json
import os
from pathlib import Path
import shutil
import sqlite3
import subprocess
import sys
import tempfile
import zipfile

src = Path(__file__).resolve().parents[1]
template = Path(os.getenv("HARNESS_TEST_TEMPLATE", src.parent / "micro-service-template"))
skill = src / "skills/install-micro-service-harness/scripts/install.py"
go = json.loads(subprocess.check_output(["go", "env", "-json", "GOPATH", "GOCACHE", "GOMODCACHE"]))


def tree(path):
    return {str(p.relative_to(path)): hashlib.sha256(p.read_bytes()).hexdigest()
            if p.is_file() else None for p in path.rglob("*")}


with tempfile.TemporaryDirectory() as t:
    home = Path(t).resolve()
    repo = home / "no git"
    child = repo / "apps/client/internal"
    env = dict(os.environ, **go)
    env.update(HOME=str(home), CODEX_HOME=str(home/"codex"), GOBIN=str(home/"bin"),
               GOWORK="off", GOPROXY="off", GOTOOLCHAIN="local")
    # Exercise the real Skill install path before the public M12 release.
    module="github.com/newde36524/micro-service-harness"
    version="v0.0.0-m12"
    proxy=home/"proxy"
    folder=proxy/module/"@v"
    folder.mkdir(parents=True)
    (folder/"list").write_text(version+"\n")
    (folder/(version+".mod")).write_bytes((src/"go.mod").read_bytes())
    (folder/(version+".info")).write_text(json.dumps({"Version":version,"Time":"2026-01-01T00:00:00Z"}))
    with zipfile.ZipFile(folder/(version+".zip"),"w") as archive:
        for base in ("cmd","internal","go.mod","go.sum","LICENSE"):
            path=src/base
            for f in path.rglob("*") if path.is_dir() else [path]:
                if f.is_file():
                    archive.write(f,module+"@"+version+"/"+f.relative_to(src).as_posix())
    env.update(GOMODCACHE=str(home/"modules"),GONOPROXY="none",GOSUMDB="off",
               GOPROXY=proxy.as_uri()+","+(Path(go["GOMODCACHE"])/"cache/download").as_uri())
    exe = home / "bin/harness"
    state = home / ".micro-service-harness/state.db"
    for f in template.rglob("*"):
        if f.is_symlink() or any(part.startswith(".") or part in ("vendor","logs")
                               for part in f.relative_to(template).parts):
            continue
        if f.suffix in (".go", ".api", ".proto") or f.name in ("go.mod","go.sum"):
            target = repo/f.relative_to(template)
            target.parent.mkdir(parents=True, exist_ok=True)
            shutil.copyfile(f,target)
    assert not (repo/".git").exists()
    baseline = tree(repo)

    def call(*args, cwd=child, data=None):
        return subprocess.check_output(args, cwd=cwd, env=env, text=True,
                                       input=json.dumps(data), timeout=165).strip()

    def hook(kind, turn, cwd=child, **kw):
        return call(exe, "hook", "--family", cwd=cwd, data=dict(
            hook_event_name=kind, session_id="session-"+turn, turn_id=turn, cwd=str(cwd), **kw))

    def ask(turn, cwd=child):
        return hook("UserPromptSubmit", turn, cwd, prompt="修改 RPC 接口字段")

    assert not state.exists() and not exe.exists()
    receipt = call(sys.executable,skill)
    env.update(GOMODCACHE=go["GOMODCACHE"], GOPROXY="off", GOSUMDB="sum.golang.org")
    print(receipt,flush=True)
    assert "user_hooks=6/6" in receipt and version in receipt
    assert str(repo) in receipt and "registered=project:" in receipt
    identity = call(exe,"extension","detect")
    assert identity in call(sys.executable,skill)
    assert len(call(exe,"projects").splitlines())==1
    p=json.loads(call(exe,"policy","status").split(" ",1)[1])
    assert p["auto"] and "./apps/iot" in p["contracts"]["apps/sys/proto/sys.proto"]
    print("contracts",len(p["contracts"]),"generated",len(p["generated"]),flush=True)
    hook("UserPromptSubmit","teach",prompt="以后本项目修改 RPC 接口必须验证所有调用方。")
    hook("Stop","teach")
    with sqlite3.connect(state) as db:
        rid=db.execute("SELECT id FROM rules WHERE active=1 AND key='contract.verify_consumers'").fetchone()[0]
    assert rid in ask("recall")
    hook("Stop","recall")
    assert tree(repo)==baseline
    alias=home/"alias"
    alias.symlink_to(child)
    assert call(exe,"extension","detect",cwd=alias)==identity
    other=home/"no git extra"
    other.mkdir()
    assert not ask("other",other)
    call(exe,"projects","disable",repo)
    assert not ask("disabled")
    call(exe,"projects","enable",repo)
    assert rid in ask("again")
    call(exe,"unregister")
    assert not ask("removed")
    assert identity in call(sys.executable,skill)
    assert rid in ask("restored")
    assert tree(repo)==baseline
    with sqlite3.connect(state) as db:
        assert not db.execute("SELECT 1 FROM events WHERE turn IN ('disabled','other','removed')").fetchone()
    contract="apps/client/api/device.api"
    tool=dict(tool_name="Bash",tool_use_id="edit",tool_input={"command":"echo //trial >> "+contract})
    hook("UserPromptSubmit","verify12",repo,prompt="修改 API 并验证")
    hook("PreToolUse","verify12",repo,**tool)
    with (repo/contract).open("a") as f:
        f.write("\n//trial\n")
    assert "verify" in hook("PostToolUse","verify12",repo,**tool)
    print(call(exe,"verify","verify12").splitlines()[-1])
    assert "consumer_test_evidence pass" in hook("Stop","verify12",repo)
    print("PASS no Git, Skill, registration, isolation, recall, pause, unregister, restore, verify")

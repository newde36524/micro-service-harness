"""Offline @latest packaging and Hook acceptance against a disposable template clone."""
import json
import os
from pathlib import Path
import sqlite3
import subprocess
import tempfile
import sys
import zipfile

src = Path(__file__).resolve().parents[1]
template = Path(os.environ.get("HARNESS_TEST_TEMPLATE", src.parent/"micro-service-template")).resolve()
module = "github.com/newde36524/micro-service-harness"
version = "v0.0.0-m11"
go = json.loads(subprocess.check_output(["go","env","-json","GOCACHE","GOMODCACHE","GOPATH"]))
with tempfile.TemporaryDirectory() as temp:
    home = Path(temp).resolve()
    repo = home/"derived"
    proxy = home/"proxy"
    folder = proxy/module/"@v"
    folder.mkdir(parents=True)
    (folder/"list").write_text(version+"\n")
    (folder/(version+".mod")).write_bytes((src/"go.mod").read_bytes())
    (folder/(version+".info")).write_text(json.dumps({"Version":version,"Time":"2026-01-01T00:00:00Z"}))
    with zipfile.ZipFile(folder/(version+".zip"),"w") as archive:
        for base in ("cmd","internal","go.mod","go.sum","LICENSE"):
            path = src/base
            for f in path.rglob("*") if path.is_dir() else [path]:
                if f.is_file():
                    archive.write(f,module+"@"+version+"/"+f.relative_to(src).as_posix())
    env = dict(os.environ,**go)
    env.update(HOME=str(home),CODEX_HOME=str(home/".codex"),GOBIN=str(home/"bin"),
               GOWORK="off",GOTOOLCHAIN="local",GOMODCACHE=str(home/"modules"),
               GOPROXY=proxy.as_uri()+","+ (Path(go["GOMODCACHE"])/"cache/download").as_uri(),
               GONOPROXY="none",GOSUMDB="off")
    subprocess.run(["go","install",module+"/cmd/harness@latest"],cwd=home,env=env,check=True)
    env.update(GOMODCACHE=go["GOMODCACHE"],GOPROXY="off")
    exe = home/"bin/harness"
    def cli(*args,data=None):
        return subprocess.check_output([exe,*args],cwd=repo if repo.exists() else home,
            env=env,input=json.dumps(data),text=True,timeout=160)
    print(cli("extension","install"),flush=True)
    subprocess.run(["git","clone","--no-hardlinks","-q",template,repo],check=True)
    cli("register",str(repo))
    contract="apps/sys/proto/sys.proto"
    def event(kind,**kw):
        return cli("hook","--family",data=dict(cwd=str(repo),hook_event_name=kind,
            session_id="desk11",turn_id=turn,**kw))
    turn="trial11"
    event("SessionStart")
    event("UserPromptSubmit",prompt="[M5:trial11] 更新接口契约并验证所有调用方")
    p=json.loads(cli("policy","discover"))
    assert "strict=false " + json.dumps(p,separators=(",",":")) == cli("policy","status").strip()
    pkgs=p["contracts"][contract]
    assert all("./apps/"+app in pkgs for app in ["admin","client","sys","job","iot"])
    assert "apps/client/api/device.api" in p["sources"]["apps/client/internal/types/types.go"]
    print("contracts",len(p["contracts"]),"outputs",len(p["generated"]),"packages",len(pkgs),flush=True)
    failures=[]
    for i,contract in enumerate(["apps/client/api/device.api","apps/sys/proto/demo.proto","apps/sys/proto/sys.proto"]):
        turn="trial11"+str(i) if i else "trial11"
        if i:
            event("UserPromptSubmit",prompt="[M5:trial11] 更新契约并验证所有调用方")
        pkgs=p["contracts"][contract]
        tool=dict(tool_name="Bash",tool_use_id="edit"+str(i),tool_input={"command":"echo //trial >> "+contract})
        event("PreToolUse",**tool)
        with (repo/contract).open("a") as f:
            f.write("\n//trial\n")
        assert "verify" in event("PostToolUse",**tool)
        try:
            cli("verify",turn)
            expected="pass"
        except subprocess.CalledProcessError as exc:
            print(exc.output)
            failures.append(contract)
            expected="fail"
        report=event("Stop")
        assert "consumer_test_evidence "+expected in report,report
        with sqlite3.connect(home/".micro-service-harness/state.db") as db:
            result,packages=db.execute("SELECT result,packages FROM checks WHERE turn=?",(turn,)).fetchone()
            assert result.startswith(expected+"|") and json.loads(packages)==pkgs
        print(contract,len(pkgs),result,flush=True)
    if failures:
        sys.exit("Business tests failed: "+", ".join(failures))
    print("PASS M11")

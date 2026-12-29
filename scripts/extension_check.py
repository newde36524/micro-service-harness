"""Run from a real template checkout. Never install hooks in the calling user's home."""
from pathlib import Path
import tempfile,os,sqlite3,subprocess,sys,json,shutil,hashlib
exe=Path(sys.argv[1]).resolve()
src=Path.cwd()
with tempfile.TemporaryDirectory() as tmp:
    home=Path(tmp)
    env=dict(os.environ,HOME=str(home),CODEX_HOME=str(home/'.codex'))
    def run(repo,*args,data=None):
        return subprocess.check_output([exe,*args],cwd=repo,env=env,text=True,input=json.dumps(data))
    def hook(repo,turn,prompt="增加 RPC 接口字段"):
        return run(repo,"hook","--family",data=dict(hook_event_name="UserPromptSubmit",cwd=str(repo),session_id=turn,turn_id=turn,prompt=prompt))
    def digest(repo):
        return {str(x.relative_to(repo)):hashlib.sha256(x.read_bytes()).hexdigest() for x in repo.rglob('*') if x.is_file()}
    repo=home/"renamed"
    subprocess.check_call(["git","clone","-q","--no-hardlinks",str(src),str(repo)])
    for f in [repo/"go.mod",*(repo/"apps").glob("*/*.go")]:
        f.write_bytes(f.read_bytes().replace(b"micro-service-template",b"example.org/custom"))
    other=home/"micro-service-template"
    (other/".git").mkdir(parents=True)
    (other/"go.mod").write_text("module micro-service-template\n")
    (other/".harness.yaml").write_text("template: {id: go-zero-microservice, version: 1}")
    (other/"AGENTS.md").write_text("修改 RPC 接口必须验证所有调用方")
    assert "user_hooks=6/6" in run(repo,"extension","install")
    state=home/".micro-service-harness/state.db"
    assert not hook(other,"ignored") and not state.exists()
    (repo/"apps").rename(repo/"hidden-apps")
    assert "unregistered" in run(repo,"extension","detect")
    (repo/"hidden-apps").rename(repo/"apps")
    with (repo/"AGENTS.md").open("a") as f: f.write("\n- 修改 RPC 接口时，必须验证所有调用方。\n")
    before=digest(repo)
    run(repo,"register")
    hook(repo,"one")
    with sqlite3.connect(state) as db:
        original=db.execute("select root from projects").fetchone()[0]
        rule=db.execute("select id from rules where key='contract.verify_consumers' and active=0").fetchone()[0]
        assert not db.execute("select count(*) from rules where active=1").fetchone()[0]
        print(run(repo,"guidance"))
        run(repo,"memory","approve",rule)
        run(repo,"memory","scope","template",rule)
        assert rule in hook(repo,"two")
        assert before==digest(repo)
        moved=home/"moved"
        repo.rename(moved)
        assert not hook(moved,"before_move")
        run(moved,"projects","move",str(repo),str(moved))
        assert rule in hook(moved,"three")
        assert db.execute("select root from events where turn='three'").fetchone()[0]==original
        child=home/"reinitialized"
        shutil.copytree(moved,child,ignore=shutil.ignore_patterns(".git"))
        assert not hook(child,"unregistered_copy")
        assert "unregistered" in run(child,"extension","detect")
        run(child,"register")
        assert "registered=" in run(child,"extension","detect")
        baseline=digest(child)
        assert rule in hook(child,"four")
        assert db.execute("select root from events where turn='four'").fetchone()[0]!=original
        run(child,"extension","off")
        assert not hook(child,"paused")
        assert db.execute("select count(*) from events where turn='paused'").fetchone()[0]==0
        run(child,"extension","on")
        assert rule in hook(child,"five")
        assert digest(child)==baseline
        run(child,"extension","uninstall")
        assert not (home/".codex/hooks.json").exists()
        assert not hook(child,"stale")
        assert not db.execute("select 1 from events where turn='stale'").fetchone()
        print("PASS unrelated, rename, move, no Git, review, inheritance, pause, zero checkout writes")

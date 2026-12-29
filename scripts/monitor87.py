"""macOS acceptance. Queue a Desktop project in an isolated HOME without opening it."""
import os, plistlib, secrets, shutil, sqlite3, subprocess, tempfile, time
from pathlib import Path

with tempfile.TemporaryDirectory() as temp:
    home=Path(temp).resolve()
    exe=home/"harness"
    shutil.copy2(Path(__file__).resolve().parents[1]/"bin/harness",exe)
    key="project:"+secrets.token_hex(16)
    name="local.micro-service-harness.test."+secrets.token_hex(5)
    domain="gui/"+str(os.getuid())
    plist=home/"monitor.plist"
    project=str(Path.cwd())
    assert "/Desktop/" in project
    cmd=[str(exe),"monitor-due",key]
    init=subprocess.run(cmd,env=dict(os.environ,HOME=str(home)),capture_output=True)
    assert b"no rows" in init.stderr,init.stderr
    with sqlite3.connect(home/".micro-service-harness/state.db") as db:
        db.execute("insert into projects values(?,1)",(key,))
        db.execute("insert into identities values(?,?,'demo')",(key,project))
        db.execute("insert into m12_paths(path,project) values(?,?)",(project,key))
        db.execute("insert into m86_auto values(?,?)",(key,project))
        db.execute("insert into m81_sources(root,file,line,digest,rule) values(?,'AGENTS.md',1,'test','demo')",(key,))
        db.execute("insert into cards(rule,status) values('demo','candidate')")
        db.commit()
        plist.write_bytes(plistlib.dumps(dict(Label=name,ProgramArguments=cmd,EnvironmentVariables=dict(HOME=str(home)),RunAtLoad=True)))
        subprocess.run(["launchctl","bootstrap",domain,str(plist)],check=True)
        try:
            for _ in range(60):
                info=subprocess.check_output(["launchctl","print",domain+"/"+name],text=True)
                if "last exit code = 0" in info:break
                time.sleep(.2)
            else:raise AssertionError("monitor did not exit successfully")
            assert db.execute("select state from m87_queue").fetchall()==[("queued",)]
            assert not db.execute("select * from m86_runs").fetchall()
            print("PASS launchd pending Desktop project queued, zero test executions")
        finally:
            subprocess.run(["launchctl","bootout",domain+"/"+name],check=True)

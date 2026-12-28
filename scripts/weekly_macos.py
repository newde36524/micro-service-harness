"""Install or remove a weekly report or hourly collection check for an enabled Harness project."""
import os
from pathlib import Path
import plistlib
import re
import subprocess
import sys
import shutil

if len(sys.argv) != 3 or sys.argv[1] not in ('install', 'remove', 'monitor-install','monitor-remove'):
    raise SystemExit('weekly_macos.py install|remove|monitor-install|monitor-remove project:UUID')
action, project = sys.argv[1:]
if not re.fullmatch(r'project:[0-9a-f-]{36}', project):
    raise SystemExit('invalid project identity')
source = Path(__file__).resolve().parents[1]/'bin/harness'
monitor = action.startswith('monitor-')
label = 'local.micro-service-harness.' + ('monitor.' if monitor else 'weekly.') + project.split(':')[1]
exe = Path.home()/'Library/Application Support/micro-service-harness'/label/'harness'
domain = 'gui/' + str(os.getuid())
path = Path.home()/'Library/LaunchAgents'/(label + '.plist')
job = dict(Label=label, ProgramArguments=[str(exe),'weekly-due',project],
           StartCalendarInterval=dict(Weekday=1,Hour=9,Minute=0))
if monitor:
    job = dict(Label=label, ProgramArguments=[str(exe),'monitor-due',project], StartInterval=3600)
    job['EnvironmentVariables']={'PATH':'/usr/bin:/bin:/usr/sbin:/sbin:/opt/homebrew/bin:/usr/local/bin:/usr/local/go/bin'}
if action in ('install','monitor-install'):
    if not os.access(source, os.X_OK):
        raise SystemExit('build bin/harness first')
    path.parent.mkdir(exist_ok=True)
    if path.exists():
        raise SystemExit('job already exists')
    exe.parent.mkdir(parents=True, exist_ok=True)
    with source.open('rb') as src, exe.open('xb') as dst:
        shutil.copyfileobj(src,dst)
    exe.chmod(0o700)
    with path.open('xb') as f:
        plistlib.dump(job, f)
    try:
        subprocess.run(['launchctl','bootstrap',domain,str(path)],check=True)
    except Exception:
        path.unlink()
        exe.unlink()
        raise
else:
    if plistlib.loads(path.read_bytes()) != job:
        raise SystemExit('job differs; inspect first')
    subprocess.run(['launchctl','bootout',domain+'/'+label],check=True)
    path.unlink()
    exe.unlink()
print(label)

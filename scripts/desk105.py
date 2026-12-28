"""Run init then A and B concurrently in the same private temporary directory."""
import json, os, sqlite3, subprocess, sys, time
from pathlib import Path
from template_fixture import seed_template

home=Path(sys.argv[1]).resolve()
role=sys.argv[2]
if role not in ('init','A','B','crash','resume','recheck') or home.stat().st_uid!=os.getuid() or home.stat().st_mode&0o077:
    raise ValueError("expected private temporary directory and valid role")
repo=home/'repo'
exe=Path(__file__).resolve().parents[1]/'bin/harness'
env=dict(os.environ,HOME=str(home),CODEX_HOME=str(home),GOCACHE=str(home/'cache'))
def cli(*args,data=None):
    return subprocess.check_output([exe,*args],cwd=repo,input=json.dumps(data),env=env,text=True)
if role=='init':
    repo.mkdir()
    (repo/'.git').mkdir()
    (repo/'go.mod').write_text('module sample\ngo 1.24\n')
    seed_template(repo)
    (repo/'client').mkdir()
    (repo/'client/contract_test.go').write_text('''package client
import("testing";"os")
func TestRecovered(t *testing.T){b,e:=os.ReadFile("../contract.txt"); if e!=nil||string(b)!="v2"{t.Fatal("wrong version")}}
''')
    (repo/'policy.json').write_text(json.dumps(dict(contracts={'contract.txt':['./client']},requireReceipt=True)))
    cli('init','--apply')
    cli('policy','policy.json','--strict')
    sys.exit()
other='B' if role=='A' else 'A'
def barrier(label):
    (home/(role+label)).touch(exist_ok=False)
    for _ in range(900):
        if (home/(other+label)).exists():return
        time.sleep(.1)
    raise TimeoutError(label)
def send(kind,active=False):
    data=dict(stop_hook_active=active,session_id='desk105'+role,turn_id=turn,hook_event_name=kind,cwd=str(repo))
    if kind=='UserPromptSubmit':data.update(prompt='更新契约')
    if 'ToolUse' in kind:data.update(tool_name='Bash',tool_use_id='same',tool_input={'command':'printf v2 > contract.txt'})
    return cli('hook',data=data)
file=repo/'contract.txt'
if role in ('crash','resume','recheck'):
    stage=role
    role='C'
    turn='crashed' if stage=='crash' else 'resume105'
    if stage=='crash':
        send('UserPromptSubmit')
        send('PreToolUse')
        file.write_text('interrupted')
        os._exit(73)
    if stage=='resume':
        child=subprocess.run([sys.executable,'-B',__file__,str(home),'crash'])
        if child.returncode!=73:raise RuntimeError(child.returncode)
        send('UserPromptSubmit')
        send('PreToolUse')
        file.write_text('v2')
        send('PostToolUse')
        out=send('Stop')
        assert json.loads(out)['decision']=='block',out
        print('child exit 73',out)
    else:
        out=send('Stop',True)
        assert 'consumer_test_evidence pass' in out,out
        print(out)
    sys.exit()
turn='race'+role
send('UserPromptSubmit')
send('PreToolUse')
barrier('ready')
file.write_text(role)
barrier('written')
if role=='A':send('PostToolUse')
out=send('Stop')
assert 'overlapping writers' in out and '"block"' not in out,out
if role=='B':
    send('PostToolUse')
    assert 'overlapping writers' in send('Stop')
barrier('done')
print(role,'PASS collision')
if role=='B':sys.exit()
turn='lost'
send('UserPromptSubmit')
send('PreToolUse')
file.write_text('orphan')
# An interrupted tool sent neither Post nor Stop.
turn='fresh'
send('UserPromptSubmit')
file.write_text('v2')
send('PostToolUse') # dropped Pre
out=send('Stop')
assert json.loads(out)['decision']=='block',out
print(cli('verify',turn))
out=send('Stop',True)
assert 'consumer_test_evidence pass' in out,out
with sqlite3.connect(home/'.micro-service-harness/state.db') as db:
    assert db.execute('select count(*) from m104_writers').fetchone()==(0,)
    for key in ('lost','fresh'):
        raw,report=db.execute('select state,report from checks where turn=?',(key,)).fetchone()
        t=json.loads(raw)['Tracking']
        print(key,report,t['MissingPre'],t['MissingPost'])
        if key=='lost':assert t['MissingPost']==1 and 'interrupted' in report
        else:assert t['MissingPre']==1
print('PASS M10.5')

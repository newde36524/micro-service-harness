import os,sys,subprocess,json,tempfile,pathlib
cache=subprocess.check_output(["go","env","GOCACHE"],text=True).strip()
exe=pathlib.Path(sys.argv[1]).resolve()
with tempfile.TemporaryDirectory() as d:
 p=pathlib.Path(d)/'repo'; p.mkdir()
 (p/'.git').mkdir()
 (p/'client').mkdir()
 (p/'go.mod').write_text('module sample\ngo 1.24\n')
 (p/'client/consumer_test.go').write_text('''package client
import("testing";"os")
func TestVersion(t *testing.T){b,err:=os.ReadFile("../contract.txt"); if err!=nil||string(b)!="v2"{t.Fatal("wrong version")}}
''')
 (p/'m.json').write_text(json.dumps(dict(contracts={'contract.txt':['./client']},requireReceipt=True)))
 def cli(*args,data=None,code=0):
  r=subprocess.run([exe,*args],cwd=p,capture_output=True,input=json.dumps(data),text=True,env={**os.environ,'HOME':d,'GOCACHE':cache})
  if (r.returncode==0)!=(code==0):raise RuntimeError((args,r.stdout,r.stderr))
  return r.stdout
 from template_fixture import seed_template
 seed_template(p)
 cli('init','--apply');cli('policy','m.json','--strict')
 def event(kind,**kw):return cli('hook',data=dict(session_id=turn,turn_id=turn,hook_event_name=kind,cwd=str(p),**kw))
 def edit(ref,value):
  args=dict(tool_name='Bash',tool_use_id=ref,tool_input={'command':'write contract.txt'})
  event('PreToolUse',**args);f.write_text(value);event('PostToolUse',**args)
 f=p/'contract.txt'
 for i,mode in enumerate(['pass','omitted','fail','fail-still','omitted','pass']):
  turn='task'+str(i);f.write_text('v1')
  event('UserPromptSubmit',prompt='调整契约')
  edit('edit','v0' if mode.startswith('fail') else 'v2')
  if mode!='omitted':cli('verify',turn,code=int(mode.startswith('fail')))
  first=json.loads(event('Stop'))
  if mode!='pass':
   assert first['decision']=='block'
   if mode=='fail':edit('fix','v2')
   cli('verify',turn,code=int(mode=='fail-still'))
   assert 'decision' not in json.loads(event('Stop',stop_hook_active=True))
 print(cli('stats'))
 report=json.loads(cli('stats','--json'))['Current']
 for k,w in [('FirstCheck',(2,6)),('FirstTest',(4,6)),('Recovery',(3,4)),('ReceiptRecovery',(2,2)),('FailureRecovery',(1,2)),('TestRecovery',(1,2)),('Recurrence',(2,4))]:
  v=report[k];assert (v['Count'],v['Total'])==w,(k,v)

"""Replay file evidence, manual review and a separate session with a temporary HOME."""
import json
import os
from pathlib import Path
import subprocess
import sys
import tempfile

exe=Path(sys.argv[1]).resolve()
with tempfile.TemporaryDirectory() as d:
    root=Path(d)/'repo'
    (root/'.git').mkdir(parents=True)
    def cli(*args,data=None):
        return subprocess.check_output([exe,*args],text=True,cwd=root,input=json.dumps(data),
            env={**os.environ,'HOME':d,'CODEX_HOME':d})
    def hook(kind,**args):
        return cli('hook',data=dict(cwd=str(root),session_id=session,turn_id=turn,hook_event_name=kind,**args))
    def write(path,text):
        if '--compare' in sys.argv:
            command='write '+path
        else:
            command=f"p=Path('{path}'); t=Path(d)/'main.go'"
        tool=dict(tool_name='Bash',tool_use_id=turn,tool_input={'command':command})
        hook('PreToolUse',**tool)
        (root/path).write_text(text)
        hook('PostToolUse',**tool)
    def run(t,prompt,path=None,text=None):
        global turn
        turn=t
        out=hook('UserPromptSubmit',prompt=prompt)
        if path: write(path,text)
        hook('Stop')
        return out
    from template_fixture import seed_template
    seed_template(root)
    cli('init','--apply')
    import re
    good='package demo\nfunc Run(commit func() error,notify func())error{if err:=commit();err!=nil{return err};notify();return nil}'
    bad='package demo\nfunc Run(commit func() error,notify func())error{notify();return commit()}'
    def learn(tag,advice):
        global session,turn
        session='s'+tag
        run('old'+tag,'创建函数',tag+'.go',bad)
        turn='new'+tag
        token=re.search(r'HARNESS61\|([a-f0-9]+)\|',hook('UserPromptSubmit',prompt='你把通知放早了，事务应该成功后再通知。'))[1]
        write(tag+'.go',good)
        hook('Stop',last_assistant_message=f'HARNESS61|{token}|事务|通知移到提交成功之后|{advice}')
    learn('a','外部副作用依赖事务结果时，应验证提交成功才触发，提交失败不触发并保留原错误')
    rule,key=cli('memory','list').split()[:2]
    cli('memory','approve',rule)
    session='verify'
    def edit(ref,path,text):
        tool=dict(tool_name='Bash',tool_use_id=ref,tool_input={'command':'write '+path})
        hook('PreToolUse',**tool)
        (root/path).write_text(text)
        hook('PostToolUse',**tool)
    cli('guards','approve',rule)
    digest=key.split('.')[-1]
    for label,identifier,source in [('normal',rule,'id'),('legacy',digest,'alias'),('full',key,'alias'),('bogus','bad','missing'),('cross',rule,'id'),('duplicate',rule,'duplicate')]:
        turn=label
        notice=hook('UserPromptSubmit',prompt='创建事务通知函数')
        assert 'HARNESS62|'+rule+'|判断' in notice and digest not in notice
        edit('before',label+'.go',bad)
        first=dict(last_assistant_message=f'HARNESS62|{rule}|偏离')
        assert json.loads(hook('Stop',**first))['decision']=='block'
        assert not hook('Stop',**first)
        if label=='cross':turn='followup'
        edit('after',label+'.go',good)
        answer=f'HARNESS62|{identifier}|符合'
        if label=='duplicate':answer+='\nHARNESS62|'+digest+'|偏离'
        last=dict(stop_hook_active=True,last_assistant_message=answer)
        assert 'fixed' in hook('Stop',**last)
        assert not hook('Stop',**last)
        events=cli('audit',label).splitlines()
        assert len(events)==2,events
        final,initial=events
        assert 'decision=block' in initial and 'state=requested' in initial and 'self=偏离' in initial
        assert 'decision=allow' in final and 'state=fixed' in final and 'source='+source in final
        assert ('self=符合' if source in ('id','alias') else 'self=unknown') in final
        print(label,source,'ok')

    # Each two-Stop repair must remain a single failed first check. This also
    # verifies that the continuation with a different turn ID is not recounted.
    stats=json.loads(cli('stats','--json','--details'))
    c=stats['Current']['Compliance']
    assert c['FirstCompliance']=={'Count':0,'Total':6},c
    assert c['RepairSuccess']=={'Count':6,'Total':6},c
    assert c['RepeatViolation']=={'Count':5,'Total':5},c
    assert '自动修复成功率 100.0% (6/6)' in cli('weekly','--current')
    import sqlite3
    with sqlite3.connect(Path(d)/'.micro-service-harness'/'state.db') as db:
        db.execute('PRAGMA foreign_keys=ON')
        db.execute('DELETE FROM events')
        assert db.execute('SELECT count(*) FROM m64_audit').fetchone()[0]==0
    assert json.loads(cli('stats','--json'))['Current']['Compliance']==c
    print('audit retention and compliance rates ok')

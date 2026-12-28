"""Offline M8.4 Hook replay with real files and isolated reviews."""
import json, os, sqlite3, subprocess, sys, tempfile
from pathlib import Path
from template_fixture import seed_template

exe=Path(sys.argv[1]).resolve()
with tempfile.TemporaryDirectory() as d:
    root=Path(d)/'repo'
    (root/'.git').mkdir(parents=True)
    seed_template(root)
    def cli(*a,data=None):
        return subprocess.check_output([exe,*a],text=True,cwd=root,input=json.dumps(data),
            env={**os.environ,'HOME':d,'CODEX_HOME':d})
    def hook(kind,**kw):
        return cli('hook',data=dict(cwd=str(root),session_id=turn,turn_id=turn,hook_event_name=kind,**kw))
    def edit(ref,file,body):
        kw=dict(tool_name='Bash',tool_use_id=ref,tool_input={'command':'write '+file})
        hook('PreToolUse',**kw)
        (root/file).write_text(body)
        hook('PostToolUse',**kw)
    doc=root/'AGENTS.md'
    text='事务流程必须先校验再提交，提交成功后才能通知，校验或提交失败时原样返回错误。'
    doc.write_text(text)
    cli('init','--apply')
    turn='learn'
    token=hook('UserPromptSubmit',prompt='提炼工程规范').split('HARNESS81|')[1].split('|')[0]
    hook('Stop',last_assistant_message=f'HARNESS81|{token}|事务流程|要求|{text}')
    rid=cli('memory','list').split()[0]
    cli('memory','approve',rid)
    assert 'pending go.validate-commit-notify.v1' in cli('guards')
    (root/'steps').mkdir()
    (root/'steps/go.mod').write_text('module example.org/steps\ngo 1.23\n')
    lib=root/'steps/flow.go'
    code='package steps\nfunc Flush(f func()error)error{return f()}\nfunc Emit(f func()){f()}'
    lib.write_text(code)
    (root/'app').mkdir()
    (root/'app/go.mod').write_text('module example.org/app\ngo 1.23\nrequire example.org/steps v0.0.0\nreplace example.org/steps => ../steps\n')
    header='package app\nimport s "example.org/steps"\nfunc Save(validate, commit func()error, notify func())error{'
    check='if err:=validate();err!=nil{return err};'
    commit='if err:=s.Flush(commit);err!=nil{return err};'
    notify='s.Emit(notify);return nil}'
    good=header+check+commit+notify
    early=header+check+'s.Emit(notify);return s.Flush(commit)}'
    late=header+commit+check+notify
    file='app/save.go'
    with sqlite3.connect(Path(d)/'.micro-service-harness/state.db') as db:
        for turn,want in [('observe','skipped'),('correct','passed'),('fix','fixed'),('late','fixed'),('discard','fixed'),('bypass','unknown'),('drift','unknown'),('extra','unknown'),('fail','failed'),('refuse','skipped'),('revoked',None)]:
            lib.write_text(code)
            (root/file).unlink(missing_ok=True)
            if turn=='correct':cli('guards','approve',rid)
            msg=hook('UserPromptSubmit',prompt='实现事务流程。'+('不自动修复。' if turn=='refuse' else ''))
            assert rid in msg,msg
            edit('first',file,good.replace(commit,'_=s.Flush(commit);') if turn=='discard' else good if turn=='correct' else late if turn=='late' else early)
            if turn=='revoked':cli('guards','disable',rid)
            out=hook('Stop',last_assistant_message='检查通过')
            if turn in ('observe','correct','refuse','revoked'):
                assert 'block' not in out,out
            else:
                assert json.loads(out)['decision']=='block',out
                assert not hook('Stop',last_assistant_message='检查通过')
                if turn=='drift':lib.write_text(code.replace('Flush(f func()error)error{return f()', 'Flush(cb func()error)error{return cb()'))
                edit('second',file,good.replace('s.Flush(commit)','commit()') if turn=='bypass' else late if turn=='fail' else good)
                if turn=='extra':edit('other','steps/flow.go',code.replace('f()','f() /* edit */'))
                assert 'block' not in hook('Stop',stop_hook_active=True)
            row=db.execute("select state from m65_checks where turn=?",(turn,)).fetchone()
            print(turn,row)
            if turn=='revoked':
                assert row==('skipped',)
            else: assert row==(want,),row
    stats=json.loads(cli('stats','--json'))['Current']['Documents']
    assert 'flow=ordered modules=2' in cli('audit','discard')
    assert stats['Recovered']==3,stats
    print("PASS",stats)

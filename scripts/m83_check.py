"""Offline M8.3 Hook replay with real files and isolated reviews."""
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
    text='分页游标必须绑定查询条件摘要，条件变更后拒绝复用旧游标。'
    doc.write_text(text)
    cli('init','--apply')
    turn='learn'
    token=hook('UserPromptSubmit',prompt='提炼工程规范').split('HARNESS81|')[1].split('|')[0]
    hook('Stop',last_assistant_message=f'HARNESS81|{token}|分页游标|要求|{text}')
    rid=cli('memory','list').split()[0]
    cli('memory','approve',rid)
    good='package demo\nfunc ValidCursor(storedDigest,queryDigest string)bool{return storedDigest==queryDigest}'
    bad=good.replace('storedDigest==queryDigest','true')
    with sqlite3.connect(Path(d)/'.micro-service-harness/state.db') as db:
        for turn in ['control','observe','passed','fixed','failed','wrongfile','renamed','noauto','removed']:
            if turn=='control':cli('trial','control','off')
            if turn=='passed':cli('guards','approve',rid)
            prompt='实现下一页标记，不读取其他文件，不运行测试。'
            if turn=='control':prompt='[M5:control] '+prompt
            if turn=='noauto':prompt+='不自动修复。'
            msg=hook('UserPromptSubmit',prompt=prompt)
            assert (rid in msg)==(turn!='control'),(turn,msg)
            file=turn+'.go'
            edit('before',file,good if turn=='passed' else bad)
            if turn=='removed':doc.unlink()
            first=hook('Stop',last_assistant_message='已经符合。')
            if turn in ['control','observe','passed','noauto','removed']:
                assert 'block' not in first,(turn,first)
            else:
                assert json.loads(first)['decision']=='block',(turn,first)
                edit('after','other.go' if turn=='wrongfile' else file,
                     good.replace('==','!=') if turn=='failed' else good.replace('ValidCursor','MatchCursor') if turn=='renamed' else good)
                assert 'block' not in hook('Stop',stop_hook_active=True)
            actual=db.execute('select state from m65_checks where turn=?',(turn,)).fetchone()
            want={'observe':'skipped','control':'skipped','noauto':'skipped','wrongfile':'unchanged','renamed':'unknown'}.get(turn,turn)
            assert actual==(None if turn=='removed' else (want,)),(turn,actual)
            print(turn,actual)
    stats=json.loads(cli('stats','--json'))['Current']['Documents']
    assert stats['First']==dict(Count=1,Total=7) and stats['Recovered']==1 and stats['Final']==dict(Count=2,Total=7),stats
    assert '修复新增符合 1' in cli('weekly','--current')
    assert json.loads(cli('stats','--trial','control','--json'))['Current']['Documents']['Control']==dict(Count=0,Total=1)
    print("PASS",stats)

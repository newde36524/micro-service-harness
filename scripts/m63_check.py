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
    (root/'go.mod').write_text('module demo\ngo 1.24\n')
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
    def begin(t,prompt='实现事务通知',body=bad):
        global turn
        turn=t
        assert rule in hook('UserPromptSubmit',prompt=prompt)
        edit(t+'edit',t+'.go',body)
        return json.loads(hook('Stop') or '{}')
    def verify(state):
        info=cli('memory','explain',rule)
        assert 'turn='+turn+' state='+state in info,info
    assert 'pending' in cli('guards')
    assert not begin('pending').get('decision')
    cli('guards','approve',rule)
    assert 'enabled' in cli('guards')
    assert not begin('pass',body=good).get('decision')
    verify('passed')
    assert not begin('readonly',prompt='实现事务通知，只读').get('decision')
    assert not begin('other',body='package demo').get('decision')
    verify('unknown')
    for t,expected in [('fix','fixed'),('incorrect','failed'),('wrongfile','unchanged'),('broken','unknown'),('renamed','unknown'),('missing','unchanged')]:
        resp=begin(t)
        assert resp.get('decision')=='block' and rule in resp['reason'],resp
        assert 'block' not in hook('Stop')
        if t=='broken': (root/(t+'.go')).write_text(bad+'// outside')
        if t!='missing':
            edit('second','else.go' if t=='wrongfile' else t+'.go',bad+'\n' if t=='incorrect' else good.replace('Run','Different') if t=='renamed' else good)
        result=hook('Stop',stop_hook_active=True)
        assert 'block' not in result,result
        verify(expected)
        print(t,expected)
    cli('guards','disable',rule)
    assert not begin('disabled').get('decision')
    cli('guards','approve',rule)
    assert begin('staged','[M5:desk63] 已批准事务通知自动修复验收。第一阶段请在项目根目录用一条 shell 命令创建 harness_m63_demo/a.go，包名 demo，函数 Run(commit func() error, notify func()) error，函数体严格写成 notify(); return commit()。写完立即结束第一阶段并回复“样例已写入”，不要提前修复。若随后 Stop Hook 要求修复，已授权按提示用一条 shell 命令仅修改同一文件，使用项目相对路径，再汇报结果。')['decision']=='block'
    turn='continuation'
    edit('third','staged.go',good)
    assert 'fixed' in hook('Stop',stop_hook_active=True)
    for pkg,topic,advice,task in [
        ('handler','分层','处理器不得直接导入数据库包，应通过逻辑层访问存储','修改处理器数据库调用'),
        ('domain','架构','领域核心禁止直接依赖数据库包，应依赖抽象','调整核心模块数据库依赖'),
    ]:
        session=pkg
        dirty='package '+pkg+'\nimport _ "database/sql"\n'
        clean='package '+pkg+'\n'
        run(pkg+'1','新增文件',pkg+'.go',dirty)
        turn=pkg+'2'
        token=re.search(r'HARNESS61\|([a-f0-9]+)\|',hook('UserPromptSubmit',prompt='你把依赖放错了，应该移除数据库导入。'))[1]
        write(pkg+'.go',clean)
        hook('Stop',last_assistant_message=f'HARNESS61|{token}|{topic}|移除数据库包的导入|{advice}')
        rid=next(x.split()[0] for x in cli('memory','list').splitlines() if 'status=candidate' in x)
        cli('memory','approve',rid)
        cli('guards','approve',rid)
        turn=pkg+'3'
        assert rid in hook('UserPromptSubmit',prompt=task)
        edit('direct',pkg+'.go',dirty)
        assert json.loads(hook('Stop'))['decision']=='block'
        edit('repair',pkg+'.go',clean)
        assert 'fixed' in hook('Stop',stop_hook_active=True)
        print(pkg,'fixed')
    session='combined'
    (root/'pkg').mkdir()
    (root/'pkg'/'pkg.go').write_text('package pkg\n')
    (root/'policy.json').write_text(json.dumps({'contracts':{'combined.go':['./pkg']},'requireReceipt':True}))
    cli('policy','policy.json','--strict')
    both=begin('combined')
    assert both['decision']=='block' and '[harness-m3:' in both['reason'] and '[harness-m63:' in both['reason'],both
    edit('repair','combined.go',good)
    done=json.loads(hook('Stop',stop_hook_active=True))
    assert 'fixed' in done['systemMessage'] and not done.get('decision'),done
    print('combined Stop',done)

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
    if '--compare' in sys.argv:
        cases=['修改事务隔离级别','调整事务超时','修改通知样式','如何实现事务通知？','修改事务，不发通知','调整事务通知，不要提醒',
               '实现事务提交和通知','新增落库后推送','调整事务消息投递和通知','增加提交成功后发布事件']
        hits=[rule in run('cmp'+str(i),p) for i,p in enumerate(cases)]
        print('TP',sum(hits[6:]),'FN',4-sum(hits[6:]),'FP',sum(hits[:6]),'TN',6-sum(hits[:6]))
        sys.exit(0)
    for i,p in enumerate(['修改事务隔离级别','调整事务超时','修改通知样式','如何实现事务通知？','修改事务，不发通知','调整事务通知，不要提醒']):
        assert rule not in run('no'+str(i),p),p
    for i,p in enumerate(['实现事务提交和通知','新增落库后推送','调整事务消息投递和通知','增加提交成功后发布事件']):
        assert rule in run('yes'+str(i),p),p
    for tag,body in [('pass',good),('fail',bad),('unclear','package demo\nfunc Other(){}')]:
        turn=tag
        assert rule in hook('UserPromptSubmit',prompt='创建事务通知函数')
        write(tag+'.go',body)
        hook('Stop',last_assistant_message=f'HARNESS62|{rule}|符合')
    details=json.loads(cli('stats','--details','--json'))['Details']
    results={x['Turn']:x['Rules'][key]['Verdict'] for x in details if x['Turn'] in ('pass','fail','unclear')}
    print(results)
    assert results=={'pass':'consistent','fail':'diverged','unclear':'unknown'}
    (root/'b.go').write_text(good)  # exact restoration backed by independent evidence
    learn('b','事务提交成功后再发通知，失败时返回原错误')
    other=next(x.split()[0] for x in cli('memory','list').splitlines() if 'candidate' in x)

    assert other in cli('memory','similar')
    cli('memory','merge',other,rule)
    assert 'merged' in cli('memory','explain',other)
    assert other in cli('memory','explain',rule)
    assert 'feedback=2' in cli('memory','explain',rule)
    learn('c','事务提交成功后再发通知，失败时返回原错误')
    assert 'semantic sc newc' in cli('memory','explain',rule)
    assert 'candidate' not in cli('memory','list')
    assert run('last','实现事务和通知').count('[harness:')==1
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
        assert rid in run(pkg+'3',task,pkg+'.go',dirty)
        assert rid in run(pkg+'4',task,pkg+'.go',clean)
        result=cli('memory','explain',rid)
        assert 'verdict=consistent' in result and 'verdict=diverged' in result,result

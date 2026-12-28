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
        tool=dict(tool_name='Bash',tool_use_id=turn,tool_input={'command':'printf data > '+path})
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
    session='A'
    run('a','新建 JSON 配置','alpha.json','{"mode":1}\n')
    run('b','你又把配置挤在一行了，JSON 应该用四个空格缩进。','alpha.json','{\n    "mode":1\n}\n')
    listing=cli('memory','list')
    print(listing)
    assert 'candidate' in listing and 'active=0' in listing
    key=listing.split()[1]
    rule=listing.split()[0]
    print(cli('memory','explain',rule))
    session='B'
    assert '[harness:' not in run('c','新建 JSON 配置')
    cli('memory','approve',rule)
    session='C'
    assert rule in run('d','创建另一个 JSON 配置','beta.json','{\n    "b":2\n}\n')
    assert not run('e','修改 YAML 配置')
    assert not run('f','如何修改 JSON？')
    assert rule in run('g','更新 JSON 配置','beta.json','{"b":3}\n')
    tasks=json.loads(cli('stats','--details','--json'))['Details']
    scores=[t['Rules'][key]['Verdict'] for t in tasks if t['Turn'] in ('d','g')]
    print(scores)
    assert scores==['consistent','diverged']
    cli('memory','disable',rule)
    assert not run('h','新建 JSON 配置')

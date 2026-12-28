"""Exercise real hook I/O in an isolated repository. No model or personal data."""
import json
import os
from pathlib import Path
import subprocess
import sys
import tempfile

exe = Path(sys.argv[1]).resolve()
with tempfile.TemporaryDirectory() as home:
    repo = Path(home)/'repo'
    (repo/'.git').mkdir(parents=True)
    src, gen = repo/'src', repo/'gen'
    (repo/'policy.json').write_text(json.dumps({'generated': {'gen':'src'}}))

    def cli(*args, data=None):
        return subprocess.check_output([exe,*args], cwd=repo, text=True,
            env={**os.environ,'HOME':home,'CODEX_HOME':home},
            input=json.dumps(data))

    def event(name, **kw):
        return cli('hook', data=dict(cwd=str(repo),session_id='desktop',
            turn_id=turn,hook_event_name=name,**kw))

    from template_fixture import seed_template
    seed_template(repo)
    cli('init','--apply')
    cli('policy','policy.json')
    turn='seed'
    event('UserPromptSubmit',prompt='以后修改生成文件，先修改源定义再生成。')
    event('Stop')
    cases={'unknown':[], 'output-first':[[gen],[src]],
           'pair-only':[[gen,src]],'source-first':[[src],[gen]]}
    for turn,steps in cases.items():
        src.write_text('1')
        gen.write_text('1')
        assert 'generated.edit_source' in event('UserPromptSubmit',prompt='修改生成文件')
        for i,files in enumerate(steps):
            call=dict(tool_name='Bash',tool_use_id=str(i),tool_input={'command':'; '.join('write '+f.name for f in files)})
            event('PreToolUse',**call)
            for f in files:
                f.write_text('2')
            event('PostToolUse',**call)
        event('Stop')
    health=json.loads(cli('health','--session','desktop','--json'))
    assert health['Session']['Prompt']==5 and health['Session']['Stop']==5
    assert json.loads(cli('health','--session','missing','--json'))['Session']['State']=='NOT_OBSERVED'
    stats=json.loads(cli('stats','--details','--json'))
    for task in stats['Details']:
        if task['Turn'] in cases:
            verdict=task['Rules']['generated.edit_source']['Verdict']
            print(task['Turn'],verdict)
            assert verdict==task['Turn']
    e=stats['Current']['Effects']['generated.edit_source']
    assert (e['Emitted'],e['Supported'],e['Contrary'],e['Unverified'])==(4,1,1,2),e

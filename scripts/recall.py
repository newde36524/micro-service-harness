"""Replay labeled Hook requests against an installed or previous binary."""
import json, pathlib, subprocess, sys, tempfile, os, re
P = pathlib.Path
exe = P(sys.argv[1]).resolve()
cases = (P(__file__).resolve().parents[1]/'testdata/recall.tsv').read_text().splitlines()
with tempfile.TemporaryDirectory() as home:
    repo = P(home)/'repo'
    (repo/'.git').mkdir(parents=True)
    def run(*args, data=None):
        return subprocess.check_output([exe,*args],input=json.dumps(data),text=True,
            cwd=repo,env={**os.environ,'HOME':home})
    def submit(turn,prompt):
        return run('hook',data=dict(session_id=turn,turn_id=turn,hook_event_name='UserPromptSubmit',cwd=str(repo),prompt=prompt))
    from template_fixture import seed_template
    seed_template(repo)
    run('init','--apply')
    submit('seed1','以后修改 RPC 必须检查调用方')
    submit('seed2','以后修改生成文件，先修改源定义再生成。')
    keys={'c':'contract.verify_consumers','g':'generated.edit_source'}
    counts={key:dict(tp=0,fn=0,fp=0,tn=0) for key in keys.values()}
    errors=[]
    for n,line in enumerate(cases,1):
        label,prompt=line.split('\t')
        out=submit('case'+str(n),prompt)
        for tag,key in keys.items():
            got=key in out
            want=tag in label
            counts[key][('t' if got==want else 'f')+('p' if got else 'n')]+=1
            if got!=want: errors.append([n,key,'extra' if got else 'miss'])
    print(json.dumps(dict(tasks=len(cases),counts=counts,errors=errors),ensure_ascii=False))
    if errors: sys.exit(1)

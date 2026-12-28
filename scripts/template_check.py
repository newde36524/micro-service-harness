"""Exercise the approved mapping with real Go packages in an isolated copy."""
from pathlib import Path
import json, os, subprocess, shutil, sys, tempfile
exe, src, profile = map(lambda x:Path(x).resolve(),sys.argv[1:])
cfg=json.loads(profile.read_text())
go=json.loads(subprocess.check_output(['go','env','-json','GOCACHE','GOPATH','GOMODCACHE']))
with tempfile.TemporaryDirectory() as home:
    root=Path(home)/'repo'
    subprocess.check_call(['git','init','-q',str(root)])
    for folder in ['apps','internal','common','domain','scheduler']:
        shutil.copytree(src/folder,root/folder,symlinks=True)
    for name in ['go.mod','go.sum']:
        shutil.copyfile(src/name,root/name)
    def cli(*args,data=None):
        r=subprocess.run([exe,*args],cwd=root,env={**os.environ,**go,'HOME':home},capture_output=True,input=json.dumps(data),text=True)
        if r.returncode: raise RuntimeError((r.stdout[-650:],r.stderr[-300:]))
        return r.stdout
    def hook(kind,**kw):
        return cli('hook',data=dict(session_id=turn,turn_id=turn,hook_event_name=kind,cwd=str(root),**kw))
    cli('init','--apply')
    cli('policy',str(profile))
    for i,name in enumerate([*cfg['contracts'],*cfg['generated'],'go.mod']):
        turn='case'+str(i)
        f=root/name
        original=f.read_bytes()
        f.write_bytes(original+b'\n')
        hook('UserPromptSubmit',prompt='修改 '+name)
        def edit(ref,content):
            args=dict(tool_name='Bash',tool_use_id=ref,tool_input={'command':'write '+name})
            hook('PreToolUse',**args)
            f.write_bytes(content)
            hook('PostToolUse',**args)
        edit('a',original)
        if name in cfg['contracts']:
            apps={s.split('/')[2] for s in cfg['contracts'][name]}
            expected={'./'+x.split('/',1)[1] for x in subprocess.check_output(['go','list',*['./apps/'+a+'/...' for a in apps]],cwd=root,text=True).splitlines()}
            assert expected==set(cfg['contracts'][name]),name
            print(name,cli('verify',turn).splitlines()[-1],flush=True)
            assert 'consumer_test_evidence pass:' in hook('Stop')
            edit('b',original+b'\n\n')
            assert 'missing or stale' in hook('Stop')
            f.write_bytes(original)
        else:
            result=hook('Stop')
            assert ('generated_source_pair unknown:' in result)==(name!='go.mod'),result
    print('3 contracts, 3 stale receipts, 9 generated, 1 unrelated passed')

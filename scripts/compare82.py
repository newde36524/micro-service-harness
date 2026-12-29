"""Offline comparison. Run from the template with one or more binary paths."""
from pathlib import Path
import sqlite3, subprocess, tempfile, json, os, sys

def measure(exe):
    with tempfile.TemporaryDirectory() as tmp:
        home=Path(tmp).resolve()
        repo=home/"test"
        env=dict(os.environ,HOME=str(home),CODEX_HOME=str(home/".codex"))
        subprocess.check_call(["git","clone","--no-hardlinks","-q",".",repo])
        import shutil
        shutil.rmtree(repo/"docs/development")
        doc=repo/"AGENTS.md"
        doc.write_text("分页游标必须绑定查询条件摘要。\n")
        def run(*args,ev=None):
            return subprocess.check_output([exe,*args],cwd=repo,env=env,input=json.dumps(ev),text=True)
        run("register",str(repo))
        run("extension","install")
        def ask(t,prompt):
            ev=dict(cwd=str(repo),session_id=t,turn_id=t,hook_event_name="UserPromptSubmit",prompt=prompt)
            out=json.loads(run("hook","--family",ev=ev) or "{}")
            return out.get("hookSpecificOutput",{}).get("additionalContext","")
        def propose(t,subject,direction,advice):
            req=ask(t,"请提炼项目工程规范")
            token=req.split("HARNESS81|")[1].split("|")[0]
            ev=dict(cwd=str(repo),session_id=t,turn_id=t,hook_event_name="Stop",
                    last_assistant_message=f"HARNESS81|{token}|{subject}|{direction}|{advice}")
            run("hook","--family",ev=ev)
            with sqlite3.connect(home/".micro-service-harness/state.db") as db:
                return db.execute("select rule,status from cards order by rowid desc limit 1").fetchone()
        rid,status=propose("first","分页游标","要求","分页游标必须绑定查询条件摘要。")
        assert status=="candidate"
        run("memory","approve",rid)
        pos=["分页游标","翻页游标","下一页标记","分页标记","续页标记","page cursor","nextPageToken","page_token"]
        neg=["编辑器游标","数据库游标","page_token_count","token","页码","分页大小","上一页按钮","登录凭证"]
        def score(label,ls):
            return sum(rid in ask(label+str(i),"修改"+x+"。仅回复编号。") for i,x in enumerate(ls))
        hits,fp=score("p",pos),score("n",neg)
        cases=[("分页游标","要求","必须设置有效期"),("分页游标","禁止","禁止明文记录日志"),("分页游标","要求","必须关联查询条件摘要"),("分页游标","禁止","禁止绑定查询条件摘要"),("翻页游标","禁止","禁止关联筛选条件指纹")]
        flags=[]
        for i,(sub,direction,tail) in enumerate(cases):
            text=sub+tail+"。"
            doc.write_text(doc.read_text()+text+"\n")
            cid,status=propose("case"+str(i),sub,direction,text)
            flags.append(status=="conflict")
            run("memory","reject",cid)
        doc.write_text(doc.read_text()+"存档批次必须保持唯一。\n")
        requests=sum("HARNESS81|" in ask("daily"+str(i),p) for i,p in enumerate(["继续","修改商品价格","实现新功能","调整订单状态","修复样式"]))
        print(exe.name,"hits",hits,"/8 false positives",fp,"/8 false conflicts",sum(flags[:3]),"/3 true conflicts",sum(flags[3:]),"/2 extraction requests",requests,"/5")
        if exe.name=="harness":
            assert (hits,fp,flags,requests)==(8,0,[False]*3+[True]*2,0)
for path in sys.argv[1:]:
    measure(Path(path).resolve())

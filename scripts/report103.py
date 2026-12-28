"""Summarize completed M10.3 runs and compare the matched M10.2 workload."""
import argparse
import json
from pathlib import Path
from statistics import median


def require(test,message):
    if not test:
        raise ValueError(message)


def resources(run):
    seconds = run["seconds"]
    samples = run["samples"]
    streams = run["streams"]
    require(run["elapsed"] >= seconds and len(streams) == 32,"incomplete workers")
    require(sum(s["Count"] for s in streams)==run["requests"] and
            all(s["Count"]==sum(s["Buckets"]) and s["Count"]>0 for s in streams),"counts")
    prev = (0,0)
    windows = []
    for item in samples:
        t,n = item["at"], item["count"]
        require(prev[0]<t and prev[1]<n<=run["requests"],"progress")
        windows.append((n-prev[1])/(t-prev[0]))
        prev=t,n
    require(samples and seconds-samples[-1]["at"]<45,"incomplete samples")
    stats = {}
    for key in ("host_mib","linux_mib","mysql_mib","host_cpu","linux_cpu","mysql_cpu","free_gib"):
        data=[s[key] for s in samples if key in s]
        require(data,"missing "+key)
        stats[key]=dict(first=data[0],last=data[-1],min=min(data),max=max(data),
                        median=round(median(data),2),samples=len(data))
    hist=[sum(s["Buckets"][i] for s in streams) for i in range(10)]
    upper={}
    for p in (50,95,99):
        idx=next(i for i in range(10) if sum(hist[:i+1])*100>=run["requests"]*p)
        upper[p]=2**idx if idx<9 else None
    return dict(run=run["run"],seconds=seconds,elapsed=run["elapsed"],requests=run["requests"],
                rate=run["rate"],retries=run["retries"],latency_upper_ms=upper,
                max_ms=max(s["MaxUS"] for s in streams)/1000,
                interval_rate=dict(min=round(min(windows),2),median=round(median(windows),2),max=round(max(windows),2)),
                stats=stats)


def matched(base,run):
    require(base["mode"]==run["mode"]=="codex" and base["source_sha256"]==run["source_sha256"],"different mode or fixture")
    a,b=base["multi"],run["multi"]
    require(a["requests"]==b["requests"] and not base.get("soak") and not run.get("soak"),"different load")
    for d in (base,run):
        m=d["multi"]
        require(m["replicas"]==3 and m["killed"]==4 and m["recovered"]==8
                and m["balance"]==m["requests"]*(m["requests"]+1)//2
                and sum(w["completed"] for w in m["workers"])==m["requests"]
                and sum(w["stale_rejected"] for w in m["workers"])==8
                and sum(w["duplicates"] for w in m["workers"])==4,"invalid recovery")
    part=run["partition"]
    require(part["denied"]>0 and part["stale_rejected"] and part["successor_lock_intact"]
            and part["renewed"] and part["isolated_cancelled"] and part["result"]==18 and part["token"]==2,
            "invalid takeover")
    fields={k:(a[k],b[k]) for k in ("rate","seconds","max_ack_gap_ms")}
    fields["p99_ms"]=(a["enqueue_to_ack_ms"]["99"],b["enqueue_to_ack_ms"]["99"])
    return {k:dict(before=x,after=y,delta_pct=round(100*(y/x-1),2) if x else None) for k,(x,y) in fields.items()}


if __name__=="__main__":
    parser=argparse.ArgumentParser(description=__doc__)
    parser.add_argument("reports",type=Path,nargs="+")
    args=parser.parse_args()
    data=[json.loads(p.read_text()) for p in args.reports]
    if len(data) not in (1,2):
        parser.error("one soak report or two CLI reports required")
    print(json.dumps(resources(data[0]) if len(data)==1 else matched(*data),indent=2))

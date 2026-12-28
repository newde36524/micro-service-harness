"""Compare two completed local reports without running Codex."""
import argparse
import json
from pathlib import Path


def compare(before, after):
    a, b = before["multi"], after["multi"]
    if before["mode"] != after["mode"] or a["requests"] != b["requests"]:
        raise ValueError("mismatched workload or mode")
    if before["source_sha256"] != after["source_sha256"]:
        raise ValueError("different dispatch.go fixtures")
    if before.get("soak") or after.get("soak"):
        raise ValueError("do not mix sustained traffic with fixed workloads")
    if "release_ms" in before or not all("batches" in w for w in b["workers"]):
        raise ValueError("expected adjacent versions")
    if "release_ms" in after:
        if not all("batches" in w for w in a["workers"]):
            raise ValueError("expected M10.1 baseline")
        locks = after["locks"]
        if (locks["deadlock"], locks["timeout"], locks["recovered"], locks["values"]) != (1213,1205,2,[3,3]):
            raise ValueError("incomplete lock evidence")
    elif any("batches" in w for w in a["workers"]):
        raise ValueError("expected M10 then M10.1")
    for result in (a,b):
        n = result["requests"]
        workers = result["workers"]
        if (len(workers)!=4 or result["replicas"]!=3 or result["balance"]!=n*(n+1)//2
                or sum(w["completed"] for w in workers)!=n
                or sum(w["duplicates"] for w in workers)!=4
                or sum(w["stale_rejected"] for w in workers)!=8):
            raise ValueError("invalid recovery evidence")
    metrics = {k:(a[k],b[k]) for k in ("rate","seconds","max_ack_gap_ms")}
    for p in ("50","95","99","100"):
        metrics["p"+p+"_ms"] = (a["enqueue_to_ack_ms"][p],b["enqueue_to_ack_ms"][p])
    return {k:dict(before=x,after=y,change_pct=round(100*(y/x-1),2) if x else None)
            for k,(x,y) in metrics.items()}


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("before",type=Path)
    parser.add_argument("after",type=Path)
    args = parser.parse_args()
    print(json.dumps(compare(json.loads(args.before.read_text()),json.loads(args.after.read_text())),indent=2))

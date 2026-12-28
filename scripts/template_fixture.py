"""Seed isolated regression repositories with pinned template entrypoints."""
import os, subprocess
from pathlib import Path

def seed_template(repo):
    src = Path(os.getenv("HARNESS_TEST_TEMPLATE", Path(__file__).resolve().parents[2]/"micro-service-template"))
    mod = repo/"go.mod"
    if not mod.exists():
        mod.write_text("module example.org/fixture\n")
    name = mod.read_bytes().split()[1]
    (repo/"apps").mkdir(exist_ok=True)
    # Exclude fixtures from the test repository's go test ./...
    (repo/"apps/go.mod").write_text("module example.org/entries\n")
    for app in ("admin", "job", "client"):
        path = f"apps/{app}/{app}.go"
        data = subprocess.check_output(["git","-C",src,"show","d154933:"+path])
        (repo/path).parent.mkdir(parents=True,exist_ok=True)
        with (repo/path).open("xb") as f:
            f.write(data.replace(b"micro-service-template",name))

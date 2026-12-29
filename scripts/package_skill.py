"""Bundle the current Harness sources with its installer, excluding local state."""
import json
import re
import subprocess
import tempfile
import sys
from pathlib import Path
from zipfile import ZipFile, ZIP_DEFLATED

root = Path(__file__).resolve().parents[1]
skill = root / "skills/install-micro-service-harness"
if len(sys.argv) != 2:
    sys.exit("usage: python3 scripts/package_skill.py OUTPUT.zip")

sys.dont_write_bytecode = True
sys.path.insert(0, str(skill / "scripts"))
from install import bundled_fingerprint, tree_fingerprint


def git(*args):
    return subprocess.check_output(["git", *args], cwd=root, text=True).strip()


with ZipFile(sys.argv[1], "x", ZIP_DEFLATED) as archive:
    for name in ("SKILL.md", "agents/openai.yaml", "scripts/install.py"):
        archive.write(skill / name, skill.name + "/" + name)
    files = [root / name for name in ("LICENSE", "go.mod", "go.sum")]
    for folder in ("cmd", "internal"):
        files.extend(f for f in sorted((root / folder).rglob("*"))
                     if f.suffix in (".go", ".gotmpl") and not f.name.endswith("_test.go"))
    for f in files:
        if f.is_symlink() or not f.is_file():
            sys.exit(f"unexpected source file {f}")
        archive.write(f, skill.name + "/assets/source/" + f.relative_to(root).as_posix())

# Bind the exact archived inputs to a stable release, even when the packaging
# commit only changes docs or the Skill. Untagged sources stay unversioned.
with ZipFile(sys.argv[1], "a", ZIP_DEFLATED) as archive, tempfile.TemporaryDirectory() as tmp:
    archive.extractall(tmp)
    digest = bundled_fingerprint(Path(tmp) / skill.name / "assets/source")
    info = dict(fingerprint=digest, tag="", commit="")
    if (root / ".git").exists():
        for tag in git("tag", "--sort=-version:refname", "--merged", "HEAD").splitlines():
            if not re.fullmatch(r"v1\.[0-9]+\.[0-9]+", tag):
                continue
            commit = git("rev-parse", "refs/tags/" + tag + "^{commit}")
            if digest == tree_fingerprint(git, commit):
                info.update(tag=tag, commit=commit)
                break
    archive.writestr(skill.name + "/assets/build.json", json.dumps(info) + "\n")

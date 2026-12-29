"""Bundle the current Harness sources with its installer, excluding local state."""
import sys
from pathlib import Path
from zipfile import ZipFile, ZIP_DEFLATED

root = Path(__file__).resolve().parents[1]
skill = root / "skills/install-micro-service-harness"
if len(sys.argv) != 2:
    sys.exit("usage: python3 scripts/package_skill.py OUTPUT.zip")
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

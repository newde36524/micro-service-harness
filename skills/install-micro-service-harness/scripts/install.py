"""Install once, without changing an existing Hook path or Codex trust."""
import json
import os
from pathlib import Path
import shlex
import shutil
import subprocess
import sys
import tempfile

MODULE = "github.com/newde36524/micro-service-harness"
PACKAGE = MODULE + "/cmd/harness"
EVENTS = ("SessionStart", "UserPromptSubmit", "PreToolUse", "PostToolUse",
          "PostModelRequest", "Stop")


def run(*args, **kwargs):
    return subprocess.check_output(args, text=True, timeout=360, **kwargs).strip()


def configured(config):
    if config.is_symlink() or config.parent.is_symlink():
        sys.exit("请先核对符号链接形式的 Codex 配置。")
    if not config.exists():
        return None
    groups = json.loads(config.read_text(encoding="utf-8")).get("hooks", {})
    paths = []
    for event in EVENTS:
        hits = []
        for group in groups.get(event, []):
            for hook in group.get("hooks", []):
                command = hook.get("command", "")
                if "--family" not in command or "harness" not in command:
                    continue
                parts = shlex.split(command)
                if len(parts) != 3 or parts[1:] != ["hook", "--family"]:
                    sys.exit("检测到自定义 Harness 启动方式，请先核对 hooks.json。")
                expected = "'" + parts[0].replace("'", "'\\''") + "' hook --family"
                if (not os.path.isabs(parts[0]) or command != expected or
                        group != {"hooks": [{"type": "command", "command": command}]}):
                    sys.exit("发现自定义 Hook 配置，保留原设置。")
                hits.append(Path(parts[0]))
        if len(hits) > 1:
            sys.exit("存在重复的 Harness Hook，请先核对 hooks.json。")
        paths.extend(hits)
    if not paths:
        return None
    if len(paths) != len(EVENTS) or len(set(paths)) != 1:
        sys.exit("Harness Hook 路径冲突或配置不完整，请先核对 hooks.json。")
    return paths[0]


def version(binary):
    if binary.is_symlink() or not binary.is_file() or not os.access(binary, os.X_OK):
        sys.exit(f"请核对现有程序路径 {binary}")
    rows = [line.split() for line in run("go", "version", "-m", str(binary)).splitlines()]
    if ["path", PACKAGE] in rows:
        for row in rows:
            if len(row) >= 3 and row[:2] == ["mod", MODULE]:
                return row[2]
    sys.exit(f"无法确认程序来自 {MODULE}，已保留 {binary}")


def find_root(start):
    """Only an explicit Skill invocation selects the closest project."""
    start = start.resolve(strict=True)
    for parent in (start, *start.parents):
        if parent == parent.parent:
            break
        for marker in ("go.mod", "go.work", "package.json", "pyproject.toml", "requirements.txt", "Cargo.toml", "pom.xml", "build.gradle", "build.gradle.kts", "composer.json", "Gemfile", "mix.exs", "pubspec.yaml", "Package.swift", "CMakeLists.txt"):
            f = parent / marker
            if f.is_file() and not f.is_symlink():
                return parent, marker
    return None, None


def supports_registration(binary):
    usage = subprocess.run([str(binary)], capture_output=True, text=True, timeout=10)
    if "harness register [PATH] | stack |" not in usage.stderr:
        sys.exit("当前程序不支持技术栈隔离。请先升级到 M13 或更高版本，未注册项目。")


def register(binary, root):
    if not root:
        return
    receipt = run(str(binary), "register", str(root))
    detected = run(str(binary), "extension", "detect")
    if not receipt.startswith("registered=") or receipt != detected:
        sys.exit("注册回读不一致，请检查 harness projects。")
    print(receipt)
    print("技术栈", run(str(binary), "stack"))
    if (root / "go.mod").is_file():
        print("映射状态", run(str(binary), "policy", "status").split(" ", 1)[0])


def main():
    root, marker = find_root(Path.cwd())
    if root:
        print(f"工程根目录 {root}（依据 {marker}）", flush=True)
    else:
        print("未找到工程，仅检查或安装用户级扩展。", flush=True)
    if sys.platform not in ("darwin", "linux"):
        sys.exit("此安装流程仅支持 macOS 和 Linux。")
    for tool in ("go", "codex"):
        if not shutil.which(tool):
            sys.exit(f"请先安装 {tool} 并检查 PATH。")
    home = Path.home()
    config = Path(os.getenv("CODEX_HOME") or home / ".codex") / "hooks.json"
    if not config.is_absolute():
        sys.exit("CODEX_HOME 必须为绝对路径。")
    paused = home / ".micro-service-harness" / "paused"
    binary = configured(config)
    if binary:
        # Only use a verified absolute binary, never execute the Hook shell command.
        print("已配置", binary, version(binary), "user_hooks=6/6",
              "paused=" + str(paused.exists()).lower())
        if root and not paused.exists():
            supports_registration(binary)
            register(binary, root)
        return
    if paused.exists():
        sys.exit("Harness 已暂停。安装会取消暂停，已保留当前状态。")
    env = dict(os.environ, GOWORK="off")
    settings = json.loads(run("go", "env", "-json", "GOBIN", "GOPATH", env=env))
    directory = Path(settings["GOBIN"] or Path(settings["GOPATH"].split(os.pathsep)[0]) / "bin")
    if not directory.is_absolute():
        sys.exit("请检查 Go 安装目录。")
    directory.mkdir(parents=True, exist_ok=True)
    binary = directory.resolve() / "harness"
    if binary.exists() or binary.is_symlink():
        release = version(binary)
    else:
        with tempfile.TemporaryDirectory(dir=binary.parent) as tmp:
            source = Path(__file__).resolve().parents[1] / "assets" / "source"
            if source.is_dir():
                print("从 Skill 随附的 Harness 源码编译，使用 go.sum 校验依赖。", flush=True)
                command = ["go", "install", "-mod=readonly", "-buildvcs=false", "./cmd/harness"]
                cwd = source
            else:
                command = ["go", "install", PACKAGE + "@latest"]
                cwd = tmp
            subprocess.run(command, cwd=cwd,
                           env=dict(env, GOBIN=tmp), check=True, timeout=600)
            built = Path(tmp) / "harness"
            release = version(built)
            if not source.is_dir() and release.startswith(("v1.0.", "v1.1.")):
                print("代理仍返回旧版本，重试 v1.2.0。", flush=True)
                subprocess.run(["go", "install", PACKAGE + "@v1.2.0"], cwd=tmp,
                               env=dict(env, GOBIN=tmp), check=True, timeout=600)
                release = version(built)
                if release != "v1.2.0":
                    sys.exit("安装版本核验失败，未配置 Hooks。")
            supports_registration(built)
            os.link(built, binary)
    if configured(config) or paused.exists():
        sys.exit("安装过程中配置已变化，请重新检查。")
    supports_registration(binary)
    run(str(binary), "extension", "install")
    status = run(str(binary), "extension", "status")
    if configured(config) != binary or status != "user_hooks=6/6 paused=false":
        sys.exit("安装后验证失败 " + status)
    print("安装完成", binary, release, status)
    register(binary, root)
    print("请在 Codex CLI 的 /hooks 中核对并信任这六条用户级命令。")


if __name__ == "__main__":
    try:
        main()
    except (OSError, ValueError, AttributeError, TypeError, subprocess.SubprocessError) as exc:
        sys.exit(f"安装未完成，请检查依赖和用户配置。{exc}")

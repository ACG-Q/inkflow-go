#!/usr/bin/env python3
"""Inkflow release helper.

Updates the backend version in main.go, commits it, creates an annotated tag
whose message is used as the GitHub Release body, and pushes master plus the
tag so the Build & Release workflow publishes the release.
"""

from __future__ import annotations

import argparse
import datetime as dt
import re
import subprocess
import sys
from pathlib import Path

ROOT = Path(__file__).resolve().parent.parent
MAIN_GO = ROOT / "main.go"
RELEASE_BRANCH = "master"
REMOTE = "origin"

SEMVER_RE = re.compile(
    r"^(0|[1-9]\d*)\.(0|[1-9]\d*)\.(0|[1-9]\d*)"
    r"(?:-((?:0|[1-9]\d*|\d*[A-Za-z-][0-9A-Za-z-]*)"
    r"(?:\.(?:0|[1-9]\d*|\d*[A-Za-z-][0-9A-Za-z-]*))*))?"
    r"(?:\+([0-9A-Za-z-]+(?:\.[0-9A-Za-z-]+)*))?$",
    re.ASCII,
)

VERSION_LINE_RE = re.compile(r'(?m)^var version = "[^"]*"(\r?)$')
COMMIT_RE = re.compile(r"^(?P<type>[A-Za-z]+)(?:\((?P<scope>[^)]+)\))?!?:\s*(?P<subject>.+)$")

GROUP_ORDER = ("新增", "修复", "优化", "文档", "测试", "构建与维护", "其他")
TYPE_GROUPS = {
    "feat": "新增",
    "fix": "修复",
    "perf": "优化",
    "refactor": "优化",
    "style": "优化",
    "docs": "文档",
    "doc": "文档",
    "test": "测试",
    "tests": "测试",
    "build": "构建与维护",
    "ci": "构建与维护",
    "chore": "构建与维护",
    "revert": "构建与维护",
}

ARTIFACTS = (
    ("Windows", "amd64", "inkflow-windows-amd64.exe"),
    ("Linux", "amd64", "inkflow-linux-amd64"),
    ("Linux", "arm64", "inkflow-linux-arm64"),
    ("Linux", "armv7", "inkflow-linux-armv7"),
    ("Linux", "armv6", "inkflow-linux-armv6"),
    ("Linux", "386", "inkflow-linux-386"),
)


class ReleaseError(RuntimeError):
    """Raised when a release precondition or step fails."""


def normalize_version(raw: str) -> str:
    """Validate a SemVer version and strip an optional leading ``v``."""
    value = raw.strip()
    if value.startswith(("v", "V")):
        value = value[1:]
    if not SEMVER_RE.fullmatch(value):
        raise ReleaseError(
            f"无效的版本号: {raw}（示例: 0.1.0 或 0.2.0-beta.1）"
        )
    return value


def is_prerelease(version: str) -> bool:
    """Return True when the version carries a SemVer pre-release suffix."""
    core = version.split("+", 1)[0]
    return "-" in core


def release_tag(version: str) -> str:
    """Return the Git tag name for a normalized version."""
    return f"v{version}"


def update_main_version(source: str, version: str) -> str:
    """Replace the single ``var version`` declaration in main.go."""
    matches = list(VERSION_LINE_RE.finditer(source))
    if len(matches) != 1:
        raise ReleaseError(
            f"main.go 中应恰好存在一处 var version 声明，实际找到 {len(matches)} 处"
        )
    match = matches[0]
    line_ending = match.group(1)
    replacement = f'var version = "{version}"{line_ending}'
    return source[: match.start()] + replacement + source[match.end() :]


def classify_commit(subject: str) -> tuple[str, str] | None:
    """Map a commit subject to a release-note group and formatted line."""
    stripped = subject.strip()
    if not stripped or stripped.startswith("chore(release):") or stripped.startswith("Merge "):
        return None
    match = COMMIT_RE.match(stripped)
    if not match:
        return "其他", f"- {stripped}"
    group = TYPE_GROUPS.get(match.group("type").lower(), "其他")
    scope = match.group("scope")
    message = match.group("subject").strip()
    if scope:
        return group, f"- **{scope}**：{message}"
    return group, f"- {message}"


def format_commits(subjects: list[str]) -> str:
    """Format commit subjects into grouped Markdown, without emoji."""
    grouped: dict[str, list[str]] = {group: [] for group in GROUP_ORDER}
    for subject in subjects:
        classified = classify_commit(subject)
        if classified is None:
            continue
        group, line = classified
        grouped[group].append(line)

    sections: list[str] = []
    for group in GROUP_ORDER:
        lines = grouped[group]
        if not lines:
            continue
        sections.append(f"#### {group}\n\n" + "\n".join(lines))
    if not sections:
        return "- 初始版本发布"
    return "\n\n".join(sections)


def build_release_body(
    version: str,
    prerelease: bool,
    release_date: str,
    notes: str,
) -> str:
    """Build the Markdown release body embedded in the annotated tag."""
    tag = release_tag(version)
    release_kind = "预览版本（Pre-release）" if prerelease else "正式版本"
    artifact_rows = "\n".join(
        f"| {platform} | {arch} | `{filename}` |" for platform, arch, filename in ARTIFACTS
    )
    return "\n".join(
        [
            f"## Inkflow {tag}",
            "",
            f"- 发布日期：{release_date}",
            f"- 发布类型：{release_kind}",
            "",
            "### 更新内容",
            "",
            notes.strip(),
            "",
            "### 下载文件",
            "",
            "| 平台 | 架构 | 文件 |",
            "| --- | --- | --- |",
            artifact_rows,
            "",
            "### 使用说明",
            "",
            "下载对应平台的文件后，运行 `inkflow version` 可确认当前版本。",
            "",
        ]
    )


def run_command(args: list[str], cwd: Path = ROOT) -> subprocess.CompletedProcess[str]:
    """Run a command and capture UTF-8 output."""
    try:
        return subprocess.run(
            args,
            cwd=cwd,
            text=True,
            encoding="utf-8",
            errors="replace",
            capture_output=True,
        )
    except FileNotFoundError as exc:
        raise ReleaseError(f"找不到命令: {args[0]}") from exc


def run_git(*args: str, check: bool = True) -> subprocess.CompletedProcess[str]:
    """Run a git command, raising ReleaseError on failure unless check=False."""
    result = run_command(["git", *args])
    if check and result.returncode != 0:
        detail = (result.stderr or result.stdout).strip()
        raise ReleaseError(f"git {' '.join(args)} 失败: {detail}")
    return result


def current_branch() -> str:
    result = run_git("symbolic-ref", "--short", "HEAD")
    return result.stdout.strip()


def tag_exists(tag: str) -> bool:
    result = run_git("rev-parse", "-q", "--verify", f"refs/tags/{tag}", check=False)
    return result.returncode == 0


def previous_version_tag() -> str | None:
    result = run_git(
        "describe",
        "--tags",
        "--abbrev=0",
        "--match",
        "v*",
        check=False,
    )
    if result.returncode != 0:
        return None
    tag = result.stdout.strip()
    return tag or None


def collect_commit_subjects(previous_tag: str | None) -> list[str]:
    revision = f"{previous_tag}..HEAD" if previous_tag else "HEAD"
    result = run_git("log", "--no-merges", "--pretty=format:%s", revision)
    return [line for line in result.stdout.splitlines() if line.strip()]


def read_custom_notes(args: argparse.Namespace) -> str | None:
    if args.notes is not None:
        notes = args.notes.strip()
        if not notes:
            raise ReleaseError("--notes 不能为空")
        return notes
    if args.notes_file is not None:
        path = Path(args.notes_file)
        if not path.is_absolute():
            path = Path.cwd() / path
        try:
            notes = path.read_text(encoding="utf-8").strip()
        except OSError as exc:
            raise ReleaseError(f"读取 --notes-file 失败: {exc}") from exc
        if not notes:
            raise ReleaseError("--notes-file 内容不能为空")
        return notes
    return None


def submodule_paths() -> list[str]:
    """Return configured git submodule paths from .gitmodules."""
    result = run_git(
        "config",
        "--file",
        ".gitmodules",
        "--get-regexp",
        r"^submodule\..*\.path$",
        check=False,
    )
    if result.returncode != 0:
        return []
    paths: list[str] = []
    for line in result.stdout.splitlines():
        parts = line.strip().split(None, 1)
        if len(parts) == 2 and parts[1]:
            paths.append(parts[1])
    return paths


def ensure_submodules_pushed() -> None:
    """Reject releases when a submodule commit is not reachable from any remote branch."""
    for path in submodule_paths():
        result = run_git("-C", path, "branch", "-r", "--contains", "HEAD", check=False)
        if result.returncode != 0:
            detail = (result.stderr or result.stdout).strip()
            raise ReleaseError(f"无法检查子模块 {path} 的远端分支: {detail}")
        if not result.stdout.strip():
            raise ReleaseError(
                f"子模块 {path} 存在未推送的提交，请先推送子模块后再发布"
            )


def create_annotated_tag(tag: str, body: str) -> None:
    """Create an annotated tag with the body preserved verbatim as Markdown."""
    run_git("tag", "-a", tag, "--cleanup=verbatim", "-m", body)


def write_main_source(source: str) -> None:
    with MAIN_GO.open("w", encoding="utf-8", newline="") as handle:
        handle.write(source)


def write_main_version(source: str, version: str) -> None:
    write_main_source(update_main_version(source, version))


def run_go_tests() -> None:
    result = run_command(["go", "test", "./..."])
    if result.returncode != 0:
        output = "\n".join(
            part.strip() for part in (result.stdout, result.stderr) if part and part.strip()
        )
        raise ReleaseError(f"go test ./... 失败\n{output}")


def release(args: argparse.Namespace) -> None:
    version = normalize_version(args.version)
    tag = release_tag(version)
    prerelease = is_prerelease(version)

    branch = current_branch()
    if branch != RELEASE_BRANCH:
        raise ReleaseError(f"当前分支为 {branch}，只能在 {RELEASE_BRANCH} 分支发布")
    if tag_exists(tag):
        raise ReleaseError(f"标签 {tag} 已存在")
    ensure_submodules_pushed()

    main_status = run_git("status", "--porcelain", "--", "main.go").stdout.strip()
    if main_status:
        raise ReleaseError("main.go 存在未提交改动，请先处理后再发布")

    original_source = MAIN_GO.read_text(encoding="utf-8")
    update_main_version(original_source, version)

    custom_notes = read_custom_notes(args)
    if custom_notes is not None:
        notes = custom_notes
    else:
        previous_tag = previous_version_tag()
        notes = format_commits(collect_commit_subjects(previous_tag))

    release_date = dt.date.today().isoformat()
    body = build_release_body(version, prerelease, release_date, notes)

    if args.dry_run:
        print(f"[dry-run] 将更新 main.go 版本为 {version}")
        print(f"[dry-run] 将创建提交: chore(release): {tag}")
        print(f"[dry-run] 将创建标签: {tag}（pre-release={prerelease}）")
        print(f"[dry-run] 将推送 {REMOTE} {RELEASE_BRANCH} 与 {tag}")
        print()
        print(body)
        return

    write_main_version(original_source, version)
    try:
        run_go_tests()
    except ReleaseError:
        write_main_source(original_source)
        raise

    run_git("add", "--", "main.go")
    run_git("commit", "-m", f"chore(release): {tag}", "--", "main.go")
    create_annotated_tag(tag, body)

    try:
        run_git("push", REMOTE, RELEASE_BRANCH)
    except ReleaseError as exc:
        raise ReleaseError(
            f"{exc}\n本地提交与标签 {tag} 已创建，请修复后手动推送: "
            f"git push {REMOTE} {RELEASE_BRANCH}"
        ) from exc

    try:
        run_git("push", REMOTE, tag)
    except ReleaseError as exc:
        raise ReleaseError(
            f"{exc}\n{RELEASE_BRANCH} 已推送，但标签 {tag} 推送失败，请手动执行: "
            f"git push {REMOTE} {tag}"
        ) from exc

    print(f"已发布 {tag}（{'预览版本' if prerelease else '正式版本'}）")
    print(f"提交与标签已推送到 {REMOTE}，GitHub Actions 将自动创建 Release。")


def build_parser() -> argparse.ArgumentParser:
    parser = argparse.ArgumentParser(
        description="更新后端版本号、提交、打标签并推送以触发 GitHub Release。"
    )
    parser.add_argument("version", help="语义化版本号，例如 0.1.0 或 0.2.0-beta.1")
    parser.add_argument(
        "--dry-run",
        action="store_true",
        help="只检查并打印发布计划与 Release 正文，不修改文件也不推送",
    )
    notes_group = parser.add_mutually_exclusive_group()
    notes_group.add_argument("--notes", help="覆盖自动生成的更新内容（Markdown 文本）")
    notes_group.add_argument("--notes-file", help="从文件读取更新内容以覆盖自动汇总")
    return parser


def main(argv: list[str] | None = None) -> int:
    parser = build_parser()
    args = parser.parse_args(argv)
    try:
        release(args)
    except ReleaseError as exc:
        print(f"发布失败: {exc}", file=sys.stderr)
        return 1
    return 0


if __name__ == "__main__":
    raise SystemExit(main())

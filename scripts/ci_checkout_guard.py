#!/usr/bin/env python3
"""Capture or verify branch/HEAD/index/tracked-diff checkout state."""
import difflib
import os
import pathlib
import subprocess
import sys

LOCATOR_VARS = [
    "GIT_DIR", "GIT_WORK_TREE", "GIT_COMMON_DIR", "GIT_INDEX_FILE",
    "GIT_OBJECT_DIRECTORY", "GIT_ALTERNATE_OBJECT_DIRECTORIES", "GIT_NAMESPACE",
    "GIT_SHALLOW_FILE", "GIT_GRAFT_FILE", "GIT_CONFIG", "GIT_CONFIG_COUNT",
    "GIT_CONFIG_PARAMETERS", "GIT_PREFIX", "GIT_QUARANTINE_PATH",
    "GIT_IMPLICIT_WORK_TREE",
]

FIELDS = [
    ("branch", ["symbolic-ref", "--quiet", "--short", "HEAD"], None),
    ("head", ["rev-parse", "HEAD"], None),
    ("index", ["ls-files", "--stage"], None),
    ("staged", ["diff", "--cached", "--binary", "--no-ext-diff", "--no-color"], None),
    ("tracked", ["diff", "--binary", "--no-ext-diff", "--no-color"], None),
    ("status", ["status", "--porcelain=v1", "--untracked-files=no"], None),
]


def fail(message):
    print(f"ci-checkout-guard: {message}", file=sys.stderr)
    raise SystemExit(1)


def run_git(workspace, args, allow_failure=False):
    env = {k: v for k, v in os.environ.items() if k not in LOCATOR_VARS}
    proc = subprocess.run(
        ["git", "-C", str(workspace), *args],
        env=env, capture_output=True,
    )
    if proc.returncode != 0 and not allow_failure:
        fail(f"git {' '.join(args)} failed: {proc.stderr.decode('utf-8', 'replace').strip()}")
    if allow_failure and args[0] == "symbolic-ref" and proc.returncode != 0:
        return b"DETACHED"
    return proc.stdout


def snapshot(workspace):
    state = {}
    for name, args, _ in FIELDS:
        state[name] = run_git(workspace, args, allow_failure=(name == "branch"))
    return state


def write_state(directory, state):
    directory.mkdir(parents=True, exist_ok=True)
    for name, data in state.items():
        (directory / name).write_bytes(data)


def main():
    if len(sys.argv) < 3 or sys.argv[1] not in ("capture", "verify"):
        fail("usage: ci_checkout_guard.py capture|verify <guard-dir> [--workspace DIR]")
    action, guard_dir = sys.argv[1], pathlib.Path(sys.argv[2]).resolve()
    workspace = pathlib.Path(os.environ.get("GITHUB_WORKSPACE", os.getcwd())).resolve()
    if len(sys.argv) >= 5 and sys.argv[3] == "--workspace":
        workspace = pathlib.Path(sys.argv[4]).resolve()
    try:
        guard_dir.relative_to(workspace)
        fail(f"guard directory must be outside the worktree: {guard_dir}")
    except ValueError:
        pass
    if action == "capture":
        state = snapshot(workspace)
        write_state(guard_dir / "before", state)
        print(f"ci-checkout-guard: captured checkout state of {workspace} in {guard_dir / 'before'}")
        return
    if not (guard_dir / "before").is_dir():
        fail(f"missing captured state in {guard_dir / 'before'}")
    current = snapshot(workspace)
    write_state(guard_dir / "after", current)
    changed = []
    for name, _, _ in FIELDS:
        before = (guard_dir / "before" / name).read_bytes()
        after = current[name]
        if before == after:
            continue
        changed.append(name)
        text_before = before.decode("utf-8", "replace").splitlines()
        text_after = after.decode("utf-8", "replace").splitlines()
        print(f"ci-checkout-guard: {name} changed:")
        for line in list(difflib.unified_diff(
            text_before, text_after, fromfile=f"before/{name}", tofile=f"after/{name}", lineterm=""
        ))[:120]:
            print(line)
    if changed:
        fail("source checkout state changed during the job (" + ", ".join(changed) + f"); evidence preserved in {guard_dir}")
    print(f"ci-checkout-guard: source checkout state unchanged ({workspace})")


if __name__ == "__main__":
    main()

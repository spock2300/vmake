#!/usr/bin/env python3
"""Prepare an isolated, outside-the-repository test environment for CI."""
import os
import pathlib
import shutil
import subprocess
import sys
import tempfile

LOCATOR_VARS = [
    "GIT_DIR", "GIT_WORK_TREE", "GIT_COMMON_DIR", "GIT_INDEX_FILE",
    "GIT_OBJECT_DIRECTORY", "GIT_ALTERNATE_OBJECT_DIRECTORIES", "GIT_NAMESPACE",
    "GIT_SHALLOW_FILE", "GIT_GRAFT_FILE", "GIT_CONFIG", "GIT_CONFIG_COUNT",
    "GIT_CONFIG_PARAMETERS", "GIT_PREFIX", "GIT_QUARANTINE_PATH",
    "GIT_IMPLICIT_WORK_TREE",
]


def fail(message):
    print(f"ci-preflight: {message}", file=sys.stderr)
    raise SystemExit(1)


def within(parent, child):
    try:
        child.relative_to(parent)
        return True
    except ValueError:
        return False


def main():
    script_root = pathlib.Path(__file__).resolve().parent.parent
    workspace = pathlib.Path(os.environ.get("GITHUB_WORKSPACE", str(script_root))).resolve()
    inherited = [name for name in LOCATOR_VARS if os.environ.get(name)]
    if inherited:
        fail("inherited Git locator variables must be removed from the job environment: " + ", ".join(inherited))

    base = pathlib.Path(os.environ.get("RUNNER_TEMP") or tempfile.gettempdir())
    if not base.is_absolute():
        fail(f"temporary root must be absolute: {base}")
    ci_root = (base / "vmake-ci-env").resolve()
    if within(workspace, ci_root) or within(script_root, ci_root):
        fail(f"temporary root is inside the repository: {ci_root}")
    if ci_root.exists():
        shutil.rmtree(ci_root)
    dirs = {
        "home": ci_root / "home",
        "vmake_home": ci_root / "vmake-home",
        "cache": ci_root / "cache",
        "tmp": ci_root / "tmp",
        "go_cache": ci_root / "go-cache",
        "go_tmp": ci_root / "go-tmp",
        "go_path": ci_root / "gopath",
        "go_mod_cache": ci_root / "go-mod-cache",
        "logs": ci_root / "logs",
    }
    for path in dirs.values():
        path.mkdir(parents=True, exist_ok=True)

    clean_env = {k: v for k, v in os.environ.items()
                 if k not in LOCATOR_VARS and k != "GIT_CEILING_DIRECTORIES"}
    git = shutil.which("git")
    if not git:
        fail("git is required for CI isolation preflight")
    probe = subprocess.run(
        [git, "rev-parse", "--show-toplevel"],
        cwd=dirs["tmp"], env=clean_env, capture_output=True, text=True,
    )
    if probe.returncode == 0:
        fail(f"temporary root is inside Git worktree {probe.stdout.strip()}: {dirs['tmp']}")

    home = dirs["home"]
    vmake_home = dirs["vmake_home"]
    if vmake_home == home / ".vmake":
        fail("VMAKE_HOME must be a distinct isolated storage root")
    values = {
        "VMAKE_CI_ROOT": str(ci_root),
        "HOME": str(home),
        "USERPROFILE": str(home),
        "VMAKE_HOME": str(vmake_home),
        "VMAKE_CACHE": str(dirs["cache"]),
        "TMPDIR": str(dirs["tmp"]),
        "TMP": str(dirs["tmp"]),
        "TEMP": str(dirs["tmp"]),
        "GOCACHE": str(dirs["go_cache"]),
        "GOTMPDIR": str(dirs["go_tmp"]),
        "GOPATH": str(dirs["go_path"]),
        "GOMODCACHE": str(dirs["go_mod_cache"]),
        "GIT_CEILING_DIRECTORIES": str(ci_root),
    }
    github_env = os.environ.get("GITHUB_ENV")
    if github_env:
        with open(github_env, "a", encoding="utf-8") as fh:
            for key, value in values.items():
                fh.write(f"{key}={value}\n")
    print(f"ci-preflight: isolated root {ci_root} outside {workspace}; Go and VMAKE caches are under the temp root")
    print(f"ci-preflight: git discovery probe from {dirs['tmp']} found no repository; ceiling is {ci_root}")


if __name__ == "__main__":
    main()

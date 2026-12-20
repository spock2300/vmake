import hashlib
import json
import os
from pathlib import Path
import shutil
import subprocess
import tempfile
import urllib.request

EXTENSION_ORIGIN = "https://github.com/spock2300/vmake-tools.git"


def ensure_extension_repository(destination, origin=EXTENSION_ORIGIN):
    destination = Path(destination)
    destination.mkdir(parents=True, exist_ok=True)
    if not (destination / ".git").exists():
        subprocess.run(["git", "init", "-q", str(destination)], check=True)
    top = subprocess.run(
        ["git", "-C", str(destination), "rev-parse", "--show-toplevel"],
        check=True, capture_output=True, text=True,
    ).stdout.strip()
    if os.path.normcase(str(Path(top).resolve())) != os.path.normcase(str(destination.resolve())):
        raise RuntimeError(f"extension directory is not an independent Git worktree root: {destination}")
    current = subprocess.run(
        ["git", "-C", str(destination), "remote", "get-url", "origin"],
        capture_output=True, text=True,
    )
    if current.returncode != 0:
        subprocess.run(["git", "-C", str(destination), "remote", "add", "origin", origin], check=True)
    elif current.stdout.strip() != origin:
        subprocess.run(["git", "-C", str(destination), "remote", "set-url", "origin", origin], check=True)
    recorded = subprocess.run(
        ["git", "-C", str(destination), "remote", "get-url", "origin"],
        check=True, capture_output=True, text=True,
    ).stdout.strip()
    if recorded != origin:
        raise RuntimeError(f"extension origin mismatch: {recorded!r} != {origin!r}")
    return destination


def setup_toolchain(destination, origin=EXTENSION_ORIGIN):
    destination = Path(destination)
    ensure_extension_repository(destination, origin)
    manifest = Path(__file__).with_name("arm_toolchain.json")
    definition = json.loads(manifest.read_text(encoding="utf-8"))
    installation = definition["installations"]["windows/amd64"]
    with tempfile.TemporaryDirectory(prefix="vmake-arm-download-") as temporary:
        archive = Path(temporary) / installation["file"]
        with urllib.request.urlopen(installation["url"], timeout=60) as response, archive.open("wb") as output:
            shutil.copyfileobj(response, output)
        with archive.open("rb") as source:
            actual = hashlib.file_digest(source, "sha256").hexdigest()
        if actual != installation["sha256"]:
            raise RuntimeError(f"ARM archive SHA256 mismatch: {actual}")
        assets = destination / "assets" / "toolchains"
        assets.mkdir(parents=True, exist_ok=True)
        shutil.copyfile(archive, assets / installation["file"])
    toolchain = destination / "arm-none-eabi"
    toolchain.mkdir(parents=True, exist_ok=True)
    shutil.copyfile(manifest, toolchain / "toolchain.json")
    print(f"Windows ARM toolchain definition ready: {destination}")


def extension_destination():
    storage = os.environ.get("VMAKE_HOME")
    base = Path(storage) if storage else Path.home() / ".vmake"
    return base / "extensions" / "ci-arm"


if __name__ == "__main__":
    setup_toolchain(extension_destination())

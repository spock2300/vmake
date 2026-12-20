#!/bin/sh
# Run the scoped Go test suite with atomic statement coverage and enforce the
# recorded coverage gates. The run always uses a disposable root outside the
# repository so tests cannot touch live ~/.vmake state or a parent Git repo.
set -eu

repo_root=$(CDPATH= cd -- "$(dirname -- "$0")/.." && pwd -P)
tmp_parent=${VMAKE_COVERAGE_TMPROOT:-${RUNNER_TEMP:-/tmp}}
case "$tmp_parent" in
/*) ;;
*)
	echo "coverage: temp root must be absolute: $tmp_parent" >&2
	exit 1
	;;
esac
for name in GIT_DIR GIT_WORK_TREE GIT_COMMON_DIR GIT_INDEX_FILE GIT_OBJECT_DIRECTORY \
	GIT_ALTERNATE_OBJECT_DIRECTORIES GIT_NAMESPACE GIT_SHALLOW_FILE GIT_GRAFT_FILE \
	GIT_CONFIG GIT_CONFIG_COUNT GIT_CONFIG_PARAMETERS GIT_PREFIX GIT_QUARANTINE_PATH \
	GIT_IMPLICIT_WORK_TREE GIT_CEILING_DIRECTORIES VMAKE_TRUST_ALL; do
	unset "$name" 2>/dev/null || true
done
case "$tmp_parent" in
"$repo_root"|"$repo_root"/*)
	echo "coverage: temp root must be outside the repository: $tmp_parent" >&2
	exit 1
	;;
esac
check_dir=$tmp_parent
while [ ! -e "$check_dir" ]; do
	parent=$(dirname -- "$check_dir")
	if [ "$parent" = "$check_dir" ]; then
		break
	fi
	check_dir=$parent
done
if [ -d "$check_dir" ]; then
	check_abs=$(CDPATH= cd -- "$check_dir" && pwd -P)
	case "$check_abs/" in
	"$repo_root"/*)
		echo "coverage: temp root is inside the repository: $tmp_parent" >&2
		exit 1
		;;
	esac
	if command -v git >/dev/null 2>&1; then
		inside=$(cd "$check_abs" && git rev-parse --show-toplevel 2>/dev/null || true)
		if [ -n "$inside" ]; then
			echo "coverage: temp root is inside a Git repository ($inside): $tmp_parent" >&2
			exit 1
		fi
	fi
fi
mkdir -p "$tmp_parent"
work=$(mktemp -d "$tmp_parent/vmake-coverage.XXXXXX")
work=$(CDPATH= cd -- "$work" && pwd -P)
case "$work/" in
"$repo_root"/*)
	echo "coverage: temp root must be outside the repository: $work" >&2
	rm -rf "$work"
	exit 1
	;;
esac
keep=${VMAKE_COVERAGE_KEEP:-}
cleanup() {
	if [ "$keep" = "1" ]; then
		echo "coverage: retained $work"
	else
		rm -rf "$work"
	fi
}
trap cleanup EXIT HUP INT TERM

mkdir -p "$work/home" "$work/state" "$work/vmake-home" "$work/cache" \
	"$work/tmp" "$work/go-cache" "$work/go-tmp" "$work/gopath"
HOME="$work/home"
USERPROFILE="$HOME"
VMAKE_HOME="$work/vmake-home"
VMAKE_CACHE="$work/cache"
TMPDIR="$work/tmp"
TMP="$TMPDIR"
TEMP="$TMPDIR"
GOCACHE="$work/go-cache"
GOTMPDIR="$work/go-tmp"
GOPATH="$work/gopath"
export HOME USERPROFILE VMAKE_HOME VMAKE_CACHE TMPDIR TMP TEMP GOCACHE GOTMPDIR GOPATH
export CGO_ENABLED=0

if command -v git >/dev/null 2>&1; then
	inside=$(cd "$TMPDIR" && env -u GIT_CEILING_DIRECTORIES git rev-parse --show-toplevel 2>/dev/null || true)
	if [ -n "$inside" ]; then
		echo "coverage: temp root is inside a Git repository ($inside): $TMPDIR" >&2
		exit 1
	fi
fi
GIT_CEILING_DIRECTORIES="$work"
export GIT_CEILING_DIRECTORIES

profile="$work/coverage.out"
log="$work/go-test.log"
if ! (cd "$repo_root" && go test -covermode=atomic -coverprofile="$profile" -count=1 \
	./cmd/vmake/... ./pkg/... ./internal/...) >"$log" 2>&1; then
	echo "coverage: scoped Go tests failed:" >&2
	tail -n 200 "$log" >&2
	exit 1
fi
if [ ! -s "$profile" ]; then
	echo "coverage: no coverage profile was produced" >&2
	exit 1
fi

# Recorded statement-weighted baseline for default per-package
# `go test -coverprofile` over the scoped packages, measured on the Issue 08
# branch after the hardening test additions. The audit's 84.8% aggregate used a
# different coverage metric/profile; CI must not drop below this recorded value.
BASELINE_TOTAL=${VMAKE_COVERAGE_MIN_TOTAL:-75.4}
MIN_KCONFIG=${VMAKE_COVERAGE_MIN_KCONFIG:-80}
MIN_SCRIPTFS=${VMAKE_COVERAGE_MIN_SCRIPTFS:-80}
MIN_PIPELINE_FILE=${VMAKE_COVERAGE_MIN_PIPELINE_FILE:-60}
MIN_CACHE=${VMAKE_COVERAGE_MIN_CACHE:-50}
MIN_COMPLETION=${VMAKE_COVERAGE_MIN_COMPLETION:-40}
MIN_UPDATE=${VMAKE_COVERAGE_MIN_UPDATE:-60}
export BASELINE_TOTAL MIN_KCONFIG MIN_SCRIPTFS MIN_PIPELINE_FILE MIN_CACHE MIN_COMPLETION MIN_UPDATE

python3 - "$profile" <<'PY'
import fnmatch
import os
import sys

module = "github.com/spock2300/vmake/"
profile = sys.argv[1]
blocks = {}
with open(profile, encoding="utf-8") as fh:
    for line in fh:
        if not line or line.startswith("mode:"):
            continue
        location, statements, count = line.rsplit(" ", 2)
        if location.startswith(module):
            location = location[len(module):]
        statements = int(statements)
        count = int(count)
        key = (location, statements)
        prev = blocks.get(key)
        if prev is None:
            blocks[key] = [statements, count > 0]
        elif count > 0:
            prev[1] = True

by_file = {}
by_package = {}
total = [0, 0]
for (location, statements), (_, covered) in sorted(blocks.items()):
    path = location.split(":", 1)[0]
    package = os.path.dirname(path)
    file_entry = by_file.setdefault(path, [0, 0])
    package_entry = by_package.setdefault(package, [0, 0])
    for entry in (file_entry, package_entry, total):
        entry[0] += statements
        if covered:
            entry[1] += statements

def pct(entry):
    if entry[0] == 0:
        return 0.0
    return 100.0 * entry[1] / entry[0]

def check(label, entry, minimum):
    value = pct(entry)
    ok = entry[0] > 0 and value + 1e-9 >= minimum
    status = "PASS" if ok else "FAIL"
    print(f"  {label}: {value:.1f}% ({entry[1]}/{entry[0]}) >= {minimum:.1f}% [{status}]")
    if not ok:
        failures.append(f"{label} ({value:.1f}% < {minimum:.1f}%)")

failures = []
print("Coverage summary (atomic statement coverage):")
check("total weighted", total, float(os.environ["BASELINE_TOTAL"]))
check("pkg/kconfig", by_package.get("pkg/kconfig", [0, 0]), float(os.environ["MIN_KCONFIG"]))
check("internal/scriptfs", by_package.get("internal/scriptfs", [0, 0]), float(os.environ["MIN_SCRIPTFS"]))

pipeline_min = float(os.environ["MIN_PIPELINE_FILE"])
pipeline_targets = ["pkg/pipeline/clean.go", "pkg/pipeline/test_runner.go", "pkg/pipeline/manifest.go"]
install_files = sorted(path for path in by_file if fnmatch.fnmatch(path, "pkg/pipeline/install*.go"))
if not install_files:
    failures.append("pkg/pipeline/install*.go (missing from coverage profile)")
for path in install_files + pipeline_targets:
    check(path, by_file.get(path, [0, 0]), pipeline_min)

check("cmd/vmake/cache_cmd.go", by_file.get("cmd/vmake/cache_cmd.go", [0, 0]), float(os.environ["MIN_CACHE"]))
check("cmd/vmake/completion.go", by_file.get("cmd/vmake/completion.go", [0, 0]), float(os.environ["MIN_COMPLETION"]))
check("cmd/vmake/update.go", by_file.get("cmd/vmake/update.go", [0, 0]), float(os.environ["MIN_UPDATE"]))

if failures:
    print("Coverage threshold failures:")
    for failure in failures:
        print(f"  - {failure}")
    sys.exit(1)
print("All coverage thresholds passed.")
PY

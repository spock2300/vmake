#!/usr/bin/env python3
"""Audit a go test -json log: print skipped tests, failures and verify required tests ran and passed."""
import argparse
import json
import pathlib
import sys


def fail(message):
    print(f"ci-required-tests: {message}", file=sys.stderr)
    raise SystemExit(1)


def parse_args():
    parser = argparse.ArgumentParser()
    parser.add_argument("log")
    parser.add_argument("--unit-outcome", default="success")
    parser.add_argument("--expect-file", action="append", default=[])
    parser.add_argument("--expect", action="append", default=[])
    return parser.parse_args()


def expected_pairs(args):
    pairs = []
    files = args.expect_file
    if not files and not args.expect:
        files = [str(pathlib.Path(__file__).with_name("ci-required-tests.txt"))]
    for path in files:
        for raw in pathlib.Path(path).read_text(encoding="utf-8").splitlines():
            line = raw.strip()
            if not line or line.startswith("#"):
                continue
            if ":" not in line:
                fail(f"malformed expected test entry {line!r} in {path}")
            package, test = line.split(":", 1)
            pairs.append((package, test))
    for entry in args.expect:
        if ":" not in entry:
            fail(f"malformed --expect entry {entry!r}")
        package, test = entry.split(":", 1)
        pairs.append((package, test))
    return list(dict.fromkeys(pairs))


def main():
    args = parse_args()
    log_path = pathlib.Path(args.log)
    if not log_path.is_file():
        fail(f"go test log not found: {log_path}")
    statuses = {}
    outputs = {}
    skipped = []
    failed = set()
    raw_lines = []
    for line in log_path.read_text(encoding="utf-8", errors="replace").splitlines():
        try:
            event = json.loads(line)
        except json.JSONDecodeError:
            if line.strip():
                raw_lines.append(line)
            continue
        package = event.get("Package", "")
        test = event.get("Test", "")
        action = event.get("Action", "")
        key = (package, test)
        if action == "output":
            outputs.setdefault(key, []).append(event.get("Output", ""))
        elif action in ("pass", "fail", "skip") and test:
            statuses[key] = action
            if action == "skip" and key not in [item[0] for item in skipped]:
                reason = ""
                for out in reversed(outputs.get(key, [])):
                    stripped = out.strip()
                    if stripped and not stripped.startswith(("=== ", "--- ", "PASS", "FAIL")):
                        reason = stripped
                        break
                skipped.append((key, reason))
            if action == "fail":
                failed.add(key)

    print(f"Skipped tests ({len(skipped)}):")
    for (package, test), reason in skipped:
        suffix = f" — {reason}" if reason else ""
        print(f"  {package}:{test}{suffix}")

    pairs = expected_pairs(args)
    problems = []
    for pair in pairs:
        state = statuses.get(pair)
        if state == "pass":
            continue
        detail = state or "missing"
        if state == "skip":
            detail = "skipped"
        problems.append(f"{pair[0]}:{pair[1]} ({detail})")
    if failed:
        print(f"Failed tests ({len(failed)}):")
        for package, test in sorted(failed):
            print(f"  {package}:{test}")
            recent = [out.rstrip("\n") for out in outputs.get((package, test), []) if out.strip()][-20:]
            for out in recent:
                print(f"    {out}")
    if args.unit_outcome != "success":
        print(f"ci-required-tests: go test outcome is {args.unit_outcome}")
        if not failed:
            printed = 0
            for (package, test), lines in outputs.items():
                if test:
                    continue
                for out in lines:
                    if out.strip():
                        print(f"  {package}: {out.rstrip()}")
                        printed += 1
            if printed == 0 and raw_lines:
                print("Unparsed go test output:")
                for line in raw_lines[-80:]:
                    print(f"  {line}")
        fail("scoped tests failed")
    if problems:
        print("Required test failures:")
        for problem in problems:
            print(f"  - {problem}")
        fail(f"{len(problems)} required test(s) missing, skipped or failed")
    if not pairs:
        fail("no required tests configured")
    print(f"Required tests passed ({len(pairs)}): " + ", ".join(f"{pkg.split('/')[-1]}:{test}" for pkg, test in pairs))


if __name__ == "__main__":
    main()

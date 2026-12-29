#!/usr/bin/env python3
# SPDX-License-Identifier: AGPL-3.0-or-later
"""Run every Go test under the race detector, spread over processes and machines.

go test runs one package's tests in one process, so a package whose tests do
not call t.Parallel keeps a single processor busy. This builds each package's
tests once, asks the program for their names, and runs groups of them at the
same time, in the package's directory as go test does.

--shard I/N runs every Nth test of each package, starting at test I. Shards
0/N to N-1/N, for example in parallel CI jobs, run every test exactly once.

Usage: python3 tools/race.py [--root DIR] [--jobs N] [--shard I/N] [--timeout 20m] [PACKAGE...]
"""
import argparse
import concurrent.futures
import json
import os
from pathlib import Path
import re
import subprocess
import sys
import tempfile
import time

from mutate import default_root, shard_spec, TableError

NAME = re.compile(r"(?:Test|Fuzz|Example)\w*")


def environment():
    return dict(os.environ, GOWORK="off")


def packages(root, patterns):
    """Return (import path, directory) of each package that has tests."""
    result = subprocess.run(["go", "list", "-json=ImportPath,Dir,TestGoFiles,XTestGoFiles", *patterns], cwd=root,
                            env=environment(), text=True, capture_output=True, check=False)
    if result.returncode != 0:
        raise RuntimeError(result.stderr)
    found, decoder, text = [], json.JSONDecoder(), result.stdout.lstrip()
    while text:
        package, end = decoder.raw_decode(text)
        if package.get("TestGoFiles") or package.get("XTestGoFiles"):
            found.append((package["ImportPath"], package["Dir"]))
        text = text[end:].lstrip()
    return found


def build(root, package, program):
    """Build a package's tests and return their names."""
    path, directory = package
    result = subprocess.run(["go", "test", "-race", "-c", "-o", str(program), path], cwd=root, env=environment(),
                            text=True, capture_output=True, check=False)
    if result.returncode != 0:
        raise RuntimeError("{} does not build\n{}{}".format(path, result.stdout, result.stderr))
    listed = subprocess.run([str(program), "-test.list=."], cwd=directory, env=dict(environment(), PWD=directory),
                            text=True, capture_output=True, check=False)
    if listed.returncode != 0:
        raise RuntimeError("{} cannot list its tests\n{}{}".format(path, listed.stdout, listed.stderr))
    return [line for line in listed.stdout.splitlines() if NAME.fullmatch(line)]


def groups(names, shard, jobs):
    """Return this shard's names in up to jobs groups; together the shards hold each name once."""
    index, count = shard
    mine = names[index::count]
    return [mine[start::jobs] for start in range(min(jobs, len(mine)))]


def run(package, program, names, timeout):
    path, directory = package
    started = time.monotonic()
    result = subprocess.run([str(program), "-test.count=1", "-test.timeout=" + timeout, "-test.run=^({})$".format("|".join(names))],
                            cwd=directory, env=dict(environment(), PWD=directory), text=True, encoding="utf-8", errors="replace",
                            stdout=subprocess.PIPE, stderr=subprocess.STDOUT, check=False)
    ok = result.returncode == 0 and "testing: warning: no tests to run" not in result.stdout.splitlines()
    return ok, path, len(names), time.monotonic() - started, result.stdout


def main(argv=None):
    parser = argparse.ArgumentParser(description="Run every Go test under the race detector.")
    parser.add_argument("packages", nargs="*", default=["./..."])
    parser.add_argument("--root", type=Path)
    parser.add_argument("--jobs", type=int, default=min(4, os.cpu_count() or 1), help="processes at once")
    parser.add_argument("--shard", type=shard_spec, default=(0, 1), metavar="I/N")
    parser.add_argument("--timeout", default="20m", help="limit for one process")
    args = parser.parse_args(argv)
    jobs, failures, total = max(1, args.jobs), 0, 0
    try:
        root = (args.root or default_root()).resolve()
        found = packages(root, args.packages or ["./..."])
        if not found:
            raise RuntimeError("no package has tests")
        with tempfile.TemporaryDirectory(prefix="race-") as directory, concurrent.futures.ThreadPoolExecutor(jobs) as pool:
            programs = [Path(directory) / "{}.test".format(number) for number in range(len(found))]
            names = list(pool.map(lambda pair: build(root, *pair), zip(found, programs)))
            work = [(package, program, group) for package, program, tests in zip(found, programs, names)
                    for group in groups(tests, args.shard, jobs)]
            for ok, path, count, seconds, output in pool.map(lambda item: run(*item, args.timeout), work):
                print("{} {} ({} tests, {:.1f}s)".format("ok  " if ok else "FAIL", path, count, seconds), flush=True)
                total += count
                if not ok:
                    failures += 1
                    print(output, flush=True)
    except (RuntimeError, TableError) as error:
        print(error, file=sys.stderr)
        return 2
    print("shard {}/{}: {} tests, {} failed groups".format(*args.shard, total, failures))
    return 1 if failures else 0


if __name__ == "__main__":
    sys.exit(main())

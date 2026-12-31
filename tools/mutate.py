#!/usr/bin/env python3
# SPDX-License-Identifier: AGPL-3.0-or-later
"""Check that regression tests reject deliberate defects.

Each mutation table is a JSON list of objects:

    {"name": "...", "file": "repo/relative/path.go",
     "before": "text that occurs exactly once", "after": "replacement",
     "package": "./some/package", "run": "^TestRegexp$",
     "env": {"OPTIONAL": "variables"}}

For every entry the repository is copied to a temporary directory, the
mutation is applied to the copy, and `go test -run RUN PACKAGE` must fail
with a test failure. A mutation that still passes, or that breaks the build
instead of a test, is reported. The same test must pass on an unmutated copy
first, so a failure is known to come from the mutation. The real tree is
never modified.

Go reuses a build only when it happens in the same directory, so each job
puts its copies, one after another, in a directory of its own: a mutation then
rebuilds just the package it changes. The unmutated tests are built once per
package, and each runs once however many entries name it.

Go keeps every build in its cache for days, and a mutated one is never used
again: a thousand of them can fill a disk. So a mutation's builds are deleted
from the cache as soon as its test has run, and the rest of what the run built
when it ends. Only the
app's own packages are deleted, never a dependency or part of Go, which other
builds share.

--check runs no tests. It confirms in about a second that every entry still
fits the tree: the file exists, `before` occurs exactly once and differs from
`after`, and `run` names exactly one test (`^TestName$`, optionally followed
by `/subtest`) that is defined in the package. Put it in `make check` so a
table that drifted from the code fails at once instead of in a slow run.

--shard I/N runs only the entries whose position across all tables, counted
from 0, leaves remainder I when divided by N. Running shards 0/N to N-1/N,
for example in parallel CI jobs, tests every entry exactly once, each in its
own copy as usual. --check always covers every entry.

Usage: python3 tools/mutate.py [--root DIR] [--jobs N] [--shard I/N] [--list | --check] TABLE...
"""
import argparse
import concurrent.futures
import json
import os
from pathlib import Path
import queue
import re
import shutil
import subprocess
import sys
import tempfile
import threading

# Skipped at the top of the tree: VCS data, workspace files that would point
# the copy at other checkouts, and local data directories.
TOP_LEVEL_IGNORED = {".git", "go.work", "go.work.sum", "data", "bin", "dist", ".release"}
# Skipped at any depth.
IGNORED_PATTERNS = ("node_modules", "__pycache__", "*.db", "*.db-wal", "*.db-shm", "*.test")
FIELDS = {"name", "file", "before", "after", "package", "run", "env"}
REQUIRED = FIELDS - {"env"}
TEST_TIMEOUT = "120s"
# A run pattern that names one test: the anchored top-level name, then an
# optional subtest pattern after the first slash, as go test splits -run.
ONE_TEST = re.compile(r"\^((?:Test|Fuzz|Example)[A-Za-z0-9_]*)\$(?:/.*)?", re.S)
PROCESS_TIMEOUT = 300
# A shard: two plain ASCII decimal numbers, I/N.
SHARD = re.compile(r"([0-9]+)/([0-9]+)", re.ASCII)
# How go -x shows a package being compiled, and then stored in the cache with
# the path quoted if it needs to be. Both name the package's build directory.
COMPILED = re.compile(r"^\S*[\\/]compile(?:\.exe)? -o (\$WORK[\\/]b\d+)[\\/]_pkg_\.a .*? -p (\S+) ", re.M)
STORED = re.compile(r'^cp (\$WORK[\\/]b\d+)[\\/]_pkg_\.a ("?)(\S.*?-d)\2 # internal$', re.M)
# What go says on stderr itself, among the commands -x lists.
MESSAGE = re.compile(r"# \S+( \[\S+\])?$|go: |go test did not finish|panic: |package \S+|\S+\.go:\d+|\t|note: |too many errors")
# A build's path below the cache's own directory.
CACHED = re.compile(r"([0-9a-f]{2})[\\/]\1[0-9a-f]{62}-d")


class TableError(Exception):
    """A mutation table is malformed or its anchors do not match the tree."""


def default_root():
    """Return the nearest directory at or above the working one with a go.mod."""
    here = Path.cwd().resolve()
    for directory in (here, *here.parents):
        if (directory / "go.mod").is_file():
            return directory
    raise TableError("no go.mod found; pass --root")


def check_entry(entry, where):
    """Return the problems with one table entry, as readable strings."""
    if not isinstance(entry, dict):
        return [where + ": an entry must be an object"]
    problems = []
    for key in sorted(set(entry) - FIELDS):
        problems.append(where + ": unknown field " + json.dumps(key))
    for key in sorted(REQUIRED - set(entry)):
        problems.append(where + ": missing field " + json.dumps(key))
    for key in sorted(REQUIRED & set(entry)):
        if not isinstance(entry[key], str):
            problems.append(where + ": " + key + " must be a string")
        elif key != "after" and not entry[key]:
            problems.append(where + ": " + key + " must not be empty")
    if problems:
        return problems
    if entry["before"] == entry["after"]:
        problems.append(where + ": before and after are the same")
    file = Path(entry["file"])
    if file.is_absolute() or ".." in file.parts:
        problems.append(where + ": file must be relative to the repository")
    if not entry["package"].startswith("./") or any(c.isspace() for c in entry["package"]):
        problems.append(where + ": package must be a ./relative Go package path")
    env = entry.get("env", {})
    if not isinstance(env, dict) or not all(isinstance(k, str) and k and isinstance(v, str) for k, v in env.items()):
        problems.append(where + ": env must map variable names to strings")
    return problems


def read_tables(paths, root):
    """Read and check every table. Return (entries that fit, problems)."""
    entries = []
    problems = []
    names = {}
    for path in paths:
        try:
            table = json.loads(Path(path).read_text(encoding="utf-8"))
        except (OSError, ValueError) as error:
            problems.append(str(path) + ": " + str(error))
            continue
        if not isinstance(table, list) or not table:
            problems.append(str(path) + ": a table must be a non-empty list")
            continue
        for index, entry in enumerate(table):
            where = "{}[{}]".format(path, index)
            found = check_entry(entry, where)
            if found:
                problems.extend(found)
                continue
            where = "{} ({})".format(where, entry["name"])
            if entry["name"] in names:
                problems.append(where + ": name already used at " + names[entry["name"]])
            names[entry["name"]] = where
            target = root / entry["file"]
            try:
                count = target.read_text(encoding="utf-8").count(entry["before"])
            except OSError as error:
                problems.append(where + ": " + str(error))
                continue
            if count != 1:
                problems.append("{}: anchor occurs {} times in {}, want exactly once".format(where, count, entry["file"]))
                continue
            entries.append((where, entry))
    return entries, problems


def load_tables(paths, root):
    """Read and check every table. Raise TableError listing all problems."""
    entries, problems = read_tables(paths, root)
    if problems:
        raise TableError("\n".join(problems))
    return [entry for _, entry in entries]


def test_names(directory):
    """Return the test, fuzz and example function names defined in directory."""
    found = set()
    for path in sorted(directory.glob("*_test.go")):
        try:
            source = path.read_text(encoding="utf-8")
        except (OSError, UnicodeDecodeError):
            continue
        found.update(re.findall(r"^func\s+((?:Test|Fuzz|Example)[A-Za-z0-9_]*)\s*\(", source, re.M))
    return found


def check_run(where, entry, root, cache):
    """Return the problems with an entry's run pattern and its test."""
    match = ONE_TEST.fullmatch(entry["run"])
    if match is None:
        return ["{}: run {} must name exactly one test, as ^TestName$ with an optional /subtest".format(
            where, json.dumps(entry["run"]))]
    directory = (root / entry["package"]).resolve()
    if not directory.is_dir() or not directory.is_relative_to(root):
        return ["{}: package {} is not a directory in the repository".format(where, entry["package"])]
    if directory not in cache:
        cache[directory] = test_names(directory)
    if match[1] not in cache[directory]:
        return ["{}: {} is not defined in {}".format(where, match[1], entry["package"])]
    return []


def check_tables(paths, root):
    """Return (entry count, problems) for --check, running no tests."""
    entries, problems = read_tables(paths, root)
    cache = {}
    for where, entry in entries:
        problems.extend(check_run(where, entry, root, cache))
    return len(entries), problems


def ignore(root):
    """Return a copytree ignore function for a tree rooted at root."""
    patterns = shutil.ignore_patterns(*IGNORED_PATTERNS)

    def ignored(directory, names):
        skipped = set(patterns(directory, names))
        if Path(directory).resolve() == root:
            skipped |= TOP_LEVEL_IGNORED & set(names)
        return skipped

    return ignored


def copy_tree(root, destination):
    """Copy the repository at root to destination, leaving out ignored paths."""
    shutil.copytree(root, destination, ignore=ignore(root.resolve()), symlinks=True)


def go_env(entry):
    env = dict(os.environ)
    env.update(GOWORK="off", GOPROXY="off", GOSUMDB="off", GOTOOLCHAIN="local")
    env["GOFLAGS"] = (env.get("GOFLAGS", "") + " -mod=mod -buildvcs=false").strip()
    env.update(entry.get("env", {}))
    return env


def execute(command, directory, env):
    try:
        return subprocess.run(command, cwd=directory, env=env, text=True, encoding="utf-8", errors="replace",
                              capture_output=True, timeout=PROCESS_TIMEOUT, check=False)
    except subprocess.TimeoutExpired as error:
        return subprocess.CompletedProcess(command, -1, error.stdout or "", "go test did not finish")


def go_test(checkout, entry):
    """Build and run an entry's test. The app's own checks vet the code."""
    return execute(["go", "test", "-x", "-count=1", "-vet=off", "-ldflags=-s -w", "-gcflags=-N -l", "-timeout=" + TEST_TIMEOUT,
                    "-run", entry["run"], entry["package"]], checkout, go_env(entry))


def cache_directory():
    """Return the directory go keeps its builds in, or None if it has none."""
    found = subprocess.run(["go", "env", "GOCACHE"], text=True, capture_output=True, check=False).stdout.strip()
    return Path(found) if found and Path(found).is_absolute() else None


def module_path(root):
    """Return the module named in root's go.mod, or "" if it names none."""
    match = re.search(r'^module\s+"?([^\s"]+)"?', (root / "go.mod").read_text(encoding="utf-8"), re.M)
    return match[1] if match else ""


def stored_builds(output, cache, module):
    """Return the cached files that go -x said it stored for module's packages.

    A package of the copied module is built under the copy's own path, so no
    other run can be using it. Go's packages and dependencies are shared with
    every build on the machine, even when this run was first to need them.
    """
    if cache is None or not module:
        return set()
    # Go names the generated test program main.
    own = {work for work, package in COMPILED.findall(output)
           if package in (module, "main") or package.startswith(module + "/")}
    found = set()
    for work, quote, text in STORED.findall(output):
        path = Path(text.replace("\\\\", "\\") if quote else text)
        if work in own and path.is_relative_to(cache) and CACHED.fullmatch(str(path.relative_to(cache))):
            found.add(path)
    return found


def discard(paths):
    """Delete cached builds. Go builds one again if it ever needs it."""
    for path in paths:
        try:
            path.unlink(missing_ok=True)
        except OSError:
            pass  # a leftover costs space, not a wrong result


def without_commands(result):
    """Return a go -x result with the messages go prints without -x."""
    kept = "".join(line for line in result.stderr.splitlines(keepends=True) if MESSAGE.match(line))
    if result.returncode != 0 and not kept and not result.stdout.strip():
        kept = result.stderr[-2000:]  # better a noisy reason than none
    return subprocess.CompletedProcess(result.args, result.returncode, result.stdout, kept)


def verdict(result):
    """Classify a go test result as passed, failed (a test failed) or broken."""
    output = result.stdout + result.stderr
    if result.returncode == 0:
        return "passed"
    if "--- FAIL:" in output or "panic: test timed out" in output:
        return "failed"
    return "broken"


class Once:
    """Remember what make returned for each key; make runs once per key."""

    def __init__(self):
        self.lock = threading.Lock()
        self.results = {}

    def get(self, key, make):
        with self.lock:
            mine = key not in self.results
            future = self.results.setdefault(key, concurrent.futures.Future())
        if mine:
            try:
                future.set_result(make())
            except BaseException as error:
                future.set_exception(error)
        return future.result()


class Runner:
    """Test entries in copies of root kept under base, jobs at a time."""

    def __init__(self, root, base, jobs):
        self.root, self.base = root, Path(base)
        self.original = self.base / "original"
        copy_tree(root, self.original)
        self.binaries, self.baselines = Once(), Once()
        self.cache, self.module = cache_directory(), module_path(root)
        self.kept, self.warm = set(), set()
        self.lock = threading.Lock()
        self.slots = queue.SimpleQueue()
        for number in range(jobs):
            self.slots.put(self.base / "job-{}".format(number))

    def build(self, entry, number):
        """Build a package's unmutated tests; return (program, go's result)."""
        program = self.base / "tests-{}".format(number)
        result = execute(["go", "test", "-x", "-c", "-vet=off", "-ldflags=-s -w", "-gcflags=-N -l", "-o", str(program), entry["package"]],
                         self.original, go_env(entry))
        with self.lock:
            self.kept |= stored_builds(result.stderr, self.cache, self.module)
        return program, without_commands(result)

    def baseline(self, checkout, entry):
        """Run an entry's test on the unmutated copy, as go test would."""
        env = tuple(sorted(entry.get("env", {}).items()))
        program, built = self.binaries.get((entry["package"], env), lambda: self.build(entry, len(self.binaries.results)))
        if built.returncode != 0:
            return built
        if not program.exists():  # go test -c writes nothing for a package without tests
            return subprocess.CompletedProcess([], 0, "no tests to run", "")
        directory = checkout / entry["package"]
        return execute([str(program), "-test.count=1", "-test.timeout=" + TEST_TIMEOUT, "-test.run=" + entry["run"]],
                       directory, dict(go_env(entry), PWD=str(directory)))

    def run_entry(self, entry):
        """Return (ok, message) for one mutation, tested in its own copy."""
        slot = self.slots.get()
        try:
            if slot.exists():
                shutil.rmtree(slot)
            copy_tree(self.root, slot)
            return self.check(slot, entry)
        finally:
            self.slots.put(slot)

    def check(self, checkout, entry):
        key = (entry["package"], entry["run"], tuple(sorted(entry.get("env", {}).items())))
        baseline = self.baselines.get(key, lambda: self.baseline(checkout, entry))
        if verdict(baseline) != "passed":
            return False, "BASELINE FAILED: {}\n{}{}".format(entry["name"], baseline.stdout, baseline.stderr)
        if "no tests to run" in baseline.stdout + baseline.stderr:
            return False, "NO TESTS: {} selects nothing with -run {}".format(entry["name"], entry["run"])
        path = checkout / entry["file"]
        source = path.read_text(encoding="utf-8")
        path.write_text(source.replace(entry["before"], entry["after"], 1), encoding="utf-8")
        result = go_test(checkout, entry)
        self.tidy(checkout, entry, stored_builds(result.stderr, self.cache, self.module))
        return judge(entry, without_commands(result))

    def tidy(self, checkout, entry, stored):
        """Delete a mutation's builds, keeping what later mutations reuse.

        The first of its kind in a job's directory also builds the unmutated
        packages around it, so its builds stay until the run ends.
        """
        kind = (checkout, entry["package"], str(Path(entry["file"]).parent), tuple(sorted(entry.get("env", {}).items())))
        with self.lock:
            first = kind not in self.warm
            self.warm.add(kind)
            if first:
                self.kept |= stored
        if not first:
            discard(stored)

    def close(self):
        """Delete every build the run left in the cache."""
        with self.lock:
            discard(self.kept)
            self.kept = set()


def judge(entry, result):
    """Return (ok, message) for a mutated test run."""
    outcome = verdict(result)
    if outcome == "failed":
        return True, "PASS: regression rejects broken " + entry["name"]
    if outcome == "broken":
        return False, "BROKEN: {} does not build, so it proves nothing\n{}{}".format(entry["name"], result.stdout, result.stderr)
    return False, "SURVIVED: {} passed {} -run {}".format(entry["name"], entry["package"], entry["run"])


def shard_spec(text):
    """Parse an I/N shard argument into (index, count), with 0 <= I < N."""
    match = SHARD.fullmatch(text)
    if match is None:
        raise argparse.ArgumentTypeError("shard must be I/N, for example 0/3")
    index, count = int(match[1]), int(match[2])
    if index >= count:  # also refuses N = 0
        raise argparse.ArgumentTypeError("shard I/N needs 0 <= I < N")
    return index, count


def shard(entries, spec):
    """Return the entries that belong to shard spec = (index, count)."""
    index, count = spec
    return [entry for position, entry in enumerate(entries) if position % count == index]


def check_main(args):
    try:
        root = (args.root or default_root()).resolve()
    except TableError as error:
        print(error, file=sys.stderr)
        return 2
    count, problems = check_tables(args.tables, root)
    if problems:
        for problem in problems:
            print(problem, file=sys.stderr)
        print("{} problem{} found; fix the tables before running mutations".format(
            len(problems), "" if len(problems) == 1 else "s"), file=sys.stderr)
        return 1
    print("all {} mutation entries match the tree".format(count))
    return 0


def main(argv=None):
    parser = argparse.ArgumentParser(description="Check that regression tests reject deliberate defects.")
    parser.add_argument("tables", nargs="+", help="JSON mutation tables")
    parser.add_argument("--root", type=Path, help="repository root (default: nearest go.mod)")
    parser.add_argument("--jobs", type=int, default=min(4, os.cpu_count() or 1), help="mutations tested at once")
    parser.add_argument("--shard", type=shard_spec, default=(0, 1), metavar="I/N",
                        help="test only every Nth entry, starting at entry I (default 0/1, every entry)")
    mode = parser.add_mutually_exclusive_group()
    mode.add_argument("--list", action="store_true", help="list the mutations without running them")
    mode.add_argument("--check", action="store_true", help="check every entry against the tree without running tests")
    args = parser.parse_args(argv)
    if args.check:
        return check_main(args)
    try:
        root = (args.root or default_root()).resolve()
        entries = shard(load_tables(args.tables, root), args.shard)
    except TableError as error:
        print(error, file=sys.stderr)
        return 2
    if args.list:
        for entry in entries:
            print("{}: {} -run {} ({})".format(entry["name"], entry["package"], entry["run"], entry["file"]))
        return 0
    failures = 0
    jobs = max(1, args.jobs)
    with tempfile.TemporaryDirectory(prefix="mutate-") as base, concurrent.futures.ThreadPoolExecutor(max_workers=jobs) as pool:
        runner = Runner(root, base, jobs)
        try:
            for ok, message in pool.map(runner.run_entry, entries):
                print(message, flush=True)
                failures += not ok
        finally:
            pool.shutdown(cancel_futures=True)
            runner.close()
    if failures:
        print("{} of {} mutations were not caught".format(failures, len(entries)), file=sys.stderr)
        return 1
    print("all {} mutations were caught".format(len(entries)))
    return 0


if __name__ == "__main__":
    sys.exit(main())

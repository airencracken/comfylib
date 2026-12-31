#!/usr/bin/env python3
# SPDX-License-Identifier: AGPL-3.0-or-later
"""Self-test for tools/mutate.py against the fixture module in testdata.

Run with: python3 tools/test_mutate.py
"""
import contextlib
import importlib.util
import io
import json
from pathlib import Path
import sys
import tempfile
import unittest
from unittest.mock import patch

TOOLS = Path(__file__).resolve().parent
FIXTURE = TOOLS / "testdata" / "fixture"
sys.path.insert(0, str(TOOLS))

import mutate  # noqa: E402  (imported after the path is set)


def run(*args):
    """Run the engine in-process and return (status, stdout, stderr)."""
    out, err = io.StringIO(), io.StringIO()
    with contextlib.redirect_stdout(out), contextlib.redirect_stderr(err):
        status = mutate.main(["--root", str(FIXTURE), *map(str, args)])
    return status, out.getvalue(), err.getvalue()


def entry(**changes):
    base = {
        "name": "addition",
        "file": "fixture.go",
        "before": "return a + b",
        "after": "return a - b",
        "package": "./",
        "run": "^TestAdd$",
    }
    base.update(changes)
    return {key: value for key, value in base.items() if value is not None}


class MutateTest(unittest.TestCase):
    def test_adversarial_non_utf8_test_output_is_a_failure(self):
        original = mutate.subprocess.run
        def noisy_test(command, **kwargs):
            return original([sys.executable, "-c",
                             "import sys; sys.stdout.buffer.write(b'--- FAIL: bad input \\xff\\n'); sys.exit(1)"],
                            **kwargs)
        with patch.object(mutate.subprocess, "run", side_effect=noisy_test):
            result = mutate.go_test(FIXTURE, entry())
        self.assertIn("\ufffd", result.stdout)
        self.assertEqual(mutate.verdict(result), "failed")

    def setUp(self):
        self.temporary = tempfile.TemporaryDirectory(prefix="mutate-test-")
        self.addCleanup(self.temporary.cleanup)
        self.source = (FIXTURE / "fixture.go").read_text(encoding="utf-8")
        self.addCleanup(self.assert_fixture_untouched)

    def assert_fixture_untouched(self):
        self.assertEqual((FIXTURE / "fixture.go").read_text(encoding="utf-8"), self.source,
                         "the engine modified the real tree")

    def table(self, *entries, raw=None):
        path = Path(self.temporary.name) / "table{}.json".format(len(list(Path(self.temporary.name).iterdir())))
        path.write_text(raw if raw is not None else json.dumps(list(entries)), encoding="utf-8")
        return path

    def test_a_caught_mutation_passes(self):
        status, out, _ = run(FIXTURE / "caught.json")
        self.assertEqual(status, 0)
        self.assertIn("PASS: regression rejects broken addition", out)

    def test_a_surviving_mutation_fails_the_run(self):
        status, out, err = run(FIXTURE / "survivor.json")
        self.assertEqual(status, 1)
        self.assertIn("SURVIVED: greeting", out)
        self.assertIn("1 of 1 mutations were not caught", err)

    def test_one_survivor_among_caught_mutations_still_fails(self):
        status, out, _ = run(FIXTURE / "caught.json", FIXTURE / "survivor.json")
        self.assertEqual(status, 1)
        self.assertIn("PASS: regression rejects broken addition", out)
        self.assertIn("SURVIVED: greeting", out)

    def test_a_mutation_that_breaks_the_build_is_not_counted_as_caught(self):
        status, out, _ = run(self.table(entry(name="syntax", after="return a +")))
        self.assertEqual(status, 1)
        self.assertIn("BROKEN: syntax", out)

    def test_a_run_pattern_that_selects_nothing_is_reported(self):
        status, out, _ = run(self.table(entry(name="nothing", run="^TestMissing$")))
        self.assertEqual(status, 1)
        self.assertIn("NO TESTS: nothing", out)

    def test_table_env_reaches_the_test(self):
        mode = entry(name="mode", before='return "on"', after='return "off"', run="^TestMode$")
        status, out, _ = run(self.table(dict(mode, env={"FIXTURE_MODE": "on"})))
        self.assertEqual(status, 0, out)
        # Without the variable the test skips, so the mutation survives.
        status, out, _ = run(self.table(mode))
        self.assertEqual(status, 1)
        self.assertIn("SURVIVED: mode", out)

    def test_missing_and_repeated_anchors_stop_before_running(self):
        for before, count in (("return a * b", "0 times"), ("return", "3 times")):
            status, out, err = run(self.table(entry(before=before)))
            self.assertEqual(status, 2)
            self.assertIn(count, err)
            self.assertEqual(out, "")

    def test_malformed_tables_are_rejected(self):
        cases = {
            "not json": "[",
            "not a list": json.dumps({"name": "x"}),
            "empty list": "[]",
            "entry not an object": json.dumps(["x"]),
            "missing field": json.dumps([entry(run=None)]),
            "unknown field": json.dumps([dict(entry(), extra="x")]),
            "empty name": json.dumps([entry(name="")]),
            "empty before": json.dumps([entry(before="")]),
            "number field": json.dumps([entry(run=1)]),
            "no change": json.dumps([entry(after="return a + b")]),
            "absolute file": json.dumps([entry(file=str(FIXTURE / "fixture.go"))]),
            "escaping file": json.dumps([entry(file="../fixture/fixture.go")]),
            "bad package": json.dumps([entry(package="example.com/fixture")]),
            "package with space": json.dumps([entry(package="./ x")]),
            "env not an object": json.dumps([dict(entry(), env=["A=1"])]),
            "env value not a string": json.dumps([dict(entry(), env={"A": 1})]),
            "missing file": json.dumps([entry(file="missing.go")]),
            "duplicate names": json.dumps([entry(), entry(before='return "hello"', after='return ""')]),
        }
        for name, raw in cases.items():
            with self.subTest(name):
                status, out, err = run(self.table(raw=raw))
                self.assertEqual(status, 2, err)
                self.assertEqual(out, "")
                self.assertTrue(err)

    def test_check_accepts_tables_that_fit_without_running_tests(self):
        with patch.object(mutate.subprocess, "run", side_effect=AssertionError("--check ran a command")):
            status, out, err = run("--check", FIXTURE / "caught.json", FIXTURE / "survivor.json",
                                   self.table(entry(name="subtest", run="^TestAdd$/small_numbers")),
                                   self.table(entry(name="mode", before='return "on"', after='return "off"',
                                                    run="^TestMode$")))
        self.assertEqual(status, 0, err)
        self.assertEqual(out, "all 4 mutation entries match the tree\n")
        self.assertEqual(err, "")

    def test_check_lists_every_drifted_entry_and_fails(self):
        table = self.table(
            entry(name="unanchored", run="TestAdd"),
            entry(name="prefix", run="^TestAdd"),
            entry(name="two tests", run="^(TestAdd|TestMode)$"),
            entry(name="alternation", run="^TestAdd$|^TestMode$"),
            entry(name="missing test", run="^TestGone$"),
            entry(name="prefix of a real test", run="^TestAd$"),
            entry(name="missing package", package="./missing"),
            entry(name="outside the repository", package="./.."),
            entry(name="repeated anchor", before="return"),
            entry(name="no file", file="gone.go"),
            entry(name="same", after="return a + b"),
        )
        with patch.object(mutate.subprocess, "run", side_effect=AssertionError("--check ran a command")):
            status, out, err = run("--check", table)
        self.assertEqual(status, 1)
        self.assertEqual(out, "")
        for name, reason in (
            ("unanchored", "must name exactly one test"),
            ("prefix", "must name exactly one test"),
            ("two tests", "must name exactly one test"),
            ("alternation", "must name exactly one test"),
            ("missing test", "TestGone is not defined in ./"),
            ("prefix of a real test", "TestAd is not defined in ./"),
            ("missing package", "package ./missing is not a directory in the repository"),
            ("outside the repository", "package ./.. is not a directory in the repository"),
            ("repeated anchor", "anchor occurs 3 times"),
            ("no file", "gone.go"),
        ):
            with self.subTest(name):
                self.assertRegex(err, r"\(" + name + r"\): .*" + reason)
        self.assertIn("before and after are the same", err)
        self.assertIn("11 problems found", err)

    def test_check_adversarial_run_patterns_are_rejected(self):
        for pattern in ("^TestAdd$\n", " ^TestAdd$", "^TestAdd$ ", "^TestAdd.*$", "^Test[A]dd$", "^$",
                        "^TestAdd$$", "(?i)^testadd$", "^TestAdd\u200b$"):
            with self.subTest(pattern=pattern):
                status, _, err = run("--check", self.table(entry(run=pattern)))
                self.assertEqual(status, 1)
                self.assertIn("must name exactly one test", err)

    def test_check_ignores_commented_and_non_test_definitions(self):
        root = Path(self.temporary.name) / "repo"
        root.mkdir()
        (root / "go.mod").write_text("module example.com/x\n", encoding="utf-8")
        (root / "x.go").write_text("package x\n\nfunc TestInSource() {}\nfunc F() int { return 1 }\n", encoding="utf-8")
        (root / "x_test.go").write_text("package x\n\n// func TestCommented(t *testing.T) {}\n"
                                        "func TestReal(t *testing.T) {}\n", encoding="utf-8")
        table = self.table(entry(name="real", file="x.go", before="return 1", after="return 2", run="^TestReal$"),
                           entry(name="source", file="x.go", before="return 1", after="return 3", run="^TestInSource$"),
                           entry(name="comment", file="x.go", before="return 1", after="return 4",
                                 run="^TestCommented$"))
        out, err = io.StringIO(), io.StringIO()
        with contextlib.redirect_stdout(out), contextlib.redirect_stderr(err):
            status = mutate.main(["--root", str(root), "--check", str(table)])
        self.assertEqual(status, 1)
        self.assertNotIn("(real)", err.getvalue())
        self.assertIn("(source): TestInSource is not defined", err.getvalue())
        self.assertIn("(comment): TestCommented is not defined", err.getvalue())
        self.assertIn("2 problems found", err.getvalue())

    def test_check_reports_malformed_tables_with_the_rest(self):
        status, out, err = run("--check", self.table(raw="["), FIXTURE / "caught.json")
        self.assertEqual(status, 1)
        self.assertEqual(out, "")
        self.assertIn("1 problem found", err)

    def test_check_and_list_are_exclusive(self):
        with contextlib.redirect_stderr(io.StringIO()), self.assertRaises(SystemExit) as raised:
            mutate.main(["--check", "--list", str(FIXTURE / "caught.json")])
        self.assertEqual(raised.exception.code, 2)

    def test_list_prints_without_running(self):
        status, out, _ = run("--list", FIXTURE / "caught.json", FIXTURE / "survivor.json")
        self.assertEqual(status, 0)
        self.assertEqual(out.splitlines(), [
            "addition: ./ -run ^TestAdd$ (fixture.go)",
            "greeting: ./ -run ^TestAdd$ (fixture.go)",
        ])

    def test_shards_partition_every_entry_exactly_once(self):
        tables = (FIXTURE / "caught.json", FIXTURE / "survivor.json")
        _, everything, _ = run("--list", *tables)
        for count in (1, 2, 3, 5):
            with self.subTest(count=count):
                listed = []
                for index in range(count):
                    status, out, _ = run("--list", "--shard", "{}/{}".format(index, count), *tables)
                    self.assertEqual(status, 0)
                    listed.extend(out.splitlines())
                self.assertEqual(sorted(listed), sorted(everything.splitlines()))

    def test_a_shard_runs_only_its_own_entries(self):
        tables = (FIXTURE / "caught.json", FIXTURE / "survivor.json")
        status, out, _ = run("--shard", "0/2", *tables)
        self.assertEqual(status, 0)
        self.assertIn("all 1 mutations were caught", out)
        status, _, err = run("--shard", "1/2", *tables)
        self.assertEqual(status, 1)
        self.assertIn("SURVIVED: greeting", err + _)

    def test_adversarial_shard_specs_are_rejected(self):
        for spec in ("2/2", "3/2", "-1/2", "1", "/", "a/b", "0/0", "1/0", " 0/2", "0/2/3", "0x1/2", "", "\u0661/2"):
            with self.subTest(spec=spec):
                with contextlib.redirect_stderr(io.StringIO()), self.assertRaises(SystemExit) as raised:
                    mutate.main(["--list", "--shard", spec, str(FIXTURE / "caught.json")])
                self.assertEqual(raised.exception.code, 2)

    def test_the_copy_leaves_out_workspace_vcs_and_data(self):
        root = Path(self.temporary.name) / "repo"
        for path in ("go.mod", "go.work", "go.work.sum", ".git/HEAD", "data/app.db", "internal/data/keep.go",
                     "cmd/app/main.go", "web/node_modules/x.js", "state.db", "bin/app"):
            (root / path).parent.mkdir(parents=True, exist_ok=True)
            (root / path).write_text("x", encoding="utf-8")
        destination = Path(self.temporary.name) / "copy"
        mutate.copy_tree(root, destination)
        copied = sorted(str(p.relative_to(destination)) for p in destination.rglob("*") if p.is_file())
        self.assertEqual(copied, ["cmd/app/main.go", "go.mod", "internal/data/keep.go"])

    def test_each_job_reuses_its_directory_with_a_fresh_copy(self):
        base = Path(self.temporary.name) / "base"
        runner, seen = mutate.Runner(FIXTURE, base, 1), []

        def mutated_test(checkout, tested):
            seen.append((checkout, (checkout / "litter").exists(), (checkout / tested["file"]).read_text(encoding="utf-8")))
            (checkout / "litter").write_text("left behind", encoding="utf-8")
            return mutate.subprocess.CompletedProcess([], 1, "--- FAIL: x", "")
        with patch.object(mutate, "go_test", side_effect=mutated_test):
            for after in ("return a - b", "return a * b"):
                self.assertTrue(runner.run_entry(entry(after=after))[0])
        self.assertEqual([checkout for checkout, _, _ in seen], [base / "job-0"] * 2)
        self.assertEqual([litter for _, litter, _ in seen], [False, False])
        self.assertIn("return a - b", seen[0][2])
        self.assertNotIn("return a - b", seen[1][2])

    def test_an_unmutated_test_runs_once_for_each_environment(self):
        runner, runs = mutate.Runner(FIXTURE, Path(self.temporary.name) / "base", 2), []
        original = runner.baseline

        def counted(checkout, tested):
            runs.append(tested["run"])
            return original(checkout, tested)
        entries = [entry(), entry(), entry(env={"FIXTURE": "1"}), entry(run="^TestMissing$")]
        with patch.object(runner, "baseline", side_effect=counted):
            results = [runner.run_entry(each) for each in entries]
        self.assertEqual(runs, ["^TestAdd$", "^TestAdd$", "^TestMissing$"])
        self.assertEqual([ok for ok, _ in results], [True, True, True, False])
        self.assertIn("NO TESTS", results[3][1])

    def test_a_test_that_already_fails_proves_nothing(self):
        root = Path(self.temporary.name) / "broken"
        mutate.copy_tree(FIXTURE, root)
        source = root / "fixture.go"
        source.write_text(source.read_text(encoding="utf-8").replace("return a + b", "return a + b + 1"), encoding="utf-8")
        failing = entry(before="return a + b + 1", after="return a - b")
        ok, message = mutate.Runner(root, Path(self.temporary.name) / "one", 1).run_entry(failing)
        self.assertEqual((ok, message.split(":")[0]), (False, "BASELINE FAILED"))
        source.write_text("package fixture\nfunc broken( {", encoding="utf-8")
        ok, message = mutate.Runner(root, Path(self.temporary.name) / "two", 1).run_entry(entry())
        self.assertEqual((ok, message.split(":")[0]), (False, "BASELINE FAILED"))

    def test_a_run_leaves_no_builds_in_the_cache(self):
        original, seen, reused = mutate.stored_builds, [], []

        def watched(output, cache, module):
            # What the first of its kind built is still there for the next.
            reused.append([path.exists() for path in seen[1]] if len(seen) > 1 else [])
            found = original(output, cache, module)
            self.assertTrue(all(path.is_file() for path in found))
            seen.append(found)
            return found
        table = self.table(entry(), entry(name="other", after="return a * b"), entry(name="third", after="return b - a"))
        with patch.object(mutate, "stored_builds", side_effect=watched):
            status, _, _ = run("--jobs", "1", table)
        self.assertEqual(status, 0)
        self.assertEqual(len(seen), 4)  # the unmutated tests, then each mutation
        self.assertTrue(all(seen), "go -x no longer says what it stores")
        self.assertTrue(reused[-1] and all(reused[-1]))
        self.assertEqual([path for path in set().union(*seen) if path.exists()], [])

    def test_a_later_mutation_is_deleted_at_once(self):
        runner = mutate.Runner(FIXTURE, Path(self.temporary.name) / "base", 1)
        self.addCleanup(runner.close)
        with patch.object(mutate, "discard") as discard:
            runner.run_entry(entry())
            discard.assert_not_called()
            runner.run_entry(entry(after="return a * b"))
            self.assertEqual(discard.call_count, 1)
            stored = discard.call_args[0][0]
        self.assertTrue(stored)
        self.assertFalse(stored & runner.kept)
        mutate.discard(stored)

    def test_an_interrupted_run_still_cleans_up(self):
        with patch.object(mutate.Runner, "close") as close, patch.object(mutate.Runner, "run_entry", side_effect=KeyboardInterrupt):
            with self.assertRaises(KeyboardInterrupt):
                run("--jobs", "1", FIXTURE / "caught.json")
        close.assert_called_once_with()

    def test_adversarial_output_never_names_a_file_to_delete(self):
        digest = "ab" + "0" * 62
        good = "/cache/ab/" + digest + "-d"

        def stored(path, package="example.org/app", cache="/cache", module="example.org/app", work="$WORK/b007"):
            output = "/usr/lib/go/pkg/tool/linux_amd64/compile -o $WORK/b007/_pkg_.a -trimpath x -p {} -complete\n".format(package)
            output += "cp {}/_pkg_.a {} # internal\n".format(work, path)
            return mutate.stored_builds(output, Path(cache) if cache else None, module)
        for package in ("example.org/app", "example.org/app/internal/x", "main"):
            self.assertEqual(stored(good, package), {Path(good)}, package)
        spaced = "/my cache/ab/" + digest + "-d"
        self.assertEqual(stored(json.dumps(spaced), cache="/my cache"), {Path(spaced)})
        for package in ("runtime", "net/http", "example.org/application", "example.org/other", "vendor/example.org/app"):
            self.assertEqual(stored(good, package), set(), package)
        for bad in ("/etc/passwd", "/elsewhere/ab/" + digest + "-d", "/cache/../etc/ab/" + digest + "-d", "/cache/x/ab/" + digest + "-d",
                    "/cache/cd/" + digest + "-d", "/cache/ab/" + digest + "-a", "/cache/ab/" + digest[:-1] + "-d", "ab/" + digest + "-d"):
            self.assertEqual(stored(bad), set(), bad)
        self.assertEqual(stored(good, work="$WORK/b008"), set())
        self.assertEqual(stored(good, cache=None), set())
        self.assertEqual(stored(good, module=""), set())
        self.assertEqual(mutate.stored_builds("packagefile example.org/app=" + good + "\n", Path("/cache"), "example.org/app"), set())

    def test_the_module_is_read_from_go_mod(self):
        root = Path(self.temporary.name)
        for text, want in (("// app\nmodule example.org/app // note\n\ngo 1.26\n", "example.org/app"), ('module "example.org/q"\n', "example.org/q"),
                           ("go 1.26\n", "")):
            (root / "go.mod").write_text(text, encoding="utf-8")
            self.assertEqual(mutate.module_path(root), want)

    def test_builds_other_runs_share_stay_in_the_cache(self):
        # A cache of its own makes this run the first to build Go's packages.
        cache = Path(self.temporary.name) / "cache"
        with patch.dict(mutate.os.environ, GOCACHE=str(cache)):
            status, _, _ = run("--jobs", "2", self.table(entry(), entry(name="other", after="return a * b"), entry(name="third", after="return b - a")))
            self.assertEqual(status, 0)
            exports = mutate.execute(["go", "list", "-export", "-deps", "-f", "{{.Export}}", "testing"], FIXTURE, mutate.go_env(entry()))
        self.assertEqual(exports.returncode, 0, exports.stderr)
        self.assertGreater(sum(path.stat().st_size for path in cache.glob("*/*-d")), 1 << 20)
        self.assertEqual([line for line in exports.stdout.split() if not Path(line).is_file()], [])
        self.assertEqual(self.app_builds(cache), [])

    def app_builds(self, cache):
        return [path for path in cache.glob("*/*-d") if path.read_bytes().startswith(b"!<arch>") and b"example.com/fixture" in path.read_bytes()]

    def test_a_build_that_is_already_gone_is_no_error(self):
        directory = Path(self.temporary.name) / "directory"
        directory.mkdir()
        mutate.discard({directory, directory / "missing"})
        self.assertTrue(directory.is_dir())

    def test_a_broken_build_is_reported_without_go_commands(self):
        status, out, _ = run(self.table(entry(after="return missing")))
        self.assertEqual(status, 1)
        self.assertIn("undefined: missing", out)
        for noise in ("mkdir", "packagefile", "$WORK"):
            self.assertNotIn(noise, out)

    def test_go_environment_isolates_the_copy(self):
        env = mutate.go_env(entry())
        self.assertEqual(env["GOWORK"], "off")
        self.assertIn("-mod=mod", env["GOFLAGS"].split())
        self.assertEqual(env["GOPROXY"], "off")


# Each important --check rule, broken on purpose: the tests above must notice.
CHECK_MUTATIONS = (
    ("run patterns must be anchored", 'ONE_TEST.fullmatch(entry["run"])', 'ONE_TEST.search(entry["run"])',
     "test_check_adversarial_run_patterns_are_rejected"),
    ("the named test must exist", 'if match[1] not in cache[directory]:', 'if False:',
     "test_check_lists_every_drifted_entry_and_fails"),
    ("packages stay in the repository", "or not directory.is_relative_to(root)", "",
     "test_check_lists_every_drifted_entry_and_fails"),
    ("only test files define tests", 'directory.glob("*_test.go")', 'directory.glob("*.go")',
     "test_check_ignores_commented_and_non_test_definitions"),
    ("check failures exit non-zero", "        return 1\n    print(\"all {} mutation entries",
     "        return 0\n    print(\"all {} mutation entries", "test_check_lists_every_drifted_entry_and_fails"),
    ("shards keep only their own entries", "if position % count == index]", "if position % count <= index]",
     "test_shards_partition_every_entry_exactly_once"),
    ("shard indexes stay below the count", "if index >= count:", "if index > count:",
     "test_adversarial_shard_specs_are_rejected"),
    ("shards are plain decimal numbers", "SHARD.fullmatch(text)", "SHARD.match(text)",
     "test_adversarial_shard_specs_are_rejected"),
    ("every mutation gets a fresh copy", "                shutil.rmtree(slot)\n            copy_tree(self.root, slot)",
     "                pass\n            shutil.copytree(self.root, slot, dirs_exist_ok=True)", "test_each_job_reuses_its_directory_with_a_fresh_copy"),
    ("the unmutated test must pass", 'if verdict(baseline) != "passed":', "if False:",
     "test_a_test_that_already_fails_proves_nothing"),
    ("unmutated results are kept apart by environment", 'entry["run"], tuple(sorted(entry.get("env", {}).items())))', 'entry["run"])',
     "test_an_unmutated_test_runs_once_for_each_environment"),
    ("a mutation's builds are deleted", "        if not first:\n            discard(stored)", "        if False:\n            discard(stored)",
     "test_a_later_mutation_is_deleted_at_once"),
    ("shared builds last until the run ends", "        if not first:\n", "        if True:\n",
     "test_a_run_leaves_no_builds_in_the_cache"),
    ("the run deletes what it kept", "            discard(self.kept)\n", "", "test_a_run_leaves_no_builds_in_the_cache"),
    ("an interrupted run cleans up", "        finally:\n            pool.shutdown(cancel_futures=True)\n            runner.close()",
     "        except ValueError:\n            pass\n        else:\n            runner.close()", "test_an_interrupted_run_still_cleans_up"),
    ("builds others share are not deleted", 'if package in (module, "main") or package.startswith(module + "/")}', "if True}",
     "test_adversarial_output_never_names_a_file_to_delete"),
    ("only files in the cache are deleted", "if work in own and path.is_relative_to(cache) and CACHED.fullmatch(str(path.relative_to(cache))):", "if work in own:",
     "test_adversarial_output_never_names_a_file_to_delete"),
    ("go's commands stay out of reports", "if MESSAGE.match(line))", "if True)", "test_a_broken_build_is_reported_without_go_commands"),
    ("check runs no tests", "        return check_main(args)\n", "        pass\n",
     "test_check_accepts_tables_that_fit_without_running_tests"),
)


class CheckMutationTest(unittest.TestCase):
    def test_check_mutations_are_caught(self):
        source = (TOOLS / "mutate.py").read_text(encoding="utf-8")
        global mutate
        original = mutate
        self.addCleanup(lambda: globals().__setitem__("mutate", original))
        with tempfile.TemporaryDirectory(prefix="mutate-self-") as temporary:
            for name, before, after, test in CHECK_MUTATIONS:
                with self.subTest(name):
                    self.assertEqual(source.count(before), 1, "anchor drifted")
                    path = Path(temporary) / (name.replace(" ", "_") + ".py")
                    path.write_text(source.replace(before, after, 1), encoding="utf-8")
                    spec = importlib.util.spec_from_file_location("mutate_mutant", path)
                    mutant = importlib.util.module_from_spec(spec)
                    spec.loader.exec_module(mutant)
                    mutate = mutant
                    try:
                        result = unittest.TestResult()
                        with contextlib.redirect_stdout(io.StringIO()), contextlib.redirect_stderr(io.StringIO()):
                            MutateTest(test).run(result)
                    finally:
                        mutate = original
                    self.assertFalse(result.wasSuccessful(), name + " survived " + test)


if __name__ == "__main__":
    unittest.main()

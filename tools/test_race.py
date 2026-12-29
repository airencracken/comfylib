#!/usr/bin/env python3
# SPDX-License-Identifier: AGPL-3.0-or-later
"""Self-test for tools/race.py against small modules made here."""
import contextlib
import io
from pathlib import Path
import random
import subprocess
import sys
import tempfile
import unittest
import unittest.mock

sys.path.insert(0, str(Path(__file__).resolve().parent))

import race  # noqa: E402  (imported after the path is set)

PASSING = """package a
import ("fmt"; "os"; "testing")
func note(name string) { f, _ := os.OpenFile(os.Getenv("NOTES"), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600); fmt.Fprintln(f, name); f.Close() }
func TestOne(t *testing.T) { note(t.Name()); if _, err := os.Stat("a_test.go"); err != nil { t.Fatal("not in the package directory") } }
func TestTwo(t *testing.T) { note(t.Name()) }
func TestTwoMore(t *testing.T) { note(t.Name()) }
func TestÜber(t *testing.T) { note(t.Name()) }
func FuzzSeed(f *testing.F) { f.Add(1); f.Fuzz(func(t *testing.T, n int) { note("FuzzSeed") }) }
func Example_shown() { note("Example_shown"); fmt.Println("x") // Output: x
}
func BenchmarkNever(b *testing.B) { note("BenchmarkNever") }
"""
RACY = """package b
import "testing"
func TestRacy(t *testing.T) { n := 0; done := make(chan bool); go func() { n++; close(done) }(); n++; <-done; _ = n }
"""


class RaceTest(unittest.TestCase):
    def setUp(self):
        temporary = tempfile.TemporaryDirectory(prefix="race-test-")
        self.addCleanup(temporary.cleanup)
        self.root = Path(temporary.name)
        (self.root / "go.mod").write_text("module example.org/fixture\n\ngo 1.26.0\n", encoding="utf-8")
        self.write("a/a_test.go", PASSING.replace("// Output: x\n}", "\n\t// Output: x\n}"))
        self.write("nested/a/other_test.go", "package a\nimport \"testing\"\nfunc TestSameFolderName(t *testing.T) {}\n")
        self.write("plain/plain.go", "package plain\n")

    def write(self, name, text):
        path = self.root / name
        path.parent.mkdir(parents=True, exist_ok=True)
        path.write_text(text, encoding="utf-8")

    def run_race(self, *args):
        """Return (status, output, the tests that ran, sorted)."""
        notes, out = self.root / "notes", io.StringIO()
        notes.unlink(missing_ok=True)
        with unittest.mock.patch.dict(race.os.environ, {"NOTES": str(notes)}), \
                contextlib.redirect_stdout(out), contextlib.redirect_stderr(out):
            status = race.main(["--root", str(self.root), *args])
        ran = sorted(notes.read_text(encoding="utf-8").split()) if notes.exists() else []
        return status, out.getvalue(), ran

    def test_shards_run_every_test_exactly_once(self):
        everything = sorted(["TestOne", "TestTwo", "TestTwoMore", "TestÜber", "FuzzSeed", "Example_shown"])
        status, out, ran = self.run_race()
        self.assertEqual((status, ran), (0, everything), out)
        self.assertIn("shard 0/1: 7 tests", out)
        seen = []
        for index in range(3):
            status, out, ran = self.run_race("--shard", "{}/3".format(index))
            self.assertEqual(status, 0, out)
            seen += ran
        self.assertEqual(sorted(seen), everything)

    def test_groups_partition_names(self):
        source = random.Random(5)
        for _ in range(300):
            names = ["Test{}".format(number) for number in range(source.randrange(40))]
            count, jobs = source.randrange(1, 9), source.randrange(1, 9)
            parts = [race.groups(names, (index, count), jobs) for index in range(count)]
            self.assertEqual(sorted(name for part in parts for group in part for name in group), sorted(names))
            self.assertTrue(all(group for part in parts for group in part), "an empty group would run nothing")
            self.assertTrue(all(len(part) <= jobs for part in parts))

    def test_races_and_failures_fail_the_run(self):
        self.write("b/b_test.go", RACY)
        status, out, _ = self.run_race("./b")
        self.assertEqual(status, 1, out)
        self.assertIn("DATA RACE", out)
        self.write("b/b_test.go", "package b\nimport \"testing\"\nfunc TestBad(t *testing.T) { t.Fatal(\"nope\") }\n")
        status, out, _ = self.run_race()
        self.assertEqual(status, 1)
        self.assertIn("nope", out)

    def test_a_package_that_cannot_build_or_is_missing_fails(self):
        self.assertEqual(self.run_race("./plain")[0], 2)
        self.assertEqual(self.run_race("./missing")[0], 2)
        self.write("b/b_test.go", "package b\nfunc broken( {")
        self.assertEqual(self.run_race()[0], 2)

    def test_adversarial_shards_are_rejected(self):
        for spec in ("1/1", "-1/2", "0/0", "a/b", "1", "", " 0/2", "\u0661/2"):
            with self.subTest(spec=spec), contextlib.redirect_stderr(io.StringIO()), self.assertRaises(SystemExit):
                race.main(["--shard", spec])


class RaceMutationTest(unittest.TestCase):
    def test_deliberate_defects_are_caught(self):
        source = Path(race.__file__).read_text(encoding="utf-8")
        for name, before, after, test in (
                ("every group runs", "for start in range(min(jobs, len(mine)))]", "for start in range(min(jobs, len(mine)) - 1)]", "test_groups_partition_names"),
                ("shards do not overlap", "names[index::count]", "names[index:]", "test_shards_run_every_test_exactly_once"),
                ("the race detector is on", '"-race", ', "", "test_races_and_failures_fail_the_run"),
                ("failures are reported", "return 1 if failures else 0", "return 0", "test_races_and_failures_fail_the_run"),
                ("tests run in their directory", "cwd=directory, env=dict(environment(), PWD=directory), text=True, encoding",
                 "env=environment(), text=True, encoding", "test_shards_run_every_test_exactly_once")):
            with self.subTest(mutation=name), tempfile.TemporaryDirectory() as directory:
                self.assertEqual(source.count(before), 1)
                here, there = Path(race.__file__).parent, Path(directory)
                (there / "mutate.py").write_text((here / "mutate.py").read_text(encoding="utf-8"), encoding="utf-8")
                (there / "test_race.py").write_text(Path(__file__).read_text(encoding="utf-8"), encoding="utf-8")
                (there / "race.py").write_text(source.replace(before, after), encoding="utf-8")
                result = subprocess.run([sys.executable, "-B", "test_race.py", "RaceTest." + test], cwd=directory,
                                        capture_output=True, text=True, check=False)
                self.assertNotEqual(result.returncode, 0, "survived: " + name)
                self.assertIn("FAIL:", result.stderr, result.stderr)


if __name__ == "__main__":
    unittest.main()

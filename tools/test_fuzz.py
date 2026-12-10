#!/usr/bin/env python3
# SPDX-License-Identifier: AGPL-3.0-or-later
"""Tests for fuzz.sh, run against a fake go command that records each call."""
import os
from pathlib import Path
import subprocess
import tempfile
import unittest

FUZZ = Path(__file__).resolve().parent / "fuzz.sh"

# A stand-in for go: two packages with three fuzz targets and a plain test
# between them. Each fuzz run is appended to $FUZZ_LOG; FAIL_TARGET fails one.
FAKE_GO = r"""#!/bin/sh
case $1 in
	test)
		if [ "$2" = -list ]; then
			[ "$4" = ./... ] || exit 1
			printf 'FuzzOne\nTestPlain\nFuzzTwo\nok  \texample/a\t0.01s\n'
			printf '?   \texample/none\t[no test files]\n'
			printf 'FuzzThree\nok  \texample/b\t(cached)\n'
			exit 0
		fi
		printf '%s %s %s\n' "$8" "$5" "$7" >> "$FUZZ_LOG"
		[ "$5" != "^$FAIL_TARGET\$" ]
		;;
esac
"""

ALL = ["example/a ^FuzzOne$ 3s", "example/a ^FuzzTwo$ 3s", "example/b ^FuzzThree$ 3s"]


class FuzzScriptTest(unittest.TestCase):
    def setUp(self):
        self.temporary = tempfile.TemporaryDirectory(prefix="fuzz-test-")
        self.addCleanup(self.temporary.cleanup)
        directory = Path(self.temporary.name)
        go = directory / "go"
        go.write_text(FAKE_GO, encoding="utf-8")
        go.chmod(0o755)
        self.log = directory / "fuzz.log"
        self.env = dict(os.environ, PATH=str(directory) + os.pathsep + os.environ["PATH"],
                        FUZZ_LOG=str(self.log), FAIL_TARGET="")

    def fuzz(self, *args, **env):
        self.log.write_text("", encoding="utf-8")
        result = subprocess.run(["sh", str(FUZZ), *args], env=dict(self.env, **env), text=True,
                                capture_output=True, check=False)
        return result, self.log.read_text(encoding="utf-8").splitlines()

    def test_without_a_shard_every_target_runs_for_the_full_time(self):
        result, ran = self.fuzz("3s")
        self.assertEqual(result.returncode, 0, result.stderr)
        self.assertEqual(ran, ALL)
        self.assertIn("3 of 3 fuzz targets passed in shard 0/1", result.stdout)

    def test_shards_together_run_every_target_exactly_once(self):
        for count in (1, 2, 3, 4):
            with self.subTest(count=count):
                ran = []
                for index in range(count):
                    result, part = self.fuzz("3s", "{}/{}".format(index, count))
                    self.assertEqual(result.returncode, 0, result.stderr)
                    ran.extend(part)
                self.assertEqual(sorted(ran), sorted(ALL))

    def test_a_failing_target_fails_its_shard(self):
        result, _ = self.fuzz("3s", "1/2", FAIL_TARGET="FuzzTwo")
        self.assertNotEqual(result.returncode, 0)
        result, _ = self.fuzz("3s", "0/2", FAIL_TARGET="FuzzTwo")
        self.assertEqual(result.returncode, 0, result.stderr)

    def test_adversarial_shards_are_refused_before_fuzzing(self):
        for shard in ("1/1", "2/1", "-1/2", "1", "/", "/2", "1/", "a/b", "0/0", "00/2", "0/02", "0/2/3",
                      " 0/2", "0/2 ", "0x1/2", "١/2", "1/99999", "$(id)/2", "*/2"):
            with self.subTest(shard=shard):
                result, ran = self.fuzz("3s", shard)
                self.assertEqual(result.returncode, 2, result.stdout + result.stderr)
                self.assertEqual(ran, [])


if __name__ == "__main__":
    unittest.main()

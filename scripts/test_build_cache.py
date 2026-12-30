"""Tests of .github/scripts/build-cache.sh with the real go: a cache nobody used for weeks
outlives the first command of a job, and what the job leaves unused goes at its end.

Run: python3 -m unittest discover -s scripts -p 'test_build_cache.py'
"""
from __future__ import annotations

import os
import subprocess
import tempfile
import time
import unittest
from pathlib import Path

SCRIPT = Path(__file__).resolve().parents[1] / ".github/scripts/build-cache.sh"
WEEKS = 20 * 24 * 3600


class BuildCacheTests(unittest.TestCase):
    def setUp(self):
        tmp = tempfile.TemporaryDirectory()
        self.addCleanup(tmp.cleanup)
        self.tmp = Path(tmp.name)
        self.cache, self.lint = self.tmp / "go", self.tmp / "lint"
        self.env = os.environ | {"GOCACHE": str(self.cache), "GOLANGCI_LINT_CACHE": str(self.lint),
                                 "GOFLAGS": "-mod=mod", "GOTOOLCHAIN": "local", "GOWORK": "off", "GO111MODULE": "on"}
        # Two packages that import nothing: each is one compilation.
        for name in ("tool", "tests"):
            (self.tmp / "src" / name).mkdir(parents=True)
            (self.tmp / "src" / name / "a.go").write_text(f"package {name}\n\nfunc F() int {{ return {len(name)} }}\n")
        (self.tmp / "src/go.mod").write_text("module example.com/m\n\ngo 1.21\n")

    def build(self, package: str) -> bool:
        """Builds it; whether it had to be compiled."""
        done = subprocess.run(["go", "build", "-x", f"./{package}"], cwd=self.tmp / "src", env=self.env,
                              capture_output=True, text=True)
        self.assertEqual(done.returncode, 0, done.stderr)
        return "/compile" in done.stderr

    def run_script(self, *args) -> subprocess.CompletedProcess:
        return subprocess.run([str(SCRIPT), *args], env=self.env, capture_output=True, text=True)

    def entries(self, cache: Path) -> list[Path]:
        return [path for path in cache.glob("*/*") if path.is_file()]

    def weeks_pass(self, seconds: float = WEEKS) -> None:
        then = time.time() - seconds
        for path in (*self.entries(self.cache), *self.entries(self.lint)):
            os.utime(path, (then, then))
        for cache in (self.cache, self.lint):
            if (cache / "trim.txt").exists():
                (cache / "trim.txt").write_text(str(int(then)))

    def test_go_itself_clears_an_old_cache_after_the_first_command(self):
        # The behavior the script is for: when Go changes it, the script can go.
        self.assertTrue(self.build("tool") and self.build("tests"))
        self.assertFalse(self.build("tests"))
        self.weeks_pass()
        self.build("tool")
        self.assertTrue(self.build("tests"))

    def test_kept_it_serves_the_whole_job(self):
        self.build("tool"), self.build("tests")
        self.weeks_pass()
        self.assertEqual(self.run_script("keep").returncode, 0)
        self.assertFalse(self.build("tool"))
        self.assertFalse(self.build("tests"))

    def test_trimmed_it_holds_what_the_job_used(self):
        self.build("tool"), self.build("tests")
        (self.lint / "ab").mkdir(parents=True)
        (self.lint / "ab/of-a-dependency-d").write_text("")
        self.weeks_pass()
        self.run_script("keep")
        self.build("tests")
        self.assertEqual(self.run_script("trim").returncode, 0)
        self.assertFalse(self.build("tests"))
        self.assertTrue(self.build("tool"))
        self.assertTrue((self.cache / "trim.txt").exists())
        # golangci-lint reads what it knows of a dependency only after a change.
        self.assertEqual([path.name for path in self.entries(self.lint)], ["of-a-dependency-d"])

    def test_what_another_job_used_days_ago_stays(self):
        self.build("tool")
        self.weeks_pass(3 * 24 * 3600)
        self.run_script("keep"), self.run_script("trim")
        self.assertFalse(self.build("tool"))

    def test_a_first_run_has_no_cache_yet(self):
        self.assertEqual(self.run_script("trim").returncode, 0)
        self.assertEqual(self.run_script("keep").returncode, 0)
        self.assertTrue(self.build("tool"))
        self.assertEqual(self.run_script().returncode, 2)


if __name__ == "__main__":
    unittest.main()

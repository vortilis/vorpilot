"""Tests of scripts/release-notes: a release's notes from CHANGELOG.md.

Run: python3 -m unittest discover -s scripts -p 'test_release_notes.py'
"""
from __future__ import annotations

import subprocess
import sys
import tempfile
import unittest
from pathlib import Path

SCRIPT = Path(__file__).resolve().parent / "release-notes"

CHANGELOG = """# Changelog

Intro text.

## [Unreleased]

### Desktop — added

- Not released yet.

## [0.9.2] - 2026-12-10

### Server CE — fixed

- CE fix in 0.9.2.

### Desktop — fixed

- Desktop fix in 0.9.2.

## [0.9.1] - 2026-12-01

### Server CE — changed

- CE only in 0.9.1.

### Desktop and Server CE — changed

- Shared change in 0.9.1.

## [0.9.0] - 2026-11-25

### Desktop — added

- First Desktop entry.

## [0.8.9] - 2026-11-20

## [0.8.8] - 2026-11-19

### Server CE — fixed

- CE only.
"""


class ReleaseNotesTests(unittest.TestCase):
    def setUp(self) -> None:
        self.dir = tempfile.TemporaryDirectory()
        self.changelog = Path(self.dir.name) / "CHANGELOG.md"
        self.changelog.write_text(CHANGELOG, encoding="utf-8")

    def tearDown(self) -> None:
        self.dir.cleanup()

    def run_notes(self, *args: str) -> subprocess.CompletedProcess[str]:
        return subprocess.run([sys.executable, str(SCRIPT), *args, "--changelog", str(self.changelog)],
                              capture_output=True, text=True, check=False)

    def test_ce_is_the_whole_section_without_its_heading(self) -> None:
        result = self.run_notes("ce", "0.9.2")
        self.assertEqual(result.returncode, 0, result.stderr)
        self.assertEqual(result.stdout,
                         "### Server CE — fixed\n\n- CE fix in 0.9.2.\n\n### Desktop — fixed\n\n- Desktop fix in 0.9.2.\n")

    def test_a_missing_or_empty_section_is_an_error_in_every_mode(self) -> None:
        for version, state in (("0.9.3", "is missing"), ("0.8.9", "is empty")):
            for mode in ("ce", "check"):
                with self.subTest(version=version, mode=mode):
                    result = self.run_notes(mode, version)
                    self.assertEqual(result.returncode, 1)
                    self.assertIn(state, result.stderr)
        self.assertEqual(self.run_notes("check", "0.9.2").returncode, 0)

    def test_unreleased_never_counts(self) -> None:
        self.assertNotIn("Not released yet", self.run_notes("ce", "0.9.2").stdout)

    def write(self, text: str) -> None:
        self.changelog.write_text(text, encoding="utf-8")

    def test_an_unknown_subsection_is_refused_in_every_mode(self) -> None:
        # "Server and Desktop" (the older wording) would drop out of the Desktop notes.
        self.write("## [1.0.0] - 2026-12-01\n\n### Server and Desktop — fixed\n\n- Shared fix.\n")
        for mode in ("ce", "check"):
            with self.subTest(mode=mode):
                result = self.run_notes(mode, "1.0.0")
                self.assertEqual(result.returncode, 1)
                self.assertIn("### Server and Desktop — fixed", result.stderr)

    def test_a_section_of_headings_alone_is_empty(self) -> None:
        self.write("## [1.0.0] - 2026-12-01\n\n### Desktop — fixed\n\n")
        result = self.run_notes("check", "1.0.0")
        self.assertEqual(result.returncode, 1)
        self.assertIn("is empty", result.stderr)

    def test_headings_inside_code_blocks_are_text(self) -> None:
        self.write("## [1.0.0] - 2026-12-01\n\n### Desktop — changed\n\n- Run:\n\n  ```\n  ## not a heading\n"
                   "  ### nor this\n  ```\n\n## [0.9.0] - 2026-11-25\n\n### Desktop — added\n\n- Old.\n")
        result = self.run_notes("ce", "1.0.0")
        self.assertEqual(result.returncode, 0, result.stderr)
        self.assertIn("## not a heading", result.stdout)
        self.assertNotIn("Old.", result.stdout)


if __name__ == "__main__":
    unittest.main()

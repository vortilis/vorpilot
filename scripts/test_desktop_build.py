"""Tests of the Desktop app's release build (build/desktop/, .github/workflows/desktop.yml).

The builder images must carry the Go and Wails of scripts/go-toolchain: their
names carry no version, so a drift would build a release with another Go (and
build.sh refuses such an image at run time). The workflow builds unsigned files
and attests each; it must stay without secrets and publications, run only for
this repository's release branches or by hand, and pin every action by commit.
Read as text: the test needs nothing beyond the standard library.
"""

from __future__ import annotations

import re
import subprocess
import unittest
from pathlib import Path

ROOT = Path(__file__).resolve().parents[1]
WORKFLOW = ROOT / ".github/workflows/desktop.yml"
DOCKERFILES = [
    ROOT / "build/desktop/linux/Dockerfile.amd64",
    ROOT / "build/desktop/linux/Dockerfile.arm64",
    ROOT / "build/desktop/windows/Dockerfile.amd64",
]
# makensis alone, for repacking the installer around the signed exe.
NSIS = ROOT / "build/desktop/windows/Dockerfile.nsis"


def one(pattern: str, text: str) -> str:
    found = re.findall(pattern, text, re.M)
    if len(found) != 1:
        raise AssertionError(f"expected one match of {pattern!r}, found {found}")
    return found[0]


def job(name: str) -> str:
    """The text of one job of the workflow, up to the next job."""
    text = WORKFLOW.read_text()
    start = text.index(f"\n  {name}:\n")
    following = re.search(r"\n  [a-z][a-z-]*:\n", text[start + 1:])
    return text[start:start + 1 + following.start()] if following else text[start:]


class BuilderImageTests(unittest.TestCase):
    def test_builders_carry_the_pinned_go_and_wails(self):
        out = subprocess.run([str(ROOT / "scripts/go-toolchain"), "versions"], capture_output=True, text=True,
                             check=True).stdout
        pins = dict(line.split("=", 1) for line in out.split())
        for dockerfile in DOCKERFILES:
            with self.subTest(dockerfile=dockerfile.relative_to(ROOT)):
                text = dockerfile.read_text()
                self.assertEqual("go" + one(r"^ARG GO_VERSION=(\S+)$", text), pins["go"])
                self.assertEqual(one(r"^ARG WAILS_VERSION=(\S+)$", text), pins["wails"])
                # The Desktop ships unobfuscated: no instruction installs garble.
                instructions = [line for line in text.splitlines() if not line.lstrip().startswith("#")]
                self.assertFalse([line for line in instructions if "garble" in line])

    def test_builders_start_from_a_base_pinned_by_digest(self):
        for dockerfile in DOCKERFILES + [NSIS]:
            with self.subTest(dockerfile=dockerfile.relative_to(ROOT)):
                self.assertRegex(one(r"^FROM (.+)$", dockerfile.read_text()), r"@sha256:[0-9a-f]{64}$")

    def test_the_repack_image_has_the_windows_builders_nsis(self):
        # The same base digest and Debian package: the installer repacked around
        # the signed exe is what the build's own makensis made.
        windows = (ROOT / "build/desktop/windows/Dockerfile.amd64").read_text()
        nsis = NSIS.read_text()
        self.assertEqual(one(r"^FROM (?:--platform=\S+ )?(\S+)$", nsis), one(r"^FROM (?:--platform=\S+ )?(\S+)$", windows))
        self.assertRegex(windows, r"(?m)^\s+nsis \\$")
        self.assertIn("install -y --no-install-recommends nsis", nsis)

    def test_build_scripts_get_no_secrets(self):
        for script in ("linux", "windows"):
            text = (ROOT / f"build/desktop/{script}/build.sh").read_text()
            with self.subTest(script=script):
                self.assertNotRegex(text, r"(?i)(token|secret|password)=")


class WorkflowTests(unittest.TestCase):
    def setUp(self):
        self.text = WORKFLOW.read_text()

    def test_runs_for_release_branches_and_by_hand_only(self):
        on = self.text[self.text.index("\non:\n"):self.text.index("\npermissions:")]
        self.assertIn('branches: ["release/v*"]', on)
        self.assertIn("workflow_dispatch:", on)
        self.assertNotIn("pull_request", on)
        self.assertNotIn("tags:", on)
        # Another forge runs nothing.
        self.assertIn("if: github.server_url == 'https://github.com'", job("meta"))

    def test_holds_no_secret_and_publishes_nothing(self):
        self.assertNotIn("secrets.", self.text)
        self.assertRegex(self.text, r"(?m)^permissions: \{\}$")
        for forbidden in ("contents: write", "packages: write", "gh release", "docker push", "cosign"):
            self.assertNotIn(forbidden, self.text)

    def test_builds_upload_with_read_access_only(self):
        # The builds run third-party code (npm): no OIDC token, no write access.
        for name in ("darwin", "linux", "windows"):
            text = job(name)
            with self.subTest(job=name):
                self.assertIn("contents: read", text)
                self.assertNotIn("id-token", text)
                self.assertNotIn("attestations", text)
                self.assertRegex(text, r"upload-artifact@[0-9a-f]{40}")
                self.assertIn("if-no-files-found: error", text)

    def test_a_job_that_runs_nothing_of_the_repository_attests_every_file(self):
        text = job("attest")
        self.assertIn("needs: [meta, darwin, linux, windows]", text)
        self.assertIn("id-token: write", text)
        self.assertIn("attestations: write", text)
        self.assertNotIn("contents:", text)
        self.assertNotIn("checkout", text)
        self.assertNotRegex(text, r"(?m)^\s+run:")
        self.assertIn("pattern: desktop-*", text)
        self.assertEqual(text.count("subject-path: files/*/*"), 2, "the attestation and its second attempt")

    def test_darwin_builds_both_architectures_with_their_platform(self):
        text = job("darwin")
        self.assertIn("runs-on: macos-15", text)
        self.assertIn("arch: [arm64, amd64]", text)
        self.assertIn('make desktop PLATFORM="darwin/$ARCH"', text)
        self.assertIn('vorpilot-darwin-$ARCH.app.zip', text)

    def test_windows_ships_the_rendered_nsis_sources(self):
        text = job("windows")
        self.assertIn("vorpilot-windows-amd64-nsis.tar.gz .nsis-amd64", text)

    def test_linux_and_windows_build_in_the_pinned_builders(self):
        for name, script in (("linux", "linux"), ("windows", "windows")):
            text = job(name)
            with self.subTest(job=name):
                self.assertIn(f"-f build/desktop/{script}/Dockerfile.amd64", text)
                self.assertIn(f"build/desktop/{script}/build.sh:/build.sh:ro", text)
                self.assertIn("EXPECT_GO=", text)
                self.assertIn("EXPECT_WAILS=", text)

    def test_every_action_is_pinned_by_commit(self):
        for action in re.findall(r"uses: (\S+)", self.text):
            with self.subTest(action=action):
                self.assertRegex(action, r"^[\w.-]+/[\w.-]+@[0-9a-f]{40}$")


if __name__ == "__main__":
    unittest.main()

"""Tests of the Desktop app's release build (build/desktop/, .github/workflows/desktop.yml).

The builder images must carry the Go and Wails of scripts/go-toolchain: their
names carry no version, so a drift would build a release with another Go (and
build.sh refuses such an image at run time). The workflow builds unsigned files
and attests each; it must stay without secrets and publications, run only for
this repository's release branches or by hand, and pin every action by commit.
The Windows installer installs for one user and must remove no more than it put.
Read as text: the test needs nothing beyond the standard library.
"""

from __future__ import annotations

import hashlib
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
INSTALLER = ROOT / "desktop/build/windows/installer"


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


class WindowsInstallerTests(unittest.TestCase):
    """project.nsi, without its comments: what it must keep is easy to lose when
    the file is taken anew from Wails' template."""

    def setUp(self):
        lines = (INSTALLER / "project.nsi").read_text().splitlines()
        self.script = "\n".join(line for line in lines if not line.lstrip().startswith("#"))

    def test_the_uninstall_entry_is_the_users(self):
        # An installer without administrator rights cannot write HKLM, and NSIS
        # says nothing when it fails. Both before the include that reads them.
        head = self.script[:self.script.index('!include "wails_tools.nsh"')]
        self.assertIn('!define REQUEST_EXECUTION_LEVEL "user"', head)
        self.assertIn('!define WAILS_INSTALL_SCOPE "user"', head)

        self.assertIn("!insertmacro wails.writeUninstaller", self.block("Section"))
        # An entry of an administrator's install goes, the next version finds the folder.
        for section in ("Section", 'Section "uninstall"'):
            self.assertIn("!insertmacro deleteMachineEntry", self.block(section))
        self.assertIn('InstallDirRegKey HKCU "${UNINST_KEY}" "UninstallString"', self.script)

    def block(self, start: str) -> str:
        """The instructions from a line up to the end of its block, one space
        between words, so that what is compared is what makensis runs."""
        lines = [" ".join(line.split()) for line in self.script.splitlines()]
        begin = lines.index(start)
        end = {"Function": "FunctionEnd", "Section": "SectionEnd", "!macro": "!macroend"}[start.split()[0]]
        return "\n".join(line for line in lines[begin + 1:lines.index(end, begin)] if line)

    def test_uninstalling_removes_only_the_apps_own_files(self):
        self.assertEqual(re.findall(r"RMDir\s+/r\s+(.+)", self.script), ['"$AppData\\${PRODUCT_EXECUTABLE}" # Remove the WebView2 DataPath'])
        section = self.block('Section "uninstall"')
        # The app first; while it cannot be deleted everything else stays.
        app = section.index('ClearErrors\nDelete "$INSTDIR\\${PRODUCT_EXECUTABLE}"\n${If} ${Errors}\nSetErrorLevel 1\nAbort ')
        for later in ("RMDir /r ", 'Delete "$INSTDIR\\${PRODUCT_EXECUTABLE}.old"', 'Delete "$INSTDIR\\uninstall.exe"',
                      'RMDir "$INSTDIR"', "!insertmacro wails.deleteUninstaller"):
            self.assertGreater(section.index(later), app, later)

    def test_nothing_happens_while_the_app_runs(self):
        # NSIS clears the error flag when it is read: one reading, kept in $1.
        self.assertEqual(self.block("!macro checkNotRunning FILE"), "\n".join([
            '${If} ${FileExists} "${FILE}"', "ClearErrors", 'FileOpen $0 "${FILE}" a',
            "${If} ${Errors}", 'StrCpy $1 "running"', "${Else}", "FileClose $0", "${EndIf}", "${EndIf}"]))
        self.assertRegex(self.block("!macro stopWhileRunning"), "^" + r"\n".join([
            r"\$\{Do\}", r'StrCpy \$1 ""', r'!insertmacro checkNotRunning "\$INSTDIR\\\$\{PRODUCT_EXECUTABLE\}"',
            r'!insertmacro checkNotRunning "\$INSTDIR\\\$\{PRODUCT_EXECUTABLE\}\.old"', r'\$\{If\} \$1 == ""',
            r"\$\{ExitDo\}", r"\$\{EndIf\}", r"MessageBox .* /SD IDCANCEL IDRETRY \+3", "SetErrorLevel 1", "Quit",
            r"\$\{Loop\}"]) + "$")
        self.assertEqual(self.block("Function un.onInit"), "!insertmacro stopWhileRunning")
        install = self.block("Section")
        self.assertLess(install.index("!insertmacro stopWhileRunning"), install.index("!insertmacro installWebView2"))
        self.assertRegex(install, r"SetOutPath \$INSTDIR\n!insertmacro wails\.files\n")

    def test_packs_our_webview2_bootstrapper_and_not_wails(self):
        self.assertIn('File "webview2\\MicrosoftEdgeWebview2Setup.exe"', self.script)
        self.assertNotIn("wails.webview2runtime", self.script)
        digest, name = (INSTALLER / "webview2/SHA256SUMS").read_text().split()
        self.assertEqual(hashlib.sha256((INSTALLER / "webview2" / name).read_bytes()).hexdigest(), digest,
                         "refresh both with make webview2-setup")

    def test_the_build_exports_what_the_repack_needs(self):
        build = (ROOT / "build/desktop/windows/build.sh").read_text()
        for packed in ("project.nsi", "wails_tools.nsh", "webview2/MicrosoftEdgeWebview2Setup.exe"):
            self.assertIn(f"/build/windows/installer/{packed}", build)
        for define in ("UNINSTALLER_EXPORT", "UNINSTALLER_SIGNED"):
            # "= 0" stops makensis when the copy fails.
            self.assertRegex(self.script, rf"!ifdef {define}\n\s+!uninstfinalize 'cp .*{define}.*' = 0\n!endif")

    def test_the_build_stamps_the_version_before_wails_reads_it(self):
        build = (ROOT / "build/desktop/windows/build.sh").read_text()
        self.assertLess(build.index("project.info.productVersion = "), build.index("\n  wails build "))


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

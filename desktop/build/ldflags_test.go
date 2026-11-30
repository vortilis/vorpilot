// ldflags_test.go pins what desktop/build/ldflags.sh gives each target: a macOS
// build carries its architecture's fixed Mach-O UUID (-B, exactly 32 hex digits,
// the same value the `uuid` mode prints for the Makefile's check), Linux and
// Windows builds carry none, and a universal macOS build is refused. The script
// is the one source of the Desktop app's linker flags, so a slip here would reach
// every build at once.
package build_test

import (
	"os"
	"os/exec"
	"regexp"
	"strings"
	"testing"
)

// runLdflags runs ./ldflags.sh with env added to a minimal environment; args go
// to the script. It returns stdout and whether the script succeeded.
func runLdflags(t *testing.T, env []string, args ...string) (string, bool) {
	t.Helper()
	bash, err := exec.LookPath("bash")
	if err != nil {
		t.Skip("bash not available")
	}
	cmd := exec.Command(bash, append([]string{"ldflags.sh"}, args...)...)
	cmd.Env = append([]string{"PATH=" + os.Getenv("PATH")}, env...)
	out, err := cmd.Output()
	return strings.TrimSpace(string(out)), err == nil
}

var bFlag = regexp.MustCompile(`(?:^| )-B 0x([0-9a-f]+)(?: |$)`)

// uuidHex is the UUID as -B takes it: dashes dropped, lower case.
func uuidHex(uuid string) string {
	return strings.ToLower(strings.ReplaceAll(uuid, "-", ""))
}

func TestLdflagsMacOSUUIDPerArch(t *testing.T) {
	seen := map[string]string{}
	for _, arch := range []string{"arm64", "amd64"} {
		for _, mode := range []string{"release", "debug", "dev"} {
			flags, ok := runLdflags(t, []string{"VERSION=1.2.3", "BUILD_MODE=" + mode, "TARGET_OS=darwin", "TARGET_ARCH=" + arch})
			if !ok {
				t.Fatalf("%s/%s: ldflags.sh failed", arch, mode)
			}
			m := bFlag.FindStringSubmatch(flags)
			if m == nil {
				t.Fatalf("%s/%s: no -B in %q", arch, mode, flags)
			}
			if len(m[1]) != 32 {
				t.Fatalf("%s/%s: -B has %d hex digits, want 32 (a shorter one is zero-padded)", arch, mode, len(m[1]))
			}
			if prev, ok := seen[arch]; ok && prev != m[1] {
				t.Fatalf("%s: mode %s gives -B %s, another mode %s — one UUID for every build", arch, mode, m[1], prev)
			}
			seen[arch] = m[1]
		}
		uuid, ok := runLdflags(t, []string{"TARGET_ARCH=" + arch}, "uuid")
		if !ok {
			t.Fatalf("%s: ldflags.sh uuid failed", arch)
		}
		if !regexp.MustCompile(`^[0-9A-F]{8}-[0-9A-F]{4}-[0-9A-F]{4}-[0-9A-F]{4}-[0-9A-F]{12}$`).MatchString(uuid) {
			t.Fatalf("%s: uuid mode prints %q, not dwarfdump's form", arch, uuid)
		}
		if uuidHex(uuid) != seen[arch] {
			t.Fatalf("%s: uuid mode %s does not match -B %s", arch, uuid, seen[arch])
		}
	}
	if seen["arm64"] == seen["amd64"] {
		t.Fatal("arm64 and amd64 share a Mach-O UUID; each architecture needs its own")
	}
}

func TestLdflagsNoUUIDOutsideMacOS(t *testing.T) {
	for _, target := range [][]string{
		{},
		{"TARGET_OS=linux", "TARGET_ARCH=amd64"},
		{"TARGET_OS=linux", "TARGET_ARCH=arm64"},
		{"TARGET_OS=windows", "TARGET_ARCH=amd64"},
	} {
		flags, ok := runLdflags(t, append([]string{"VERSION=1.2.3", "BUILD_MODE=release"}, target...))
		if !ok {
			t.Fatalf("%v: ldflags.sh failed", target)
		}
		if bFlag.MatchString(flags) {
			t.Fatalf("%v: -B outside macOS: %q", target, flags)
		}
		if !strings.Contains(flags, "-X main.version=1.2.3") {
			t.Fatalf("%v: no version stamp in %q", target, flags)
		}
	}
}

func TestLdflagsRefusesBadMacOSTargets(t *testing.T) {
	for _, arch := range []string{"universal", "", "386"} {
		if flags, ok := runLdflags(t, []string{"VERSION=1.2.3", "TARGET_OS=darwin", "TARGET_ARCH=" + arch}); ok {
			t.Fatalf("darwin/%q: accepted, flags %q", arch, flags)
		}
		if uuid, ok := runLdflags(t, []string{"TARGET_ARCH=" + arch}, "uuid"); ok {
			t.Fatalf("uuid for %q: accepted, printed %q", arch, uuid)
		}
	}
}

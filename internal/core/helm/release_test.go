// release_test.go pins the record decoder: gzip and plain records, damaged
// base64, gzip and JSON, the size limit, Helm's empty timestamps, the README
// kept from the chart's files (odd files never fail the record), and when an
// in-flight record's operation started.
package helm

import (
	"bytes"
	"compress/gzip"
	"encoding/base64"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"
)

// encodeRecord encodes v as Helm stores it: base64(gzip(JSON)), or
// base64(JSON) when plain.
func encodeRecord(t *testing.T, v any, plain bool) []byte {
	t.Helper()
	raw, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	if !plain {
		var buf bytes.Buffer
		gz := gzip.NewWriter(&buf)
		if _, err := gz.Write(raw); err != nil {
			t.Fatal(err)
		}
		if err := gz.Close(); err != nil {
			t.Fatal(err)
		}
		raw = buf.Bytes()
	}
	return []byte(base64.StdEncoding.EncodeToString(raw))
}

func sampleRecord() map[string]any {
	return map[string]any{
		"name":      "web",
		"namespace": "apps",
		"version":   3,
		"info": map[string]any{
			"first_deployed": "2026-11-01T10:00:00.123456+01:00",
			"last_deployed":  "2026-11-02T10:00:00Z",
			"description":    "Upgrade complete",
			"status":         "deployed",
			"notes":          "Thanks",
		},
		"chart": map[string]any{
			"metadata": map[string]any{
				"name": "web", "version": "1.2.3", "appVersion": "2.0",
				"dependencies": []any{map[string]any{"name": "redis", "alias": "cache", "version": "~18", "repository": "oci://r", "enabled": true}},
			},
			"values":    map[string]any{"replicas": 1, "cache": map[string]any{"enabled": true}},
			"templates": []any{map[string]any{"name": "templates/x.yaml", "data": "aGVsbG8="}},
		},
		"config":   map[string]any{"replicas": 3},
		"manifest": "---\n# Source: web/templates/svc.yaml\napiVersion: v1\nkind: Service\nmetadata:\n  name: web\n",
		"hooks": []any{map[string]any{
			"name": "migrate", "kind": "Job", "path": "web/templates/job.yaml", "events": []any{"pre-upgrade"},
			"last_run": map[string]any{"started_at": "", "completed_at": "", "phase": "Unknown"},
		}},
	}
}

func TestDecode_GzipAndPlain(t *testing.T) {
	for _, plain := range []bool{false, true} {
		release, err := Decode(encodeRecord(t, sampleRecord(), plain), 0)
		if err != nil {
			t.Fatalf("plain=%v: %v", plain, err)
		}
		if release.Name != "web" || release.Version != 3 || release.Info.Status != "deployed" {
			t.Fatalf("plain=%v: %+v", plain, release)
		}
		if release.Chart.Metadata.Version != "1.2.3" || release.Chart.Metadata.Dependencies[0].ValuesKey() != "cache" {
			t.Fatalf("plain=%v: chart %+v", plain, release.Chart.Metadata)
		}
		if release.Info.FirstDeployed.IsZero() || !release.Hooks[0].LastRun.StartedAt.IsZero() {
			t.Fatalf("plain=%v: times %v / %v", plain, release.Info.FirstDeployed, release.Hooks[0].LastRun.StartedAt)
		}
	}
}

// InFlight: a pending-* record started at its last deploy, an uninstalling one
// at its deletion (the last deploy is the old one), anything else is settled.
func TestInFlight(t *testing.T) {
	cases := []struct {
		status      string
		wantFlight  bool
		wantStarted string
	}{
		{"pending-upgrade", true, "2026-11-02T10:00:00Z"},
		{"pending-rollback", true, "2026-11-02T10:00:00Z"},
		{"pending-install", true, "2026-11-02T10:00:00Z"},
		{"uninstalling", true, "2026-11-03T08:30:00Z"},
		{"deployed", false, ""},
		{"failed", false, ""},
		{"superseded", false, ""},
	}
	for _, tc := range cases {
		record := sampleRecord()
		info := record["info"].(map[string]any)
		info["status"] = tc.status
		info["deleted"] = "2026-11-03T08:30:00Z"
		release, err := Decode(encodeRecord(t, record, true), 0)
		if err != nil {
			t.Fatal(err)
		}
		started, inFlight := release.InFlight()
		if inFlight != tc.wantFlight {
			t.Errorf("%s: in flight %v, want %v", tc.status, inFlight, tc.wantFlight)
			continue
		}
		if !tc.wantFlight {
			continue
		}
		if got := started.UTC().Format("2006-01-02T15:04:05Z"); got != tc.wantStarted {
			t.Errorf("%s: started %s, want %s", tc.status, got, tc.wantStarted)
		}
	}
}

// LastHookStart: the latest recorded hook start at or after since; an earlier
// run (a rollback copies the old revision's hooks) does not count.
func TestLastHookStart(t *testing.T) {
	record := sampleRecord()
	record["hooks"] = []any{
		map[string]any{"name": "old", "last_run": map[string]any{"started_at": "2026-11-01T09:00:00Z"}},
		map[string]any{"name": "pre", "last_run": map[string]any{"started_at": "2026-11-02T10:01:00Z"}},
		map[string]any{"name": "post", "last_run": map[string]any{"started_at": "2026-11-02T10:04:00Z"}},
		map[string]any{"name": "never", "last_run": map[string]any{"started_at": ""}},
	}
	release, err := Decode(encodeRecord(t, record, true), 0)
	if err != nil {
		t.Fatal(err)
	}
	since := release.Info.LastDeployed.Time // 2026-11-02T10:00:00Z
	if got := release.LastHookStart(since).UTC().Format("15:04"); got != "10:04" {
		t.Errorf("latest hook start since the operation began = %s, want 10:04", got)
	}
	if got := release.LastHookStart(since.Add(time.Hour)); !got.IsZero() {
		t.Errorf("no hook started after since, got %v", got)
	}
}

func TestDecode_Damaged(t *testing.T) {
	gzipJunk := []byte(base64.StdEncoding.EncodeToString([]byte{0x1f, 0x8b, 0x00, 0x01}))
	jsonJunk := []byte(base64.StdEncoding.EncodeToString([]byte("{not json")))
	for name, data := range map[string][]byte{"base64": []byte("!!!"), "gzip": gzipJunk, "json": jsonJunk} {
		if _, err := Decode(data, 0); !errors.Is(err, ErrRecordDamaged) {
			t.Errorf("%s: %v, want ErrRecordDamaged", name, err)
		}
	}
}

func TestDecode_SizeLimit(t *testing.T) {
	record := sampleRecord()
	record["manifest"] = strings.Repeat("x", 4096)
	if _, err := Decode(encodeRecord(t, record, false), 1024); !errors.Is(err, ErrRecordTooLarge) {
		t.Fatalf("err = %v, want ErrRecordTooLarge", err)
	}
	if _, err := Decode(encodeRecord(t, record, false), 1<<20); err != nil {
		t.Fatalf("under the limit: %v", err)
	}
}

// withFiles is sampleRecord with the chart's files set to files.
func withFiles(files any) map[string]any {
	record := sampleRecord()
	record["chart"].(map[string]any)["files"] = files
	return record
}

func TestDecode_KeepsTheTopLevelReadmeOnly(t *testing.T) {
	record := withFiles([]any{
		map[string]any{"name": "LICENSE", "data": []byte("Apache")},
		map[string]any{"name": "docs/README.md", "data": []byte("# Docs")},
		map[string]any{"name": "readme.md", "data": []byte("# Web\nA chart.")},
	})
	release, err := Decode(encodeRecord(t, record, false), 0)
	if err != nil {
		t.Fatal(err)
	}
	if release.Chart.Files.Readme != "# Web\nA chart." {
		t.Fatalf("readme = %q", release.Chart.Files.Readme)
	}
	plain, err := Decode(encodeRecord(t, sampleRecord(), false), 0)
	if err != nil || plain.Chart.Files.Readme != "" {
		t.Fatalf("no files: %v, %q", err, plain.Chart.Files.Readme)
	}
}

func TestDecode_ReadmeOverTheLimitOrNotUTF8(t *testing.T) {
	big := withFiles([]any{map[string]any{"name": ReadmeFile, "data": bytes.Repeat([]byte("x"), MaxReadmeBytes+1)}})
	release, err := Decode(encodeRecord(t, big, false), 0)
	if err != nil || release.Chart.Files.Readme != "" {
		t.Fatalf("over the limit: %v, %d bytes kept", err, len(release.Chart.Files.Readme))
	}
	latin1 := withFiles([]any{map[string]any{"name": ReadmeFile, "data": []byte("caf\xe9")}})
	release, err = Decode(encodeRecord(t, latin1, false), 0)
	if err != nil || release.Chart.Files.Readme != "caf�" {
		t.Fatalf("invalid UTF-8: %v, %q", err, release.Chart.Files.Readme)
	}
	// Within the limit as stored, over it once every invalid byte becomes U+FFFD.
	grows := withFiles([]any{map[string]any{"name": ReadmeFile, "data": bytes.Repeat([]byte{'a', 0xff}, MaxReadmeBytes/2)}})
	release, err = Decode(encodeRecord(t, grows, false), 0)
	if err != nil || release.Chart.Files.Readme != "" {
		t.Fatalf("over the limit once shown: %v, %d bytes kept", err, len(release.Chart.Files.Readme))
	}
}

func TestDecode_ReadmeAmongOddEntries(t *testing.T) {
	record := withFiles([]any{
		"stray",
		map[string]any{"name": ReadmeFile, "data": []byte("# First")},
		map[string]any{"name": 7},
		map[string]any{"name": "README.MD", "data": []byte("# Last")},
	})
	release, err := Decode(encodeRecord(t, record, false), 0)
	if err != nil || release.Chart.Files.Readme != "# Last" {
		t.Fatalf("err %v, readme %q", err, release.Chart.Files.Readme)
	}
}

func TestDecode_OddFilesLeaveTheRecordReadable(t *testing.T) {
	for name, files := range map[string]any{
		"not a list":      "README.md",
		"an object":       map[string]any{"name": ReadmeFile, "data": []byte("# Web")},
		"not base64":      []any{map[string]any{"name": ReadmeFile, "data": "%%%"}},
		"not an object":   []any{"README.md"},
		"null":            nil,
		"a name, no data": []any{map[string]any{"name": ReadmeFile}},
	} {
		release, err := Decode(encodeRecord(t, withFiles(files), false), 0)
		if err != nil || release.Chart.Metadata.Version != "1.2.3" || release.Chart.Files.Readme != "" {
			t.Errorf("%s: err %v, release %+v", name, err, release)
		}
	}
}

func TestSecretName(t *testing.T) {
	if got := SecretName("web", 7); got != "sh.helm.release.v1.web.v7" {
		t.Fatal(got)
	}
}

// Package helm reads Helm releases from the Secrets Helm keeps them in, without
// the Helm SDK: a revision is a Secret of type helm.sh/release.v1 named
// sh.helm.release.v1.<release>.v<revision>, labelled name, owner=helm, status,
// version and modifiedAt, whose data.release is base64(gzip(JSON)) of Helm's
// release record. Only the fields the UI shows are decoded.
//
// release.go decodes one record. The decoder is its own unit so that other
// readers of release manifests (an upgrade-readiness check) can reuse it.
package helm

import (
	"bytes"
	"compress/gzip"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"
)

// SecretType is the type of the Secrets Helm stores releases in.
const SecretType = "helm.sh/release.v1"

// Labels Helm sets on a release Secret.
const (
	LabelOwner      = "owner"
	LabelName       = "name"
	LabelStatus     = "status"
	LabelVersion    = "version"
	LabelModifiedAt = "modifiedAt"
	OwnerHelm       = "helm"
)

// DefaultMaxDecodedBytes bounds one decoded record: Helm caps the Secret at
// about 1 MiB of compressed data, so a record far beyond this is damaged or
// hostile, and decoding it would hold the memory for nothing.
const DefaultMaxDecodedBytes = 32 << 20

// ErrRecordTooLarge reports a record above the decode limit.
var ErrRecordTooLarge = errors.New("helm release record exceeds the size limit")

// ErrRecordDamaged reports a record that is not base64, gzip or JSON.
var ErrRecordDamaged = errors.New("helm release record is damaged")

// SecretName is the name of the Secret holding a release's revision.
func SecretName(release string, revision int) string {
	return fmt.Sprintf("sh.helm.release.v1.%s.v%d", release, revision)
}

// Release is the part of Helm's release record the UI reads.
type Release struct {
	Name      string         `json:"name"`
	Namespace string         `json:"namespace"`
	Version   int            `json:"version"`
	Info      Info           `json:"info"`
	Chart     Chart          `json:"chart"`
	Config    map[string]any `json:"config"`
	Manifest  string         `json:"manifest"`
	Hooks     []Hook         `json:"hooks"`
	// ApplyMethod is how Helm applied the revision: "ssa" (server-side
	// apply, Helm 4 installs) or "csa"/"" (client-side, Helm 3). An upgrade
	// keeps it, hooks included.
	ApplyMethod string `json:"apply_method"`
}

// ServerSideApply: the release's objects and hooks are server-side applied.
func (r *Release) ServerSideApply() bool { return r.ApplyMethod == "ssa" }

// Info is the release's status and timeline.
type Info struct {
	FirstDeployed Time `json:"first_deployed"`
	LastDeployed  Time `json:"last_deployed"`
	// Deleted is when an uninstall began (Helm writes it with the
	// uninstalling status; LastDeployed then still names the last deploy).
	Deleted     Time   `json:"deleted"`
	Description string `json:"description"`
	Status      string `json:"status"`
	Notes       string `json:"notes"`
}

// InFlight reports whether the record is one Helm writes when an operation
// starts and rewrites when it ends — pending-install, pending-upgrade,
// pending-rollback or uninstalling — and when that operation started. A record
// left in such a state by an operation that died stays so for good: only its age
// tells a running operation from a stuck one. started is zero when Helm wrote no
// time.
func (r *Release) InFlight() (started time.Time, inFlight bool) {
	switch {
	case r.Info.Status == "uninstalling":
		return r.Info.Deleted.Time, true
	case strings.HasPrefix(r.Info.Status, "pending-"):
		return r.Info.LastDeployed.Time, true
	}
	return time.Time{}, false
}

// LastHookStart is the latest hook start Helm recorded at or after since —
// Helm writes the record as each hook starts, so it marks the operation's
// latest progress; zero when no hook started since. Starts before since are
// an earlier operation's (a rollback copies the old revision's hooks).
func (r *Release) LastHookStart(since time.Time) time.Time {
	var last time.Time
	for _, h := range r.Hooks {
		if t := h.LastRun.StartedAt.Time; !t.Before(since) && t.After(last) {
			last = t
		}
	}
	return last
}

// Chart is the stored chart: its metadata, default values and README
// (templates and the other files are not decoded). Helm stores no subchart
// templates; the subcharts' defaults sit under their keys in Values.
//
// Checked on a cluster (Helm 3.19): Metadata.Dependencies holds only the
// enabled subcharts, each renamed to its alias; Lock.Dependencies holds every
// subchart under its own chart name, without alias or condition.
type Chart struct {
	Metadata ChartMetadata  `json:"metadata"`
	Values   map[string]any `json:"values"`
	Lock     *ChartLock     `json:"lock"`
	Files    ChartFiles     `json:"files"`
}

// ReadmeFile is the chart file shown as the release's README.
const ReadmeFile = "README.md"

// MaxReadmeBytes bounds the README kept from a record, as shown (invalid
// UTF-8 replaced); a longer one is not shown rather than cut. It keeps a
// revision in full well under the 4 MiB a gRPC message carries by default.
const MaxReadmeBytes = 256 << 10

// ChartFiles is the chart's files as Helm stored them ([{name, data}], data in
// base64), of which only the top-level README.md is kept. Every record decoded
// passes over the files (a list, a history, a plan read records too), so they
// are read without copying: the other files (licences, CRDs, dashboards) and a
// README over the limit are never decoded at all.
type ChartFiles struct {
	// Readme is README.md, valid UTF-8 (invalid bytes replaced), or "" when
	// the chart has none or it is over MaxReadmeBytes.
	Readme string
}

// rawFile is one stored chart file with its data left as the JSON text.
type rawFile struct {
	Name string   `json:"name"`
	Data rawBytes `json:"data"`
}

// rawBytes keeps a JSON value as the slice of the input it was given, without
// the copy json.RawMessage makes: valid only while that input is, which is
// while the record decodes.
type rawBytes []byte

// UnmarshalJSON implements json.Unmarshaler.
func (r *rawBytes) UnmarshalJSON(data []byte) error {
	*r = data
	return nil
}

// UnmarshalJSON implements json.Unmarshaler. It never fails: files it cannot
// read leave no README, and the rest of the record stays readable.
func (f *ChartFiles) UnmarshalJSON(data []byte) error {
	f.Readme = ""
	var files []rawFile
	// data is valid JSON (the record's decoder checked it): what does not fit
	// the shape is skipped, and what fits is still read.
	_ = json.Unmarshal(data, &files)
	limit := base64.StdEncoding.EncodedLen(MaxReadmeBytes) + len(`""`)
	for _, file := range files {
		if !strings.EqualFold(file.Name, ReadmeFile) || len(file.Data) == 0 || len(file.Data) > limit {
			continue
		}
		var content []byte
		if err := json.Unmarshal(file.Data, &content); err != nil {
			continue
		}
		if readme := strings.ToValidUTF8(string(content), "�"); len(readme) <= MaxReadmeBytes {
			f.Readme = readme
		}
	}
	return nil
}

// ChartLock is Chart.lock as stored.
type ChartLock struct {
	Dependencies []Dependency `json:"dependencies"`
}

// ChartMetadata is Chart.yaml as stored.
type ChartMetadata struct {
	Name         string       `json:"name"`
	Version      string       `json:"version"`
	AppVersion   string       `json:"appVersion"`
	Description  string       `json:"description"`
	KubeVersion  string       `json:"kubeVersion"`
	Dependencies []Dependency `json:"dependencies"`
	// Home and Sources name the chart's project (its site, its code).
	Home    string   `json:"home"`
	Sources []string `json:"sources"`
}

// Dependency is a first-level subchart as the chart declares it.
type Dependency struct {
	Name       string   `json:"name"`
	Version    string   `json:"version"`
	Repository string   `json:"repository"`
	Condition  string   `json:"condition"`
	Tags       []string `json:"tags"`
	Enabled    bool     `json:"enabled"`
	Alias      string   `json:"alias"`
}

// ValuesKey is the key of the subchart's values: its alias, else its name.
func (d Dependency) ValuesKey() string {
	if d.Alias != "" {
		return d.Alias
	}
	return d.Name
}

// Hook is a hook of the release and its last run.
type Hook struct {
	Name           string   `json:"name"`
	Kind           string   `json:"kind"`
	Path           string   `json:"path"`
	Manifest       string   `json:"manifest"`
	Events         []string `json:"events"`
	LastRun        LastRun  `json:"last_run"`
	Weight         int      `json:"weight"`
	DeletePolicies []string `json:"delete_policies"`
}

// LastRun is how a hook's last run went.
type LastRun struct {
	StartedAt   Time   `json:"started_at"`
	CompletedAt Time   `json:"completed_at"`
	Phase       string `json:"phase"`
}

// Time accepts Helm's timestamps: RFC 3339, and "" or null for none (Helm
// writes a zero time as "").
type Time struct{ time.Time }

// UnmarshalJSON implements json.Unmarshaler.
func (t *Time) UnmarshalJSON(data []byte) error {
	s := strings.Trim(string(data), `"`)
	if s == "" || s == "null" {
		t.Time = time.Time{}
		return nil
	}
	parsed, err := time.Parse(time.RFC3339Nano, s)
	if err != nil {
		return err
	}
	t.Time = parsed
	return nil
}

// Decode decodes the data.release value of a release Secret (Helm's base64
// text), gzip-compressed or not (older Helm wrote it plain), refusing more than
// maxBytes of decoded JSON (0: DefaultMaxDecodedBytes).
func Decode(data []byte, maxBytes int64) (*Release, error) {
	var release Release
	if err := decodeInto(data, maxBytes, &release); err != nil {
		return nil, err
	}
	return &release, nil
}

// decodeInto decodes a data.release value as Decode does into out, whose
// fields pick what is kept: encoding/json skips the rest without keeping it.
func decodeInto(data []byte, maxBytes int64, out any) error {
	if maxBytes <= 0 {
		maxBytes = DefaultMaxDecodedBytes
	}
	raw := make([]byte, base64.StdEncoding.DecodedLen(len(data)))
	n, err := base64.StdEncoding.Decode(raw, bytes.TrimSpace(data))
	if err != nil {
		return fmt.Errorf("%w: base64: %v", ErrRecordDamaged, err)
	}
	raw = raw[:n]

	var reader io.Reader = bytes.NewReader(raw)
	if len(raw) >= 2 && raw[0] == 0x1f && raw[1] == 0x8b {
		gz, err := gzip.NewReader(reader)
		if err != nil {
			return fmt.Errorf("%w: gzip: %v", ErrRecordDamaged, err)
		}
		defer func() { _ = gz.Close() }()
		reader = gz
	}
	decoded, err := io.ReadAll(io.LimitReader(reader, maxBytes+1))
	if err != nil {
		return fmt.Errorf("%w: %v", ErrRecordDamaged, err)
	}
	if int64(len(decoded)) > maxBytes {
		return ErrRecordTooLarge
	}
	if err := json.Unmarshal(decoded, out); err != nil {
		return fmt.Errorf("%w: json: %v", ErrRecordDamaged, err)
	}
	return nil
}

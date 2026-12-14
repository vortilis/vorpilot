// current.go reads every release's current revision — the one `helm upgrade`
// builds the release's current objects from — for checks over all releases
// (the upgrade-readiness check). Only the manifest, the chart's metadata and
// the status are decoded; values, config, hooks and files are skipped.
package helm

import (
	"context"
	"sort"
	"strings"
	"sync"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// Release statuses that matter for the current revision (Helm's names).
const (
	statusDeployed   = "deployed"
	statusFailed     = "failed"
	statusSuperseded = "superseded"
)

// CurrentRelease is a release's current revision.
type CurrentRelease struct {
	Namespace string
	Name      string
	Revision  int
	Status    string
	Chart     ChartMetadata
	Objects   []ManifestObject
}

// ReleaseScan is how a CurrentReleases call went.
type ReleaseScan struct {
	// Releases with a current revision; Read of them decoded, Unreadable not
	// (gone, refused, damaged); Skipped releases have none (pending, or no
	// revision Helm upgrades from).
	Releases   int
	Read       int
	Unreadable int
	Skipped    int
	// Limited: more releases than the limit; the rest were not read.
	Limited bool
	// NamespaceByNamespace: the caller may not list Secrets cluster-wide, so
	// only the namespaces it may read them in were read.
	NamespaceByNamespace bool
}

// manifestRecord is the slice of a release record CurrentReleases decodes.
type manifestRecord struct {
	Info struct {
		Status string `json:"status"`
	} `json:"info"`
	Chart struct {
		Metadata ChartMetadata `json:"metadata"`
	} `json:"chart"`
	Manifest string `json:"manifest"`
}

// CurrentReleases finds the current revision of every release in the
// cluster — at most limit of them (0: no limit), in namespace/name order —
// reads each and calls visit with it, one call at a time. A revision that
// cannot be read is counted, not an error; an error is only the listing's.
func (r *Reader) CurrentReleases(ctx context.Context, limit int, visit func(CurrentRelease)) (ReleaseScan, error) {
	metas, partial, err := r.listMeta(ctx, "", "")
	if err != nil {
		return ReleaseScan{}, err
	}
	current, skipped := currentRevisions(metas)
	scan := ReleaseScan{Releases: len(current), Skipped: skipped, NamespaceByNamespace: partial}
	if limit > 0 && len(current) > limit {
		current = current[:limit]
		scan.Limited = true
	}
	var visitMu, countMu sync.Mutex
	r.parallel(len(current), func(i int) {
		if ctx.Err() != nil {
			return
		}
		meta := current[i]
		record, readErr := r.readManifestRecord(ctx, meta.namespace, meta.release, meta.revision)
		countMu.Lock()
		if readErr != nil {
			scan.Unreadable++
		} else {
			scan.Read++
		}
		countMu.Unlock()
		if readErr != nil {
			return
		}
		release := CurrentRelease{
			Namespace: meta.namespace, Name: meta.release, Revision: meta.revision,
			Status: firstNonEmpty(record.Info.Status, meta.status), Chart: record.Chart.Metadata,
			Objects: SplitManifest(record.Manifest),
		}
		visitMu.Lock()
		defer visitMu.Unlock()
		visit(release)
	})
	return scan, ctx.Err()
}

// readManifestRecord GETs one revision and decodes its manifestRecord.
func (r *Reader) readManifestRecord(ctx context.Context, namespace, release string, revision int) (*manifestRecord, error) {
	secret, err := r.core.CoreV1().Secrets(namespace).Get(ctx, SecretName(release, revision), metav1.GetOptions{})
	if err != nil {
		return nil, err
	}
	if secret.Type != SecretType {
		return nil, ErrRecordDamaged
	}
	data, ok := secret.Data["release"]
	if !ok {
		return nil, ErrRecordDamaged
	}
	var record manifestRecord
	if err := decodeInto(data, 0, &record); err != nil {
		return nil, err
	}
	return &record, nil
}

// currentRevisions picks each release's current revision as `helm upgrade`
// does (Helm 4 pkg/action/upgrade.go): the last revision when deployed, else
// the newest deployed one, else the last one when it failed or was superseded.
// A release whose last revision is pending, or with no revision to start
// from, is skipped (helm upgrade refuses it). Sorted by namespace and name.
func currentRevisions(metas []revisionMeta) ([]revisionMeta, int) {
	type history struct {
		last, deployed revisionMeta
		hasDeployed    bool
	}
	releases := map[string]*history{}
	for _, meta := range metas {
		key := meta.namespace + "/" + meta.release
		h := releases[key]
		if h == nil {
			h = &history{last: meta}
			releases[key] = h
		}
		if meta.revision > h.last.revision {
			h.last = meta
		}
		if meta.status == statusDeployed && (!h.hasDeployed || meta.revision > h.deployed.revision) {
			h.deployed, h.hasDeployed = meta, true
		}
	}
	current := make([]revisionMeta, 0, len(releases))
	skipped := 0
	for _, h := range releases {
		switch {
		case h.last.status == statusDeployed:
			current = append(current, h.last)
		case isPendingStatus(h.last.status):
			skipped++
		case h.hasDeployed:
			current = append(current, h.deployed)
		case h.last.status == statusFailed || h.last.status == statusSuperseded:
			current = append(current, h.last)
		default:
			skipped++
		}
	}
	sort.Slice(current, func(i, j int) bool {
		if current[i].namespace != current[j].namespace {
			return current[i].namespace < current[j].namespace
		}
		return current[i].release < current[j].release
	})
	return current, skipped
}

// isPendingStatus: Helm's pending-install, pending-upgrade, pending-rollback.
func isPendingStatus(status string) bool { return strings.HasPrefix(status, "pending-") }

func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if value != "" {
			return value
		}
	}
	return ""
}

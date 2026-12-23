// current.go reads every release's current revision — the one `helm upgrade`
// builds the release's current objects from — for checks over all releases
// (the upgrade-readiness check). Only the manifest, the chart's metadata and
// the status are decoded; values, config, hooks and files are skipped. For one
// release it reads, whole, the revision an operation starts from: the upgrade
// base (UpgradeBase, what an upgrade or a mapping builds on) or a rollback's
// target (Revision).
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
	releases := map[string]*releaseHistory{}
	for _, meta := range metas {
		key := meta.namespace + "/" + meta.release
		h := releases[key]
		if h == nil {
			h = &releaseHistory{last: meta}
			releases[key] = h
		}
		h.add(meta)
	}
	current := make([]revisionMeta, 0, len(releases))
	skipped := 0
	for _, h := range releases {
		if base, ok := h.upgradeBase(); ok {
			current = append(current, base)
		} else {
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

// releaseHistory is what picking one release's upgrade base needs of its
// revisions: the last one, and the newest deployed one.
type releaseHistory struct {
	last, deployed revisionMeta
	hasDeployed    bool
}

func (h *releaseHistory) add(meta revisionMeta) {
	if meta.revision > h.last.revision {
		h.last = meta
	}
	if meta.status == statusDeployed && (!h.hasDeployed || meta.revision > h.deployed.revision) {
		h.deployed, h.hasDeployed = meta, true
	}
}

// upgradeBase is the revision `helm upgrade` builds the current objects from;
// ok=false when it refuses (the last revision pending) or has none.
func (h *releaseHistory) upgradeBase() (revisionMeta, bool) {
	switch {
	case h.last.status == statusDeployed:
		return h.last, true
	case isPendingStatus(h.last.status):
		return revisionMeta{}, false
	case h.hasDeployed:
		return h.deployed, true
	case h.last.status == statusFailed || h.last.status == statusSuperseded:
		return h.last, true
	}
	return revisionMeta{}, false
}

// UpgradeBase is one release's upgrade base (currentRevisions' rule) and its
// last revision.
type UpgradeBase struct {
	// Revision and Status are the base's; Release is its record (nil when
	// there is no base).
	Revision int
	Status   string
	Release  *Release
	// LastRevision and LastStatus are the release's latest revision's.
	LastRevision int
	LastStatus   string
}

// OK: Helm has a revision to upgrade from.
func (b UpgradeBase) OK() bool { return b.Release != nil }

// Manifest is the base's manifest — the objects Helm patches from on a
// client-side upgrade — empty without a base.
func (b UpgradeBase) Manifest() string {
	if b.Release == nil {
		return ""
	}
	return b.Release.Manifest
}

// Revision returns revision's record of release name (0: the latest) — a
// rollback's target, which the operation builds.
func (r *Reader) Revision(ctx context.Context, namespace, name string, revision int) (*Release, error) {
	_, release, err := r.record(ctx, namespace, name, revision)
	return release, err
}

// UpgradeBase reads release name's upgrade base — the revision `helm
// upgrade` builds its current objects from and deletes what it drops from —
// with its latest revision's number and status. Without a base (the latest
// pending, or nothing to start from) Release is nil and the error nil.
func (r *Reader) UpgradeBase(ctx context.Context, namespace, name string) (UpgradeBase, error) {
	metas, err := r.revisions(ctx, namespace, name)
	if err != nil {
		return UpgradeBase{}, err
	}
	history := &releaseHistory{last: metas[0]}
	for _, meta := range metas {
		history.add(meta)
	}
	out := UpgradeBase{LastRevision: history.last.revision, LastStatus: history.last.status}
	base, ok := history.upgradeBase()
	if !ok {
		return out, nil
	}
	_, release, err := r.record(ctx, namespace, name, base.revision)
	if err != nil {
		return UpgradeBase{}, err
	}
	out.Revision, out.Status, out.Release = base.revision, base.status, release
	return out, nil
}

// MapBase reads the revision a mapping of release name's records starts
// from: the upgrade base, or — while the latest is pending, where Helm
// upgrades from nothing — the pending latest itself, as helm mapkubeapis
// does: its mapped copy becomes the deployed revision and ends the stuck
// operation.
func (r *Reader) MapBase(ctx context.Context, namespace, name string) (UpgradeBase, error) {
	base, err := r.UpgradeBase(ctx, namespace, name)
	if err != nil || base.OK() || !isPendingStatus(base.LastStatus) {
		return base, err
	}
	_, latest, err := r.record(ctx, namespace, name, base.LastRevision)
	if err != nil {
		return UpgradeBase{}, err
	}
	base.Revision, base.Status, base.Release = base.LastRevision, base.LastStatus, latest
	return base, nil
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

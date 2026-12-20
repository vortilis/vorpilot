// mapapis.go: the MapAPIs operation — helm mapkubeapis in the SDK's own
// release store. It maps the revision `helm upgrade` starts from (the latest
// when deployed, else the newest deployed, else the latest failed or
// superseded) — or, while the latest is pending, that pending latest, as the
// plugin does — with the mapping the plan showed (its digest), and stores the
// result as a new revision: nothing is applied to the cluster. An
// uninstalled release is refused.
//
// The order is the SDK's own for a new revision (rollback.go): the new record
// is created first — an existing one (another client was quicker) fails it
// with the history as it was, but for the trim Create does to MaxHistory
// first — and only then is every older deployed revision superseded, so the
// release never lacks a deployed one. The new record is a deep copy of the
// base: info, labels and hooks are its own, so marking the base superseded
// changes nothing of it. It keeps the base's status when the base is failed
// or superseded (a failed install stays failed, mapped); a pending base's
// copy is deployed and the pending one superseded, ending the operation that
// never finished — what it left half applied stays as it is.
package ops

import (
	"errors"
	"fmt"
	"maps"
	"time"

	"helm.sh/helm/v4/pkg/action"
	helmrelease "helm.sh/helm/v4/pkg/release"
	rcommon "helm.sh/helm/v4/pkg/release/common"
	release "helm.sh/helm/v4/pkg/release/v1"
	"helm.sh/helm/v4/pkg/storage/driver"

	"vortilis.com/vorpilot/internal/core/helm/mapapis"
)

// MapAPIsDescription is the new revision's description, the plugin's words:
// rolling back past it restores the APIs the cluster no longer serves.
const MapAPIsDescription = "Kubernetes deprecated API upgrade - DO NOT rollback from this version"

// Refusals of MapAPIs.
var (
	ErrMapUninstalled = errors.New("the release is uninstalled")
	ErrMapNoBase      = errors.New("the release has no revision to map")
	ErrMapNothing     = errors.New("every API the release uses is served")
	ErrMapChanged     = errors.New("the release changed since the plan: plan again")
)

// MapBase is the latest revision of a release and the one a mapping starts
// from (the file comment's rule), from the SDK's store.
func MapBase(cfg *action.Configuration, name string) (latest, base *release.Release, err error) {
	all, err := cfg.Releases.History(name)
	if err != nil {
		return nil, nil, err
	}
	latest, deployed := latestAndDeployed(all)
	switch {
	case latest == nil:
		return nil, nil, ErrMapNoBase
	case latest.Info.Status == rcommon.StatusDeployed, latest.Info.Status.IsPending():
		return latest, latest, nil
	case latest.Info.Status == rcommon.StatusUninstalled || latest.Info.Status == rcommon.StatusUninstalling:
		return latest, nil, ErrMapUninstalled
	case deployed != nil:
		return latest, deployed, nil
	case latest.Info.Status == rcommon.StatusFailed || latest.Info.Status == rcommon.StatusSuperseded:
		return latest, latest, nil
	}
	return latest, nil, ErrMapNoBase
}

// latestAndDeployed are the newest revision of all, and the newest deployed one.
func latestAndDeployed(all []helmrelease.Releaser) (latest, deployed *release.Release) {
	for _, r := range all {
		rel, ok := r.(*release.Release)
		if !ok {
			continue
		}
		if latest == nil || rel.Version > latest.Version {
			latest = rel
		}
		if rel.Info.Status == rcommon.StatusDeployed && (deployed == nil || rel.Version > deployed.Version) {
			deployed = rel
		}
	}
	return latest, deployed
}

// MapRevision maps base's manifest and hooks with served: the new manifest,
// the new hooks (a hook left with no object dropped, a null one in a damaged
// record too), the mappings.
func MapRevision(base *release.Release, served mapapis.Served) (string, []*release.Hook, []mapapis.Mapping, error) {
	var present []*release.Hook
	for _, hook := range base.Hooks {
		if hook != nil {
			present = append(present, hook)
		}
	}
	manifests := make([]mapapis.HookManifest, len(present))
	for i, hook := range present {
		manifests[i] = mapapis.HookManifest{Name: hook.Name, Manifest: hook.Manifest}
	}
	manifest, hookTexts, mappings, err := mapapis.MapRelease(base.Manifest, manifests, served)
	if err != nil {
		return "", nil, nil, err
	}
	hooks := make([]*release.Hook, 0, len(present))
	for i, hook := range present {
		if hookTexts[i] == "" && hook.Manifest != "" {
			continue // nothing of it left: its API is gone
		}
		copied := *hook
		copied.Events = append(copied.Events[:0:0], hook.Events...)
		copied.DeletePolicies = append(copied.DeletePolicies[:0:0], hook.DeletePolicies...)
		copied.OutputLogPolicies = append(copied.OutputLogPolicies[:0:0], hook.OutputLogPolicies...)
		copied.Manifest = hookTexts[i]
		hooks = append(hooks, &copied)
	}
	return manifest, hooks, mappings, nil
}

// mapAPIs runs MapAPIs with served (the cluster's discovery; tests give theirs).
func mapAPIs(cfg *action.Configuration, req Request, served mapapis.Served, now time.Time) (Result, error) {
	latest, base, err := MapBase(cfg, req.Release)
	if err != nil {
		return Result{}, err
	}
	pending := base.Info.Status.IsPending()
	if latest.Version != req.ExpectedRevision {
		return Result{}, ErrMapChanged
	}
	manifest, hooks, mappings, err := MapRevision(base, served)
	if err != nil {
		return Result{}, err
	}
	if len(mappings) == 0 {
		return Result{}, ErrMapNothing
	}
	if mapapis.Digest(mappings) != req.MappingDigest {
		return Result{}, ErrMapChanged
	}
	next := *base
	info := *base.Info
	info.Description = MapAPIsDescription
	info.LastDeployed = now
	info.RollbackRevision = 0
	info.Deleted = time.Time{}
	info.Resources = nil
	if pending {
		info.Status = rcommon.StatusDeployed
	}
	next.Info = &info
	next.Labels = maps.Clone(base.Labels)
	next.Manifest, next.Hooks = manifest, hooks
	next.Version = latest.Version + 1

	cfg.Releases.MaxHistory = MaxHistory
	if err := cfg.Releases.Create(&next); err != nil {
		if errors.Is(err, driver.ErrReleaseExists) {
			return Result{}, ErrMapChanged
		}
		return Result{}, err
	}
	if info.Status == rcommon.StatusDeployed {
		var stuck *release.Release
		if pending {
			stuck = base
		}
		if err := supersedeBefore(cfg, req.Release, next.Version, stuck); err != nil {
			return Result{}, fmt.Errorf("revision %d is stored; superseding the older ones: %w", next.Version, err)
		}
	}
	return Result{Mapped: len(mappings)}, nil
}

// supersedeBefore marks every deployed revision older than version
// superseded, and stuck (a pending revision the new one replaces) too.
func supersedeBefore(cfg *action.Configuration, name string, version int, stuck *release.Release) error {
	deployed, err := cfg.Releases.DeployedAll(name)
	if err != nil && !errors.Is(err, driver.ErrNoDeployedReleases) {
		return err
	}
	if stuck != nil {
		deployed = append(deployed, stuck)
	}
	for _, r := range deployed {
		rel, ok := r.(*release.Release)
		if !ok || rel.Version >= version {
			continue
		}
		rel.Info.Status = rcommon.StatusSuperseded
		if err := cfg.Releases.Update(rel); err != nil {
			return err
		}
	}
	return nil
}

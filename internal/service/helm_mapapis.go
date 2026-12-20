// Package service - helm_mapapis.go: the APIs a release's records name that
// the cluster no longer serves. A release stuck on them cannot be upgraded
// (Helm builds the current objects from the records) until they are mapped
// (MAP_APIS, the mapapis package), and a rollback or an uninstall that would
// build or run them fails half way — a rollback leaves the release
// pending-rollback, an uninstall uninstalling — so both are refused, in the
// plan and again at the run.
//
// The records are read with the caller's credentials; the cluster's APIs come
// from the caller's discovery, one request per group/version named. A group
// whose discovery fails is never guessed at: the mapping and the checks
// refuse, saying so.
package service

import (
	"context"
	"fmt"
	"strings"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	pbv1 "vortilis.com/vorpilot/gen/go/scout/v1"
	"vortilis.com/vorpilot/internal/core/helm"
	"vortilis.com/vorpilot/internal/core/helm/mapapis"
	"vortilis.com/vorpilot/internal/core/helm/ops"
)

// hookManifests are a revision's hooks as the mapping takes them.
func hookManifests(release *helm.Release, events []string) []mapapis.HookManifest {
	var out []mapapis.HookManifest
	for _, hook := range release.Hooks {
		if events == nil || len(helm.HooksOn([]helm.Hook{hook}, events)) > 0 {
			out = append(out, mapapis.HookManifest{Name: hook.Name, Manifest: hook.Manifest})
		}
	}
	return out
}

// planMapAPIs plans MAP_APIS on release name in namespace: the mapping of the
// revision it starts from (the upgrade base, or a pending latest), its
// digest, the permissions on the records.
func (s *HelmService) planMapAPIs(ctx context.Context, reader *helm.Reader, namespace, name string) (*pbv1.PlanHelmOperationResponse, error) {
	base, err := reader.MapBase(ctx, namespace, name)
	if err != nil {
		return nil, err
	}
	resp := &pbv1.PlanHelmOperationResponse{CurrentRevision: int32(base.LastRevision)}
	resp.Denied, resp.PermissionsUnknown = reader.RecordsGaps(ctx, namespace, pbv1.HelmOperationKind_HELM_OPERATION_KIND_MAP_APIS)
	if reason := mapBaseRefusal(base); reason != "" {
		resp.BlockedReason = reason
		return resp, nil
	}
	_, _, mappings, err := mapapis.MapRelease(base.Release.Manifest, hookManifests(base.Release, nil), mapapis.NewDiscovery(ctx, reader.Discovery()))
	switch {
	case err != nil:
		resp.BlockedReason = "Could not map the release's APIs: " + err.Error() + "."
	case len(mappings) == 0:
		resp.BlockedReason = "Every API the release uses is served: there is nothing to map."
	}
	for _, m := range mappings {
		resp.MappedApis = append(resp.MappedApis, &pbv1.HelmAPIMapping{
			Resource:       &pbv1.HelmResource{ApiVersion: m.From, Kind: m.Kind, Namespace: m.Namespace, Name: m.Name},
			FromApiVersion: m.From, ToApiVersion: m.To, Hook: m.Hook != "",
		})
	}
	if len(mappings) > 0 {
		resp.MappingDigest = mapapis.Digest(mappings)
	}
	return resp, nil
}

// mapBaseRefusal is why the records cannot be mapped from base's state
// (MapBase's: a pending latest is mapped).
func mapBaseRefusal(base helm.UpgradeBase) string {
	switch {
	case base.LastStatus == "uninstalled" || base.LastStatus == "uninstalling":
		return "The release is " + base.LastStatus + "."
	case !base.OK():
		return "The release has no revision to map."
	}
	return ""
}

// The hooks each check runs: a rollback runs the target's rollback hooks, an
// uninstall the latest revision's delete hooks.
var (
	rollbackHooks  = []string{"pre-rollback", "post-rollback"}
	uninstallHooks = []string{"pre-delete", "post-delete"}
	noHooks        = []string{}
)

// apisRefusal is why a rollback to revision (the latest's own: a redeploy)
// or an uninstall of release name would fail on APIs the cluster no longer
// serves, "" when it would not or the release cannot be read (the plan and
// the run say why). The rollback builds the latest revision's manifest and
// the target's and runs the target's rollback hooks; the uninstall builds the
// latest manifest, less the objects it keeps, and runs its delete hooks — and
// of a release already uninstalled with its history, nothing: Helm only
// purges the records.
func (s *HelmService) apisRefusal(ctx context.Context, reader *helm.Reader, kind pbv1.HelmOperationKind, namespace, name string, revision int) string {
	uninstall := kind == pbv1.HelmOperationKind_HELM_OPERATION_KIND_UNINSTALL
	if kind != pbv1.HelmOperationKind_HELM_OPERATION_KIND_ROLLBACK && !uninstall {
		return ""
	}
	latest, err := reader.Latest(ctx, namespace, name)
	if err != nil {
		return ""
	}
	target := latest
	if !uninstall && revision != latest.Version {
		if target, err = reader.Revision(ctx, namespace, name, revision); err != nil {
			return ""
		}
	}
	base := func() (helm.UpgradeBase, error) { return reader.MapBase(ctx, namespace, name) }
	return refusalFor(uninstall, latest, target, mapapis.NewDiscovery(ctx, reader.Discovery()), base)
}

// refusalFor is apisRefusal on what it read: latest, the rollback's target
// (latest for a redeploy; unused by an uninstall), and base, read only when a
// refusal needs its fix.
func refusalFor(uninstall bool, latest, target *helm.Release, served mapapis.Served, base func() (helm.UpgradeBase, error)) string {
	fix := func() string { return remedy(base, served) }
	if uninstall {
		if latest.Info.Status == "uninstalled" {
			return ""
		}
		built := *latest
		built.Manifest = helm.WithoutKept(latest.Manifest)
		apis, err := unservedOf(&built, uninstallHooks, served)
		return refusal(err, apis, func(list string) string {
			return withFix("This release uses APIs the cluster no longer serves ("+list+")", fix(), "the uninstall would stop half way")
		})
	}
	revision := target.Version
	apis, err := unservedOf(target, rollbackHooks, served)
	if text := refusal(err, apis, func(list string) string {
		if target == latest {
			return withFix("This revision uses APIs the cluster no longer serves ("+list+")", fix(), "the redeploy would fail")
		}
		return fmt.Sprintf("Revision %d uses APIs the cluster no longer serves (%s): the rollback would fail and leave the release pending.", revision, list)
	}); text != "" || target == latest {
		return text
	}
	current, err := unservedOf(latest, noHooks, served)
	return refusal(err, current, func(list string) string {
		return withFix("The latest revision uses APIs the cluster no longer serves ("+list+")", fix(), "the rollback would fail")
	})
}

// withFix ends a refusal with the fix and what would happen without it
// ("…: map them first, or the rollback would fail."), or with what would
// happen alone when there is no fix to offer.
func withFix(head, fix, otherwise string) string {
	if fix == "" {
		return head + ": " + otherwise + "."
	}
	return head + ": " + fix + ", or " + otherwise + "."
}

// remedy is what clears unserved APIs in release name's latest revision:
// mapping the records (a pending latest included), unless the revision Helm
// upgrades from is clean and older (the latest is a failed upgrade, which a
// mapping leaves as it is) — then an upgrade, which builds from that clean
// revision. "" when the release's state allows neither (uninstalled, no
// revision to build from): offering a mapping the mapping would refuse leads
// nowhere. mapBase is MapBase.
func remedy(mapBase func() (helm.UpgradeBase, error), served mapapis.Served) string {
	base, err := mapBase()
	if err != nil || mapBaseRefusal(base) != "" {
		return ""
	}
	if base.Revision != base.LastRevision {
		if apis, err := unservedOf(base.Release, nil, served); err == nil && len(apis) == 0 {
			return "upgrade the release to replace its latest revision"
		}
	}
	return "map them first"
}

// unservedOf lists the unserved APIs of release's manifest and of its hooks
// on events (nil: all hooks; empty: none).
func unservedOf(release *helm.Release, events []string, served mapapis.Served) ([]string, error) {
	apis, err := mapapis.Unserved(release.Manifest, served)
	if err != nil {
		return nil, err
	}
	if events != nil && len(events) == 0 {
		return apis, nil
	}
	seen := map[string]bool{}
	for _, api := range apis {
		seen[api] = true
	}
	for _, hook := range hookManifests(release, events) {
		hookAPIs, err := mapapis.Unserved(hook.Manifest, served)
		if err != nil {
			return nil, err
		}
		for _, api := range hookAPIs {
			if !seen[api] {
				seen[api] = true
				apis = append(apis, api)
			}
		}
	}
	return apis, nil
}

// refusal words a check: a failed discovery says so (an API is never
// guessed to be served), unserved apis go through text, none is "".
func refusal(err error, apis []string, text func(list string) string) string {
	switch {
	case err != nil:
		return "Could not check the APIs the release uses: " + err.Error() + "."
	case len(apis) == 0:
		return ""
	}
	return text(strings.Join(apis, ", "))
}

// unservedAPIs is GetHelmRelease's banner: the unserved APIs of the revision
// a mapping starts from (the upgrade base, or a pending latest); none when
// they cannot be checked.
func unservedAPIs(ctx context.Context, reader *helm.Reader, namespace, name string) []string {
	base, err := reader.MapBase(ctx, namespace, name)
	if err != nil || !base.OK() {
		return nil
	}
	apis, err := mapapis.Unserved(base.Release.Manifest, mapapis.NewDiscovery(ctx, reader.Discovery()))
	if err != nil {
		return nil
	}
	return apis
}

// upgradeRefusal refuses an upgrade preview of release name whose upgrade
// base names APIs the cluster no longer serves: Helm builds the current
// objects from it and fails before anything changes, with an error that does
// not say what to do. nil when the base is clean, absent or cannot be checked
// (the preview's own run then says what it can).
func upgradeRefusal(ctx context.Context, reader *helm.Reader, namespace, name string) error {
	base, err := reader.UpgradeBase(ctx, namespace, name)
	if err != nil || !base.OK() {
		return nil
	}
	apis, err := mapapis.Unserved(base.Release.Manifest, mapapis.NewDiscovery(ctx, reader.Discovery()))
	if err != nil || len(apis) == 0 {
		return nil
	}
	return status.Error(codes.FailedPrecondition, fmt.Sprintf(
		"Revision %d, which Helm upgrades from, uses APIs the cluster no longer serves (%s): Helm cannot upgrade the release until they are mapped. Map them on the release's page first.",
		base.Revision, strings.Join(apis, ", ")))
}

// mappingUnchanged refuses a MAP_APIS run when the release or the mapping is
// no longer what its plan showed — FAILED_PRECONDITION before the operation
// starts, as for the other kinds; the operation checks both again as it
// writes, for a change in between.
func mappingUnchanged(ctx context.Context, reader *helm.Reader, namespace, name string, latest *helm.Release, req *pbv1.RunHelmOperationRequest) error {
	if err := unchangedSincePreview(latest, req.GetExpectedRevision(), "", "", ""); err != nil {
		return err
	}
	base, err := reader.MapBase(ctx, namespace, name)
	if err != nil {
		return err
	}
	if reason := mapBaseRefusal(base); reason != "" {
		return status.Error(codes.FailedPrecondition, reason)
	}
	_, _, mappings, err := mapapis.MapRelease(base.Release.Manifest, hookManifests(base.Release, nil), mapapis.NewDiscovery(ctx, reader.Discovery()))
	if err != nil {
		return status.Error(codes.FailedPrecondition, "Could not map the release's APIs: "+err.Error()+".")
	}
	return unchangedSincePreview(latest, 0, "the mapping", req.GetMappingDigest(), mapapis.Digest(mappings))
}

// mapAPIsRequest completes a MAP_APIS run's request with what its plan showed.
func mapAPIsRequest(req *pbv1.RunHelmOperationRequest, out *ops.Request) {
	out.ExpectedRevision = int(req.GetExpectedRevision())
	out.MappingDigest = req.GetMappingDigest()
}

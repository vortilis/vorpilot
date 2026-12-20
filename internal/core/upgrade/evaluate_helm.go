// evaluate_helm.go: what only Helm knows. A release whose current manifest
// names kinds the cluster no longer serves cannot be upgraded now (Helm
// builds the current objects from that manifest); and a chart's kubeVersion
// constraint, checked against the version in the shape the cluster reports
// it, may refuse the cluster now or a target. Releases declaring versions the
// path removes are evidence of an API's use (evaluate_apiuse.go).
package upgrade

import (
	"fmt"

	"github.com/Masterminds/semver/v3"
	"k8s.io/apimachinery/pkg/runtime/schema"
)

// HelmReleaseType is the resource_type of an object that is a Helm release:
// not a Kubernetes resource, the link goes to the release's page.
const HelmReleaseType = "helm-release"

// helmRelease is the object naming release, first in its findings.
func helmRelease(release *HelmReleaseFacts) ObjectRef {
	return ObjectRef{Kind: "Helm release", ResourceType: HelmReleaseType, Namespace: release.Namespace, Name: release.Name}
}

// helmGone adds a finding per release whose manifest uses kinds the cluster
// no longer serves: the release first (its page maps the APIs), then the
// objects.
func (e *evaluation) helmGone() {
	for i := range e.facts.Helm {
		release := &e.facts.Helm[i]
		gone := Finding{
			Check: CheckHelmAPIs, Severity: SeverityBlocker, Signal: SignalHelm,
			Title:   fmt.Sprintf("Release %s/%s uses APIs this cluster no longer serves", release.Namespace, release.Name),
			Detail:  fmt.Sprintf("Helm builds the current objects from the manifest of revision %d, so helm upgrade fails now.", release.Revision),
			Action:  "Map the removed APIs on the release's page (or run helm mapkubeapis), then upgrade it.",
			Objects: []ObjectRef{helmRelease(release)},
		}
		found := false
		for _, kind := range release.Kinds {
			// A served kind, or one whose group version's discovery failed
			// (unknown, not gone), is not this finding's.
			if e.facts.Served.Serves(kind.GVK) || e.facts.Served.Failed[kind.GVK.GroupVersion()] {
				continue
			}
			for _, object := range kind.Objects {
				found = true
				gone.addObject(ObjectRef{Kind: kind.GVK.Kind, Namespace: object.Namespace, Name: object.Name})
			}
			gone.MoreObjects += kind.More
		}
		if found {
			e.add(gone)
		}
	}
}

// highPatch stands for any later patch of a minor: a constraint like
// "<1.33.0" accepts v1.33.0-eks-x (a prerelease of 1.33.0) but not v1.33.4-eks-x.
const highPatch = 99

// helmKubeVersions judges charts' kubeVersion constraints against the cluster
// now and at each target, in the shape the cluster reports versions.
func (e *evaluation) helmKubeVersions() {
	for i := range e.facts.Helm {
		release := &e.facts.Helm[i]
		if release.KubeVersion == "" {
			continue
		}
		constraint, err := semver.NewConstraint(release.KubeVersion)
		if err != nil {
			continue // Helm refuses such a chart on its own; nothing to add
		}
		chart := fmt.Sprintf("%s %s", release.Chart, release.ChartVersion)
		object := helmRelease(release)
		if !accepts(constraint, e.facts.Server.Git) {
			e.add(Finding{
				Check: CheckHelmKubeVersion, Severity: SeverityWarning,
				Title: fmt.Sprintf("Chart %s does not accept this cluster's version", chart),
				Detail: fmt.Sprintf("Release %s/%s: its kubeVersion %q refuses %s, so helm upgrade with this chart version fails now. A constraint without \"-0\" refuses the prerelease-shaped versions of managed platforms.",
					release.Namespace, release.Name, release.KubeVersion, e.facts.Server.Git),
				Action:  "Use a chart version whose kubeVersion accepts the cluster.",
				Objects: []ObjectRef{object},
			})
			continue
		}
		for _, step := range e.steps {
			if accepts(constraint, e.facts.Server.Shaped(step.To, 0)) && accepts(constraint, e.facts.Server.Shaped(step.To, highPatch)) {
				continue
			}
			e.add(Finding{
				Check: CheckHelmKubeVersion, Severity: SeverityWarning, Step: step.To,
				Title: fmt.Sprintf("Chart %s does not accept %s", chart, step.To),
				Detail: fmt.Sprintf("Release %s/%s: its kubeVersion %q refuses %s, so helm upgrade with this chart version fails after this step.",
					release.Namespace, release.Name, release.KubeVersion, e.facts.Server.Shaped(step.To, highPatch)),
				Action:  fmt.Sprintf("Upgrade the release to a chart version that accepts %s.", step.To),
				Timing:  TimingBeforeControlPlane,
				Objects: []ObjectRef{object},
			})
			break // the first step it refuses says it all
		}
	}
}

func accepts(constraint *semver.Constraints, version string) bool {
	parsed, err := semver.NewVersion(version)
	if err != nil {
		return true // a version semver cannot read is no evidence against the chart
	}
	return constraint.Check(parsed)
}

// gvrText is "flowschemas.flowcontrol.apiserver.k8s.io/v1beta3".
func gvrText(gvr schema.GroupVersionResource) string {
	if gvr.Group == "" {
		return gvr.Resource + "/" + gvr.Version
	}
	return gvr.Resource + "." + gvr.Group + "/" + gvr.Version
}

// resourceKey is Scout's key of a resource: "{group}.{resource}", or the
// resource alone in the core group (the discovery cache's key).
func resourceKey(group, resource string) string {
	if group == "" {
		return resource
	}
	return group + "." + resource
}

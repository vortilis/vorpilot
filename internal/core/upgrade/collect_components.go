// collect_components.go: the components (components.go), from the DaemonSets
// and Deployments of every namespace, a page at a time; only the recognised
// are kept, and of the workloads of Helm releases no image rule knows, enough
// to tell them by their chart once the releases are read (withCharts).
package upgrade

import (
	"context"
	"sort"
	"strings"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/kubernetes"
)

var (
	daemonSetGVK  = schema.GroupVersionKind{Group: "apps", Version: "v1", Kind: "DaemonSet"}
	deploymentGVK = schema.GroupVersionKind{Group: "apps", Version: "v1", Kind: "Deployment"}
)

// workloadPage is one page of a workload list, reduced to what recognition
// reads.
type workloadPage struct {
	items     []workload
	next      string
	remaining *int64
}

type workload struct {
	ref         ObjectRef
	managers    []string
	labels      map[string]string
	annotations map[string]string
	containers  []corev1.Container
}

func workloadOf(kind, resourceType string, meta *metav1.ObjectMeta, spec *corev1.PodSpec) workload {
	managers := make([]string, 0, len(meta.ManagedFields))
	for _, field := range meta.ManagedFields {
		managers = append(managers, field.Manager)
	}
	return workload{
		ref:      ObjectRef{Kind: kind, ResourceType: resourceType, Namespace: meta.Namespace, Name: meta.Name},
		managers: managers, labels: meta.Labels, annotations: meta.Annotations, containers: spec.Containers,
	}
}

// componentScan is what the workloads told: the components their images
// name (and the Helm releases each was seen in), and the workloads of each
// Helm release whose images none does.
type componentScan struct {
	platform  Platform
	found     map[string]*ComponentFacts
	releases  map[string]map[string]bool // component id → its releases
	byRelease map[string]*releaseWorkloads
}

func newComponentScan(platform Platform) componentScan {
	return componentScan{
		platform: platform, found: map[string]*ComponentFacts{},
		releases: map[string]map[string]bool{}, byRelease: map[string]*releaseWorkloads{},
	}
}

// releaseWorkloads are a release's unrecognised workloads, up to maxObjects.
type releaseWorkloads struct {
	install   InstallKind
	workloads []releaseWorkload
}

type releaseWorkload struct {
	ref   ObjectRef
	image string // its first container's
}

// of are the workloads of the release that run rule's component: those whose
// image has the name of one of rule's (a mirror renames the path, seldom the
// name), else all of them; and the image of the first.
func (p *releaseWorkloads) of(rule *componentRule) (string, []ObjectRef) {
	names := map[string]bool{}
	for _, image := range rule.images {
		names[lastSegment(image)] = true
	}
	chosen := make([]releaseWorkload, 0, len(p.workloads))
	for _, w := range p.workloads {
		if names[lastSegment(imagePath(w.image))] {
			chosen = append(chosen, w)
		}
	}
	if len(chosen) == 0 {
		chosen = p.workloads
	}
	refs := make([]ObjectRef, 0, len(chosen))
	for _, w := range chosen {
		refs = append(refs, w.ref)
	}
	return chosen[0].image, refs
}

func lastSegment(path string) string { return path[strings.LastIndex(path, "/")+1:] }

// collectComponents finds the components of platform's rules.
func collectComponents(ctx context.Context, core kubernetes.Interface, served ServedAPIs, platform Platform, opts Options) (componentScan, Coverage) {
	dsType, deployType := served.ResourceType(daemonSetGVK), served.ResourceType(deploymentGVK)
	lists := []struct {
		what string
		page func(metav1.ListOptions) (workloadPage, error)
	}{
		{"list DaemonSets", func(list metav1.ListOptions) (workloadPage, error) {
			page, err := core.AppsV1().DaemonSets("").List(ctx, list)
			if err != nil {
				return workloadPage{}, err
			}
			out := workloadPage{next: page.Continue, remaining: page.RemainingItemCount}
			for i := range page.Items {
				out.items = append(out.items, workloadOf("DaemonSet", dsType, &page.Items[i].ObjectMeta, &page.Items[i].Spec.Template.Spec))
			}
			return out, nil
		}},
		{"list Deployments", func(list metav1.ListOptions) (workloadPage, error) {
			page, err := core.AppsV1().Deployments("").List(ctx, list)
			if err != nil {
				return workloadPage{}, err
			}
			out := workloadPage{next: page.Continue, remaining: page.RemainingItemCount}
			for i := range page.Items {
				out.items = append(out.items, workloadOf("Deployment", deployType, &page.Items[i].ObjectMeta, &page.Items[i].Spec.Template.Spec))
			}
			return out, nil
		}},
	}
	scan := newComponentScan(platform)
	scanned, total := 0, 0
	var partial []Coverage
	for _, source := range lists {
		read, more, err := readWorkloads(source.page, opts, &scan)
		scanned += read
		total += read + more
		if err != nil {
			partial = append(partial, partialOf(err, source.what, read, read))
		} else if more > 0 {
			partial = append(partial, Coverage{State: CoveragePartial, Note: "Too many workloads to read them all."})
		}
	}
	return scan, componentsCoverage(scanned, total, partial)
}

// readWorkloads reads one kind's pages into scan; how many it read, how many
// it left (past the object limit), and the error that stopped it.
func readWorkloads(page func(metav1.ListOptions) (workloadPage, error), opts Options, scan *componentScan) (int, int, error) {
	list := metav1.ListOptions{Limit: opts.PageSize}
	read := 0
	for {
		got, err := page(list)
		if err != nil {
			return read, 0, err
		}
		for i := range got.items {
			read++
			scan.record(got.items[i])
		}
		if got.next == "" {
			return read, 0, nil
		}
		if read >= opts.ObjectLimit {
			return read, max(remaining(got.remaining), 1), nil
		}
		list.Continue = got.next
	}
}

// record adds a workload to its component, if its main containers run a
// recognised image (init containers are not: aws-node's runs an older image
// than the CNI itself); else, if a Helm release owns it, to that release's
// unrecognised workloads. A third-party copy the provider manages or builds
// is left out. With several installs, the oldest version speaks for the
// component, and so does how that one was installed.
func (s *componentScan) record(w workload) {
	if len(w.containers) == 0 {
		return
	}
	managed := providerManaged(w.labels)
	for _, container := range w.containers {
		rule := recognise(container.Image, s.platform)
		if rule == nil {
			continue
		}
		if rule.thirdParty() && (managed || providerBuild(container.Image)) {
			return
		}
		install, release := installOf(w.managers, w.annotations)
		s.add(rule.id, container.Image, imageTag(container.Image), false, install, release, []ObjectRef{w.ref})
		if release != "" {
			if s.releases[rule.id] == nil {
				s.releases[rule.id] = map[string]bool{}
			}
			s.releases[rule.id][release] = true
		}
		return
	}
	release := helmReleaseOf(w.annotations)
	if release == "" || managed {
		return
	}
	pending := s.byRelease[release]
	if pending == nil {
		pending = &releaseWorkloads{}
		pending.install, _ = installOf(w.managers, w.annotations)
		s.byRelease[release] = pending
	}
	if len(pending.workloads) < maxObjects {
		pending.workloads = append(pending.workloads, releaseWorkload{ref: w.ref, image: w.containers[0].Image})
	}
}

// add puts workloads on component id; version replaces its own when older
// (or when it has none), with the image, where it came from and the install.
func (s *componentScan) add(id, image, version string, fromChart bool, install InstallKind, release string, workloads []ObjectRef) {
	component := s.found[id]
	if component == nil {
		component = &ComponentFacts{ID: id}
		s.found[id] = component
	}
	for _, ref := range workloads {
		if len(component.Workloads) < maxObjects {
			component.Workloads = append(component.Workloads, ref)
		}
	}
	if component.Image == "" || olderTag(version, component.Version) {
		component.Image, component.Version, component.FromChart = image, version, fromChart
		component.Install, component.HelmRelease = install, release
	}
}

// withCharts completes the scan with the releases' charts: a recognised
// component installed by its own chart and with no version in its tag takes
// the chart's appVersion; a release whose chart installs a component, and no
// image of it was seen in, is another install of that component (the oldest
// version still speaks for it). The components come out sorted by id.
func (s *componentScan) withCharts(charts map[string]HelmChart) []ComponentFacts {
	for _, component := range s.found {
		chart, ok := charts[component.HelmRelease]
		rule := componentRuleOf(component.ID)
		if !ok || component.Install != InstallHelm || !rule.thirdParty() || recogniseChart(chart.Name, s.platform) != rule {
			continue
		}
		if _, parsed := parseAddonVersion(component.Version); !parsed && chart.AppVersion != "" {
			component.Version, component.FromChart = chart.AppVersion, true
		}
	}
	releases := make([]string, 0, len(s.byRelease))
	for release := range s.byRelease {
		releases = append(releases, release)
	}
	sort.Strings(releases) // the same release wins on every run
	for _, release := range releases {
		chart := charts[release]
		rule := recogniseChart(chart.Name, s.platform)
		if rule == nil || s.releases[rule.id][release] {
			continue // no component's chart, or its image was seen there
		}
		pending := s.byRelease[release]
		image, workloads := pending.of(rule)
		s.add(rule.id, image, chart.AppVersion, true, pending.install, release, workloads)
	}
	return sortedComponents(s.found)
}

// olderTag: tag is a version older than current's, or current is no version.
func olderTag(tag, current string) bool {
	now, ok := parseAddonVersion(current)
	if !ok {
		return true
	}
	next, ok := parseAddonVersion(tag)
	return ok && next.compare(now) < 0
}

func sortedComponents(found map[string]*ComponentFacts) []ComponentFacts {
	out := make([]ComponentFacts, 0, len(found))
	for _, component := range found {
		out = append(out, *component)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

// componentsCoverage is checked when both lists were read whole; partial when
// some were read; else the first failure's state.
func componentsCoverage(scanned, total int, partial []Coverage) Coverage {
	coverage := Coverage{State: CoverageChecked, Scanned: scanned, Total: total}
	if len(partial) == 0 {
		return coverage
	}
	coverage.State = CoveragePartial
	if scanned == 0 {
		coverage.State = partial[0].State
	}
	notes := make([]string, 0, len(partial))
	for _, part := range partial {
		notes = append(notes, sentence(part.Note))
	}
	coverage.Note = strings.Join(notes, " ")
	return coverage
}

// volumeplugins.go: the in-tree volume plugins Kubernetes removed, and the
// rule on the PersistentVolumes and StorageClasses still naming them. A plugin
// with CSI migration keeps working through its CSI driver, so its objects
// break only where the cluster lacks that driver (no CSIDriver object) — from
// the minor its migration is on by default, which may come before the in-tree
// code's removal (Portworx); one removed without migration leaves its volumes
// unmountable and its StorageClasses unable to provision. Where every
// PersistentVolume was read and none uses the plugin, only new claims on its
// StorageClasses break: a Warning, not a Blocker. When the cluster's default
// StorageClass is one of the plugin's, the finding says so: claims that name
// no class break too. Volumes declared inline in pods are not read (that
// would take every pod's spec): the coverage says so.
//
// Sources, checked on volumePluginsChecked:
// kubernetes.io/docs/reference/storage/volume-types/, the CSI migration status
// (kubernetes.io/blog/2022/09/26/storage-in-tree-to-csi-migration-status-update-1.25/)
// and the release notes of 1.31 (cephfs, rbd) and 1.36 (portworxVolume).
package upgrade

import (
	"fmt"
	"sort"
	"strings"

	corev1 "k8s.io/api/core/v1"
)

const volumePluginsChecked = "2026-12-13"

// inTreePlugin is a removed in-tree volume plugin.
type inTreePlugin struct {
	field       string // its PersistentVolume source field
	provisioner string // its in-tree provisioner; "" when it had none
	removed     Minor
	driver      string // the CSI driver its volumes migrate to; "" without migration
	// migratedIn is the minor whose CSI migration serves its volumes by
	// default, when that is before removed (zero: removed).
	migratedIn Minor
	// uses: a PersistentVolume source is of this plugin.
	uses func(*corev1.PersistentVolumeSource) bool
}

// needsDriverFrom is the minor from which the plugin's volumes work only
// through its CSI driver.
func (p inTreePlugin) needsDriverFrom() Minor {
	if !p.migratedIn.IsZero() {
		return p.migratedIn
	}
	return p.removed
}

type pvSource = corev1.PersistentVolumeSource

var inTreePlugins = []inTreePlugin{
	{field: "awsElasticBlockStore", provisioner: "kubernetes.io/aws-ebs", removed: Minor{Major: 1, Minor: 27}, driver: "ebs.csi.aws.com",
		uses: func(s *pvSource) bool { return s.AWSElasticBlockStore != nil }},
	{field: "azureDisk", provisioner: "kubernetes.io/azure-disk", removed: Minor{Major: 1, Minor: 27}, driver: "disk.csi.azure.com",
		uses: func(s *pvSource) bool { return s.AzureDisk != nil }},
	{field: "azureFile", provisioner: "kubernetes.io/azure-file", removed: Minor{Major: 1, Minor: 30}, driver: "file.csi.azure.com",
		uses: func(s *pvSource) bool { return s.AzureFile != nil }},
	{field: "cinder", provisioner: "kubernetes.io/cinder", removed: Minor{Major: 1, Minor: 26}, driver: "cinder.csi.openstack.org",
		uses: func(s *pvSource) bool { return s.Cinder != nil }},
	{field: "gcePersistentDisk", provisioner: "kubernetes.io/gce-pd", removed: Minor{Major: 1, Minor: 28}, driver: "pd.csi.storage.gke.io",
		uses: func(s *pvSource) bool { return s.GCEPersistentDisk != nil }},
	{field: "vsphereVolume", provisioner: "kubernetes.io/vsphere-volume", removed: Minor{Major: 1, Minor: 30}, driver: "csi.vsphere.vmware.com",
		uses: func(s *pvSource) bool { return s.VsphereVolume != nil }},
	// CSIMigrationPortworx is on by default from 1.31, GA in 1.33 (feature-gates-removed).
	{field: "portworxVolume", provisioner: "kubernetes.io/portworx-volume", removed: Minor{Major: 1, Minor: 36}, driver: "pxd.portworx.com",
		migratedIn: Minor{Major: 1, Minor: 31}, uses: func(s *pvSource) bool { return s.PortworxVolume != nil }},
	{field: "glusterfs", provisioner: "kubernetes.io/glusterfs", removed: Minor{Major: 1, Minor: 26},
		uses: func(s *pvSource) bool { return s.Glusterfs != nil }},
	{field: "cephfs", removed: Minor{Major: 1, Minor: 31},
		uses: func(s *pvSource) bool { return s.CephFS != nil }},
	{field: "rbd", provisioner: "kubernetes.io/rbd", removed: Minor{Major: 1, Minor: 31},
		uses: func(s *pvSource) bool { return s.RBD != nil }},
	{field: "flocker", provisioner: "kubernetes.io/flocker", removed: Minor{Major: 1, Minor: 25},
		uses: func(s *pvSource) bool { return s.Flocker != nil }},
	{field: "quobyte", provisioner: "kubernetes.io/quobyte", removed: Minor{Major: 1, Minor: 25},
		uses: func(s *pvSource) bool { return s.Quobyte != nil }},
	{field: "storageos", provisioner: "kubernetes.io/storageos", removed: Minor{Major: 1, Minor: 25},
		uses: func(s *pvSource) bool { return s.StorageOS != nil }},
	{field: "scaleIO", provisioner: "kubernetes.io/scaleio", removed: Minor{Major: 1, Minor: 22},
		uses: func(s *pvSource) bool { return s.ScaleIO != nil }},
	{field: "photonPersistentDisk", provisioner: "kubernetes.io/photon-pd", removed: Minor{Major: 1, Minor: 16},
		uses: func(s *pvSource) bool { return s.PhotonPersistentDisk != nil }},
}

// inTreeOfVolume is the removed in-tree plugin a PersistentVolume uses ("").
func inTreeOfVolume(source *corev1.PersistentVolumeSource) string {
	for _, plugin := range inTreePlugins {
		if plugin.uses(source) {
			return plugin.field
		}
	}
	return ""
}

// inTreeOfProvisioner is the removed in-tree plugin a StorageClass's
// provisioner names ("").
func inTreeOfProvisioner(provisioner string) string {
	for _, plugin := range inTreePlugins {
		if plugin.provisioner != "" && plugin.provisioner == provisioner {
			return plugin.field
		}
	}
	return ""
}

// volumePlugins judges the objects of each removed plugin.
func (e *evaluation) volumePlugins() {
	volumes := e.facts.Volumes
	for _, plugin := range inTreePlugins {
		use := volumes.InTree[plugin.field]
		if use == nil || (plugin.driver != "" && volumes.Drivers[plugin.driver]) {
			continue // nothing uses it, or its CSI driver serves it (the coverage says)
		}
		due := plugin.removed
		if plugin.driver != "" {
			due = plugin.needsDriverFrom()
		}
		step, ok := e.stepFor(due)
		if !ok {
			continue
		}
		finding := inTreeFinding(plugin, use, e.current, step, &volumes)
		finding.Evidence = inTreeEvidence(use, plugin.field)
		for _, ref := range append(append([]ObjectRef{}, use.Volumes...), use.Classes...) {
			finding.addObject(ref)
		}
		finding.MoreObjects += use.VolumeCount - len(use.Volumes) + use.ClassCount - len(use.Classes)
		e.add(finding)
	}
}

// What breaks when no PersistentVolume uses the plugin: noVolumes when the
// driver is known to be missing (or there is no migration), noVolumesIfNoDriver
// when the cluster's CSI drivers could not be read.
const (
	noVolumes           = " No PersistentVolume uses the plugin: new PersistentVolumeClaims on these StorageClasses get no volume."
	noVolumesIfNoDriver = " No PersistentVolume uses the plugin: without the driver, new PersistentVolumeClaims on these StorageClasses get no volume."
)

// inTreeFinding says what the plugin's removal does to its objects: on step,
// or on the cluster as it is at current (step zero) when it has happened. A
// Blocker while volumes use the plugin (or not every volume was read); a
// Warning when only StorageClasses name it, since only new claims break, and
// whenever the cluster's CSI drivers could not be read for a migrated plugin.
func inTreeFinding(plugin inTreePlugin, use *InTreeUse, current, step Minor, volumes *VolumeFacts) Finding {
	finding := Finding{Check: CheckVolumePlugins, Severity: SeverityBlocker, Step: step}
	if !step.IsZero() {
		finding.Timing = TimingBeforeControlPlane
	}
	objects := "volumes"
	onlyClasses := use.VolumeCount == 0 && volumes.PVsRead
	if onlyClasses {
		finding.Severity, objects = SeverityWarning, "StorageClasses"
	}
	removed := fmt.Sprintf("the in-tree plugin is removed in %s", plugin.removed)
	if !current.Less(plugin.removed) {
		removed = fmt.Sprintf("the in-tree plugin was removed in %s", plugin.removed)
	}
	switch {
	case plugin.driver == "" && onlyClasses:
		finding.Title = fmt.Sprintf("%s %s on a removed plugin", plugin.field, objects)
		finding.Detail = upperFirst(removed) + " with no migration." + noVolumes
		finding.Action = "Delete these StorageClasses, and move what uses them to a StorageClass of a CSI driver."
	case plugin.driver == "":
		finding.Title = fmt.Sprintf("%s %s on a removed plugin", plugin.field, objects)
		finding.Detail = fmt.Sprintf("%s with no migration: %s volumes cannot be mounted, and their StorageClasses cannot provision.",
			upperFirst(removed), plugin.field)
		finding.Action = "Move the data to volumes of a CSI driver, then delete these PersistentVolumes and StorageClasses."
	default:
		migratedFinding(&finding, plugin, use, current, step, removed, objects, volumes.DriversRead)
		switch {
		case onlyClasses && volumes.DriversRead:
			finding.Detail += noVolumes
		case onlyClasses:
			finding.Detail += noVolumesIfNoDriver
		}
	}
	if use.Default != "" {
		finding.Detail += defaultClassText(use.Default, plugin.driver != "" && !volumes.DriversRead)
		finding.Action += " Make a StorageClass of a CSI provisioner the cluster's default."
	}
	if use.VolumeCount == 0 && !volumes.PVsRead {
		finding.Detail += " Not every PersistentVolume was read: some may use the plugin."
	}
	return finding
}

// defaultClassText says that claims naming no StorageClass break too: the
// cluster's default class is one of the plugin's. driverUnknown: the cluster's
// CSI drivers could not be read.
func defaultClassText(class string, driverUnknown bool) string {
	if driverUnknown {
		return fmt.Sprintf(" %s is the cluster's default StorageClass: without the driver, new claims that name no StorageClass get no volume either.", class)
	}
	return fmt.Sprintf(" %s is the cluster's default StorageClass: new claims that name no StorageClass get no volume either.", class)
}

// migratedFinding words the finding of a plugin with CSI migration whose
// driver the cluster lacks, or may lack when its drivers could not be read.
func migratedFinding(finding *Finding, plugin inTreePlugin, use *InTreeUse, current, step Minor, removed, objects string, driversRead bool) {
	when := fmt.Sprintf("On %s", current)
	if !step.IsZero() {
		when = fmt.Sprintf("From %s", step)
	}
	works := fmt.Sprintf("%s %s volumes work only through CSI migration to %s (%s)", when, plugin.field, plugin.driver, removed)
	if driversRead {
		finding.Title = fmt.Sprintf("%s %s without the %s CSI driver", plugin.field, objects, plugin.driver)
		finding.Detail = fmt.Sprintf("%s, and the cluster has no CSIDriver %s.", works, plugin.driver)
		finding.Action = fmt.Sprintf("Install the %s CSI driver.", plugin.driver)
	} else {
		finding.Severity = SeverityWarning
		finding.Title = fmt.Sprintf("%s %s may lack the %s CSI driver", plugin.field, objects, plugin.driver)
		finding.Detail = works + ". The cluster's CSI drivers could not be read."
		finding.Action = fmt.Sprintf("Make sure the %s CSI driver is installed.", plugin.driver)
	}
	if use.ClassCount > 0 {
		finding.Action += fmt.Sprintf(" Point new StorageClasses at the %s provisioner.", plugin.driver)
	}
}

func inTreeEvidence(use *InTreeUse, field string) []string {
	var evidence []string
	if use.VolumeCount > 0 {
		evidence = append(evidence, fmt.Sprintf("%d %s %s.", use.VolumeCount,
			plural(use.VolumeCount, "PersistentVolume uses", "PersistentVolumes use"), field))
	}
	if use.ClassCount > 0 {
		evidence = append(evidence, fmt.Sprintf("%d %s with %s.", use.ClassCount,
			plural(use.ClassCount, "StorageClass provisions", "StorageClasses provision"), strings.Join(use.Provisioners, ", ")))
	}
	return evidence
}

// volumesCoverage is the coverage of the volume check, with the plugins CSI
// migration serves and what the check does not read.
func (e *evaluation) volumesCoverage() Coverage {
	coverage := withCheck(e.facts.VolumesCoverage, CheckVolumePlugins)
	var served []string
	for _, plugin := range inTreePlugins {
		use := e.facts.Volumes.InTree[plugin.field]
		if use != nil && plugin.driver != "" && e.facts.Volumes.Drivers[plugin.driver] {
			served = append(served, fmt.Sprintf("%s (%s) by %s", plugin.field, inTreeCounts(use), plugin.driver))
		}
	}
	sort.Strings(served)
	var notes []string
	if coverage.Note != "" {
		notes = append(notes, coverage.Note)
	}
	if len(served) > 0 {
		notes = append(notes, "Served through CSI migration: "+strings.Join(served, "; ")+".")
	}
	notes = append(notes, "Volumes declared inline in pods are not checked.")
	coverage.Note = strings.Join(notes, " ")
	return coverage
}

func inTreeCounts(use *InTreeUse) string {
	var parts []string
	if use.VolumeCount > 0 {
		parts = append(parts, fmt.Sprintf("%d %s", use.VolumeCount, plural(use.VolumeCount, "PersistentVolume", "PersistentVolumes")))
	}
	if use.ClassCount > 0 {
		parts = append(parts, fmt.Sprintf("%d %s", use.ClassCount, plural(use.ClassCount, "StorageClass", "StorageClasses")))
	}
	return strings.Join(parts, ", ")
}

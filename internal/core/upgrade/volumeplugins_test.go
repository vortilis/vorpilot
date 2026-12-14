// volumeplugins_test.go: the volume pass reads in-tree volumes, in-tree
// StorageClasses and CSI drivers in one go and keeps node-local claims for the
// drain check; the rule blocks a migrated plugin only without its driver, a
// plugin with no migration always, on the step that removes it or on the
// cluster as it is — and only warns when no volume uses it, just
// StorageClasses; the coverage names what CSI migration serves.
package upgrade

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	storagev1 "k8s.io/api/storage/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	kubefake "k8s.io/client-go/kubernetes/fake"
	k8stesting "k8s.io/client-go/testing"
)

func pv(name string, source corev1.PersistentVolumeSource) *corev1.PersistentVolume {
	return &corev1.PersistentVolume{ObjectMeta: metav1.ObjectMeta{Name: name}, Spec: corev1.PersistentVolumeSpec{PersistentVolumeSource: source}}
}

func storageCluster() *kubefake.Clientset {
	return kubefake.NewClientset(
		pv("ebs-1", corev1.PersistentVolumeSource{AWSElasticBlockStore: &corev1.AWSElasticBlockStoreVolumeSource{VolumeID: "vol-1"}}),
		pv("ebs-2", corev1.PersistentVolumeSource{AWSElasticBlockStore: &corev1.AWSElasticBlockStoreVolumeSource{VolumeID: "vol-2"}}),
		pv("gluster", corev1.PersistentVolumeSource{Glusterfs: &corev1.GlusterfsPersistentVolumeSource{EndpointsName: "g", Path: "v"}}),
		pv("csi", corev1.PersistentVolumeSource{CSI: &corev1.CSIPersistentVolumeSource{Driver: "ebs.csi.aws.com", VolumeHandle: "vol-3"}}),
		&storagev1.StorageClass{ObjectMeta: metav1.ObjectMeta{Name: "gp2", Annotations: map[string]string{defaultClassAnnotation: "true"}},
			Provisioner: "kubernetes.io/aws-ebs"},
		&storagev1.StorageClass{ObjectMeta: metav1.ObjectMeta{Name: "px", Annotations: map[string]string{defaultClassAnnotation: "false"}},
			Provisioner: "kubernetes.io/portworx-volume"},
		&storagev1.StorageClass{ObjectMeta: metav1.ObjectMeta{Name: "gp3"}, Provisioner: "ebs.csi.aws.com"},
		&storagev1.CSIDriver{ObjectMeta: metav1.ObjectMeta{Name: "ebs.csi.aws.com"}},
	)
}

func TestCollectStorage(t *testing.T) {
	volumes, coverage, local := collectStorage(context.Background(), Sources{Core: storageCluster()}, testServed(), RulesFor(PlatformKubernetes), Options{}.withDefaults())
	require.Equal(t, CoverageChecked, coverage.State)
	require.Equal(t, 7, coverage.Scanned, "4 volumes and 3 classes")
	require.Equal(t, CoverageNotApplicable, local.coverage.State, "kubeadm keeps the node")
	require.True(t, volumes.DriversRead)
	require.True(t, volumes.PVsRead)
	require.True(t, volumes.Drivers["ebs.csi.aws.com"])
	ebs := volumes.InTree["awsElasticBlockStore"]
	require.Equal(t, 2, ebs.VolumeCount)
	require.Equal(t, 1, ebs.ClassCount)
	require.Equal(t, []string{"kubernetes.io/aws-ebs"}, ebs.Provisioners)
	require.Equal(t, "gp2", ebs.Classes[0].Name)
	require.Equal(t, "gp2", ebs.Default, "the default StorageClass")
	require.Equal(t, 1, volumes.InTree["glusterfs"].VolumeCount)
	require.Equal(t, 1, volumes.InTree["portworxVolume"].ClassCount)
	require.Empty(t, volumes.InTree["portworxVolume"].Default, `"false" is not the default`)
	require.Len(t, volumes.InTree, 3, "CSI volumes and classes are not in-tree")
}

func TestCollectStorage_RefusedDriversLeaveThemUnknown(t *testing.T) {
	core := storageCluster()
	core.PrependReactor("list", "csidrivers", func(k8stesting.Action) (bool, runtime.Object, error) {
		return true, nil, apierrors.NewForbidden(schema.GroupResource{Group: "storage.k8s.io", Resource: "csidrivers"}, "", errors.New("no"))
	})
	volumes, coverage, _ := collectStorage(context.Background(), Sources{Core: core}, testServed(), RulesFor(PlatformKubernetes), Options{}.withDefaults())
	require.False(t, volumes.DriversRead)
	require.Equal(t, CoveragePartial, coverage.State)
	require.Contains(t, coverage.Note, "CSI drivers: No permission to list CSIDrivers.")
}

func TestStorageCoverage(t *testing.T) {
	refused := Coverage{State: CoverageNoAccess, Note: "No permission."}
	checked := Coverage{State: CoverageChecked}
	require.Equal(t, CoverageNoAccess, storageCoverage(refused, refused, checked).State, "nothing read")
	require.Equal(t, CoveragePartial, storageCoverage(refused, checked, checked).State)
	require.Equal(t, CoverageChecked, storageCoverage(checked, checked, checked).State)
}

// volumeFacts is VolumeFacts, every list read, with the drivers given.
func volumeFacts(drivers ...string) VolumeFacts {
	facts := VolumeFacts{InTree: map[string]*InTreeUse{}, Drivers: map[string]bool{}, DriversRead: true, PVsRead: true}
	for _, driver := range drivers {
		facts.Drivers[driver] = true
	}
	return facts
}

func TestVolumePlugins(t *testing.T) {
	facts := testFacts(t, "v1.31.4", PlatformKubernetes)
	facts.Volumes = volumeFacts()
	facts.Volumes.use("awsElasticBlockStore").VolumeCount = 2
	facts.Volumes.InTree["awsElasticBlockStore"].Volumes = []ObjectRef{{Kind: "PersistentVolume", Name: "ebs-1"}}
	facts.Volumes.use("glusterfs").VolumeCount = 1
	px := facts.Volumes.use("portworxVolume")
	px.ClassCount, px.Classes, px.Provisioners = 1, []ObjectRef{{Kind: "StorageClass", Name: "px"}}, []string{"kubernetes.io/portworx-volume"}
	report := Evaluate(facts, testSupport(t), testNow)
	byTitle := map[string]Finding{}
	for _, finding := range findings(report, CheckVolumePlugins) {
		byTitle[finding.Title] = finding
	}
	require.Len(t, byTitle, 3)

	ebs := byTitle["awsElasticBlockStore volumes without the ebs.csi.aws.com CSI driver"]
	require.Equal(t, SeverityBlocker, ebs.Severity)
	require.True(t, ebs.Step.IsZero(), "removed in 1.27: broken now")
	require.Equal(t, TimingNone, ebs.Timing)
	require.Equal(t, "On 1.31 awsElasticBlockStore volumes work only through CSI migration to ebs.csi.aws.com (the in-tree plugin was removed in 1.27), and the cluster has no CSIDriver ebs.csi.aws.com.", ebs.Detail)
	require.Equal(t, []string{"2 PersistentVolumes use awsElasticBlockStore."}, ebs.Evidence)
	require.Equal(t, 1, ebs.MoreObjects)

	gluster := byTitle["glusterfs volumes on a removed plugin"]
	require.True(t, gluster.Step.IsZero())
	require.Equal(t, "The in-tree plugin was removed in 1.26 with no migration: glusterfs volumes cannot be mounted, and their StorageClasses cannot provision.", gluster.Detail)

	portworx := byTitle["portworxVolume StorageClasses without the pxd.portworx.com CSI driver"]
	require.True(t, portworx.Step.IsZero(), "CSI migration serves Portworx by default from 1.31, before its removal")
	require.Equal(t, SeverityWarning, portworx.Severity, "no volume uses it: only new claims break")
	require.Equal(t, "On 1.31 portworxVolume volumes work only through CSI migration to pxd.portworx.com (the in-tree plugin is removed in 1.36), "+
		"and the cluster has no CSIDriver pxd.portworx.com. No PersistentVolume uses the plugin: new PersistentVolumeClaims on these StorageClasses get no volume.", portworx.Detail)
	require.Equal(t, []string{"1 StorageClass provisions with kubernetes.io/portworx-volume."}, portworx.Evidence)
	require.Contains(t, portworx.Action, "Point new StorageClasses at the pxd.portworx.com provisioner.")
}

// StorageClasses alone break only new claims: a Warning, with or without
// migration — unless not every PersistentVolume was read, where volumes on
// the plugin may hide.
func TestVolumePlugins_StorageClassesWithoutVolumes(t *testing.T) {
	facts := testFacts(t, "v1.31.4", PlatformEKS)
	facts.Volumes = volumeFacts()
	gp2 := facts.Volumes.use("awsElasticBlockStore")
	gp2.ClassCount, gp2.Classes, gp2.Provisioners = 1, []ObjectRef{{Kind: "StorageClass", Name: "gp2"}}, []string{"kubernetes.io/aws-ebs"}
	rbd := facts.Volumes.use("rbd")
	rbd.ClassCount, rbd.Classes, rbd.Provisioners = 1, []ObjectRef{{Kind: "StorageClass", Name: "ceph"}}, []string{"kubernetes.io/rbd"}
	byTitle := map[string]Finding{}
	for _, finding := range findings(Evaluate(facts, testSupport(t), testNow), CheckVolumePlugins) {
		byTitle[finding.Title] = finding
	}
	require.Len(t, byTitle, 2)
	ebs := byTitle["awsElasticBlockStore StorageClasses without the ebs.csi.aws.com CSI driver"]
	require.Equal(t, SeverityWarning, ebs.Severity)
	require.Contains(t, ebs.Detail, "new PersistentVolumeClaims on these StorageClasses get no volume")
	ceph := byTitle["rbd StorageClasses on a removed plugin"]
	require.Equal(t, SeverityWarning, ceph.Severity)
	require.Equal(t, "The in-tree plugin was removed in 1.31 with no migration. No PersistentVolume uses the plugin: new PersistentVolumeClaims on these StorageClasses get no volume.", ceph.Detail)
	require.Equal(t, "Delete these StorageClasses, and move what uses them to a StorageClass of a CSI driver.", ceph.Action)

	gp2.VolumeCount = 1
	ebs = findings(Evaluate(facts, testSupport(t), testNow), CheckVolumePlugins)[0]
	require.Equal(t, "awsElasticBlockStore volumes without the ebs.csi.aws.com CSI driver", ebs.Title)
	require.Equal(t, SeverityBlocker, ebs.Severity, "a volume on the plugin")

	gp2.VolumeCount = 0
	facts.Volumes.DriversRead = false
	ebs = findings(Evaluate(facts, testSupport(t), testNow), CheckVolumePlugins)[0]
	require.Equal(t, "awsElasticBlockStore StorageClasses may lack the ebs.csi.aws.com CSI driver", ebs.Title)
	require.True(t, strings.HasSuffix(ebs.Detail, "The cluster's CSI drivers could not be read. No PersistentVolume uses the plugin: "+
		"without the driver, new PersistentVolumeClaims on these StorageClasses get no volume."), ebs.Detail)

	facts.Volumes.DriversRead = true
	gp2.Default = "gp2"
	ebs = findings(Evaluate(facts, testSupport(t), testNow), CheckVolumePlugins)[0]
	require.Equal(t, SeverityWarning, ebs.Severity, "no volume uses it: still only new claims")
	require.True(t, strings.HasSuffix(ebs.Detail, "get no volume. gp2 is the cluster's default StorageClass: new claims that name no StorageClass get no volume either."), ebs.Detail)
	require.True(t, strings.HasSuffix(ebs.Action, " Make a StorageClass of a CSI provisioner the cluster's default."), ebs.Action)
	facts.Volumes.DriversRead = false
	ebs = findings(Evaluate(facts, testSupport(t), testNow), CheckVolumePlugins)[0]
	require.Contains(t, ebs.Detail, "gp2 is the cluster's default StorageClass: without the driver, new claims")
	facts.Volumes.DriversRead = true
	gp2.Default = ""

	facts.Volumes.PVsRead = false
	for _, finding := range findings(Evaluate(facts, testSupport(t), testNow), CheckVolumePlugins) {
		require.Equal(t, SeverityBlocker, finding.Severity, finding.Title)
		require.True(t, strings.HasSuffix(finding.Detail, " Not every PersistentVolume was read: some may use the plugin."), finding.Detail)
	}
}

func TestVolumePlugins_OnTheStepThatNeedsTheDriver(t *testing.T) {
	facts := testFacts(t, "v1.30.9", PlatformKubernetes)
	facts.Volumes = volumeFacts()
	facts.Volumes.use("portworxVolume").VolumeCount = 1
	facts.Volumes.use("cephfs").VolumeCount = 1
	byTitle := map[string]Finding{}
	for _, finding := range findings(Evaluate(facts, testSupport(t), testNow), CheckVolumePlugins) {
		byTitle[finding.Title] = finding
	}
	portworx := byTitle["portworxVolume volumes without the pxd.portworx.com CSI driver"]
	require.Equal(t, minor("1.31"), portworx.Step)
	require.Equal(t, TimingBeforeControlPlane, portworx.Timing)
	require.Equal(t, "From 1.31 portworxVolume volumes work only through CSI migration to pxd.portworx.com (the in-tree plugin is removed in 1.36), and the cluster has no CSIDriver pxd.portworx.com.", portworx.Detail)
	cephfs := byTitle["cephfs volumes on a removed plugin"]
	require.Equal(t, minor("1.31"), cephfs.Step)
	require.Contains(t, cephfs.Detail, "The in-tree plugin is removed in 1.31 with no migration")
}

// Each plugin recognises its own source field, and only it.
func TestInTreePluginsRecogniseTheirOwnSource(t *testing.T) {
	sources := map[string]corev1.PersistentVolumeSource{
		"awsElasticBlockStore": {AWSElasticBlockStore: &corev1.AWSElasticBlockStoreVolumeSource{}},
		"azureDisk":            {AzureDisk: &corev1.AzureDiskVolumeSource{}},
		"azureFile":            {AzureFile: &corev1.AzureFilePersistentVolumeSource{}},
		"cinder":               {Cinder: &corev1.CinderPersistentVolumeSource{}},
		"gcePersistentDisk":    {GCEPersistentDisk: &corev1.GCEPersistentDiskVolumeSource{}},
		"vsphereVolume":        {VsphereVolume: &corev1.VsphereVirtualDiskVolumeSource{}},
		"portworxVolume":       {PortworxVolume: &corev1.PortworxVolumeSource{}},
		"glusterfs":            {Glusterfs: &corev1.GlusterfsPersistentVolumeSource{}},
		"cephfs":               {CephFS: &corev1.CephFSPersistentVolumeSource{}},
		"rbd":                  {RBD: &corev1.RBDPersistentVolumeSource{}},
		"flocker":              {Flocker: &corev1.FlockerVolumeSource{}},
		"quobyte":              {Quobyte: &corev1.QuobyteVolumeSource{}},
		"storageos":            {StorageOS: &corev1.StorageOSPersistentVolumeSource{}},
		"scaleIO":              {ScaleIO: &corev1.ScaleIOPersistentVolumeSource{}},
		"photonPersistentDisk": {PhotonPersistentDisk: &corev1.PhotonPersistentDiskVolumeSource{}},
	}
	require.Len(t, sources, len(inTreePlugins))
	for field, source := range sources {
		require.Equal(t, field, inTreeOfVolume(&source), field)
	}
	require.Empty(t, inTreeOfVolume(&corev1.PersistentVolumeSource{CSI: &corev1.CSIPersistentVolumeSource{}}))
	require.Empty(t, inTreeOfVolume(&corev1.PersistentVolumeSource{NFS: &corev1.NFSVolumeSource{}}))
}

func TestCollectStorage_LocalVolumesWhenThePVListStops(t *testing.T) {
	core := kubefake.NewClientset()
	for _, name := range []string{"a", "b", "c"} {
		require.NoError(t, core.Tracker().Add(&corev1.PersistentVolume{
			ObjectMeta: metav1.ObjectMeta{Name: name},
			Spec: corev1.PersistentVolumeSpec{
				PersistentVolumeSource: corev1.PersistentVolumeSource{Local: &corev1.LocalVolumeSource{Path: "/d"}},
				ClaimRef:               &corev1.ObjectReference{Namespace: "db", Name: name},
			},
			Status: corev1.PersistentVolumeStatus{Phase: corev1.VolumeBound},
		}))
	}
	// Pages of one, as a server that honours limit would give.
	core.PrependReactor("list", "persistentvolumes", func(action k8stesting.Action) (bool, runtime.Object, error) {
		cont := action.(k8stesting.ListActionImpl).GetListOptions().Continue
		next := map[string]string{"": "b", "b": "c", "c": ""}[cont]
		name := map[string]string{"": "a", "b": "b", "c": "c"}[cont]
		object, err := core.Tracker().Get(schema.GroupVersionResource{Version: "v1", Resource: "persistentvolumes"}, "", name)
		if err != nil {
			return true, nil, err
		}
		return true, &corev1.PersistentVolumeList{ListMeta: metav1.ListMeta{Continue: next}, Items: []corev1.PersistentVolume{*object.(*corev1.PersistentVolume)}}, nil
	})
	opts := Options{ObjectLimit: 2, PageSize: 1}.withDefaults()
	volumes, coverage, local := collectStorage(context.Background(), Sources{Core: core}, testServed(), RulesFor(PlatformEKS), opts)
	require.False(t, volumes.PVsRead)
	require.Equal(t, CoveragePartial, coverage.State)
	require.Equal(t, CoveragePartial, local.coverage.State, "the claims of the unread volumes were not looked for")
	require.Contains(t, local.coverage.Note, "Too many PersistentVolumes")

	core.PrependReactor("list", "persistentvolumes", func(k8stesting.Action) (bool, runtime.Object, error) {
		return true, nil, apierrors.NewForbidden(schema.GroupResource{Resource: "persistentvolumes"}, "", errors.New("no"))
	})
	_, coverage, local = collectStorage(context.Background(), Sources{Core: core}, testServed(), RulesFor(PlatformEKS), opts)
	require.Equal(t, CoveragePartial, coverage.State, "the StorageClasses and drivers were read")
	require.Equal(t, CoverageNoAccess, local.coverage.State)
}

func TestVolumePlugins_WithTheDriverOnlyTheCoverageSays(t *testing.T) {
	facts := testFacts(t, "v1.31.4", PlatformEKS)
	facts.Volumes = volumeFacts("ebs.csi.aws.com")
	ebs := facts.Volumes.use("awsElasticBlockStore")
	ebs.VolumeCount, ebs.ClassCount = 3, 1
	report := Evaluate(facts, testSupport(t), testNow)
	require.Empty(t, findings(report, CheckVolumePlugins))
	require.Equal(t, "Served through CSI migration: awsElasticBlockStore (3 PersistentVolumes, 1 StorageClass) by ebs.csi.aws.com. Volumes declared inline in pods are not checked.",
		coverageFor(t, report, CheckVolumePlugins).Note)

	facts.Volumes = volumeFacts()
	facts.Volumes.DriversRead = false
	facts.Volumes.use("awsElasticBlockStore").VolumeCount = 1
	volumes := findings(Evaluate(facts, testSupport(t), testNow), CheckVolumePlugins)
	require.Len(t, volumes, 1)
	require.Equal(t, SeverityWarning, volumes[0].Severity, "the drivers could not be read")
	require.Contains(t, volumes[0].Detail, "could not be read")
}

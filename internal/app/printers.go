// printers.go provides setup for the printers registry.
//
// NewDefaultPrinterRegistry() creates a Registry with built-in extractors
// for all standard Kubernetes resource types.
//
// The registry is keyed by the exact GVR a subscription resolves to — the
// version discovery serves for the resource — so a resource registered under
// one version prints NAME/AGE on a cluster that serves another. A resource
// whose API version changed within the supported range (1.27–1.37) is
// registered under every version a cluster of that range serves, one shared
// extractor reading the fields all of them have (the field paths
// were checked against k8s.io/api 0.27–0.37). Only a version whose schema the
// extractor does not read is left out, and says so.
package app

import (
	"vortilis.com/vorpilot/internal/core/printers"
	"vortilis.com/vorpilot/internal/core/printers/extractors"
)

// NewDefaultPrinterRegistry creates a Registry pre-populated with built-in extractors.
// Registers extractors for all standard Kubernetes resource types.
// Unknown resources will use FallbackExtractor with NAME, AGE columns.
func NewDefaultPrinterRegistry() *printers.Registry {
	// The NAMESPACE column is disabled in the fallback — the namespace is always
	// available to the client through the object's metadata.namespace
	// (include_object=true) or structured_data.
	// When subscribed to one namespace, the column is redundant (known from the request).
	// When subscribed to all namespaces, the namespace is available from the object.
	fallback := printers.NewFallbackExtractor(false)

	// Create registry with fallback
	registry := printers.NewRegistry(fallback)
	registerCorePrinters(registry)
	registerAdditionalPrinters(registry)
	return registry
}

// registerVersions registers one extractor for group/resource under each of
// versions.
func registerVersions(registry *printers.Registry, group, resource string, extractor printers.CellExtractor, versions ...string) {
	for _, version := range versions {
		registry.Register(printers.GVRKey(group, version, resource), extractor)
	}
}

func registerCorePrinters(registry *printers.Registry) {
	// ============================================
	// Core v1 resources
	// ============================================
	registry.Register(printers.GVRKey("", "v1", "pods"), extractors.NewPodExtractor())
	registry.Register(printers.GVRKey("", "v1", "services"), extractors.NewServiceExtractor())
	registry.Register(printers.GVRKey("", "v1", "nodes"), extractors.NewNodeExtractor())
	registry.Register(printers.GVRKey("", "v1", "namespaces"), extractors.NewNamespaceExtractor())
	registry.Register(printers.GVRKey("", "v1", "configmaps"), extractors.NewConfigMapExtractor())
	registry.Register(printers.GVRKey("", "v1", "secrets"), extractors.NewSecretExtractor())
	registry.Register(printers.GVRKey("", "v1", "persistentvolumes"), extractors.NewPersistentVolumeExtractor())
	registry.Register(printers.GVRKey("", "v1", "persistentvolumeclaims"), extractors.NewPersistentVolumeClaimExtractor())
	registry.Register(printers.GVRKey("", "v1", "events"), extractors.NewEventExtractor())
	registry.Register(printers.GVRKey("", "v1", "endpoints"), extractors.NewEndpointsExtractor())
	registry.Register(printers.GVRKey("", "v1", "serviceaccounts"), extractors.NewServiceAccountExtractor())
	registry.Register(printers.GVRKey("", "v1", "replicationcontrollers"), extractors.NewReplicationControllerExtractor())
	registry.Register(printers.GVRKey("", "v1", "resourcequotas"), extractors.NewResourceQuotaExtractor())
	registry.Register(printers.GVRKey("", "v1", "podtemplates"), extractors.NewPodTemplateExtractor())
	registry.Register(printers.GVRKey("", "v1", "componentstatuses"), extractors.NewComponentStatusExtractor())
}

func registerAdditionalPrinters(registry *printers.Registry) {
	// ============================================
	// apps/v1 resources
	// ============================================
	registry.Register(printers.GVRKey("apps", "v1", "deployments"), extractors.NewDeploymentExtractor())
	registry.Register(printers.GVRKey("apps", "v1", "replicasets"), extractors.NewReplicaSetExtractor())
	registry.Register(printers.GVRKey("apps", "v1", "statefulsets"), extractors.NewStatefulSetExtractor())
	registry.Register(printers.GVRKey("apps", "v1", "daemonsets"), extractors.NewDaemonSetExtractor())
	registry.Register(printers.GVRKey("apps", "v1", "controllerrevisions"), extractors.NewControllerRevisionExtractor())

	// ============================================
	// batch/v1 resources
	// ============================================
	registry.Register(printers.GVRKey("batch", "v1", "jobs"), extractors.NewJobExtractor())
	registry.Register(printers.GVRKey("batch", "v1", "cronjobs"), extractors.NewCronJobExtractor())

	// ============================================
	// networking.k8s.io/v1 resources
	// ============================================
	registry.Register(printers.GVRKey("networking.k8s.io", "v1", "ingresses"), extractors.NewIngressExtractor())
	registry.Register(printers.GVRKey("networking.k8s.io", "v1", "ingressclasses"), extractors.NewIngressClassExtractor())
	registry.Register(printers.GVRKey("networking.k8s.io", "v1", "networkpolicies"), extractors.NewNetworkPolicyExtractor())

	// ServiceCIDR: v1alpha1 1.29–1.32, v1beta1 1.31–1.36, v1 1.33+.
	// IPAddress: v1alpha1 1.27–1.32, v1beta1 1.31–1.36, v1 1.33+.
	registerVersions(registry, "networking.k8s.io", "servicecidrs", extractors.NewServiceCIDRExtractor(), "v1alpha1", "v1beta1", "v1")
	registerVersions(registry, "networking.k8s.io", "ipaddresses", extractors.NewIPAddressExtractor(), "v1alpha1", "v1beta1", "v1")

	// ============================================
	// storage.k8s.io/v1 resources
	// ============================================
	registry.Register(printers.GVRKey("storage.k8s.io", "v1", "storageclasses"), extractors.NewStorageClassExtractor())
	registry.Register(printers.GVRKey("storage.k8s.io", "v1", "csinodes"), extractors.NewCSINodeExtractor())
	registry.Register(printers.GVRKey("storage.k8s.io", "v1", "csidrivers"), extractors.NewCSIDriverExtractor())
	registry.Register(printers.GVRKey("storage.k8s.io", "v1", "volumeattachments"), extractors.NewVolumeAttachmentExtractor())

	// VolumeAttributesClass: v1alpha1 1.29–1.34, v1beta1 1.31–1.36, v1 1.34+.
	registerVersions(registry, "storage.k8s.io", "volumeattributesclasses", extractors.NewVolumeAttributesClassExtractor(), "v1alpha1", "v1beta1", "v1")

	// storage.k8s.io/v1 CSI storage capacity
	registry.Register(printers.GVRKey("storage.k8s.io", "v1", "csistoragecapacities"), extractors.NewCSIStorageCapacityExtractor())

	// ============================================
	// rbac.authorization.k8s.io/v1 resources
	// ============================================
	registry.Register(printers.GVRKey("rbac.authorization.k8s.io", "v1", "rolebindings"), extractors.NewRoleBindingExtractor())
	registry.Register(printers.GVRKey("rbac.authorization.k8s.io", "v1", "clusterrolebindings"), extractors.NewClusterRoleBindingExtractor())

	// ============================================
	// autoscaling/v2 resources
	// ============================================
	registry.Register(printers.GVRKey("autoscaling", "v2", "horizontalpodautoscalers"), extractors.NewHPAExtractor())
	// Also register v1 for backwards compatibility
	registry.Register(printers.GVRKey("autoscaling", "v1", "horizontalpodautoscalers"), extractors.NewHPAExtractor())

	// ============================================
	// policy/v1 resources
	// ============================================
	registry.Register(printers.GVRKey("policy", "v1", "poddisruptionbudgets"), extractors.NewPDBExtractor())

	// ============================================
	// admissionregistration.k8s.io/v1 resources
	// ============================================
	registry.Register(printers.GVRKey("admissionregistration.k8s.io", "v1", "mutatingwebhookconfigurations"), extractors.NewMutatingWebhookConfigurationExtractor())
	registry.Register(printers.GVRKey("admissionregistration.k8s.io", "v1", "validatingwebhookconfigurations"), extractors.NewValidatingWebhookConfigurationExtractor())
	// ValidatingAdmissionPolicy(Binding): v1alpha1 1.26–1.31, v1beta1 1.28–1.33, v1 1.30+.
	registerVersions(registry, "admissionregistration.k8s.io", "validatingadmissionpolicies", extractors.NewValidatingAdmissionPolicyExtractor(), "v1alpha1", "v1beta1", "v1")
	registerVersions(registry, "admissionregistration.k8s.io", "validatingadmissionpolicybindings", extractors.NewValidatingAdmissionPolicyBindingExtractor(), "v1alpha1", "v1beta1", "v1")

	// MutatingAdmissionPolicy(Binding): v1alpha1 1.32+, v1beta1 1.34+, v1 1.36+.
	registerVersions(registry, "admissionregistration.k8s.io", "mutatingadmissionpolicies", extractors.NewMutatingAdmissionPolicyExtractor(), "v1alpha1", "v1beta1", "v1")
	registerVersions(registry, "admissionregistration.k8s.io", "mutatingadmissionpolicybindings", extractors.NewMutatingAdmissionPolicyBindingExtractor(), "v1alpha1", "v1beta1", "v1")

	// ============================================
	// certificates.k8s.io resources
	// ============================================
	registry.Register(printers.GVRKey("certificates.k8s.io", "v1", "certificatesigningrequests"), extractors.NewCertificateSigningRequestExtractor())

	// ClusterTrustBundle: v1alpha1 1.27–1.36, v1beta1 1.33+, v1 1.37+.
	registerVersions(registry, "certificates.k8s.io", "clustertrustbundles", extractors.NewClusterTrustBundleExtractor(), "v1alpha1", "v1beta1", "v1")

	// PodCertificateRequest: v1alpha1 1.34, v1beta1 1.35+, v1 1.37+ (v1alpha1
	// has no unverifiedUserAnnotations: that cell reads <none>).
	registerVersions(registry, "certificates.k8s.io", "podcertificaterequests", extractors.NewPodCertificateRequestExtractor(), "v1alpha1", "v1beta1", "v1")

	// ============================================
	// coordination.k8s.io/v1 resources
	// ============================================
	registry.Register(printers.GVRKey("coordination.k8s.io", "v1", "leases"), extractors.NewLeaseExtractor())

	// LeaseCandidate: v1alpha1 1.31, v1alpha2 1.32+, v1beta1 1.33+.
	registerVersions(registry, "coordination.k8s.io", "leasecandidates", extractors.NewLeaseCandidateExtractor(), "v1alpha1", "v1alpha2", "v1beta1")

	// ============================================
	// scheduling.k8s.io/v1 resources
	// ============================================
	registry.Register(printers.GVRKey("scheduling.k8s.io", "v1", "priorityclasses"), extractors.NewPriorityClassExtractor())

	// ============================================
	// node.k8s.io/v1 resources
	// ============================================
	registry.Register(printers.GVRKey("node.k8s.io", "v1", "runtimeclasses"), extractors.NewRuntimeClassExtractor())

	// ============================================
	// flowcontrol.apiserver.k8s.io/v1 resources
	// ============================================
	// v1beta2 1.23–1.28, v1beta3 1.26–1.31, v1 1.29+: a 1.27 or 1.28 cluster
	// serves the betas only. The v1beta2 limited level calls its shares
	// assuredConcurrencyShares, which the extractor reads too.
	registerVersions(registry, "flowcontrol.apiserver.k8s.io", "flowschemas", extractors.NewFlowSchemaExtractor(), "v1beta2", "v1beta3", "v1")
	registerVersions(registry, "flowcontrol.apiserver.k8s.io", "prioritylevelconfigurations", extractors.NewPriorityLevelConfigurationExtractor(), "v1beta2", "v1beta3", "v1")

	// ============================================
	// discovery.k8s.io/v1 resources
	// ============================================
	registry.Register(printers.GVRKey("discovery.k8s.io", "v1", "endpointslices"), extractors.NewEndpointSliceExtractor())

	// ============================================
	// resource.k8s.io resources (DRA)
	// ============================================
	// v1alpha2 1.26–1.30 (the first DRA design: claims and templates only here),
	// v1alpha3 1.31–1.33, v1beta1 1.32+, v1beta2 1.33+, v1 1.34+. The v1alpha2
	// ResourceSlice (1.30) keeps nodeName and driverName at the top level: it
	// prints NAME/AGE.
	draVersions := []string{"v1alpha3", "v1beta1", "v1beta2", "v1"}
	claimVersions := append([]string{"v1alpha2"}, draVersions...)
	registerVersions(registry, "resource.k8s.io", "deviceclasses", extractors.NewDeviceClassExtractor(), draVersions...)
	registerVersions(registry, "resource.k8s.io", "resourceclaims", extractors.NewResourceClaimExtractor(), claimVersions...)
	registerVersions(registry, "resource.k8s.io", "resourceclaimtemplates", extractors.NewResourceClaimTemplateExtractor(), claimVersions...)
	registerVersions(registry, "resource.k8s.io", "resourceslices", extractors.NewResourceSliceExtractor(), draVersions...)
	// DeviceTaintRule: v1alpha3 1.33+, v1beta2 1.36+, v1 1.37+.
	registerVersions(registry, "resource.k8s.io", "devicetaintrules", extractors.NewDeviceTaintRuleExtractor(), "v1alpha3", "v1beta2", "v1")

	// ============================================
	// internal.apiserver.k8s.io resources
	// ============================================
	registry.Register(printers.GVRKey("internal.apiserver.k8s.io", "v1alpha1", "storageversions"), extractors.NewStorageVersionExtractor())

	// ============================================
	// storagemigration.k8s.io resources
	// ============================================
	// v1alpha1 1.30–1.34, v1beta1 1.35+, v1 1.37+ (from v1beta1 the migrated
	// resource is a GroupResource, without a version).
	registerVersions(registry, "storagemigration.k8s.io", "storageversionmigrations", extractors.NewStorageVersionMigrationExtractor(), "v1alpha1", "v1beta1", "v1")

	// ============================================
	// events.k8s.io/v1 (Event v1 alternative)
	// ============================================
	registry.Register(printers.GVRKey("events.k8s.io", "v1", "events"), extractors.NewEventExtractor())

}

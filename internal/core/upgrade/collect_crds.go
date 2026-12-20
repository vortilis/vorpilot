// collect_crds.go: CustomResourceDefinitions with a deprecated served version
// or a stored version they no longer serve, who installed them and whether
// the provider keeps them; and every CRD a webhook converts, with its Service
// (collect_backends.go). A CRD carries its whole schema, so pages are small
// and read raw, and decoded into the few fields needed: encoding/json skips
// the schemas, so only the page in flight holds them.
package upgrade

import (
	"context"
	"encoding/json"
	"net/url"
	"slices"
	"strconv"
	"strings"
)

const (
	crdPath = "/apis/apiextensions.k8s.io/v1/customresourcedefinitions"
	// crdPageSize is small: the decoder holds a whole page before it reads
	// it, and one CRD's schema can be a megabyte.
	crdPageSize = 10
)

// crdPage is the part of a CRD list page the check reads.
type crdPage struct {
	Metadata struct {
		Continue           string `json:"continue"`
		RemainingItemCount *int64 `json:"remainingItemCount"`
	} `json:"metadata"`
	Items []crdItem `json:"items"`
}

// crdItem is the part of one CRD the check reads.
type crdItem struct {
	Metadata struct {
		Name          string            `json:"name"`
		Labels        map[string]string `json:"labels"`
		Annotations   map[string]string `json:"annotations"`
		ManagedFields []managedField    `json:"managedFields"`
	} `json:"metadata"`
	Spec struct {
		Group string `json:"group"`
		Names struct {
			Kind string `json:"kind"`
		} `json:"names"`
		Versions []struct {
			Name               string  `json:"name"`
			Served             bool    `json:"served"`
			Storage            bool    `json:"storage"`
			Deprecated         bool    `json:"deprecated"`
			DeprecationWarning *string `json:"deprecationWarning"`
		} `json:"versions"`
		Conversion struct {
			Strategy string `json:"strategy"`
			Webhook  *struct {
				ClientConfig struct {
					Service *struct {
						Namespace string `json:"namespace"`
						Name      string `json:"name"`
						Port      int32  `json:"port"`
					} `json:"service"`
				} `json:"clientConfig"`
			} `json:"webhook"`
		} `json:"conversion"`
	} `json:"spec"`
	Status struct {
		StoredVersions []string `json:"storedVersions"`
	} `json:"status"`
}

// crdScan is what the CRDs told: those with a deprecated or unserved version,
// and the conversions.
type crdScan struct {
	crds        []CRDFacts
	conversions []ConversionFacts
}

// collectCRDs reads every CRD a page at a time; platform tells whose CRDs the
// provider keeps.
func collectCRDs(ctx context.Context, raw RawGetter, platform Platform, opts Options) (crdScan, Coverage) {
	var scan crdScan
	if raw == nil {
		return scan, Coverage{State: CoverageNoData, Note: "No client to list CustomResourceDefinitions."}
	}
	params := url.Values{"limit": {strconv.Itoa(crdPageSize)}}
	scanned := 0
	for {
		page, err := readCRDPage(ctx, raw, params)
		if err != nil {
			return scan, partialOf(err, "list CustomResourceDefinitions", scanned, scanned)
		}
		for i := range page.Items {
			scanned++
			if crd, interesting := crdFactsOf(&page.Items[i], platform); interesting {
				scan.crds = append(scan.crds, crd)
			}
			if conversion, ok := conversionOf(&page.Items[i]); ok {
				scan.conversions = append(scan.conversions, conversion)
			}
		}
		if page.Metadata.Continue == "" {
			return scan, Coverage{State: CoverageChecked, Scanned: scanned, Total: scanned}
		}
		if scanned >= opts.ObjectLimit {
			return scan, Coverage{State: CoveragePartial, Note: "Too many CustomResourceDefinitions to read them all.",
				Scanned: scanned, Total: scanned + remaining(page.Metadata.RemainingItemCount)}
		}
		params.Set("continue", page.Metadata.Continue)
	}
}

// conversionOf is the webhook a CRD's versions are converted by; ok=false
// when none converts them. With one version there is nothing to convert: the
// API server never calls the webhook.
func conversionOf(item *crdItem) (ConversionFacts, bool) {
	conversion := item.Spec.Conversion
	if conversion.Strategy != "Webhook" || conversion.Webhook == nil || len(item.Spec.Versions) < 2 {
		return ConversionFacts{}, false
	}
	facts := ConversionFacts{CRD: item.Metadata.Name}
	if service := conversion.Webhook.ClientConfig.Service; service != nil {
		facts.Service = service.Namespace + "/" + service.Name
		facts.Port = service.Port
	}
	return facts, true
}

// crdFactsOf reduces a CRD; interesting when it serves a deprecated version or
// stores a version it no longer serves.
func crdFactsOf(item *crdItem, platform Platform) (CRDFacts, bool) {
	crd := CRDFacts{
		Name: item.Metadata.Name, Group: item.Spec.Group, Kind: item.Spec.Names.Kind,
		Resource:       strings.TrimSuffix(item.Metadata.Name, "."+item.Spec.Group),
		StoredVersions: item.Status.StoredVersions,
		Owner:          crdOwner(item.Metadata.Labels, item.Metadata.Annotations),
		Provider:       providerCRD(item, platform),
	}
	served := map[string]bool{}
	interesting := false
	for _, version := range item.Spec.Versions {
		facts := CRDVersionFacts{Name: version.Name, Served: version.Served, Storage: version.Storage, Deprecated: version.Deprecated}
		if version.DeprecationWarning != nil {
			facts.Warning = *version.DeprecationWarning
		}
		crd.Versions = append(crd.Versions, facts)
		served[version.Name] = version.Served
		interesting = interesting || (version.Deprecated && version.Served)
	}
	for _, stored := range crd.StoredVersions {
		interesting = interesting || !served[stored]
	}
	return crd, interesting
}

// managerGKEIngress is GKE's load balancer controller, which writes its CRDs
// (serviceattachments.networking.gke.io) without the add-on manager's label.
const managerGKEIngress = "glbc"

// managerEKS is EKS's add-on manager, the field manager of what it installs
// and keeps.
const managerEKS = "eks"

// addonManagerReconcile: the add-on manager keeps the object as its manifest
// says ("EnsureExists" only creates it once).
const addonManagerReconcile = "Reconcile"

// providerCRD: on GKE or AKS, the provider installed the CRD and keeps it
// updated — the add-on manager reconciles it, AKS's label names AKS, or (on
// GKE) its load balancer controller writes it (seen on GKE 1.35, no labels).
// Elsewhere the add-on manager's label is a copied manifest's, not a
// provider's.
func providerCRD(item *crdItem, platform Platform) bool {
	return providerObject(item.Metadata.Labels, managersOf(item.Metadata.ManagedFields), platform)
}

// managedField is the part of an object's managedFields entry the check
// reads, from a raw list.
type managedField struct {
	Manager string `json:"manager"`
}

// managersOf are the field managers of fields.
func managersOf(fields []managedField) []string {
	managers := make([]string, 0, len(fields))
	for _, field := range fields {
		managers = append(managers, field.Manager)
	}
	return managers
}

// providerObject: on GKE or AKS, the provider installed the object with these
// labels and field managers and keeps it updated (providerCRD says how).
func providerObject(labels map[string]string, managers []string, platform Platform) bool {
	switch platform {
	case PlatformAKS:
		return labels[labelAKSManagedBy] == "aks" || labels[labelAddonManager] == addonManagerReconcile
	case PlatformGKE:
		return labels[labelAddonManager] == addonManagerReconcile || slices.Contains(managers, managerGKEIngress)
	}
	return false
}

// Labels and annotations that name what installed an object.
const (
	helmReleaseNameAnnotation      = "meta.helm.sh/release-name"
	helmReleaseNamespaceAnnotation = "meta.helm.sh/release-namespace"
	helmChartLabel                 = "helm.sh/chart"
)

var appNameLabels = []string{"app.kubernetes.io/part-of", "app.kubernetes.io/name", "app.kubernetes.io/instance"}

// crdOwner names what installed a CRD: the Helm release Helm annotated it
// with, else the application its standard labels name.
func crdOwner(labels, annotations map[string]string) string {
	chart := labels[helmChartLabel]
	if release := annotations[helmReleaseNameAnnotation]; release != "" {
		owner := "Helm release " + annotations[helmReleaseNamespaceAnnotation] + "/" + release
		if chart != "" {
			owner += " (chart " + chart + ")"
		}
		return owner
	}
	for _, key := range appNameLabels {
		if name := labels[key]; name != "" {
			return name
		}
	}
	if chart != "" {
		return "chart " + chart
	}
	return ""
}

func readCRDPage(ctx context.Context, raw RawGetter, params url.Values) (*crdPage, error) {
	body, err := raw(ctx, crdPath, params, "application/json")
	if err != nil {
		return nil, err
	}
	defer func() { _ = body.Close() }()
	var page crdPage
	if err := json.NewDecoder(body).Decode(&page); err != nil {
		return nil, err
	}
	return &page, nil
}

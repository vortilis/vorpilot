// install.go installs a chart as a new release with the Helm 4 SDK, as
// `helm install` does: the definitions in crds/ first, then the release, its
// pre- and post-install hooks, server-side applied (the CLI's default),
// waiting for the resources to become ready. A failed install stays as a
// failed release — its failure reason shows on the release page, and it can be
// uninstalled from there. The caller checks the release name first: Helm
// itself skips that check on a dry run and reads a refused history as "free".
//
// The preview renders against the cluster when it can (a server dry run), on
// the client side with the cluster's capabilities when it cannot: on a server
// dry run Helm does not create the chart's CRDs, so its custom resources could
// not be built at all (previewInstall). What applying would say is checked
// object by object after the render (installcheck.go), with the caller's
// permissions.
package ops

import (
	"errors"
	"strings"
	"time"

	"helm.sh/helm/v4/pkg/action"
	"helm.sh/helm/v4/pkg/chart/common"
	chart "helm.sh/helm/v4/pkg/chart/v2"
	"helm.sh/helm/v4/pkg/kube"
	release "helm.sh/helm/v4/pkg/release/v1"
	"k8s.io/client-go/discovery"

	"vortilis.com/vorpilot/internal/core/helm"
)

// install runs Install (or, on a dry run, renders it).
func install(cfg *action.Configuration, req Request, timeout time.Duration) (Result, error) {
	if req.Chart == nil || req.Chart.Metadata == nil {
		return Result{}, errors.New("an install needs the chart")
	}
	if err := checkVendored(req.Chart); err != nil {
		return Result{}, err
	}
	values := req.Values
	if values == nil {
		values = map[string]any{}
	}
	if err := validateValues(req.Chart, values); err != nil {
		return Result{}, err
	}
	if req.DryRun {
		return previewInstall(cfg, req, values, timeout)
	}
	return installResult(newInstall(cfg, req, timeout).Run(req.Chart, values))
}

// newInstall is the SDK's install of req.
func newInstall(cfg *action.Configuration, req Request, timeout time.Duration) *action.Install {
	in := action.NewInstall(cfg)
	in.ReleaseName = req.Release
	in.Namespace = req.Namespace
	in.CreateNamespace = req.CreateNamespace
	in.Timeout = timeout
	in.WaitStrategy = kube.StatusWatcherStrategy
	// Helm's schema check follows a schema's references to files and URLs;
	// validateValues checks without loaders (schema.go).
	in.SkipSchemaValidation = true
	return in
}

// previewInstall renders req as the install would. A chart without CRDs
// renders against the cluster (a server dry run: capabilities and lookup
// exactly as the install sees them). A chart with CRDs, whose custom
// resources the cluster cannot build yet, renders on the client with the
// cluster's version and API versions plus the CRDs' — and so does a chart
// whose server render Helm refuses as a whole (an object that exists, a kind
// the cluster does not serve), so that the per-object check (installcheck.go)
// says which object and why. On the client Helm adds its own default API
// versions: a template that tests for an API the cluster lacks may render it
// there, and lookup finds nothing.
func previewInstall(cfg *action.Configuration, req Request, values map[string]any, timeout time.Duration) (Result, error) {
	crds, err := ChartCRDs(req.Chart)
	if err != nil {
		return Result{}, err
	}
	if len(crds) == 0 {
		server := newInstall(cfg, req, timeout)
		server.DryRunStrategy = action.DryRunServer
		// The render changes the chart it is given (dependencies): a copy, so the
		// client render below starts from the chart as it came.
		result, err := installResult(server.Run(dependencyCopy(req.Chart), values))
		if err == nil || !refusedObjects(err) {
			return result, err
		}
	}
	kubeVersion, apiVersions, err := clusterCapabilities(cfg)
	if err != nil {
		return Result{}, err
	}
	for _, crd := range crds {
		apiVersions = append(apiVersions, crd.APIVersions()...)
	}
	client := newInstall(cfg, req, timeout)
	client.DryRunStrategy = action.DryRunClient
	client.KubeVersion = kubeVersion
	client.APIVersions = apiVersions
	return installResult(client.Run(req.Chart, values))
}

// refusedObjects: Helm refused a server render's objects as a whole (an
// object that exists, a kind it cannot build), which the per-object check
// tells better.
func refusedObjects(err error) bool {
	text := err.Error()
	return strings.Contains(text, "unable to continue with install") || strings.Contains(text, "unable to build kubernetes objects")
}

// installResult is what the caller needs of an install's release.
func installResult(out any, err error) (Result, error) {
	result := Result{}
	if rel, ok := out.(*release.Release); ok && rel != nil {
		result.Manifest = rel.Manifest
		result.Hooks = hooksOf(rel.Hooks, helm.InstallHookEvents)
		if rel.Chart != nil {
			result.ChartValues = rel.Chart.Values
		}
	}
	return result, err
}

// clusterCapabilities are the cluster's version and API versions, as Helm
// reads them for a render that talks to the cluster.
func clusterCapabilities(cfg *action.Configuration) (*common.KubeVersion, common.VersionSet, error) {
	dc, err := cfg.RESTClientGetter.ToDiscoveryClient()
	if err != nil {
		return nil, nil, err
	}
	version, err := dc.ServerVersion()
	if err != nil {
		return nil, nil, err
	}
	set, err := action.GetVersionSet(dc)
	if err != nil && !discovery.IsGroupDiscoveryFailedError(err) {
		return nil, nil, err
	}
	return &common.KubeVersion{Version: version.GitVersion, Major: version.Major, Minor: version.Minor}, set, nil
}

// ChartCRDs are the custom resource definitions c and its subcharts carry in
// crds/.
func ChartCRDs(c *chart.Chart) ([]helm.CRD, error) {
	var files []string
	for _, crd := range c.CRDObjects() {
		if crd.File != nil {
			files = append(files, string(crd.File.Data))
		}
	}
	return helm.ParseCRDs(files)
}

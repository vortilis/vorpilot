// exec_auth_cluster.go builds the *clientauthv1.Cluster (cluster-info) passed to
// the execfork engine for exec-credential plugins that read CA + server from
// KUBERNETES_EXEC_INFO (aws-iam-authenticator, gke-gcloud-auth-plugin, internal
// cloud-specific plugins). Relocated from the deleted exec_auth_roundtripper.go:
// the native fork roundTripper replaced the Scout
// Layer-2 roundtripper, but Scout still SUPPLIES the cluster-info — the fork does
// NOT re-derive it from rest.Config. WrapperFor→toInternalCluster converts this
// to the fork's internal hub type and refreshCredsLocked injects it into
// KUBERNETES_EXEC_INFO when ProvideClusterInfo is set.
//
// The EAGER resolver (exec_resolve.go,
// GetExecRestConfig) is now a SECOND caller — it invokes buildAuthCluster with the
// RAW rest.Config while ExecProvider is STILL non-nil (BEFORE the eager disarm), so
// aws-iam-authenticator / gke-gcloud-auth-plugin clusters still get
// KUBERNETES_EXEC_INFO (M4). buildAuthCluster itself is UNCHANGED — the eager and
// lazy paths share it verbatim, including the defensive CAData / unk.Raw copies
// (per-CM multi-tenancy safety).
package kubernetes

import (
	"encoding/json"
	"fmt"
	"os"

	"k8s.io/apimachinery/pkg/runtime"
	clientauthv1 "k8s.io/client-go/pkg/apis/clientauthentication/v1"
	"k8s.io/client-go/rest"
	clientcmdapi "k8s.io/client-go/tools/clientcmd/api"
)

// buildAuthCluster converts kubeconfig cluster info from *rest.Config +
// *clientcmdapi.ExecConfig into *clientauthv1.Cluster suitable for the execfork
// engine (forwarded into KUBERNETES_EXEC_INFO). Required by aws-iam-
// authenticator / gke-gcloud-auth-plugin / internal cloud-specific plugins that
// read CA + server from KUBERNETES_EXEC_INFO.
//
// Populates (when non-empty on restConfig):
//   - Server, TLSServerName, InsecureSkipTLSVerify
//   - CertificateAuthorityData (with CAFile fallback — read once at
//     construction, bytes stored on the cluster value)
//   - Config extension bytes (when execCfg.ProvideClusterInfo == true AND
//     restConfig.ExecProvider.Config != nil) — type-conversion from
//     runtime.Object → runtime.RawExtension via *runtime.Unknown fast-path
//     with JSON-marshal fallback for typed objects.
//
// Returns (nil, nil) when restConfig is nil or restConfig.Host is empty (the
// caller omits the field). Returns (nil, err) only on CAFile read failure or
// Config marshal failure — caller must surface this as kubeconfig-
// misconfiguration error rather than silently dropping the data.
func buildAuthCluster(restConfig *rest.Config, execCfg *clientcmdapi.ExecConfig) (*clientauthv1.Cluster, error) {
	if restConfig == nil || restConfig.Host == "" {
		return nil, nil
	}
	out := &clientauthv1.Cluster{
		Server:                restConfig.Host,
		TLSServerName:         restConfig.ServerName,
		InsecureSkipTLSVerify: restConfig.Insecure,
	}
	// CA data: prefer in-memory CAData; fallback to CAFile (read once).
	switch {
	case len(restConfig.CAData) > 0:
		// Defensive copy so the cluster value is independent of the
		// rest.Config backing slice (rest.AnonymousClientConfig etc. may
		// share backing storage across many cluster snapshots).
		buf := make([]byte, len(restConfig.CAData))
		copy(buf, restConfig.CAData)
		out.CertificateAuthorityData = buf
	case restConfig.CAFile != "":
		buf, err := os.ReadFile(restConfig.CAFile)
		if err != nil {
			return nil, fmt.Errorf("exec auth: read CA file %q: %w", restConfig.CAFile, err)
		}
		out.CertificateAuthorityData = buf
	}
	// Config extension bytes: only when explicitly requested.
	if execCfg != nil && execCfg.ProvideClusterInfo && restConfig.ExecProvider != nil && restConfig.ExecProvider.Config != nil {
		// Fast-path: *runtime.Unknown (typical after kubeconfig parse).
		if unk, ok := restConfig.ExecProvider.Config.(*runtime.Unknown); ok && len(unk.Raw) > 0 {
			// Defensive copy of the Raw bytes. unk.Raw aliases the kubeconfig
			// parse buffer which is shared across cluster snapshots; storing
			// it directly would couple this *Cluster value's lifetime (and
			// any plugin-visible KUBERNETES_EXEC_INFO bytes) to that shared
			// backing array — a cross-tenant aliasing hazard under the
			// per-CM multi-tenancy boundary.
			buf := make([]byte, len(unk.Raw))
			copy(buf, unk.Raw)
			out.Config = runtime.RawExtension{Raw: buf}
		} else {
			// Fallback: arbitrary runtime.Object → JSON. Required if
			// upstream client-go ever switches to a typed object.
			raw, err := json.Marshal(restConfig.ExecProvider.Config)
			if err != nil {
				return nil, fmt.Errorf("exec auth: marshal cluster.Config extension: %w", err)
			}
			out.Config = runtime.RawExtension{Raw: raw}
		}
	}
	return out, nil
}

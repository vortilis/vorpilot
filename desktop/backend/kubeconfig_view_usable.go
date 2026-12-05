// kubeconfig_view_usable.go — what client-go refuses of a cluster or a user,
// told as the kubeconfig page's problems.
//
// Scout builds a cluster's client with clientcmd's ClientConfig, which first
// confirms the context is usable (ConfirmUsable: validateClusterInfo and
// validateAuthInfo of tools/clientcmd/validation.go). A definition it refuses
// leaves the cluster unreachable in the app, with nothing in the file looking
// wrong, so the page repeats those rules here. ConfirmUsable itself is not
// called: its messages quote the values (a proxy URL with its password).
// What the rest of the page already reports is not repeated: an empty server,
// a missing file, a certificate without its key, an exec plugin without a
// command or a supported apiVersion.
package backend

import (
	"net/url"

	clientcmdapi "k8s.io/client-go/tools/clientcmd/api"
)

// refusedCode marks every problem of this file: client-go will not use the definition.
const refusedCode = "client-go-refuses"

// proxySchemes are the proxy-url schemes client-go accepts.
var proxySchemes = map[string]bool{"http": true, "https": true, "socks5": true}

// clusterRefusals: what client-go refuses of c.
func clusterRefusals(c *clientcmdapi.Cluster) []credentialIssue {
	var issues []credentialIssue
	if len(c.CertificateAuthorityData) > 0 && c.CertificateAuthority != "" {
		issues = append(issues, refused("sets certificate-authority and certificate-authority-data together, which client-go refuses."))
	}
	if c.ProxyURL != "" {
		if parsed, err := url.Parse(c.ProxyURL); err != nil || !proxySchemes[parsed.Scheme] {
			issues = append(issues, refused("proxy-url is not an http, https or socks5 URL, which client-go refuses."))
		}
	}
	return issues
}

// userRefusals: what client-go refuses of u.
func userRefusals(u *clientcmdapi.AuthInfo) []credentialIssue {
	var issues []credentialIssue
	if len(u.ClientCertificateData) > 0 && u.ClientCertificate != "" {
		issues = append(issues, refused("sets client-certificate and client-certificate-data together, which client-go refuses."))
	}
	if len(u.ClientKeyData) > 0 && u.ClientKey != "" {
		issues = append(issues, refused("sets client-key and client-key-data together, which client-go refuses."))
	}
	if u.Token != "" && (u.Username != "" || u.Password != "") {
		issues = append(issues, refused("sets a token and basic auth together, which client-go refuses."))
	}
	if (u.ImpersonateUID != "" || len(u.ImpersonateGroups) > 0 || len(u.ImpersonateUserExtra) > 0) && u.Impersonate == "" {
		issues = append(issues, refused("sets as-uid, as-groups or as-user-extra without as, which client-go refuses."))
	}
	if u.Exec != nil {
		issues = append(issues, execRefusals(u)...)
	}
	return issues
}

// execRefusals: what client-go refuses of u's exec plugin.
func execRefusals(u *clientcmdapi.AuthInfo) []credentialIssue {
	var issues []credentialIssue
	if u.AuthProvider != nil {
		issues = append(issues, refused("sets an exec plugin and an auth-provider together, which client-go refuses."))
	}
	for _, variable := range u.Exec.Env {
		if variable.Name == "" {
			issues = append(issues, refused("gives its exec plugin an environment variable without a name, which client-go refuses."))
			break
		}
	}
	switch u.Exec.InteractiveMode {
	case clientcmdapi.NeverExecInteractiveMode, clientcmdapi.IfAvailableExecInteractiveMode, clientcmdapi.AlwaysExecInteractiveMode:
	case "":
		// Defaulted only for v1beta1 (and v1alpha1): a v1 plugin must say it.
		issues = append(issues, refused("exec plugin sets no interactiveMode (required with client.authentication.k8s.io/v1), which client-go refuses."))
	default:
		issues = append(issues, refused("exec plugin's interactiveMode is not Never, IfAvailable or Always, which client-go refuses."))
	}
	return issues
}

func refused(text string) credentialIssue {
	return credentialIssue{problemError, refusedCode, text}
}

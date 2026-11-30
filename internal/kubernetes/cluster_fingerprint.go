// Package kubernetes — cluster_fingerprint.go computes a SHA-256 fingerprint
// of all security-relevant kubeconfig fields (AuthInfo + Cluster TLS).
// It is used to detect credential changes of any kind:
// bearer token, OIDC, exec plugin, client certificates, impersonation, TLS config.
package kubernetes

import (
	"crypto/sha256"
	"encoding/hex"
	"hash"
	"io"
	"sort"
	"strconv"

	"k8s.io/client-go/tools/clientcmd/api"
)

// computeAuthFingerprint computes a SHA-256 hash of all security-relevant AuthInfo fields.
// It covers: bearer token, OIDC, exec plugin, client certificates, basic auth, impersonation.
// It returns "" for a nil authInfo (a context without auth).
func computeAuthFingerprint(authInfo *api.AuthInfo) string {
	if authInfo == nil {
		return ""
	}

	h := sha256.New()

	// Bearer auth
	writeField(h, "token", authInfo.Token)
	writeField(h, "tokenFile", authInfo.TokenFile)

	// Basic auth
	writeField(h, "username", authInfo.Username)
	writeField(h, "password", authInfo.Password)

	// Client certificate (mutual TLS)
	writeField(h, "clientCertificate", authInfo.ClientCertificate)
	writeBytes(h, "clientCertificateData", authInfo.ClientCertificateData)
	writeField(h, "clientKey", authInfo.ClientKey)
	writeBytes(h, "clientKeyData", authInfo.ClientKeyData)

	// Auth provider (OIDC and others)
	if authInfo.AuthProvider != nil {
		writeField(h, "authProvider.name", authInfo.AuthProvider.Name)
		writeMapSorted(h, "authProvider.config", authInfo.AuthProvider.Config)
	}

	// Exec plugin
	if authInfo.Exec != nil {
		writeField(h, "exec.command", authInfo.Exec.Command)
		writeField(h, "exec.apiVersion", authInfo.Exec.APIVersion)
		writeBool(h, "exec.provideClusterInfo", authInfo.Exec.ProvideClusterInfo)
		writeField(h, "exec.interactiveMode", string(authInfo.Exec.InteractiveMode))
		writeSlice(h, "exec.args", authInfo.Exec.Args)
		writeExecEnvVars(h, authInfo.Exec.Env)
	}

	// Impersonation
	writeField(h, "impersonate", authInfo.Impersonate)
	writeField(h, "impersonateUID", authInfo.ImpersonateUID)
	writeSlice(h, "impersonateGroups", authInfo.ImpersonateGroups)
	writeMapSliceSorted(h, "impersonateUserExtra", authInfo.ImpersonateUserExtra)

	return hex.EncodeToString(h.Sum(nil))
}

// computeClusterTLSFingerprint computes a SHA-256 hash of the TLS fields of api.Cluster
// that the Server URL comparison in detectChangeType does not cover.
// It covers: CA rotation, SNI, insecure skip, proxy.
// It returns "" for a nil clusterInfo.
func computeClusterTLSFingerprint(clusterInfo *api.Cluster) string {
	if clusterInfo == nil {
		return ""
	}

	h := sha256.New()

	// CA certificate
	writeField(h, "certificateAuthority", clusterInfo.CertificateAuthority)
	writeBytes(h, "certificateAuthorityData", clusterInfo.CertificateAuthorityData)

	// TLS options
	writeField(h, "tlsServerName", clusterInfo.TLSServerName)
	writeBool(h, "insecureSkipTLSVerify", clusterInfo.InsecureSkipTLSVerify)

	// Proxy
	writeField(h, "proxyURL", clusterInfo.ProxyURL)

	return hex.EncodeToString(h.Sum(nil))
}

// computeContextFingerprint combines the auth + TLS fingerprints into one SHA-256.
// It is the entry point called from parseConfig().
// It returns "" if both arguments are nil.
func computeContextFingerprint(authInfo *api.AuthInfo, clusterInfo *api.Cluster) string {
	authFP := computeAuthFingerprint(authInfo)
	tlsFP := computeClusterTLSFingerprint(clusterInfo)

	if authFP == "" && tlsFP == "" {
		return ""
	}

	h := sha256.New()
	writeField(h, "auth", authFP)
	writeField(h, "tls", tlsFP)
	return hex.EncodeToString(h.Sum(nil))
}

// --- Helpers ---
// hash.Hash.Write never returns an error (by contract), so we ignore return values.

// writeField writes a named string value to the hash.
func writeField(h hash.Hash, name, value string) {
	_, _ = io.WriteString(h, name)
	_, _ = io.WriteString(h, "=")
	_, _ = io.WriteString(h, value)
	_, _ = io.WriteString(h, "\n")
}

// writeBytes writes named binary data to the hash.
func writeBytes(h hash.Hash, name string, data []byte) {
	_, _ = io.WriteString(h, name)
	_, _ = io.WriteString(h, "=")
	_, _ = h.Write(data)
	_, _ = io.WriteString(h, "\n")
}

// writeBool writes a named boolean value to the hash.
func writeBool(h hash.Hash, name string, value bool) {
	_, _ = io.WriteString(h, name)
	_, _ = io.WriteString(h, "=")
	_, _ = io.WriteString(h, strconv.FormatBool(value))
	_, _ = io.WriteString(h, "\n")
}

// writeSlice writes a named string slice to the hash (natural order, order matters).
func writeSlice(h hash.Hash, name string, values []string) {
	_, _ = io.WriteString(h, name)
	_, _ = io.WriteString(h, "=[")
	for i, v := range values {
		if i > 0 {
			_, _ = io.WriteString(h, ",")
		}
		_, _ = io.WriteString(h, v)
	}
	_, _ = io.WriteString(h, "]\n")
}

// writeMapSorted writes a map[string]string to the hash with sorted keys for determinism.
func writeMapSorted(h hash.Hash, name string, m map[string]string) {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)

	_, _ = io.WriteString(h, name)
	_, _ = io.WriteString(h, "={")
	for i, k := range keys {
		if i > 0 {
			_, _ = io.WriteString(h, ",")
		}
		_, _ = io.WriteString(h, k)
		_, _ = io.WriteString(h, ":")
		_, _ = io.WriteString(h, m[k])
	}
	_, _ = io.WriteString(h, "}\n")
}

// writeMapSliceSorted writes a map[string][]string to the hash with sorted keys for determinism.
// Used for ImpersonateUserExtra.
func writeMapSliceSorted(h hash.Hash, name string, m map[string][]string) {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)

	_, _ = io.WriteString(h, name)
	_, _ = io.WriteString(h, "={")
	for i, k := range keys {
		if i > 0 {
			_, _ = io.WriteString(h, ",")
		}
		_, _ = io.WriteString(h, k)
		_, _ = io.WriteString(h, ":[")
		for j, v := range m[k] {
			if j > 0 {
				_, _ = io.WriteString(h, ",")
			}
			_, _ = io.WriteString(h, v)
		}
		_, _ = io.WriteString(h, "]")
	}
	_, _ = io.WriteString(h, "}\n")
}

// writeExecEnvVars writes []ExecEnvVar to the hash (natural order, Name+Value for each element).
func writeExecEnvVars(h hash.Hash, vars []api.ExecEnvVar) {
	_, _ = io.WriteString(h, "exec.env=[")
	for i, v := range vars {
		if i > 0 {
			_, _ = io.WriteString(h, ",")
		}
		_, _ = io.WriteString(h, v.Name)
		_, _ = io.WriteString(h, "=")
		_, _ = io.WriteString(h, v.Value)
	}
	_, _ = io.WriteString(h, "]\n")
}

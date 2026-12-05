// kubeconfig_view_credentials.go — what the kubeconfig page shows of a
// cluster's TLS and a user's credentials, and what is wrong with them, with
// no secret in it.
//
// Certificates (public by nature) are summarised: subject, organizations (the
// Kubernetes groups of a client certificate), issuer, the earliest expiry. A
// token is decoded only for its JWT claims (iss, sub, exp; never verified,
// never shown). Keys, passwords, auth-provider values and the token itself
// never enter the model, and URLs lose their user info and query.
//
// client-go refuses a field set both as *-data and as a file
// (kubeconfig_view_usable.go reports it); the summary reads the data first.
// Certificates are parsed once per call (certificateSummary memo): clusters
// often share a CA.
package backend

import (
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"net/url"
	"os"
	"strings"
	"time"

	clientcmdapi "k8s.io/client-go/tools/clientcmd/api"
)

const (
	// certExpiryWarning is how early an expiring certificate is a warning.
	certExpiryWarning = 30 * 24 * time.Hour
	// maxCertificateFileSize bounds a certificate file the page reads.
	maxCertificateFileSize = 1 << 20
	// supportedAuthProvider is the one auth-provider Desktop registers (main.go);
	// client-go itself no longer ships the others.
	supportedAuthProvider = "oidc"
)

// KubeconfigViewCluster is one file's definition of a cluster.
type KubeconfigViewCluster struct {
	ID         string `json:"id"`
	Name       string `json:"name"`
	File       string `json:"file"`
	ShadowedBy string `json:"shadowedBy"`
	// Server and ProxyURL come without user info and query.
	Server   string `json:"server"`
	ProxyURL string `json:"proxyUrl"`
	// TLS is how the server's certificate is checked: "ca-data", "ca-file",
	// "system" (the system's roots) or "insecure" (not checked).
	TLS           string                     `json:"tls"`
	CAFile        string                     `json:"caFile"`
	TLSServerName string                     `json:"tlsServerName"`
	CA            *KubeconfigViewCertificate `json:"ca"`
	// Used: a context in effect uses this definition.
	Used bool `json:"used"`
}

// KubeconfigViewUser is one file's definition of a user.
type KubeconfigViewUser struct {
	ID         string `json:"id"`
	Name       string `json:"name"`
	File       string `json:"file"`
	ShadowedBy string `json:"shadowedBy"`
	// Auth is how the user signs in, the first of: "exec", "auth-provider",
	// "token", "token-file", "client-certificate", "basic", "none".
	Auth            string                      `json:"auth"`
	Certificate     *KubeconfigViewCertificate  `json:"certificate"`
	CertificateFile string                      `json:"certificateFile"`
	KeyFile         string                      `json:"keyFile"`
	Token           *KubeconfigViewToken        `json:"token"`
	TokenFile       string                      `json:"tokenFile"`
	Username        string                      `json:"username"` // basic auth's user name
	Exec            *KubeconfigViewExec         `json:"exec"`
	AuthProvider    *KubeconfigViewAuthProvider `json:"authProvider"`
	// ActsAs* show the user's impersonation (as, as-uid, as-groups): named
	// apart from client-go's Impersonate* fields, which the core never writes
	// (internal/boundary pins it by field name).
	ActsAs       string   `json:"actsAs"`
	ActsAsUID    string   `json:"actsAsUid"`
	ActsAsGroups []string `json:"actsAsGroups"`
	// ActsAsExtraKeys are the keys of as-user-extra; its values are not shown.
	ActsAsExtraKeys []string `json:"actsAsExtraKeys"`
	Used            bool     `json:"used"`
}

// KubeconfigViewCertificate summarises a PEM bundle by its first certificate.
type KubeconfigViewCertificate struct {
	CommonName    string   `json:"commonName"`
	Organizations []string `json:"organizations"`
	Issuer        string   `json:"issuer"`
	// NotAfter (RFC3339): for a certificate authority the latest of the bundle
	// (the server can be verified until then: rotation keeps the old CA next
	// to the new one), for a client certificate the first's (the one sent).
	NotAfter string `json:"notAfter"`
	Count    int    `json:"count"`
}

// KubeconfigViewToken is what a static token tells without being shown.
type KubeconfigViewToken struct {
	JWT     bool   `json:"jwt"`
	Issuer  string `json:"issuer"`
	Subject string `json:"subject"`
	Expires string `json:"expires"` // RFC3339, "" without exp
}

// KubeconfigViewAuthProvider names a legacy auth-provider; its values are not shown.
type KubeconfigViewAuthProvider struct {
	Name       string   `json:"name"`
	ConfigKeys []string `json:"configKeys"`
}

// credentialIssue is one problem of a cluster or user; text continues a
// sentence that names the entity.
type credentialIssue struct {
	severity, code, text string
}

// certificateSummary is one parsed PEM source.
type certificateSummary struct {
	view KubeconfigViewCertificate
	// The first certificate's expiry, and the earliest and latest of the bundle.
	first, earliest, latest time.Time
	missing                 bool // the file is not there
	err                     error
}

// certificateRole tells how a bundle's expiry matters: a client certificate is
// the first one, sent as is; a certificate authority verifies while any of it
// is valid.
type certificateRole int

const (
	clientCertificateRole certificateRole = iota
	authorityRole
)

// errNoCertificate: a PEM source without a CERTIFICATE block.
var errNoCertificate = errors.New("no certificate")

// describeCluster fills view's summary of c and returns its problems.
func (b *kubeconfigViewBuilder) describeCluster(view *KubeconfigViewCluster, c *clientcmdapi.Cluster) []credentialIssue {
	view.Server = displayURL(c.Server)
	view.ProxyURL = displayURL(c.ProxyURL)
	view.TLSServerName = c.TLSServerName
	view.CAFile = c.CertificateAuthority
	hasCA := len(c.CertificateAuthorityData) > 0 || c.CertificateAuthority != ""
	view.TLS = clusterTLSMode(c)

	var issues []credentialIssue
	if strings.TrimSpace(c.Server) == "" {
		issues = append(issues, credentialIssue{problemError, "server-empty", "has no server address."})
	}
	switch {
	case c.InsecureSkipTLSVerify && hasCA:
		issues = append(issues, credentialIssue{problemError, "tls-conflict",
			"sets a certificate authority together with insecure-skip-tls-verify, which client-go refuses."})
	case c.InsecureSkipTLSVerify:
		issues = append(issues, credentialIssue{problemWarning, "tls-insecure",
			"does not check the server's certificate (insecure-skip-tls-verify)."})
	}
	ca, caIssues := b.certificate("certificate authority", authorityRole, c.CertificateAuthorityData, c.CertificateAuthority)
	view.CA = ca
	issues = append(issues, clusterRefusals(c)...)
	return append(issues, caIssues...)
}

// clusterTLSMode names how c checks the server's certificate.
func clusterTLSMode(c *clientcmdapi.Cluster) string {
	switch {
	case c.InsecureSkipTLSVerify:
		return "insecure"
	case len(c.CertificateAuthorityData) > 0:
		return "ca-data"
	case c.CertificateAuthority != "":
		return "ca-file"
	default:
		return "system"
	}
}

// describeUser fills view's summary of u and returns its problems.
func (b *kubeconfigViewBuilder) describeUser(view *KubeconfigViewUser, u *clientcmdapi.AuthInfo) []credentialIssue {
	view.Auth = userAuthKind(u)
	view.Username = u.Username
	view.CertificateFile = u.ClientCertificate
	view.KeyFile = u.ClientKey
	view.TokenFile = u.TokenFile
	view.ActsAs = u.Impersonate
	view.ActsAsUID = u.ImpersonateUID
	view.ActsAsGroups = append([]string{}, u.ImpersonateGroups...)
	view.ActsAsExtraKeys = sortedKeys(u.ImpersonateUserExtra)

	issues := userRefusals(u)
	issues = append(issues, b.clientCertificate(view, u)...)
	issues = append(issues, b.bearerToken(view, u)...)
	if u.Exec != nil {
		exec, execIssues := describeExec(u.Exec)
		view.Exec = &exec
		issues = append(issues, execIssues...)
	}
	if u.AuthProvider != nil {
		view.AuthProvider = &KubeconfigViewAuthProvider{Name: u.AuthProvider.Name, ConfigKeys: sortedKeys(u.AuthProvider.Config)}
		if u.AuthProvider.Name != supportedAuthProvider {
			issues = append(issues, credentialIssue{problemError, "auth-provider-unsupported", fmt.Sprintf(
				"auth-provider %q is not available: client-go supports only %q; use the provider's exec plugin.",
				u.AuthProvider.Name, supportedAuthProvider)})
		}
	}
	return issues
}

// userAuthKind names how u signs in, the strongest mechanism first.
func userAuthKind(u *clientcmdapi.AuthInfo) string {
	switch {
	case u.Exec != nil:
		return "exec"
	case u.AuthProvider != nil:
		return "auth-provider"
	case u.Token != "":
		return "token"
	case u.TokenFile != "":
		return "token-file"
	case len(u.ClientCertificateData) > 0 || u.ClientCertificate != "":
		return "client-certificate"
	case u.Username != "" || u.Password != "":
		return "basic"
	default:
		return "none"
	}
}

// clientCertificate summarises u's client certificate and checks it has its key.
func (b *kubeconfigViewBuilder) clientCertificate(view *KubeconfigViewUser, u *clientcmdapi.AuthInfo) []credentialIssue {
	hasCertificate := len(u.ClientCertificateData) > 0 || u.ClientCertificate != ""
	hasKey := len(u.ClientKeyData) > 0 || u.ClientKey != ""
	var issues []credentialIssue
	switch {
	case hasCertificate && !hasKey:
		issues = append(issues, credentialIssue{problemError, "certificate-without-key", "has a client certificate but no client key."})
	case hasKey && !hasCertificate:
		// client-go only uses a key together with a certificate.
		issues = append(issues, credentialIssue{problemWarning, "key-without-certificate",
			"has a client key but no client certificate: the key is not used."})
	}
	if len(u.ClientKeyData) == 0 && u.ClientKey != "" && !fileExists(u.ClientKey) {
		issues = append(issues, credentialIssue{problemError, "file-reference-missing", fmt.Sprintf("client key file not found: %s.", u.ClientKey)})
	}
	certificate, certificateIssues := b.certificate("client certificate", clientCertificateRole, u.ClientCertificateData, u.ClientCertificate)
	view.Certificate = certificate
	return append(issues, certificateIssues...)
}

// bearerToken summarises u's static token and checks its token file.
func (b *kubeconfigViewBuilder) bearerToken(view *KubeconfigViewUser, u *clientcmdapi.AuthInfo) []credentialIssue {
	var issues []credentialIssue
	if u.Token != "" {
		token, expires := summarizeToken(u.Token)
		view.Token = &token
		if expires != nil && b.now.After(*expires) {
			issues = append(issues, credentialIssue{problemError, "token-expired", fmt.Sprintf("token expired on %s.", day(*expires))})
		}
	}
	if u.TokenFile != "" && !fileExists(u.TokenFile) {
		issues = append(issues, credentialIssue{problemError, "file-reference-missing", fmt.Sprintf("token file not found: %s.", u.TokenFile)})
	}
	return issues
}

// certificate summarises a PEM source — data, else file — named what in
// messages; nil without either. role decides which expiry counts.
func (b *kubeconfigViewBuilder) certificate(what string, role certificateRole, data []byte, file string) (*KubeconfigViewCertificate, []credentialIssue) {
	if len(data) == 0 && file == "" {
		return nil, nil
	}
	summary := b.certificateSummary(data, file)
	switch {
	case summary.missing:
		return nil, []credentialIssue{{problemError, "file-reference-missing", fmt.Sprintf("%s file not found: %s.", what, file)}}
	case summary.err != nil:
		return nil, []credentialIssue{{problemError, "certificate-invalid", fmt.Sprintf("%s is not a valid PEM certificate.", what)}}
	}
	view := summary.view
	expires := summary.first
	if role == authorityRole {
		expires = summary.latest
	}
	view.NotAfter = expires.UTC().Format(time.RFC3339)
	switch {
	case !b.now.Before(expires):
		return &view, []credentialIssue{{problemError, "certificate-expired", fmt.Sprintf("%s expired on %s.", what, day(expires))}}
	case expires.Sub(b.now) < certExpiryWarning:
		return &view, []credentialIssue{{problemWarning, "certificate-expiring", fmt.Sprintf("%s expires on %s.", what, day(expires))}}
	case role == authorityRole && !b.now.Before(summary.earliest):
		// Rotation: the old authority is still listed next to the new one.
		return &view, []credentialIssue{{problemInfo, "certificate-expired-in-bundle", fmt.Sprintf(
			"one of the %d certificates of the %s expired on %s; the others are valid.", view.Count, what, day(summary.earliest))}}
	}
	return &view, nil
}

// certificateSummary parses a PEM source once per call.
func (b *kubeconfigViewBuilder) certificateSummary(data []byte, file string) certificateSummary {
	key := "file:" + file
	if len(data) > 0 {
		digest := sha256.Sum256(data)
		key = "data:" + hex.EncodeToString(digest[:])
	}
	if summary, ok := b.certificates[key]; ok {
		return summary
	}
	summary := readCertificateSource(data, file)
	b.certificates[key] = summary
	return summary
}

// readCertificateSource parses data, else the file.
func readCertificateSource(data []byte, file string) certificateSummary {
	if len(data) == 0 {
		if !fileExists(file) {
			return certificateSummary{missing: true}
		}
		read, err := readFileWithin(file, maxCertificateFileSize)
		if err != nil {
			return certificateSummary{err: err}
		}
		data = read
	}
	summary, err := parseCertificates(data)
	if err != nil {
		return certificateSummary{err: err}
	}
	return summary
}

// parseCertificates summarises the CERTIFICATE blocks of a PEM bundle; the
// view's NotAfter is left to the caller, who knows the bundle's role.
func parseCertificates(data []byte) (certificateSummary, error) {
	var summary certificateSummary
	var first *x509.Certificate
	for {
		block, rest := pem.Decode(data)
		if block == nil {
			break
		}
		data = rest
		if block.Type != "CERTIFICATE" {
			continue
		}
		certificate, err := x509.ParseCertificate(block.Bytes)
		if err != nil {
			return certificateSummary{}, err
		}
		summary.view.Count++
		if first == nil {
			first = certificate
			summary.first, summary.earliest, summary.latest = certificate.NotAfter, certificate.NotAfter, certificate.NotAfter
		}
		if certificate.NotAfter.Before(summary.earliest) {
			summary.earliest = certificate.NotAfter
		}
		if certificate.NotAfter.After(summary.latest) {
			summary.latest = certificate.NotAfter
		}
	}
	if first == nil {
		return certificateSummary{}, errNoCertificate
	}
	summary.view.CommonName = first.Subject.CommonName
	summary.view.Organizations = append([]string{}, first.Subject.Organization...)
	summary.view.Issuer = first.Issuer.CommonName
	return summary, nil
}

// summarizeToken tells whether token is a JWT and reads its iss, sub and exp
// without verifying it; the token itself is never kept.
func summarizeToken(token string) (KubeconfigViewToken, *time.Time) {
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		return KubeconfigViewToken{}, nil
	}
	payload, err := base64.RawURLEncoding.DecodeString(strings.TrimRight(parts[1], "="))
	if err != nil {
		return KubeconfigViewToken{}, nil
	}
	var claims map[string]any
	if json.Unmarshal(payload, &claims) != nil || claims == nil {
		return KubeconfigViewToken{}, nil
	}
	summary := KubeconfigViewToken{JWT: true}
	summary.Issuer, _ = claims["iss"].(string)
	summary.Subject, _ = claims["sub"].(string)
	exp, ok := claims["exp"].(float64)
	if !ok {
		return summary, nil
	}
	expires := time.Unix(int64(exp), 0).UTC()
	summary.Expires = expires.Format(time.RFC3339)
	return summary, &expires
}

// displayURL returns raw without user info, query and fragment: a proxy URL
// may carry a password. An address without "//" (host:port, or
// user:password@host:port) has no authority for url.Parse — "user" would be
// its scheme and the rest opaque, password included — so it is read the way
// client-go reads a server without a scheme (https:// in front) and shown
// without the scheme it never had.
func displayURL(raw string) string {
	if raw == "" {
		return ""
	}
	if parsed, err := url.Parse(raw); err == nil && parsed.Host != "" && parsed.Opaque == "" {
		return withoutUserInfo(parsed).String()
	}
	if strings.Contains(raw, "//") {
		return "(not a valid URL)"
	}
	parsed, err := url.Parse("https://" + raw)
	if err != nil || parsed.Host == "" {
		return "(not a valid URL)"
	}
	return strings.TrimPrefix(withoutUserInfo(parsed).String(), "https://")
}

// withoutUserInfo drops what a URL may carry of a credential.
func withoutUserInfo(parsed *url.URL) *url.URL {
	parsed.User = nil
	parsed.RawQuery, parsed.ForceQuery = "", false
	parsed.Fragment, parsed.RawFragment = "", ""
	return parsed
}

// fileExists reports whether path names an existing file.
func fileExists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

// day formats t as a date for messages.
func day(t time.Time) string {
	return t.UTC().Format("2006-01-02")
}

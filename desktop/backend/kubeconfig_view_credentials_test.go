// kubeconfig_view_credentials_test.go — the summaries of a cluster's TLS and
// a user's credentials: certificates made in the test (expired, expiring,
// valid, a bundle), invalid PEM, a certificate without its key, JWT and opaque
// tokens, URLs with user info, auth-providers, TLS settings client-go refuses —
// and that no secret of a kubeconfig reaches the model's JSON.
package backend

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"math/big"
	"sort"
	"strings"
	"testing"
	"time"

	clientcmdapi "k8s.io/client-go/tools/clientcmd/api"
)

// testCertificatePEM makes a self-signed certificate expiring at notAfter.
func testCertificatePEM(t *testing.T, commonName string, organizations []string, notAfter time.Time) []byte {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	template := &x509.Certificate{
		SerialNumber: big.NewInt(1),
		Subject:      pkix.Name{CommonName: commonName, Organization: organizations},
		NotBefore:    notAfter.Add(-365 * 24 * time.Hour),
		NotAfter:     notAfter,
	}
	der, err := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	return pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
}

func newTestBuilder() *kubeconfigViewBuilder {
	return &kubeconfigViewBuilder{now: viewNow, certificates: map[string]certificateSummary{}}
}

func issueCodes(issues []credentialIssue) []string {
	codes := make([]string, 0, len(issues))
	for _, issue := range issues {
		codes = append(codes, issue.code)
	}
	return codes
}

func TestClientCertificateSummary(t *testing.T) {
	cases := []struct {
		name     string
		notAfter time.Time
		want     string // issue code, "" for none
	}{
		{"expired", viewNow.Add(-time.Hour), "certificate-expired"},
		{"expiring", viewNow.Add(10 * 24 * time.Hour), "certificate-expiring"},
		{"valid", viewNow.Add(365 * 24 * time.Hour), ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			user := &clientcmdapi.AuthInfo{
				ClientCertificateData: testCertificatePEM(t, "jane", []string{"devs", "ops"}, tc.notAfter),
				ClientKeyData:         []byte("key"),
			}
			var view KubeconfigViewUser
			issues := newTestBuilder().describeUser(&view, user)
			if view.Auth != "client-certificate" || view.Certificate == nil {
				t.Fatalf("view = %+v", view)
			}
			// DER encodes the organizations as a SET: their order is the encoder's.
			organizations := append([]string{}, view.Certificate.Organizations...)
			sort.Strings(organizations)
			if view.Certificate.CommonName != "jane" || strings.Join(organizations, ",") != "devs,ops" {
				t.Errorf("certificate = %+v", view.Certificate)
			}
			codes := issueCodes(issues)
			if (tc.want == "" && len(codes) != 0) || (tc.want != "" && !hasCode(codes, tc.want)) {
				t.Errorf("issues = %v, want %q", codes, tc.want)
			}
		})
	}
}

// TestCertificateAuthorityRotation: a CA bundle verifies while any of it is
// valid, so an old expired authority next to the new one is a note, and the
// bundle's expiry is its latest.
func TestCertificateAuthorityRotation(t *testing.T) {
	old := testCertificatePEM(t, "old-ca", nil, viewNow.Add(-24*time.Hour))
	current := testCertificatePEM(t, "new-ca", nil, viewNow.Add(400*24*time.Hour))
	cluster := &clientcmdapi.Cluster{Server: "https://x", CertificateAuthorityData: append(old, current...)}

	var view KubeconfigViewCluster
	issues := newTestBuilder().describeCluster(&view, cluster)
	if codes := issueCodes(issues); len(codes) != 1 || codes[0] != "certificate-expired-in-bundle" || issues[0].severity != problemInfo {
		t.Errorf("issues = %v", issues)
	}
	if view.CA == nil || view.CA.Count != 2 || view.CA.CommonName != "old-ca" {
		t.Fatalf("ca = %+v", view.CA)
	}
	if view.CA.NotAfter != viewNow.Add(400*24*time.Hour).UTC().Format(time.RFC3339) {
		t.Errorf("notAfter = %s, want the latest", view.CA.NotAfter)
	}
	if view.TLS != "ca-data" {
		t.Errorf("tls = %s", view.TLS)
	}

	cluster.CertificateAuthorityData = old
	if codes := issueCodes(newTestBuilder().describeCluster(&view, cluster)); !hasCode(codes, "certificate-expired") {
		t.Errorf("a bundle wholly expired: issues = %v", codes)
	}
}

// TestClientGoRefusals: definitions clientcmd's ConfirmUsable refuses are
// reported; a valid definition has none.
func TestClientGoRefusals(t *testing.T) {
	v1Exec := func(mode clientcmdapi.ExecInteractiveMode) *clientcmdapi.ExecConfig {
		return &clientcmdapi.ExecConfig{APIVersion: "client.authentication.k8s.io/v1", Command: "true", InteractiveMode: mode}
	}
	users := map[string]*clientcmdapi.AuthInfo{
		"certificate data and file": {ClientCertificateData: []byte("x"), ClientCertificate: "/c", ClientKeyData: []byte("k")},
		"key data and file":         {ClientKeyData: []byte("k"), ClientKey: "/k"},
		"token and basic":           {Token: "t", Username: "u"},
		"groups without as":         {ImpersonateGroups: []string{"g"}},
		"exec and auth-provider":    {Exec: v1Exec(clientcmdapi.NeverExecInteractiveMode), AuthProvider: &clientcmdapi.AuthProviderConfig{Name: "oidc"}},
		"exec env without a name":   {Exec: &clientcmdapi.ExecConfig{InteractiveMode: clientcmdapi.NeverExecInteractiveMode, Env: []clientcmdapi.ExecEnvVar{{Value: "v"}}}},
		"exec without a mode":       {Exec: v1Exec("")},
		"exec with a bad mode":      {Exec: v1Exec("Sometimes")},
	}
	for name, user := range users {
		if !hasCode(issueCodes(userRefusals(user)), refusedCode) {
			t.Errorf("%s: not reported", name)
		}
	}
	clusters := map[string]*clientcmdapi.Cluster{
		"CA data and file": {CertificateAuthorityData: []byte("x"), CertificateAuthority: "/ca"},
		"ftp proxy":        {ProxyURL: "ftp://proxy:21"},
		"proxy without //": {ProxyURL: "proxy.corp:3128"},
	}
	for name, cluster := range clusters {
		if !hasCode(issueCodes(clusterRefusals(cluster)), refusedCode) {
			t.Errorf("%s: not reported", name)
		}
	}
	valid := &clientcmdapi.AuthInfo{Token: "t", Impersonate: "jane", ImpersonateGroups: []string{"g"}, Exec: v1Exec(clientcmdapi.IfAvailableExecInteractiveMode)}
	if issues := userRefusals(valid); len(issues) != 0 {
		t.Errorf("valid user: %v", issueCodes(issues))
	}
	if issues := clusterRefusals(&clientcmdapi.Cluster{ProxyURL: "socks5://proxy:1080"}); len(issues) != 0 {
		t.Errorf("valid cluster: %v", issueCodes(issues))
	}
}

func TestCertificateInvalidAndWithoutKey(t *testing.T) {
	var view KubeconfigViewUser
	codes := issueCodes(newTestBuilder().describeUser(&view, &clientcmdapi.AuthInfo{ClientCertificateData: []byte("not pem")}))
	if !hasCode(codes, "certificate-invalid") || !hasCode(codes, "certificate-without-key") {
		t.Errorf("issues = %v", codes)
	}
	codes = issueCodes(newTestBuilder().describeUser(&view, &clientcmdapi.AuthInfo{ClientKeyData: []byte("key")}))
	if !hasCode(codes, "key-without-certificate") {
		t.Errorf("issues = %v", codes)
	}
}

func testJWT(claims map[string]any) string {
	encode := func(v any) string {
		data, _ := json.Marshal(v)
		return base64.RawURLEncoding.EncodeToString(data)
	}
	return encode(map[string]string{"alg": "RS256"}) + "." + encode(claims) + ".signature"
}

func TestTokenSummary(t *testing.T) {
	expired := testJWT(map[string]any{"iss": "https://issuer", "sub": "system:serviceaccount:ns:sa", "exp": viewNow.Add(-time.Hour).Unix()})
	var view KubeconfigViewUser
	codes := issueCodes(newTestBuilder().describeUser(&view, &clientcmdapi.AuthInfo{Token: expired}))
	if view.Token == nil || !view.Token.JWT || view.Token.Issuer != "https://issuer" || view.Token.Subject != "system:serviceaccount:ns:sa" || view.Token.Expires == "" {
		t.Fatalf("token = %+v", view.Token)
	}
	if !hasCode(codes, "token-expired") {
		t.Errorf("issues = %v", codes)
	}

	view = KubeconfigViewUser{}
	codes = issueCodes(newTestBuilder().describeUser(&view, &clientcmdapi.AuthInfo{Token: "opaque-token", TokenFile: "/nonexistent/token"}))
	if view.Token == nil || view.Token.JWT || view.Auth != "token" {
		t.Errorf("opaque token = %+v, auth %s", view.Token, view.Auth)
	}
	if !hasCode(codes, "file-reference-missing") {
		t.Errorf("issues = %v", codes)
	}
}

func TestClusterTLSProblems(t *testing.T) {
	cases := []struct {
		cluster *clientcmdapi.Cluster
		want    string
		tls     string
	}{
		{&clientcmdapi.Cluster{Server: "https://x", InsecureSkipTLSVerify: true, CertificateAuthority: "/ca"}, "tls-conflict", "insecure"},
		{&clientcmdapi.Cluster{Server: "https://x", InsecureSkipTLSVerify: true}, "tls-insecure", "insecure"},
		{&clientcmdapi.Cluster{}, "server-empty", "system"},
	}
	for _, tc := range cases {
		var view KubeconfigViewCluster
		codes := issueCodes(newTestBuilder().describeCluster(&view, tc.cluster))
		if !hasCode(codes, tc.want) || view.TLS != tc.tls {
			t.Errorf("%+v: issues %v tls %s, want %s %s", tc.cluster, codes, view.TLS, tc.want, tc.tls)
		}
	}
}

func TestDisplayURL(t *testing.T) {
	cases := map[string]string{
		"http://user:pa55@proxy.local:3128/?token=x#frag": "http://proxy.local:3128/",
		"https://api.example.com:6443":                    "https://api.example.com:6443",
		"":                                                "",
		"http://[::1:bad":                                 "(not a valid URL)",
		// No "//": url.Parse would read "user" as the scheme, the rest opaque.
		"user:s3cret@proxy.corp:3128":      "proxy.corp:3128",
		"http:user:s3cret@proxy.corp:3128": "proxy.corp:3128",
		"localhost:6443":                   "localhost:6443",
	}
	for raw, want := range cases {
		if got := displayURL(raw); got != want {
			t.Errorf("displayURL(%q) = %q, want %q", raw, got, want)
		}
	}
}

func TestAuthProvider(t *testing.T) {
	var view KubeconfigViewUser
	codes := issueCodes(newTestBuilder().describeUser(&view, &clientcmdapi.AuthInfo{
		AuthProvider: &clientcmdapi.AuthProviderConfig{Name: "gcp", Config: map[string]string{"access-token": "x", "expiry": "y"}},
	}))
	if view.Auth != "auth-provider" || view.AuthProvider == nil || strings.Join(view.AuthProvider.ConfigKeys, ",") != "access-token,expiry" {
		t.Errorf("view = %+v", view.AuthProvider)
	}
	if !hasCode(codes, "auth-provider-unsupported") {
		t.Errorf("issues = %v", codes)
	}
	codes = issueCodes(newTestBuilder().describeUser(&view, &clientcmdapi.AuthInfo{
		AuthProvider: &clientcmdapi.AuthProviderConfig{Name: "oidc"},
	}))
	if len(codes) != 0 {
		t.Errorf("oidc issues = %v", codes)
	}
}

// TestUserActsAs: a user's impersonation is shown, as-user-extra by its keys only.
func TestUserActsAs(t *testing.T) {
	var view KubeconfigViewUser
	newTestBuilder().describeUser(&view, &clientcmdapi.AuthInfo{
		Impersonate:          "jane",
		ImpersonateUID:       "42",
		ImpersonateGroups:    []string{"devs"},
		ImpersonateUserExtra: map[string][]string{"scopes": {"secret-scope"}, "reason": {"x"}},
	})
	if view.ActsAs != "jane" || view.ActsAsUID != "42" || strings.Join(view.ActsAsGroups, ",") != "devs" ||
		strings.Join(view.ActsAsExtraKeys, ",") != "reason,scopes" {
		t.Errorf("view = %+v", view)
	}
}

// TestKubeconfigViewKeepsSecrets: none of the credentials a kubeconfig holds
// reaches the model's JSON.
func TestKubeconfigViewKeepsSecrets(t *testing.T) {
	secrets := []string{
		"tok-SECRET-1", "cHJpdmF0ZS1rZXktZGF0YQ==", "pass-SECRET-2", "client-SECRET-3", "client-SECRET-4",
		"env-SECRET-5", "refresh-SECRET-6", "proxy-SECRET-7", "extra-SECRET-8", "script-SECRET-9",
		"opaque-proxy-SECRET-10",
	}
	kubeconfig := `apiVersion: v1
kind: Config
clusters:
- name: c
  cluster: {server: "https://api.example.com", proxy-url: "http://u:` + secrets[7] + `@proxy:3128"}
- name: c2
  cluster: {server: "https://api2.example.com", proxy-url: "u:` + secrets[10] + `@proxy:3128"}
contexts:
- {name: a, context: {cluster: c, user: token}}
- {name: b, context: {cluster: c, user: kubelogin}}
- {name: d, context: {cluster: c, user: provider}}
- {name: e, context: {cluster: c, user: script}}
users:
- name: token
  user:
    token: ` + secrets[0] + `
    client-key-data: ` + secrets[1] + `
    username: admin
    password: ` + secrets[2] + `
    as-user-extra: {scopes: ["` + secrets[8] + `"]}
- name: kubelogin
  user:
    exec:
      apiVersion: client.authentication.k8s.io/v1
      command: kubectl
      args: [oidc-login, get-token, "--oidc-client-secret=` + secrets[3] + `", --client-secret, ` + secrets[4] + `]
      env: [{name: AZURE_SECRET, value: ` + secrets[5] + `}]
- name: provider
  user:
    auth-provider: {name: oidc, config: {refresh-token: ` + secrets[6] + `}}
- name: script
  user:
    exec:
      apiVersion: client.authentication.k8s.io/v1
      command: sh
      args: [-c, "echo {\"status\":{\"token\":\"` + secrets[9] + `\"}}"]
`
	path := writeViewFile(t, t.TempDir(), "config", kubeconfig)
	view := buildKubeconfigView([]string{path}, viewNow)
	if len(view.Users) != 4 {
		t.Fatalf("users = %d, want 4 (fixture must load)", len(view.Users))
	}
	encoded, err := json.Marshal(view)
	if err != nil {
		t.Fatal(err)
	}
	for _, secret := range secrets {
		if strings.Contains(string(encoded), secret) {
			t.Errorf("the model quotes %q", secret)
		}
	}
}

package kubernetes

import (
	"testing"

	"k8s.io/client-go/tools/clientcmd/api"
)

// TestComputeAuthFingerprint_NilAuthInfo checks graceful nil handling.
func TestComputeAuthFingerprint_NilAuthInfo(t *testing.T) {
	result := computeAuthFingerprint(nil)
	if result != "" {
		t.Errorf("expected empty string for nil authInfo, got %q", result)
	}
}

// TestComputeAuthFingerprint_BearerTokenChange checks that a bearer token change changes the hash.
func TestComputeAuthFingerprint_BearerTokenChange(t *testing.T) {
	a1 := &api.AuthInfo{Token: "token-old"}
	a2 := &api.AuthInfo{Token: "token-new"}

	fp1 := computeAuthFingerprint(a1)
	fp2 := computeAuthFingerprint(a2)

	if fp1 == fp2 {
		t.Error("bearer token change should produce different fingerprints")
	}
}

// TestComputeAuthFingerprint_OIDCConfigChange checks detection of an OIDC refresh-token change.
func TestComputeAuthFingerprint_OIDCConfigChange(t *testing.T) {
	a1 := &api.AuthInfo{
		AuthProvider: &api.AuthProviderConfig{
			Name:   "oidc",
			Config: map[string]string{"refresh-token": "old-refresh", "id-token": "id1"},
		},
	}
	a2 := &api.AuthInfo{
		AuthProvider: &api.AuthProviderConfig{
			Name:   "oidc",
			Config: map[string]string{"refresh-token": "new-refresh", "id-token": "id1"},
		},
	}

	fp1 := computeAuthFingerprint(a1)
	fp2 := computeAuthFingerprint(a2)

	if fp1 == fp2 {
		t.Error("OIDC refresh-token change should produce different fingerprints")
	}
}

// TestComputeAuthFingerprint_ExecPluginChange checks detection of exec plugin config changes.
func TestComputeAuthFingerprint_ExecPluginChange(t *testing.T) {
	a1 := &api.AuthInfo{
		Exec: &api.ExecConfig{
			Command: "gke-gcloud-auth-plugin",
			Args:    []string{"--project", "my-project"},
		},
	}
	a2 := &api.AuthInfo{
		Exec: &api.ExecConfig{
			Command: "gke-gcloud-auth-plugin",
			Args:    []string{"--project", "other-project"},
		},
	}

	fp1 := computeAuthFingerprint(a1)
	fp2 := computeAuthFingerprint(a2)

	if fp1 == fp2 {
		t.Error("exec plugin args change should produce different fingerprints")
	}
}

// TestComputeAuthFingerprint_ClientCertChange checks detection of client certificate changes.
func TestComputeAuthFingerprint_ClientCertChange(t *testing.T) {
	a1 := &api.AuthInfo{ClientCertificateData: []byte("cert-data-old")}
	a2 := &api.AuthInfo{ClientCertificateData: []byte("cert-data-new")}

	fp1 := computeAuthFingerprint(a1)
	fp2 := computeAuthFingerprint(a2)

	if fp1 == fp2 {
		t.Error("client certificate data change should produce different fingerprints")
	}
}

// TestComputeAuthFingerprint_ImpersonationChange checks detection of impersonation changes.
func TestComputeAuthFingerprint_ImpersonationChange(t *testing.T) {
	a1 := &api.AuthInfo{Impersonate: "user-a", ImpersonateGroups: []string{"group1"}}
	a2 := &api.AuthInfo{Impersonate: "user-b", ImpersonateGroups: []string{"group1"}}

	fp1 := computeAuthFingerprint(a1)
	fp2 := computeAuthFingerprint(a2)

	if fp1 == fp2 {
		t.Error("impersonation change should produce different fingerprints")
	}
}

// TestComputeAuthFingerprint_Deterministic checks that the same input gives the same hash.
func TestComputeAuthFingerprint_Deterministic(t *testing.T) {
	a := &api.AuthInfo{
		Token:    "test-token",
		Username: "admin",
		AuthProvider: &api.AuthProviderConfig{
			Name:   "oidc",
			Config: map[string]string{"refresh-token": "rt", "id-token": "id"},
		},
	}

	fp1 := computeAuthFingerprint(a)
	fp2 := computeAuthFingerprint(a)

	if fp1 != fp2 {
		t.Errorf("same input should produce same fingerprint: %q != %q", fp1, fp2)
	}
}

// TestComputeAuthFingerprint_MapOrderIndependent checks that the order of map keys does not affect the hash.
func TestComputeAuthFingerprint_MapOrderIndependent(t *testing.T) {
	// Go map iteration order is not guaranteed, but we sort the keys.
	// Create two AuthInfos with the same data and check stability.
	makeAuthInfo := func() *api.AuthInfo {
		return &api.AuthInfo{
			AuthProvider: &api.AuthProviderConfig{
				Name: "oidc",
				Config: map[string]string{
					"client-id":      "my-client",
					"idp-issuer-url": "https://issuer.example.com",
					"refresh-token":  "rt-123",
					"id-token":       "id-456",
				},
			},
		}
	}

	// Compute the fingerprint 100 times — it must be stable.
	first := computeAuthFingerprint(makeAuthInfo())
	for i := 0; i < 100; i++ {
		fp := computeAuthFingerprint(makeAuthInfo())
		if fp != first {
			t.Fatalf("map order produced different fingerprint on iteration %d: %q != %q", i, fp, first)
		}
	}
}

// TestComputeAuthFingerprint_DifferentFieldsDifferentHash checks that changing
// any single field gives a unique hash.
func TestComputeAuthFingerprint_DifferentFieldsDifferentHash(t *testing.T) {
	base := &api.AuthInfo{}
	baseFP := computeAuthFingerprint(base)

	tests := []struct {
		name string
		mod  func(a *api.AuthInfo)
	}{
		{"Token", func(a *api.AuthInfo) { a.Token = "t" }},
		{"TokenFile", func(a *api.AuthInfo) { a.TokenFile = "/tmp/token" }},
		{"Username", func(a *api.AuthInfo) { a.Username = "admin" }},
		{"Password", func(a *api.AuthInfo) { a.Password = "secret" }},
		{"ClientCertificate", func(a *api.AuthInfo) { a.ClientCertificate = "/tmp/cert" }},
		{"ClientCertificateData", func(a *api.AuthInfo) { a.ClientCertificateData = []byte("cert") }},
		{"ClientKey", func(a *api.AuthInfo) { a.ClientKey = "/tmp/key" }},
		{"ClientKeyData", func(a *api.AuthInfo) { a.ClientKeyData = []byte("key") }},
		{"Impersonate", func(a *api.AuthInfo) { a.Impersonate = "user" }},
		{"ImpersonateUID", func(a *api.AuthInfo) { a.ImpersonateUID = "uid-1" }},
		{"ImpersonateGroups", func(a *api.AuthInfo) { a.ImpersonateGroups = []string{"g1"} }},
		{"AuthProvider", func(a *api.AuthInfo) {
			a.AuthProvider = &api.AuthProviderConfig{Name: "oidc"}
		}},
		{"Exec", func(a *api.AuthInfo) {
			a.Exec = &api.ExecConfig{Command: "kubectl"}
		}},
	}

	seen := map[string]string{"base": baseFP}
	for _, tt := range tests {
		a := &api.AuthInfo{}
		tt.mod(a)
		fp := computeAuthFingerprint(a)
		if fp == baseFP {
			t.Errorf("field %s: changing it should produce different fingerprint from base", tt.name)
		}
		for prevName, prevFP := range seen {
			if fp == prevFP && prevName != tt.name {
				t.Errorf("field %s produced same fingerprint as %s", tt.name, prevName)
			}
		}
		seen[tt.name] = fp
	}
}

// TestComputeClusterTLSFingerprint_NilCluster checks graceful nil handling.
func TestComputeClusterTLSFingerprint_NilCluster(t *testing.T) {
	result := computeClusterTLSFingerprint(nil)
	if result != "" {
		t.Errorf("expected empty string for nil clusterInfo, got %q", result)
	}
}

// TestComputeClusterTLSFingerprint_CAChange checks detection of CA certificate rotation.
func TestComputeClusterTLSFingerprint_CAChange(t *testing.T) {
	c1 := &api.Cluster{CertificateAuthorityData: []byte("ca-old")}
	c2 := &api.Cluster{CertificateAuthorityData: []byte("ca-new")}

	fp1 := computeClusterTLSFingerprint(c1)
	fp2 := computeClusterTLSFingerprint(c2)

	if fp1 == fp2 {
		t.Error("CA data change should produce different fingerprints")
	}
}

// TestComputeClusterTLSFingerprint_ProxyURLChange checks detection of a proxy change.
func TestComputeClusterTLSFingerprint_ProxyURLChange(t *testing.T) {
	c1 := &api.Cluster{ProxyURL: "http://proxy1:8080"}
	c2 := &api.Cluster{ProxyURL: "http://proxy2:8080"}

	fp1 := computeClusterTLSFingerprint(c1)
	fp2 := computeClusterTLSFingerprint(c2)

	if fp1 == fp2 {
		t.Error("proxy URL change should produce different fingerprints")
	}
}

// TestComputeContextFingerprint_Combined checks that auth + TLS are combined correctly.
func TestComputeContextFingerprint_Combined(t *testing.T) {
	auth := &api.AuthInfo{Token: "my-token"}
	cluster := &api.Cluster{ProxyURL: "http://proxy:8080"}

	// The combined fingerprint must differ from the auth-only and tls-only ones.
	combined := computeContextFingerprint(auth, cluster)
	authOnly := computeContextFingerprint(auth, nil)
	tlsOnly := computeContextFingerprint(nil, cluster)

	if combined == "" {
		t.Error("combined fingerprint should not be empty")
	}
	if combined == authOnly {
		t.Error("combined should differ from auth-only")
	}
	if combined == tlsOnly {
		t.Error("combined should differ from tls-only")
	}
}

// TestComputeContextFingerprint_BothNil checks that two nil arguments give "".
func TestComputeContextFingerprint_BothNil(t *testing.T) {
	result := computeContextFingerprint(nil, nil)
	if result != "" {
		t.Errorf("expected empty string for both nil, got %q", result)
	}
}

// TestComputeAuthFingerprint_ExecEnvVars checks that Exec.Env ([]ExecEnvVar) is hashed.
func TestComputeAuthFingerprint_ExecEnvVars(t *testing.T) {
	a1 := &api.AuthInfo{
		Exec: &api.ExecConfig{
			Command: "auth-plugin",
			Env: []api.ExecEnvVar{
				{Name: "CLUSTER", Value: "prod"},
			},
		},
	}
	a2 := &api.AuthInfo{
		Exec: &api.ExecConfig{
			Command: "auth-plugin",
			Env: []api.ExecEnvVar{
				{Name: "CLUSTER", Value: "staging"},
			},
		},
	}

	fp1 := computeAuthFingerprint(a1)
	fp2 := computeAuthFingerprint(a2)

	if fp1 == fp2 {
		t.Error("exec env var change should produce different fingerprints")
	}
}

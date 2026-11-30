// own_credential_config_test.go verifies the ClusterManager surface of a
// component that acts as the caller itself: KubeconfigUserAuth summarizes a
// direct context's user only, and RestConfigOwnCredential drops the contextual
// transport and refuses an unknown cluster.
package kubernetes

import (
	"context"
	"errors"
	"net/http"
	"path/filepath"
	"testing"

	"k8s.io/client-go/tools/clientcmd"
	clientcmdapi "k8s.io/client-go/tools/clientcmd/api"
)

func TestKubeconfigUserAuthOf(t *testing.T) {
	cases := map[string]struct {
		user *clientcmdapi.AuthInfo
		want KubeconfigUserAuth
	}{
		"no user":           {nil, KubeconfigUserAuth{}},
		"no credentials":    {&clientcmdapi.AuthInfo{}, KubeconfigUserAuth{Present: true}},
		"token":             {&clientcmdapi.AuthInfo{Token: "t"}, KubeconfigUserAuth{Present: true, Token: true}},
		"token file":        {&clientcmdapi.AuthInfo{TokenFile: "/t"}, KubeconfigUserAuth{Present: true, TokenFile: true}},
		"certificate data":  {&clientcmdapi.AuthInfo{ClientCertificateData: []byte("c"), ClientKeyData: []byte("k")}, KubeconfigUserAuth{Present: true, ClientCertificate: true, ClientKey: true}},
		"certificate files": {&clientcmdapi.AuthInfo{ClientCertificate: "/c", ClientKey: "/k"}, KubeconfigUserAuth{Present: true, ClientCertificate: true, ClientKey: true}},
		"exec":              {&clientcmdapi.AuthInfo{Exec: &clientcmdapi.ExecConfig{Command: "aws"}}, KubeconfigUserAuth{Present: true, Exec: true}},
		"auth-provider":     {&clientcmdapi.AuthInfo{AuthProvider: &clientcmdapi.AuthProviderConfig{Name: "oidc"}}, KubeconfigUserAuth{Present: true, AuthProvider: true}},
		"username only":     {&clientcmdapi.AuthInfo{Username: "admin"}, KubeconfigUserAuth{Present: true, BasicAuth: true}},
		"password only":     {&clientcmdapi.AuthInfo{Password: "secret"}, KubeconfigUserAuth{Present: true, BasicAuth: true}},
	}
	for name, tc := range cases {
		if got := kubeconfigUserAuthOf(tc.user); got != tc.want {
			t.Errorf("%s: %+v, want %+v", name, got, tc.want)
		}
	}
}

func TestKubeconfigUserAuth_DirectContextsOnly(t *testing.T) {
	cm := &ClusterManager{
		clusters: map[string]*Cluster{"prod": {ID: "prod"}, "bare": {ID: "bare"}, "ghost": {ID: "ghost"}},
		config: &clientcmdapi.Config{
			Contexts: map[string]*clientcmdapi.Context{
				"prod":  {Cluster: "prod", AuthInfo: "sa"},
				"bare":  {Cluster: "bare"},
				"ghost": {Cluster: "ghost", AuthInfo: "undefined"},
			},
			AuthInfos: map[string]*clientcmdapi.AuthInfo{"sa": {Token: "static-token"}},
		},
	}
	if auth, ok := cm.KubeconfigUserAuth("prod"); !ok || auth != (KubeconfigUserAuth{Present: true, Token: true}) {
		t.Fatalf("prod = %+v, %v", auth, ok)
	}
	for _, id := range []string{"bare", "ghost"} {
		if auth, ok := cm.KubeconfigUserAuth(id); !ok || auth.Present {
			t.Errorf("%s: a context without a defined user = %+v, %v", id, auth, ok)
		}
	}
	for _, id := range []string{"remote-1234", "nowhere"} {
		if auth, ok := cm.KubeconfigUserAuth(id); ok || auth.Present {
			t.Errorf("%s is not a direct context: %+v, %v", id, auth, ok)
		}
	}
}

// The config for a direct cluster keeps its static credential but not the
// contextual transport, which would log a failed request's full URL — the
// command of an exec, secrets included.
func TestRestConfigOwnCredential_DirectConfigCarriesNoContextualTransport(t *testing.T) {
	path := filepath.Join(t.TempDir(), "kubeconfig")
	kubeconfig := clientcmdapi.NewConfig()
	kubeconfig.Clusters["prod"] = &clientcmdapi.Cluster{Server: "https://prod.example:6443", InsecureSkipTLSVerify: true}
	kubeconfig.AuthInfos["sa"] = &clientcmdapi.AuthInfo{Token: "static-token"}
	kubeconfig.Contexts["prod"] = &clientcmdapi.Context{Cluster: "prod", AuthInfo: "sa"}
	kubeconfig.CurrentContext = "prod"
	if err := clientcmd.WriteToFile(*kubeconfig, path); err != nil {
		t.Fatal(err)
	}
	t.Setenv("KUBECONFIG", path)
	cm := createTestClusterManager(t, map[string]*Cluster{"prod": {ID: "prod", Context: "prod"}})
	cm.config = kubeconfig

	config, err := cm.RestConfigOwnCredential(context.Background(), "prod")
	if err != nil {
		t.Fatal(err)
	}
	// Only the API metrics wrap it: the contextual transport would log the URL.
	if config.WrapTransport == nil {
		t.Fatal("the config does not count in the API metrics")
	}
	if _, contextual := config.WrapTransport(http.DefaultTransport).(*contextualTransport); contextual {
		t.Fatal("the config keeps the contextual transport")
	}
	if config.BearerToken != "static-token" || config.Impersonate.UserName != "" {
		t.Fatalf("config = token %q, impersonate %+v", config.BearerToken, config.Impersonate)
	}
	if _, err := cm.RestConfigOwnCredential(context.Background(), "nowhere"); !errors.Is(err, ErrClusterContextNotFound) {
		t.Fatalf("unknown cluster error = %v", err)
	}
}

// portforward_url_test.go pins podPortForwardURL: the API server address's
// path prefix (Rancher's /k8s/clusters/<id>) survives in the portforward URL.
package session

import (
	"testing"

	"k8s.io/client-go/rest"
)

func TestPodPortForwardURLKeepsServerPathPrefix(t *testing.T) {
	cases := []struct {
		host string
		want string
	}{
		{"https://10.0.0.1:6443", "https://10.0.0.1:6443/api/v1/namespaces/ns/pods/p/portforward"},
		{"https://rancher.example.com/k8s/clusters/c-m-1", "https://rancher.example.com/k8s/clusters/c-m-1/api/v1/namespaces/ns/pods/p/portforward"},
		{"https://rancher.example.com/k8s/clusters/c-m-1/", "https://rancher.example.com/k8s/clusters/c-m-1/api/v1/namespaces/ns/pods/p/portforward"},
	}
	for _, tc := range cases {
		got, err := podPortForwardURL(&rest.Config{Host: tc.host}, "ns", "p")
		if err != nil {
			t.Fatalf("%s: %v", tc.host, err)
		}
		if got.String() != tc.want {
			t.Errorf("%s: got %s, want %s", tc.host, got, tc.want)
		}
	}
}

// Package ops runs Helm operations that change a cluster — rollback, redeploy
// (a rollback to the current revision), uninstall and an upgrade with new
// values — through the Helm 4 SDK, with the caller's own credentials. It lives apart from package helm, which
// reads releases without the SDK, so that reading never links the SDK in.
//
// getter.go adapts a caller's *rest.Config to the RESTClientGetter the SDK
// builds its clients from. Nothing is read from kubeconfig files: the config
// already carries the caller's identity (impersonation on a server, the
// cluster's own credentials elsewhere), and the namespace is the release's.
package ops

import (
	"errors"
	"sync"

	"k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/cli-runtime/pkg/genericclioptions"
	"k8s.io/client-go/discovery"
	"k8s.io/client-go/discovery/cached/memory"
	"k8s.io/client-go/rest"
	"k8s.io/client-go/restmapper"
	"k8s.io/client-go/tools/clientcmd"
	clientcmdapi "k8s.io/client-go/tools/clientcmd/api"
)

// restGetter serves one operation: discovery is cached in memory for its
// lifetime and dropped with it, so a long-lived Scout holds no discovery state
// per release.
type restGetter struct {
	config    *rest.Config
	namespace string

	once      sync.Once
	discovery discovery.CachedDiscoveryInterface
	mapper    meta.RESTMapper
	err       error
}

var _ genericclioptions.RESTClientGetter = (*restGetter)(nil)

// newRESTGetter returns a getter for the release namespace. The config is
// copied: the SDK may tune QPS or timeouts on what it gets.
func newRESTGetter(config *rest.Config, namespace string) *restGetter {
	return &restGetter{config: rest.CopyConfig(config), namespace: namespace}
}

// ToRESTConfig implements genericclioptions.RESTClientGetter.
func (g *restGetter) ToRESTConfig() (*rest.Config, error) {
	return rest.CopyConfig(g.config), nil
}

func (g *restGetter) init() {
	g.once.Do(func() {
		client, err := discovery.NewDiscoveryClientForConfig(rest.CopyConfig(g.config))
		if err != nil {
			g.err = err
			return
		}
		g.discovery = memory.NewMemCacheClient(client)
		g.mapper = restmapper.NewShortcutExpander(
			restmapper.NewDeferredDiscoveryRESTMapper(g.discovery), g.discovery, nil)
	})
}

// ToDiscoveryClient implements genericclioptions.RESTClientGetter.
func (g *restGetter) ToDiscoveryClient() (discovery.CachedDiscoveryInterface, error) {
	g.init()
	return g.discovery, g.err
}

// ToRESTMapper implements genericclioptions.RESTClientGetter.
func (g *restGetter) ToRESTMapper() (meta.RESTMapper, error) {
	g.init()
	return g.mapper, g.err
}

// ToRawKubeConfigLoader implements genericclioptions.RESTClientGetter. The SDK
// asks it only for the namespace and the client config.
func (g *restGetter) ToRawKubeConfigLoader() clientcmd.ClientConfig {
	return namespaceConfig{getter: g}
}

// namespaceConfig is a clientcmd.ClientConfig that answers from the getter.
type namespaceConfig struct{ getter *restGetter }

var errNoKubeconfig = errors.New("helm operations run without a kubeconfig")

func (c namespaceConfig) RawConfig() (clientcmdapi.Config, error) {
	return clientcmdapi.Config{}, errNoKubeconfig
}

func (c namespaceConfig) ClientConfig() (*rest.Config, error) { return c.getter.ToRESTConfig() }

func (c namespaceConfig) Namespace() (string, bool, error) {
	return c.getter.namespace, true, nil
}

func (c namespaceConfig) ConfigAccess() clientcmd.ConfigAccess { return nil }

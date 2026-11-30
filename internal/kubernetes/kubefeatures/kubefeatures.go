// Package kubefeatures sets Scout's defaults for client-go feature gates,
// process-wide, before any reflector exists.
//
// WatchListClient (streaming list) is on by default since client-go 0.35: a
// reflector then fills its cache from a watch with sendInitialEvents instead
// of a LIST. Scout keeps LIST until streaming list is measured across
// the supported cluster range: the API server serves it on 1.32 and 1.34+,
// not on 1.27–1.31 and 1.33, where the reflector falls back to LIST after a
// failed attempt. One switch covers every reflector in the process — the
// informer pool, the pod log watcher with its informer factory, and any the
// embedding Desktop process builds — where a per-ListWatch opt-out would have
// to be repeated at each of them and claims the client lacks support.
//
// The standard KUBE_FEATURE_WatchListClient environment variable still wins
// over this default, to measure streaming list without a rebuild.
// Every other client-go feature keeps client-go's default and its variable.
//
// Packages that build reflectors import this one for its side effect, so their
// test binaries get the same default as Scout itself.
package kubefeatures

import (
	"os"

	clientfeatures "k8s.io/client-go/features"
)

// watchListEnv is client-go's own variable for the gate.
const watchListEnv = "KUBE_FEATURE_" + string(clientfeatures.WatchListClient)

func init() {
	_, explicit := os.LookupEnv(watchListEnv)
	clientfeatures.ReplaceFeatureGates(gates{base: clientfeatures.FeatureGates(), watchListExplicit: explicit})
}

// gates turns WatchListClient off unless its variable is set, and leaves every
// other feature to client-go's gates.
type gates struct {
	base              clientfeatures.Gates
	watchListExplicit bool
}

func (g gates) Enabled(key clientfeatures.Feature) bool {
	if key == clientfeatures.WatchListClient && !g.watchListExplicit {
		return false
	}
	return g.base.Enabled(key)
}

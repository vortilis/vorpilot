// client_cert_refresh.go — keeps a held config presenting the client certificate
// that is on disk now.
//
// A tick config (GetExecRestConfig) carries a file-based client certificate as the
// bytes read when it was resolved (inlineClientCertFiles, cluster_client.go). A
// consumer that holds such a config and dials the API server again later — a
// port-forward session opens one upgraded connection per local connection and per
// health probe — would go on presenting those bytes after the files were renewed,
// and fail once the old certificate expired. ClientCertificateRefresher gives such a
// holder a resolver that re-reads the two files before each dial.
//
// The configs it returns keep the bytes INLINE, so ReloadTLSFiles stays false and a
// consumer that builds a transport from one spawns none of client-go's cert-rotation
// goroutines (see transportProfile): only the bytes change.
package kubernetes

import (
	"bytes"
	"context"
	"crypto/tls"
	"os"
	"sync"

	"k8s.io/client-go/rest"

	logpkg "vortilis.com/vorpilot/pkg/logger"
)

// ClientCertificateRefresher returns a resolver for a consumer that holds held — a
// config GetExecRestConfig resolved for contextName — and dials the API server again
// later. Each call re-reads the cluster's client certificate files and returns held
// with the bytes now on disk: the same config while they are unchanged, a copy with
// the new bytes once they change. Everything else held carries (the caller's
// impersonation, the transport wrappers) is kept. Safe for concurrent use.
//
// A pair that cannot be read or does not load (tls.X509KeyPair: a renewal that has
// written the certificate but not yet the key) is not taken. The resolver keeps
// returning the last pair that loaded, which may well still be valid, and logs the
// failure once until it changes. It never returns an error. Calls are serialised,
// so concurrent dials during a renewal never step back to the older pair.
//
// nil when the kubeconfig does not give the cluster a client certificate and key
// as files: an exec plugin, an auth-provider, a token, inline data, or a cluster
// outside the kubeconfig (remote). An exec plugin in token mode needs nothing here
// (its injector reads the live credential cache on each request); in cert mode a
// held config keeps the plugin's certificate from when it was resolved — renewing
// that would take a new resolve. The read that decides it is profileInspect's,
// with no cert-file I/O, and runs once, when the consumer is set up.
func (cm *ClusterManager) ClientCertificateRefresher(contextName string, held *rest.Config) func(context.Context) (*rest.Config, error) {
	if cm == nil || held == nil {
		return nil
	}
	raw, err := cm.rawRestConfigForContext(contextName, profileInspect)
	if err != nil || raw == nil || raw.ExecProvider != nil || raw.AuthProvider != nil {
		return nil
	}
	if raw.CertFile == "" || raw.KeyFile == "" || len(raw.CertData) > 0 || len(raw.KeyData) > 0 {
		return nil
	}
	// inlineClientCertFiles leaves the paths in place: a held config without them
	// was not inlined from these files.
	if held.CertFile != raw.CertFile || held.KeyFile != raw.KeyFile {
		return nil
	}
	refresh := &clientCertRefresh{
		cm:          cm,
		contextName: contextName,
		certFile:    raw.CertFile,
		keyFile:     raw.KeyFile,
		current:     held,
	}
	return refresh.resolve
}

// clientCertRefresh is the state behind one ClientCertificateRefresher resolver.
type clientCertRefresh struct {
	cm          *ClusterManager
	contextName string
	certFile    string
	keyFile     string

	mu      sync.Mutex
	current *rest.Config
	// failure is the last failure logged, so a lasting one is logged once.
	failure string
}

// resolve reads the files under r.mu: a dial that read the old pair just before
// a renewal must not store it over the new one another dial already took.
func (r *clientCertRefresh) resolve(context.Context) (*rest.Config, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	certData, keyData, err := r.read()
	if err == nil && bytes.Equal(certData, r.current.CertData) && bytes.Equal(keyData, r.current.KeyData) {
		r.failure = ""
		return r.current, nil
	}
	if err == nil {
		_, err = tls.X509KeyPair(certData, keyData)
	}
	if err != nil {
		r.logFailure(err)
		return r.current, nil
	}
	next := rest.CopyConfig(r.current)
	next.CertData = certData
	next.KeyData = keyData
	r.current = next
	r.failure = ""
	r.cm.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
		"cluster_id": r.contextName,
		"cert_file":  r.certFile,
	}).Info("Client certificate changed on disk; new connections present it")
	return next, nil
}

func (r *clientCertRefresh) read() (certData, keyData []byte, err error) {
	if certData, err = os.ReadFile(r.certFile); err != nil {
		return nil, nil, err
	}
	if keyData, err = os.ReadFile(r.keyFile); err != nil {
		return nil, nil, err
	}
	return certData, keyData, nil
}

// logFailure logs err unless it is the failure logged last. Caller holds r.mu.
func (r *clientCertRefresh) logFailure(err error) {
	if err.Error() == r.failure {
		return
	}
	r.failure = err.Error()
	r.cm.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
		"cluster_id": r.contextName,
		"cert_file":  r.certFile,
		"key_file":   r.keyFile,
		"error":      err.Error(),
	}).Warn("Client certificate on disk is unusable; new connections keep the last one that loaded")
}

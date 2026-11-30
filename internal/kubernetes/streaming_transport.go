// streaming_transport.go builds SPDY streaming transports (exec, attach,
// port-forward) that honour rest.Config.Dial, so streams to a remote cluster go
// through its connection like its unary requests, and an exec
// executor that reports a stream ending without an exit status.
//
// The upgrader is k8s.io/streaming's own: client-go 0.37 keeps its
// spdy.Upgrader on the deprecated apimachinery httpstream types and adapts
// them; spdy.NewUpgraderForStreaming hands this one to its APIs, and their
// adapters unwrap it again, so connections stay unwrapped.
package kubernetes

import (
	"fmt"
	"net/http"
	"net/url"
	"time"

	"k8s.io/client-go/rest"
	"k8s.io/client-go/tools/remotecommand"
	clientspdy "k8s.io/client-go/transport/spdy"
	"k8s.io/streaming/pkg/httpstream"
	streamspdy "k8s.io/streaming/pkg/httpstream/spdy"
)

// spdyPingPeriod — as client-go's spdy.RoundTripperFor.
const spdyPingPeriod = 5 * time.Second

// DialAwareSPDYRoundTripperFor builds what client-go's spdy.RoundTripperFor
// builds — the same TLS, proxy and ping period — and installs rest.Config.Dial
// into streaming upgrades when one is present: client-go's helper does not
// propagate that field.
func DialAwareSPDYRoundTripperFor(config *rest.Config) (http.RoundTripper, httpstream.UpgradeRoundTripper, error) {
	if config == nil {
		return nil, nil, fmt.Errorf("REST config is required")
	}
	tlsConfig, err := rest.TLSConfigFor(config)
	if err != nil {
		return nil, nil, err
	}
	proxy := http.ProxyFromEnvironment
	if config.Proxy != nil {
		proxy = config.Proxy
	}
	upgraderConfig := streamspdy.RoundTripperConfig{TLS: tlsConfig, Proxier: proxy, PingPeriod: spdyPingPeriod}
	if config.Dial != nil {
		// UpgradeTransport excludes TLS and Proxier: it carries both itself.
		upgraderConfig = streamspdy.RoundTripperConfig{
			PingPeriod: spdyPingPeriod,
			UpgradeTransport: &http.Transport{
				Proxy: proxy, DialContext: config.Dial, TLSClientConfig: tlsConfig,
				ForceAttemptHTTP2: false,
			},
		}
	}
	upgrader, err := streamspdy.NewRoundTripperWithConfig(upgraderConfig)
	if err != nil {
		return nil, nil, err
	}
	wrapped, err := rest.HTTPWrappersForConfig(config, upgrader)
	if err != nil {
		return nil, nil, err
	}
	return wrapped, upgrader, nil
}

// NewDialAwareSPDYExecutor builds an SPDY exec executor over
// DialAwareSPDYRoundTripperFor that reports ErrExecStatusMissing when a v4/v5
// stream ends without an exit status (see exec_status.go).
func NewDialAwareSPDYExecutor(config *rest.Config, method string, endpoint *url.URL) (remotecommand.Executor, error) {
	transport, upgrader, err := DialAwareSPDYRoundTripperFor(config)
	if err != nil {
		return nil, err
	}
	return newStatusCheckingSPDY(upgrader, func(probing clientspdy.Upgrader) (remotecommand.Executor, error) {
		return remotecommand.NewSPDYExecutorForTransports(transport, probing, method, endpoint)
	})
}

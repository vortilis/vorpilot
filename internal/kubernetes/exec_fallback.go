// exec_fallback.go decides when an AUTO exec (WebSocket first) retries over SPDY.
//
// Only a failed WebSocket upgrade may fall back — the same rule kubectl
// applies. A WebSocket stream that was established and then ended with an
// error (the command's non-zero exit, a dropped connection) must not: the
// fallback runs the command again over SPDY with the same stdin, so a failed
// command ran twice and a terminal's `exit 1` started a new shell (an
// upload re-ran `cat > file` and truncated the file to the tail).
package kubernetes

import "k8s.io/streaming/pkg/httpstream"

// ShouldFallbackToSPDY reports whether err from the WebSocket executor means
// the upgrade itself failed (the server or a proxy does not speak WebSocket
// exec, or refused the handshake), so the SPDY executor may run the command.
func ShouldFallbackToSPDY(err error) bool {
	return httpstream.IsUpgradeFailure(err) || httpstream.IsHTTPSProxyError(err)
}

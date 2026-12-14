// Package session - PortForward Embedded Mode implementation
//
// Embedded mode - Scout creates a local TCP listener.
// Used for desktop apps (grpc native clients).
//
// Architecture:
// Desktop App → TCP (localhost:localPort) → Scout → K8s SPDY → Pod
//
// Components:
// - TCP Listener on localhost (Scout process)
// - K8s SPDY PortForwarder (client-go/tools/portforward)
// - Connection multiplexing (multiple TCP connections → single SPDY stream)
//
// Lifecycle:
// 1. startEmbedded() - create the TCP listener + K8s SPDY forwarder
// 2. acceptConnections() - accept TCP connections
// 3. handleConnection() - tunnel a single connection
// 4. Stop() - graceful shutdown
package session

import (
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/client-go/rest"
	"k8s.io/client-go/tools/portforward"
	"k8s.io/streaming/pkg/httpstream"
	scoutv1 "vortilis.com/vorpilot/gen/go/scout/v1"
	logpkg "vortilis.com/vorpilot/pkg/logger"
)

// startEmbedded starts the port-forward in embedded mode.
//
// Order:
// 1. Check that the port is available
// 2. Create the TCP listener on localhost
// 3. Set up the K8s SPDY port-forwarder
// 4. Run the forwarder in the background
// 5. Run the acceptConnections loop
//
// On error, the created resources are cleaned up.
//
// Caller holds pfs.mu (Start). The session mutex is not reentrant, so this
// reads and writes localPort directly: calling LocalPort() here or locking
// pfs.mu again deadlocked every embedded (Desktop) port-forward on Start.
func (pfs *PortForwardSession) startEmbedded() error {
	requestedLocalPort := pfs.localPort
	// 1. Check if port is available (if not ephemeral)
	if requestedLocalPort != 0 {
		if err := checkPortAvailable(requestedLocalPort); err != nil {
			return err
		}
	}

	// 2. Create TCP listener
	listenAddr := fmt.Sprintf("127.0.0.1:%d", requestedLocalPort)
	listener, err := net.Listen("tcp", listenAddr)
	if err != nil {
		return fmt.Errorf("failed to create TCP listener on %s: %w", listenAddr, err)
	}
	pfs.listener = listener

	// Update localPort if ephemeral (0 was specified)
	if requestedLocalPort == 0 {
		pfs.localPort = int32(listener.Addr().(*net.TCPAddr).Port)
	}

	// 2. Signal ready immediately (we manage connections ourselves via handleConnection)
	// We do NOT use the standard portforward.PortForwarder - it creates its own listener
	close(pfs.readyCh)

	// 3. Start accepting connections
	// Each connection is handled by handleConnection() with its own SPDY setup
	go pfs.acceptConnections()

	return nil
}

// acceptConnections accepts incoming TCP connections.
//
// A loop that:
// - Accepts new TCP connections on the listener
// - Starts handleConnection in a goroutine for each connection
// - Stops when stopCh is closed
//
// Runs in a separate goroutine started from startEmbedded()
func (pfs *PortForwardSession) acceptConnections() {
	for {
		select {
		case <-pfs.stopCh:
			return
		default:
			// Set deadline to allow periodic check of stopCh
			// Without a deadline Accept() blocks forever
			// TODO: a more elegant solution via context is possible
			conn, err := pfs.listener.Accept()
			if err != nil {
				select {
				case <-pfs.stopCh:
					// Normal shutdown
					return
				default:
					// Accept error (keep going)
					// TODO: Log error
					continue
				}
			}

			// Handle connection in background
			go pfs.handleConnection(conn)
		}
	}
}

// handleConnection handles one TCP connection.
//
// Tunneling:
// - Creates a SPDY stream to the pod via httpstream.Dialer
// - Bidirectional data copy: TCP ↔ SPDY
// - Graceful close on completion
//
// Runs in a separate goroutine for each connection
func (pfs *PortForwardSession) handleConnection(conn net.Conn) {
	defer func() {
		_ = conn.Close()
	}()

	// Track connection start (for passive monitoring)
	pfs.recordConnectionStart()

	streamConn, negotiatedProtocol, err := pfs.dialEmbeddedConnection()
	if err != nil {
		pfs.recordConnectionEnd(err)
		return
	}
	defer func() {
		_ = streamConn.Close()
	}()

	pfs.logger.TypedInfof(logpkg.LogTypeSession,
		"Embedded connection using protocol: %s", negotiatedProtocol)

	dataStream, errorStream, err := pfs.createEmbeddedStreams(streamConn)
	if err != nil {
		pfs.recordConnectionEnd(err)
		return
	}
	defer func() {
		_ = dataStream.Close()
		_ = errorStream.Close()
	}()

	copyErr := bridgeEmbeddedConnection(conn, dataStream)
	pfs.recordConnectionEnd(copyErr)

	// Close both ends to unblock the copy goroutine that did not finish first.
	_ = dataStream.Close()
	_ = conn.Close()
}

// dialEmbeddedConnection opens the upgraded connection for one local
// connection, with the session's current Kubernetes access (currentRestConfig):
// each upgrade is a new request the API server authenticates.
func (pfs *PortForwardSession) dialEmbeddedConnection() (httpstream.Connection, string, error) {
	restConfig, err := pfs.currentRestConfig(pfs.ctx)
	if err != nil {
		return nil, "", fmt.Errorf("resolve current Kubernetes access: %w", err)
	}
	serverURL, err := podPortForwardURL(restConfig, pfs.namespace, pfs.resolvedPodName)
	if err != nil {
		return nil, "", err
	}

	dialer, err := pfs.embeddedDialer(serverURL, restConfig)
	if err != nil {
		return nil, "", err
	}
	streamConn, negotiatedProtocol, err := dialer.Dial(pfs.getProtocols()...)
	if err != nil {
		return nil, "", err
	}
	return streamConn, negotiatedProtocol, nil
}

func (pfs *PortForwardSession) embeddedDialer(serverURL *url.URL, restConfig *rest.Config) (httpstream.Dialer, error) {
	switch pfs.protocol {
	case scoutv1.PortForwardProtocol_PORTFORWARD_PROTOCOL_AUTO:
		return pfs.createAutoDialerWithConfig(serverURL, restConfig)
	case scoutv1.PortForwardProtocol_PORTFORWARD_PROTOCOL_WEBSOCKET:
		return portforward.NewSPDYOverWebsocketDialerForStreaming(serverURL, restConfig)
	case scoutv1.PortForwardProtocol_PORTFORWARD_PROTOCOL_SPDY:
		return pfs.createSPDYDialerWithConfig(serverURL, restConfig)
	default:
		pfs.logger.TypedWarnf(logpkg.LogTypeSession,
			"Unknown protocol %v, using AUTO", pfs.protocol)
		return pfs.createAutoDialerWithConfig(serverURL, restConfig)
	}
}

func (pfs *PortForwardSession) createEmbeddedStreams(
	streamConn httpstream.Connection,
) (httpstream.Stream, httpstream.Stream, error) {
	dataStream, err := streamConn.CreateStream(pfs.embeddedStreamHeaders(corev1.StreamTypeData))
	if err != nil {
		return nil, nil, err
	}
	errorStream, err := streamConn.CreateStream(pfs.embeddedStreamHeaders(corev1.StreamTypeError))
	if err != nil {
		_ = dataStream.Close()
		return nil, nil, err
	}
	return dataStream, errorStream, nil
}

func (pfs *PortForwardSession) embeddedStreamHeaders(streamType string) http.Header {
	headers := http.Header{}
	headers.Set(corev1.StreamType, streamType)
	headers.Set(corev1.PortHeader, fmt.Sprintf("%d", pfs.podPort))
	headers.Set(corev1.PortForwardRequestIDHeader, "0")
	return headers
}

func bridgeEmbeddedConnection(conn net.Conn, dataStream httpstream.Stream) error {
	errCh := make(chan error, 2)
	go func() {
		_, err := io.Copy(dataStream, conn)
		errCh <- err
	}()
	go func() {
		_, err := io.Copy(conn, dataStream)
		errCh <- err
	}()
	return <-errCh
}

// checkPortAvailable checks whether a port can be used.
//
// Returns:
// - nil if the port is free
// - an error with a clear description if the port is busy or unavailable
//
// The check tries to create a temporary listener.
// The listener is closed right after it is created.
//
// Note: a race condition is possible between the check and the actual bind in
// startEmbedded, but it is unlikely. The main goal is to give the user a clear
// error, not to guarantee 100% protection from the race.
func checkPortAvailable(port int32) error {
	addr := fmt.Sprintf("127.0.0.1:%d", port)

	// Try to create a listener on the port
	listener, err := net.Listen("tcp", addr)
	if err != nil {
		// Port is busy or unavailable - return a clear error
		return fmt.Errorf("port %d is not available (already in use or restricted). Please choose a different port or use local_port=0 for automatic assignment", port)
	}

	// Port is free - close the listener right away
	_ = listener.Close()
	return nil
}

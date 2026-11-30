// Package operations provides file copy operations.
//
// This file implements FileCopyHandler - coordinator for file copy operations:
// - DOWNLOAD: Copy file from pod to client (Week 3)
// - UPLOAD: Copy file from client to pod (Week 4)
//
// The handler uses Kubernetes exec API with tar for reliable file transfer.
// Supports chunked streaming for large files with configurable chunk sizes.
//
// Memory efficiency:
// - Streaming approach (no buffering entire file)
// - Configurable chunk sizes (16KB - 256KB)
// - Proper cleanup of resources (exec connections, tar processes)
//
// Error handling:
// - Pod not found → NotFound
// - Container not found → InvalidArgument
// - File not found → NotFound
// - Permission denied → PermissionDenied
// - Network/exec errors → Internal
package operations

import (
	"context"
	"fmt"
	"io"
	"path/filepath"
	"strings"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	k8sclient "k8s.io/client-go/kubernetes"
	"k8s.io/client-go/kubernetes/scheme"
	"k8s.io/client-go/rest"
	"k8s.io/client-go/tools/remotecommand"

	pbv1 "vortilis.com/vorpilot/gen/go/scout/v1"
	"vortilis.com/vorpilot/internal/config"
	"vortilis.com/vorpilot/internal/kubernetes"
	logpkg "vortilis.com/vorpilot/pkg/logger"
)

// FileCopyHandler coordinates file copy operations between pods and clients.
// It provides routing to specialized handlers (download, upload) and common utilities.
type FileCopyHandler struct {
	handler        *OperationHandler // Base handler for Kubernetes client access
	clusterManager *kubernetes.ClusterManager
	logger         *logpkg.Logger
	metrics        interface{}            // Phase10Metrics interface (to avoid import cycle)
	downloadConfig *config.DownloadConfig // Download buffer configuration
}

// NewFileCopyHandler creates a new handler for file copy operations.
//
// Parameters:
//   - handler: Base operation handler for Kubernetes client access
//   - logger: Structured logger for operation logging
//   - metrics: Prometheus metrics (optional, can be nil)
//
// The handler delegates to the base handler for client management
// and provides file copy-specific operation routing.
func NewFileCopyHandler(handler *OperationHandler, logger *logpkg.Logger, metrics interface{}, downloadCfg *config.DownloadConfig) *FileCopyHandler {
	return &FileCopyHandler{
		handler:        handler,
		clusterManager: handler.clusterManager,
		logger:         logger,
		metrics:        metrics,
		downloadConfig: downloadCfg,
	}
}

// ExecuteDownload performs a file download operation (Pod → Client).
//
// Parameters:
//   - req: DownloadFileRequest with pod and file details
//   - stream: Server stream for sending file chunks
//
// Returns:
//   - error: gRPC error if operation fails
//
// Implementation is in download.go (Week 3).
func (fch *FileCopyHandler) ExecuteDownload(
	req *pbv1.DownloadFileRequest,
	stream pbv1.ActionService_DownloadFileServer,
) error {
	// Log request
	fch.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
		"cluster_id":  req.ClusterId,
		"namespace":   req.Namespace,
		"pod_name":    req.PodName,
		"container":   req.Container,
		"source_path": req.SourcePath,
		"chunk_size":  req.ChunkSize,
	}).Info("Executing file download operation")

	// Validate request
	if err := fch.validateDownloadRequest(req); err != nil {
		return err
	}

	// Delegate to download implementation
	return fch.executeDownload(req, stream)
}

// validateDownloadRequest validates DownloadFileRequest required fields.
func (fch *FileCopyHandler) validateDownloadRequest(req *pbv1.DownloadFileRequest) error {
	if req.ClusterId == "" {
		return status.Error(codes.InvalidArgument, "cluster_id is required")
	}
	if req.Namespace == "" {
		return status.Error(codes.InvalidArgument, "namespace is required")
	}
	if req.PodName == "" {
		return status.Error(codes.InvalidArgument, "pod_name is required")
	}
	if req.SourcePath == "" {
		return status.Error(codes.InvalidArgument, "source_path is required")
	}

	// Validate chunk_size if specified
	if req.ChunkSize != 0 {
		if req.ChunkSize < 4096 {
			return status.Error(codes.InvalidArgument, "chunk_size must be >= 4096 bytes (4KB)")
		}
		if req.ChunkSize > 1048576 {
			return status.Error(codes.InvalidArgument, "chunk_size must be <= 1048576 bytes (1MB)")
		}
	}

	return nil
}

// getRESTClient gets REST client for exec operations.
//
// Parameters:
//   - clusterID: Kubernetes cluster ID
//
// Returns:
//   - *rest.RESTClient: REST client for pod exec
//   - *rest.Config: REST config for remotecommand
//   - error: Error if client creation fails
func (fch *FileCopyHandler) getRESTClient(ctx context.Context, clusterID string) (*rest.RESTClient, *rest.Config, error) {
	// Get clientset from handler (with impersonation via ctx)
	clientset, cleanup, err := fch.handler.GetTypedClient(ctx, clusterID)
	if err != nil {
		return nil, nil, fmt.Errorf("failed to get kubernetes client: %w", err)
	}
	// Note: we don't defer cleanup() here because we need the clientset to remain valid
	// The caller is responsible for cleanup when done with the REST client
	_ = cleanup // Avoid unused warning

	// Get REST config from the EAGER exec-auth resolver (USER
	// intent — kubectl-cp is a user-initiated operation). copy.go is a
	// transport consumer: on an exec-credential cluster it hit the
	// same TLS break as exec/PF. The non-baked config (TLS intact +
	// injector) flows through createFallbackExecutor unchanged in token mode.
	// The caller credential is applied inside GetExecRestConfig — not a
	// second time here.
	restConfig, err := fch.clusterManager.GetExecRestConfig(ctx, clusterID, kubernetes.ExecIntentUser)
	if err != nil {
		return nil, nil, fmt.Errorf("failed to get REST config: %w", err)
	}

	// Get REST client for CoreV1
	restClient := clientset.CoreV1().RESTClient()

	// Type assert to *rest.RESTClient (rest.Interface → *rest.RESTClient)
	typedClient, ok := restClient.(*rest.RESTClient)
	if !ok {
		return nil, nil, fmt.Errorf("failed to assert REST client type")
	}

	return typedClient, restConfig, nil
}

// selectContainer selects target container in pod.
// If containerName is empty, returns first container in pod.
//
// Parameters:
//   - clientset: Kubernetes typed clientset
//   - namespace: Pod namespace
//   - podName: Pod name
//   - containerName: Target container name (empty = first container)
//
// Returns:
//   - string: Selected container name
//   - error: Error if pod not found or container not found
func (fch *FileCopyHandler) selectContainer(
	clientset k8sclient.Interface,
	namespace, podName, containerName string,
) (string, error) {
	ctx := context.Background()

	// Get pod to inspect containers
	pod, err := clientset.CoreV1().Pods(namespace).Get(ctx, podName, metav1.GetOptions{})
	if err != nil {
		return "", fmt.Errorf("failed to get pod: %w", err)
	}

	// If container not specified, use first container
	if containerName == "" {
		if len(pod.Spec.Containers) == 0 {
			return "", fmt.Errorf("pod has no containers")
		}
		containerName = pod.Spec.Containers[0].Name
		fch.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
			"pod":       podName,
			"namespace": namespace,
			"container": containerName,
		}).Info("Container not specified, using first container")
	} else {
		// Validate container exists
		found := false
		for _, c := range pod.Spec.Containers {
			if c.Name == containerName {
				found = true
				break
			}
		}
		if !found {
			return "", fmt.Errorf("container %s not found in pod %s", containerName, podName)
		}
	}

	return containerName, nil
}

// createFallbackExecutor creates a WebSocket-primary, SPDY-fallback executor (KEP-4006).
// Used by both download and upload operations for reliable Kubernetes exec transport.
func (fch *FileCopyHandler) createFallbackExecutor(
	restConfig *rest.Config,
	execRequest *rest.Request,
) (remotecommand.Executor, error) {
	if restConfig.Dial != nil {
		return kubernetes.NewDialAwareSPDYExecutor(restConfig, "POST", execRequest.URL())
	}
	primary, err := remotecommand.NewWebSocketExecutor(
		restConfig, "POST", execRequest.URL().String(),
	)
	if err != nil {
		return nil, fmt.Errorf("failed to create WebSocket executor: %w", err)
	}

	secondary, err := kubernetes.NewDialAwareSPDYExecutor(
		restConfig, "POST", execRequest.URL(),
	)
	if err != nil {
		return nil, fmt.Errorf("failed to create SPDY executor: %w", err)
	}

	return remotecommand.NewFallbackExecutor(primary, secondary,
		func(fallbackErr error) bool {
			// Only a failed upgrade: a tar that already ran must not run
			// again over SPDY with the same stdin.
			if !kubernetes.ShouldFallbackToSPDY(fallbackErr) {
				return false
			}
			fch.logger.TypedWarnf(logpkg.LogTypeKubernetes,
				"WebSocket upgrade failed (%v), falling back to SPDY", fallbackErr)
			return true
		},
	)
}

// executeRemoteCommand executes command in pod and returns stdout/stderr.
// Uses WebSocket executor (KEP-4006) with SPDY fallback for reliable data transfer.
// stdin is the command's input: the download's command waits for its EOF
// (prepareTarCommand), so the request must enable stdin
// (createExecRequestWithStdin).
func (fch *FileCopyHandler) executeRemoteCommand(
	ctx context.Context,
	restConfig *rest.Config,
	execRequest *rest.Request,
	stdin io.Reader,
	stdout, stderr io.Writer,
) error {
	executor, err := fch.createFallbackExecutor(restConfig, execRequest)
	if err != nil {
		return err
	}

	// Execute command with context from gRPC stream
	// This ensures command is canceled when client disconnects
	err = executor.StreamWithContext(ctx, remotecommand.StreamOptions{
		Stdin:  stdin,
		Stdout: stdout,
		Stderr: stderr,
		Tty:    false,
	})

	if err != nil {
		return fmt.Errorf("failed to execute command: %w", err)
	}

	return nil
}

// getDefaultChunkSize returns default chunk size if not specified in request.
func (fch *FileCopyHandler) getDefaultChunkSize() int32 {
	return 32768 // 32KB default
}

// prepareTarUploadCommand prepares tar command for uploading file.
// Returns command array, destination directory, and file name.
func (fch *FileCopyHandler) prepareTarUploadCommand(destinationPath string) ([]string, string, string) {
	// Clean path
	destinationPath = filepath.Clean(destinationPath)

	// Split into directory and file name
	destDir := filepath.Dir(destinationPath)
	destFile := filepath.Base(destinationPath)

	// Build tar command
	// tar xf - -C /destination/dir
	// -x: extract archive
	// -f -: read from stdin
	// -C dir: change to directory before extracting
	command := []string{
		"tar",
		"xf",
		"-",
		"-C",
		destDir,
	}

	return command, destDir, destFile
}

// createExecRequestWithStdin creates exec request with stdin enabled.
//
// Parameters:
//   - restClient: REST client for exec
//   - namespace: Pod namespace
//   - podName: Pod name
//   - containerName: Target container name
//   - command: Command to execute
//
// Returns:
//   - *rest.Request: Exec request ready for execution
func (fch *FileCopyHandler) createExecRequestWithStdin(
	restClient rest.Interface,
	namespace, podName, containerName string,
	command []string,
) *rest.Request {
	req := restClient.Post().
		Resource("pods").
		Name(podName).
		Namespace(namespace).
		SubResource("exec")

	// Set exec options with stdin enabled
	req.VersionedParams(&corev1.PodExecOptions{
		Container: containerName,
		Command:   command,
		Stdin:     true, // upload feeds the archive; download closes it to end the process
		Stdout:    true,
		Stderr:    true,
		TTY:       false,
	}, scheme.ParameterCodec)

	return req
}

// mapUploadError maps upload errors to appropriate gRPC status codes.
func (fch *FileCopyHandler) mapUploadError(err error, stderr string) error {
	errMsg := err.Error()
	stderrLower := strings.ToLower(stderr)

	// Check stderr for common tar errors
	if strings.Contains(stderrLower, "no such file or directory") {
		return status.Errorf(codes.NotFound, "destination directory not found: %v", err)
	}

	if strings.Contains(stderrLower, "permission denied") ||
		strings.Contains(stderrLower, "operation not permitted") {
		return status.Errorf(codes.PermissionDenied, "permission denied: %v", err)
	}

	if strings.Contains(stderrLower, "no space left") ||
		strings.Contains(stderrLower, "disk full") {
		return status.Errorf(codes.ResourceExhausted, "no space left on device: %v", err)
	}

	if strings.Contains(stderrLower, "read-only file system") {
		return status.Errorf(codes.PermissionDenied, "read-only file system: %v", err)
	}

	// Check error message
	if strings.Contains(strings.ToLower(errMsg), "not found") {
		return status.Errorf(codes.NotFound, "resource not found: %v", err)
	}

	if strings.Contains(strings.ToLower(errMsg), "invalid") {
		return status.Errorf(codes.InvalidArgument, "invalid argument: %v", err)
	}

	// Default to Internal error
	if stderr != "" {
		return status.Errorf(codes.Internal, "upload failed: %v (stderr: %s)", err, stderr)
	}
	return status.Errorf(codes.Internal, "upload failed: %v", err)
}

// Package app - app_init.go
//
// Builder helpers extracted from NewWithConfig. Each builder encapsulates
// one cohesive initialization stage and returns a typed struct (or primary
// object + ancillary values) that NewWithConfig wires into the App.
//
// Builders in this file:
//   - wireClusterManager: the ClusterManager wiring every mode gets (the
//     deployment config)
//   - buildActionHandlers: operation/workload/node/cronjob/job/filecopy/upload
//     handlers consumed by ActionService
//
// Licensing, the OIDC guard, how replicas share the work and the client of
// the process's own cluster they use are not here: an extension builds them
// (license.go, extension.go), the free core has none.
package app

import (
	"fmt"

	"vortilis.com/vorpilot/internal/config"
	"vortilis.com/vorpilot/internal/core/operations"
	"vortilis.com/vorpilot/internal/kubernetes"
	observabilityMetrics "vortilis.com/vorpilot/internal/observability/metrics"
	logpkg "vortilis.com/vorpilot/pkg/logger"
)

// wireClusterManager attaches what ClusterManager needs from the process in
// every mode: the deployment config. Whether it acts as the caller is an
// extension's CallerCredential, installed by the extension before anything is
// served. Where the extension starts ClusterManager itself
// (Instance.StartsClusterManager), runWithSignals does not.
func wireClusterManager(cfg *config.Config, clusterManager *kubernetes.ClusterManager) {
	// Wire AppConfig into ClusterManager for deployment-mode checks (the
	// caller credential: never in embedded Scout, never under an unknown
	// deployment). The cm.appConfig is read from request goroutines;
	// happens-before is established by app_init completing before the gRPC
	// server accepts.
	clusterManager.SetAppConfig(cfg)
}

// actionHandlers groups the seven ActionService-bound handlers produced by
// buildActionHandlers. All but `operation` and `uploadSession` are purely
// constructor-composed (no error path).
type actionHandlers struct {
	operation     *operations.OperationHandler
	workload      *operations.WorkloadHandler
	node          *operations.NodeHandler
	cronJob       *operations.CronJobHandler
	job           *operations.JobHandler
	fileCopy      *operations.FileCopyHandler
	uploadSession *operations.UploadSessionManager
}

// buildActionHandlers constructs all ActionService dependency handlers.
// Returns an error only if UploadSessionManager initialization fails (the
// one constructor in the chain that can fail — disk-backed session store).
func buildActionHandlers(
	cfg *config.Config,
	clientPool *kubernetes.ClientPool,
	clusterManager *kubernetes.ClusterManager,
	metricsCollector *observabilityMetrics.MetricsCollector,
	log *logpkg.Logger,
) (actionHandlers, error) {
	var h actionHandlers

	// Create the OperationHandler for ActionService
	h.operation = operations.NewOperationHandler(clientPool, clusterManager, log)
	h.operation.SetCRDEstablishWait(cfg.ApplyCRDEstablishTimeout, cfg.ApplyCRDEstablishPollInterval)
	h.operation.SetBulkActionLimits(cfg.Lifecycle.BulkAction)

	// Create the WorkloadHandler for ActionService
	h.workload = operations.NewWorkloadHandler(h.operation, log, nil) // metrics passed via ActionService
	log.TypedInfo(logpkg.LogTypeSystem, "WorkloadHandler initialized for ActionService")

	// Create the NodeHandler for ActionService
	var phase9Metrics interface{}
	if metricsCollector != nil {
		phase9Metrics = metricsCollector.GetPhase9Metrics()
	}
	h.node = operations.NewNodeHandler(h.operation, log, phase9Metrics)
	log.TypedInfo(logpkg.LogTypeSystem, "NodeHandler initialized for ActionService")

	// Create the CronJobHandler for ActionService
	var phase10Metrics interface{}
	if metricsCollector != nil {
		phase10Metrics = metricsCollector.GetPhase10Metrics()
	}
	h.cronJob = operations.NewCronJobHandler(h.operation, log, phase10Metrics)
	log.TypedInfo(logpkg.LogTypeSystem, "CronJobHandler initialized for ActionService")

	// Create the JobHandler for ActionService
	h.job = operations.NewJobHandler(h.operation, log, phase10Metrics)
	log.TypedInfo(logpkg.LogTypeSystem, "JobHandler initialized for ActionService")

	// Create the FileCopyHandler for ActionService
	h.fileCopy = operations.NewFileCopyHandler(h.operation, log, phase10Metrics, &cfg.Lifecycle.Download)
	log.TypedInfo(logpkg.LogTypeSystem, "FileCopyHandler initialized for ActionService")

	// The UploadSessionManager keeps a file on Scout's own disk until its last
	// chunk came. Only Desktop uploads this way, to a Scout of its own; the web
	// UI streams a file into the pod through an exec session, so a hub has none
	// (UploadFileChunk is Unimplemented there).
	if cfg.Embedded {
		upload, err := operations.NewUploadSessionManager(&cfg.Lifecycle.Upload, log, h.fileCopy)
		if err != nil {
			return actionHandlers{}, fmt.Errorf("failed to create upload session manager: %w", err)
		}
		h.uploadSession = upload
		log.TypedInfo(logpkg.LogTypeSystem, "UploadSessionManager initialized for ActionService")
	}

	return h, nil
}

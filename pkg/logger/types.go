package logger

// Constants for the log types
const (
	// LogTypeGRPC - gRPC operations and events
	LogTypeGRPC = "GRPC"

	// LogTypeKubernetes - Kubernetes API operations
	LogTypeKubernetes = "K8S"

	// LogTypeHTTP - HTTP requests and responses
	LogTypeHTTP = "HTTP"

	// LogTypeSystem - system events and operations
	LogTypeSystem = "SYS"

	// LogTypeMetrics - metrics and monitoring
	LogTypeMetrics = "METRICS"

	// LogTypeDebug - debug information
	LogTypeDebug = "DEBUG"

	// LogTypeAuth - authentication and authorization
	LogTypeAuth = "AUTH"

	// LogTypeDatabase - database operations
	LogTypeDatabase = "DB"

	// LogTypeInformer - Kubernetes informer events
	LogTypeInformer = "INFORMER"

	// LogTypeSubscription - subscription events
	LogTypeSubscription = "SUBSCRIPTION"

	// LogTypeConfig - configuration and settings
	LogTypeConfig = "CONFIG"

	// LogTypeTest - testing and load tests
	LogTypeTest = "TEST"

	// LogTypeSession - interactive sessions (port-forward, exec)
	LogTypeSession = "SESSION"

	// LogTypeLicensing - licensing and license checks
	LogTypeLicensing = "LICENSE"

	// LogTypeAccess - the access log: one line per public RPC
	LogTypeAccess = "ACCESS"
)

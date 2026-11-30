// Package config provides the configuration for the Topology Graph API.
package config

import "time"

// TopologyConfig contains configuration for topology graph building.
type TopologyConfig struct {
	// DefaultMaxDepth - default traversal depth (default: 2)
	DefaultMaxDepth int `json:"default_max_depth"`

	// DefaultMaxNodes - default max nodes in graph (default: 100)
	DefaultMaxNodes int `json:"default_max_nodes"`

	// DefaultTimeoutSeconds - default timeout in seconds (default: 30)
	DefaultTimeoutSeconds int `json:"default_timeout_seconds"`

	// MaxConcurrentRequests - max concurrent K8s API requests (default: 10)
	// Controls parallelism for batch operations and level processing
	MaxConcurrentRequests int `json:"max_concurrent_requests"`

	// MaxAllowedDepth - hard limit for depth (default: 5)
	MaxAllowedDepth int `json:"max_allowed_depth"`

	// MaxAllowedNodes - hard limit for nodes (default: 500)
	MaxAllowedNodes int `json:"max_allowed_nodes"`

	// MaxAllowedTimeoutSeconds - hard limit for timeout (default: 120)
	MaxAllowedTimeoutSeconds int `json:"max_allowed_timeout_seconds"`
}

// DefaultTopologyConfig returns default topology configuration.
func DefaultTopologyConfig() *TopologyConfig {
	return &TopologyConfig{
		DefaultMaxDepth:          2,
		DefaultMaxNodes:          100,
		DefaultTimeoutSeconds:    30,
		MaxConcurrentRequests:    10,
		MaxAllowedDepth:          5,
		MaxAllowedNodes:          500,
		MaxAllowedTimeoutSeconds: 120,
	}
}

// LoadTopologyConfigFromEnv loads topology configuration from environment variables.
func LoadTopologyConfigFromEnv() *TopologyConfig {
	return loadTopologyConfigFrom(processEnv())
}

func loadTopologyConfigFrom(env envSource) *TopologyConfig {
	config := DefaultTopologyConfig()

	// Default values (used when client doesn't specify)
	if depth := env.getEnvInt("SCOUT_TOPOLOGY_DEFAULT_MAX_DEPTH", 0); depth > 0 {
		config.DefaultMaxDepth = depth
	}
	if nodes := env.getEnvInt("SCOUT_TOPOLOGY_DEFAULT_MAX_NODES", 0); nodes > 0 {
		config.DefaultMaxNodes = nodes
	}
	if timeout := env.getEnvInt("SCOUT_TOPOLOGY_DEFAULT_TIMEOUT", 0); timeout > 0 {
		config.DefaultTimeoutSeconds = timeout
	}

	// Max concurrent requests (parallelism control)
	if concurrent := env.getEnvInt("SCOUT_TOPOLOGY_MAX_CONCURRENT_REQUESTS", 0); concurrent > 0 {
		config.MaxConcurrentRequests = concurrent
	}

	// Hard limits (prevent abuse)
	if depth := env.getEnvInt("SCOUT_TOPOLOGY_MAX_ALLOWED_DEPTH", 0); depth > 0 {
		config.MaxAllowedDepth = depth
	}
	if nodes := env.getEnvInt("SCOUT_TOPOLOGY_MAX_ALLOWED_NODES", 0); nodes > 0 {
		config.MaxAllowedNodes = nodes
	}
	if timeout := env.getEnvInt("SCOUT_TOPOLOGY_MAX_ALLOWED_TIMEOUT", 0); timeout > 0 {
		config.MaxAllowedTimeoutSeconds = timeout
	}

	return config
}

// DefaultTimeout returns the default timeout as time.Duration.
func (c *TopologyConfig) DefaultTimeout() time.Duration {
	return time.Duration(c.DefaultTimeoutSeconds) * time.Second
}

// MaxAllowedTimeout returns the max allowed timeout as time.Duration.
func (c *TopologyConfig) MaxAllowedTimeout() time.Duration {
	return time.Duration(c.MaxAllowedTimeoutSeconds) * time.Second
}

// ClampDepth clamps the depth to valid range [1, MaxAllowedDepth].
// If depth <= 0, returns DefaultMaxDepth.
func (c *TopologyConfig) ClampDepth(depth int) int {
	if depth <= 0 {
		return c.DefaultMaxDepth
	}
	if depth > c.MaxAllowedDepth {
		return c.MaxAllowedDepth
	}
	return depth
}

// ClampNodes clamps the nodes to valid range [1, MaxAllowedNodes].
// If nodes <= 0, returns DefaultMaxNodes.
func (c *TopologyConfig) ClampNodes(nodes int) int {
	if nodes <= 0 {
		return c.DefaultMaxNodes
	}
	if nodes > c.MaxAllowedNodes {
		return c.MaxAllowedNodes
	}
	return nodes
}

// ClampTimeout clamps the timeout to valid range [1s, MaxAllowedTimeout].
// If timeout <= 0, returns DefaultTimeout.
func (c *TopologyConfig) ClampTimeout(timeout time.Duration) time.Duration {
	if timeout <= 0 {
		return c.DefaultTimeout()
	}
	if timeout > c.MaxAllowedTimeout() {
		return c.MaxAllowedTimeout()
	}
	return timeout
}

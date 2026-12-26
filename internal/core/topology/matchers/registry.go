// Package matchers provides resource relationship discovery implementations.
// Each matcher handles specific resource kinds and discovers their relations.
package matchers

import "vortilis.com/vorpilot/internal/core/topology"

// NewDefaultRegistry creates a MatcherRegistry with all matchers registered.
// This is the recommended way to create a fully-configured registry.
func NewDefaultRegistry() *topology.MatcherRegistry {
	registry := topology.NewMatcherRegistry()

	// Register all matchers
	registry.Register(NewWorkloadMatcher())
	registry.Register(NewServiceMatcher())
	registry.Register(NewIngressMatcher())
	registry.Register(NewGatewayMatcher())
	registry.Register(NewEndpointSliceMatcher())
	registry.Register(NewConfigMatcher())
	registry.Register(NewStorageMatcher())
	registry.Register(NewIdentityMatcher())
	registry.Register(NewNetworkPolicyMatcher())
	registry.Register(NewScalingMatcher())
	registry.Register(NewWebhookMatcher())

	return registry
}

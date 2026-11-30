// Package config - access_scope_config.go
//
// AccessScopeConfig bounds the Desktop access scope: how many
// namespaces a NamespaceSetInformer may serve, how many candidates are
// evaluated, and how often the evaluation refreshes. Review concurrency and the
// per-namespace timeout come from AuthConfig (the same SelfSubjectRulesReview
// calls).
package config

import "time"

// AccessScopeConfig — see the package comment.
type AccessScopeConfig struct {
	// MaxNamespaces caps the namespaces one NamespaceSetInformer serves — an
	// "All namespaces" list of a namespace-limited user, one watch per
	// namespace; each costs the hub a watch per open list (measured
	// ~0.2 MiB and ~17 goroutines). Default: 50. ENV: SCOUT_ACCESS_SCOPE_MAX_NAMESPACES
	MaxNamespaces int `json:"max_namespaces"`
	// MaxCandidates caps the namespaces evaluated when the caller may list all,
	// and on Server those of a groups set and of a caller's personal layer.
	// Default: 500. ENV: SCOUT_ACCESS_SCOPE_MAX_CANDIDATES
	MaxCandidates int `json:"max_candidates"`
	// RefreshTTL: how long an evaluation serves — refreshed while someone
	// listens, dropped when idle. Changes of hints or credentials and the
	// client's "Refresh access" re-evaluate at once.
	// Default: 5m. ENV: SCOUT_ACCESS_SCOPE_REFRESH_TTL
	RefreshTTL time.Duration `json:"refresh_ttl"`
}

func defaultAccessScopeConfig() AccessScopeConfig {
	return AccessScopeConfig{MaxNamespaces: 50, MaxCandidates: 500, RefreshTTL: 5 * time.Minute}
}

func (env envSource) loadAccessScopeConfig(config *AccessScopeConfig) {
	env.loadPositiveIntEnv("SCOUT_ACCESS_SCOPE_MAX_NAMESPACES", &config.MaxNamespaces)
	env.loadPositiveIntEnv("SCOUT_ACCESS_SCOPE_MAX_CANDIDATES", &config.MaxCandidates)
	env.loadPositiveDurationEnv("SCOUT_ACCESS_SCOPE_REFRESH_TTL", &config.RefreshTTL)
}

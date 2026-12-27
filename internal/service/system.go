// Package service provides gRPC service implementations for Scout.
// This file implements SystemService for version and system information.
package service

import (
	"context"
	"fmt"
	"runtime"

	pbv1 "vortilis.com/vorpilot/gen/go/scout/v1"
	"vortilis.com/vorpilot/internal/version"
	logpkg "vortilis.com/vorpilot/pkg/logger"
)

// SystemService implements gRPC service for system information.
// Provides version info, runtime config, and diagnostics.
type SystemService struct {
	pbv1.UnimplementedSystemServiceServer

	logger    *logpkg.Logger
	configMap map[string]string
}

// NewSystemService creates a new SystemService.
// configMap is the pre-computed map of exposed config values (from CollectExposedFields).
func NewSystemService(logger *logpkg.Logger, configMap map[string]string) *SystemService {
	return &SystemService{
		logger:    logger,
		configMap: configMap,
	}
}

// ExposeConfig adds key to the runtime config GetConfig answers, for a
// setting an extension loads itself outside the core's config.
// It refuses a key the map already holds — the core's own keys are never
// overridden. Must be called before the server starts.
func (s *SystemService) ExposeConfig(key, value string) error {
	if key == "" {
		return fmt.Errorf("an exposed config key needs a name")
	}
	if _, taken := s.configMap[key]; taken {
		return fmt.Errorf("config key %s is already exposed", key)
	}
	if s.configMap == nil {
		s.configMap = make(map[string]string)
	}
	s.configMap[key] = value
	return nil
}

// GetVersion returns the build version (git commit) of the running server.
// Used by CI to verify that the deployed binary matches the expected commit.
func (s *SystemService) GetVersion(ctx context.Context, req *pbv1.GetVersionRequest) (*pbv1.GetVersionResponse, error) {
	s.logger.TypedWithContext(ctx, logpkg.LogTypeGRPC).Info("GetVersion request")

	return &pbv1.GetVersionResponse{
		Version:   version.Version,
		GoVersion: runtime.Version(),
	}, nil
}

// GetConfig returns exposed server runtime configuration values.
// The map is pre-computed at startup -- no per-request reflection cost.
func (s *SystemService) GetConfig(ctx context.Context, req *pbv1.GetConfigRequest) (*pbv1.GetConfigResponse, error) {
	s.logger.TypedWithContext(ctx, logpkg.LogTypeGRPC).Info("GetConfig request")
	return &pbv1.GetConfigResponse{
		Config: s.configMap,
	}, nil
}

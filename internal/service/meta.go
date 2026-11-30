// meta.go implements MetaService — the deployment's diagnostics.
// SyncDiagnostics: always accessible (whitelisted in license interceptor).
// Who the caller is belongs to an extension's own service: the core has no
// sessions, and Desktop and Server CE have one anonymous user.
package service

import (
	"context"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	pbv1 "vortilis.com/vorpilot/gen/go/scout/v1"
	logpkg "vortilis.com/vorpilot/pkg/logger"
)

var _ pbv1.MetaServiceServer = (*MetaService)(nil)

// MetaService implements gRPC service for diagnostics. The licence half — the
// signed diagnostics payload — comes through LicenseDiagnostics.
type MetaService struct {
	pbv1.UnimplementedMetaServiceServer

	license  LicenseDiagnostics // nil = free core: unsigned diagnostics
	embedded bool               // embedded Scout: the mode of the unsigned diagnostics
	logger   *logpkg.Logger
}

// NewMetaService creates a new MetaService. license is the licence half; nil —
// the free core — answers SyncDiagnostics with an unsigned payload whose mode
// embedded selects.
func NewMetaService(license LicenseDiagnostics, embedded bool, logger *logpkg.Logger) *MetaService {
	return &MetaService{
		license:  license,
		embedded: embedded,
		logger:   logger,
	}
}

// SyncDiagnostics returns the signed diagnostics payload built by the licence
// half (LicenseDiagnostics); without one, the unsigned payload.
func (s *MetaService) SyncDiagnostics(ctx context.Context, req *pbv1.DiagnosticsRequest) (*pbv1.DiagnosticsResponse, error) {
	nonce := req.GetNonce()

	if len(nonce) != 16 {
		return nil, status.Errorf(codes.InvalidArgument, "nonce must be 16 bytes, got %d", len(nonce))
	}

	s.logger.TypedWithFields(logpkg.LogTypeLicensing, map[string]any{
		"nonce_len": len(nonce),
	}).Info("SyncDiagnostics request")

	var resp *pbv1.DiagnosticsResponse
	var err error
	if s.license == nil {
		resp, err = unsignedDiagnostics(s.embedded)
	} else {
		resp, err = s.license.Diagnostics(ctx, nonce)
	}
	if err != nil {
		s.logger.TypedWithFields(logpkg.LogTypeLicensing, map[string]any{
			"error": err.Error(),
		}).Error("SyncDiagnostics failed")
		return nil, status.Errorf(codes.Internal, "build diagnostics response: %v", err)
	}

	return resp, nil
}

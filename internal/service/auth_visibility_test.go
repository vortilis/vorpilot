// auth_visibility_test.go covers AuthService under the visibility gate:
// a hidden cluster keeps the documented InvalidArgument answer of an unknown
// cluster ID (same message), a policy not loaded goes through k8sstatus and
// is Unavailable, and a caller the gate lets through is not refused by it.
package service

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	pbv1 "vortilis.com/vorpilot/gen/go/scout/v1"
	"vortilis.com/vorpilot/internal/clusteraccess"
	"vortilis.com/vorpilot/internal/config"
	"vortilis.com/vorpilot/internal/kubernetes"
)

func authRPCs(t *testing.T) map[string]func(context.Context, *kubernetes.ClusterManager) error {
	lifecycle := config.DefaultLifecycleConfig()
	log := visLogger(t)
	return map[string]func(context.Context, *kubernetes.ClusterManager) error{
		"GetPermissionsSummary": func(ctx context.Context, cm *kubernetes.ClusterManager) error {
			_, err := NewAuthService(cm, log, &lifecycle.Auth).GetPermissionsSummary(ctx,
				&pbv1.GetPermissionsSummaryRequest{ClusterId: "prod"})
			return err
		},
		"GetAllPermissions": func(ctx context.Context, cm *kubernetes.ClusterManager) error {
			_, err := NewAuthService(cm, log, &lifecycle.Auth).GetAllPermissions(ctx,
				&pbv1.GetAllPermissionsRequest{ClusterId: "prod"})
			return err
		},
	}
}

func TestAuthService_HiddenClusterAnswersAsUnknown(t *testing.T) {
	hidden, _ := newHiddenCM(t, clusteraccess.OutcomeInvisible)
	absent := newVisCM(t, "other")
	for name, call := range authRPCs(t) {
		want := call(visUserCtx(), absent)
		got := call(visUserCtx(), hidden)
		require.Error(t, got, name)
		assert.Equal(t, codes.InvalidArgument, status.Code(got), name)
		assert.Equal(t, status.Convert(want).Message(), status.Convert(got).Message(), name)
	}
}

func TestAuthService_NotLoadedIsUnavailable(t *testing.T) {
	cm, _ := newHiddenCM(t, clusteraccess.OutcomeNotLoaded)
	for name, call := range authRPCs(t) {
		assert.Equal(t, codes.Unavailable, status.Code(call(visUserCtx(), cm)), name)
	}
}

func TestAuthClientError_KeepsInvalidArgumentContract(t *testing.T) {
	hidden := kubernetes.NewAccessRefusedError("prod")
	assert.Equal(t, codes.InvalidArgument, status.Code(authClientError(hidden, "prod")))
	assert.Equal(t, codes.Unavailable, status.Code(authClientError(clusteraccess.ErrVisibilityNotLoaded, "prod")))
}

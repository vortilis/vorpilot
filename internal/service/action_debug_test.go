// action_debug_test.go covers what AddDebugContainer refuses before it asks a
// cluster anything.
package service

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	pbv1 "vortilis.com/vorpilot/gen/go/scout/v1"
)

func TestValidateAddDebugContainer(t *testing.T) {
	request := func(change func(*pbv1.AddDebugContainerRequest)) *pbv1.AddDebugContainerRequest {
		req := &pbv1.AddDebugContainerRequest{ClusterId: "c", Namespace: "n", PodName: "p", Image: "busybox", LifetimeSeconds: 3600}
		change(req)
		return req
	}
	for name, tt := range map[string]struct {
		change func(*pbv1.AddDebugContainerRequest)
		want   codes.Code
	}{
		"complete":          {change: func(*pbv1.AddDebugContainerRequest) {}, want: codes.OK},
		"no cluster":        {change: func(r *pbv1.AddDebugContainerRequest) { r.ClusterId = "" }, want: codes.InvalidArgument},
		"no namespace":      {change: func(r *pbv1.AddDebugContainerRequest) { r.Namespace = "" }, want: codes.InvalidArgument},
		"no pod":            {change: func(r *pbv1.AddDebugContainerRequest) { r.PodName = "" }, want: codes.InvalidArgument},
		"blank image":       {change: func(r *pbv1.AddDebugContainerRequest) { r.Image = " " }, want: codes.InvalidArgument},
		"unknown profile":   {change: func(r *pbv1.AddDebugContainerRequest) { r.Profile = 99 }, want: codes.InvalidArgument},
		"no lifetime":       {change: func(r *pbv1.AddDebugContainerRequest) { r.LifetimeSeconds = 0 }, want: codes.InvalidArgument},
		"shortest lifetime": {change: func(r *pbv1.AddDebugContainerRequest) { r.LifetimeSeconds = 60 }, want: codes.OK},
		"longest lifetime":  {change: func(r *pbv1.AddDebugContainerRequest) { r.LifetimeSeconds = 28800 }, want: codes.OK},
		"over 8 hours":      {change: func(r *pbv1.AddDebugContainerRequest) { r.LifetimeSeconds = 28801 }, want: codes.InvalidArgument},
	} {
		assert.Equal(t, tt.want, status.Code(validateAddDebugContainer(request(tt.change))), name)
	}

	_, err := (&ActionService{}).AddDebugContainer(context.Background(), &pbv1.AddDebugContainerRequest{})
	assert.Equal(t, codes.InvalidArgument, status.Code(err), "refused before anything is used")
}

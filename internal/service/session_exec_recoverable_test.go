// session_exec_recoverable_test.go pins which exec failures are reported as
// recoverable. The frontend keeps a recoverable session connected, so an
// error that ends the stream for good must not be recoverable.
package service

import (
	"errors"
	"fmt"
	"testing"

	"vortilis.com/vorpilot/internal/kubernetes"
)

func TestIsRecoverableExecError(t *testing.T) {
	s := &SessionService{}
	for _, tt := range []struct {
		name string
		err  error
		want bool
	}{
		{name: "nil", err: nil, want: false},
		{name: "lost exit status ends the session", err: fmt.Errorf("exec: %w", kubernetes.ErrExecStatusMissing), want: false},
		{name: "connection reset", err: errors.New("read: connection reset by peer"), want: true},
		{name: "command failure", err: errors.New("command terminated with exit code 2"), want: false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			if got := s.isRecoverableExecError(tt.err); got != tt.want {
				t.Fatalf("isRecoverableExecError(%v) = %v, want %v", tt.err, got, tt.want)
			}
		})
	}
}

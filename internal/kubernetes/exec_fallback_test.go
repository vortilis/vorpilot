// exec_fallback_test.go covers ShouldFallbackToSPDY: only a failed
// WebSocket upgrade or the Gorilla HTTPS-proxy dial error fall back; a
// command's exit status and other stream errors do not.
package kubernetes

import (
	"errors"
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
	utilexec "k8s.io/client-go/util/exec"
	"k8s.io/streaming/pkg/httpstream"
)

func TestShouldFallbackToSPDY(t *testing.T) {
	upgrade := &httpstream.UpgradeFailureError{Cause: errors.New("403 Forbidden")}
	cases := map[string]struct {
		err  error
		want bool
	}{
		"upgrade failure":         {upgrade, true},
		"wrapped upgrade failure": {fmt.Errorf("websocket: %w", upgrade), true},
		"https proxy dial error":  {errors.New("proxy: unknown scheme: https"), true},
		"command exit code":       {utilexec.CodeExitError{Err: errors.New("command terminated with exit code 1"), Code: 1}, false},
		"stream dropped mid-way":  {errors.New("next reader: use of closed network connection"), false},
		"no error":                {nil, false},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			assert.Equal(t, tc.want, ShouldFallbackToSPDY(tc.err))
		})
	}
}

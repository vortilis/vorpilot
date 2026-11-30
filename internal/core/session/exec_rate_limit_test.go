// exec_rate_limit_test.go covers the stdin rate limit of ExecSession.SendInput:
// a write over MaxExecInputCallsPerSecond is ErrInputRateLimited.
package session

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestSendInput_OverRateLimitIsErrInputRateLimited(t *testing.T) {
	es := newCloseStdinSession(t, false, newStdinDrainExecutor())

	var err error
	for i := 0; i < 10*MaxExecInputCallsPerSecond && err == nil; i++ {
		err = es.SendInput([]byte("x"))
	}
	assert.ErrorIs(t, err, ErrInputRateLimited)
}

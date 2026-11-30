// session_exec_rate_limit_test.go covers SendExecInput over the stdin rate
// limit: the refusal is ResourceExhausted, writes nothing, and the
// same input is accepted once the one-second window has passed.
package service

import (
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	pbv1 "vortilis.com/vorpilot/gen/go/scout/v1"
	"vortilis.com/vorpilot/internal/core/session"
)

func TestSendExecInput_RateLimitIsResourceExhaustedAndWritesNothing(t *testing.T) {
	executor := &stdinEOFExecutor{got: make(chan []byte, 1)}
	svc, id := newCloseStdinService(t, false, executor)

	accepted := 0
	var refused error
	for i := 0; i < 10*session.MaxExecInputCallsPerSecond; i++ {
		if refused = sendExecInput(svc, id, []byte("x")); refused != nil {
			break
		}
		accepted++
	}
	require.Error(t, refused, "the limit refuses a write")
	assert.Equal(t, codes.ResourceExhausted, status.Code(refused))
	assert.Contains(t, status.Convert(refused).Message(), "input rate limit exceeded")

	time.Sleep(1100 * time.Millisecond)
	require.NoError(t, sendExecInput(svc, id, []byte("y")), "the same input is accepted after the window")
	require.NoError(t, sendExecInput(svc, id, &pbv1.CloseStdin{}))
	select {
	case got := <-executor.got:
		assert.Equal(t, strings.Repeat("x", accepted)+"y", string(got), "the refused write left stdin untouched")
	case <-time.After(5 * time.Second):
		t.Fatal("the command did not read EOF on stdin")
	}
}

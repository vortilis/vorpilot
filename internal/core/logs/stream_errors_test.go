package logs

import (
	"errors"
	"testing"
)

func TestClassifyStreamError(t *testing.T) {
	tests := []struct {
		err       error
		code      ErrorCode
		permanent bool
	}{
		{errors.New("connection reset by peer"), ErrorCodeStreamInterrupted, false},
		{errors.New("write: broken pipe"), ErrorCodeStreamInterrupted, false},
		{errors.New("context deadline exceeded"), ErrorCodeStreamInterrupted, false},
		{errors.New("something unexpected happened"), ErrorCodeStreamInterrupted, false},
		// What a missing container or pod means is asked of the pod, not read here.
		{errors.New("container not found"), ErrorCodeStreamInterrupted, false},
		{errors.New("unauthorized"), ErrorCodeAuthenticationFailed, true},
		{errors.New("forbidden"), ErrorCodePermissionDenied, true},
		{errors.New("tls: bad certificate"), ErrorCodeAuthenticationFailed, true},
		{errors.New("x509: certificate signed by unknown authority"), ErrorCodeAuthenticationFailed, true},
	}
	logger := NewPodLogger(testLogsConfig(), nil)
	for _, test := range tests {
		code, permanent := logger.classifyStreamError(StreamConfig{}, test.err)
		if code != test.code || permanent != test.permanent {
			t.Errorf("%v: got code %v, permanent %v; want %v, %v", test.err, code, permanent, test.code, test.permanent)
		}
	}
}

// Package logs - stream_errors.go
//
// classifyStreamError tells the errors no retry can help (refused rights and
// credentials) from the rest. What a missing pod or container means is not read
// off an error text here: containerStream asks for the pod.
package logs

import (
	"errors"
	"strings"

	apierrors "k8s.io/apimachinery/pkg/api/errors"

	"vortilis.com/vorpilot/internal/clusteraccess"
)

// classifyStreamError returns the error code for the client and whether the
// error is permanent (no further attempt is made).
func (pl *PodLogger) classifyStreamError(config StreamConfig, err error) (ErrorCode, bool) {
	if errors.Is(err, clusteraccess.ErrRevoked) {
		return ErrorCodeAuthenticationFailed, true
	}
	if apierrors.IsUnauthorized(err) {
		return ErrorCodeAuthenticationFailed, !config.CredentialMayRotate
	}
	if apierrors.IsForbidden(err) {
		return ErrorCodePermissionDenied, true
	}
	text := strings.ToLower(err.Error())
	switch {
	case containsAny(text, "connection reset", "broken pipe", "i/o timeout", "unexpected eof"):
		return ErrorCodeStreamInterrupted, false
	case strings.Contains(text, "unauthorized"):
		return ErrorCodeAuthenticationFailed, !config.CredentialMayRotate
	case strings.Contains(text, "forbidden"):
		return ErrorCodePermissionDenied, true
	case containsAny(text, "tls:", "x509:", "certificate"):
		// Said by the API server, it is about its connection to one kubelet, not
		// about ours to the cluster.
		var answer apierrors.APIStatus
		if errors.As(err, &answer) {
			return ErrorCodeStreamInterrupted, false
		}
		return ErrorCodeAuthenticationFailed, true
	default:
		return ErrorCodeStreamInterrupted, false
	}
}

func containsAny(value string, candidates ...string) bool {
	for _, candidate := range candidates {
		if strings.Contains(value, candidate) {
			return true
		}
	}
	return false
}

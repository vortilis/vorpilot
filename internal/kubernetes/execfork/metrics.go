/*
Copyright 2018 The Kubernetes Authors.

Licensed under the Apache License, Version 2.0 (the "License");
you may not use this file except in compliance with the License.
You may obtain a copy of the License at

    http://www.apache.org/licenses/LICENSE-2.0

Unless required by applicable law or agreed to in writing, software
distributed under the License is distributed on an "AS IS" BASIS,
WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
See the License for the specific language governing permissions and
limitations under the License.
*/

// Origin: k8s.io/client-go@v0.37.1 plugin/pkg/client/auth/exec/metrics.go
// Vendored into Scout for ctx-controlled process kill. The only
// patch in this file removes the cert-expiry tracker (P3); the behavioural
// patches live in exec.go. Re-vendor procedure + exact diff: execfork/PATCHES.md.

package execfork

import (
	"errors"
	"io/fs"
	"os/exec"
	"reflect"

	"k8s.io/klog/v2"

	"k8s.io/client-go/tools/metrics"
)

// The following constants shadow the special values used in the prometheus metrics implementation.
const (
	// noError indicates that the plugin process was successfully started and exited with an exit
	// code of 0.
	noError = "no_error"
	// pluginExecutionError indicates that the plugin process was successfully started and then
	// it returned a non-zero exit code.
	pluginExecutionError = "plugin_execution_error"
	// pluginNotFoundError indicates that we could not find the exec plugin.
	pluginNotFoundError = "plugin_not_found_error"
	// clientInternalError indicates that we attempted to start the plugin process, but failed
	// for some reason.
	clientInternalError = "client_internal_error"

	// successExitCode represents an exec plugin invocation that was successful.
	successExitCode = 0
	// failureExitCode represents an exec plugin invocation that was not successful. This code is
	// used in some failure modes (e.g., plugin not found, client internal error) so that someone
	// can more easily monitor all unsuccessful invocations.
	failureExitCode = 1

	// pluginAllowed represents an exec plugin invocation that was allowed by
	// the plugin policy and/or the allowlist
	pluginAllowed = "allowed"
	// pluginAllowed represents an exec plugin invocation that was denied by
	// the plugin policy and/or the allowlist
	pluginDenied = "denied"
)

// Scout patch: the upstream certificateExpirationTracker (type, the
// process-global `var expirationMetrics`, and its `set` method) is removed.
// It was a never-evicted map[*Authenticator]time.Time — unbounded growth on
// every refresh (memory-leak vector). Scout exports no cert-expiry gauge.
// See execfork/PATCHES.md (P3). The stateless incrementCallsMetric below is
// kept verbatim (multi-tenancy-safe package-level counter).

// incrementCallsMetric increments a global metrics counter for the number of calls to an exec
// plugin, partitioned by exit code. The provided err should be the return value from
// exec.Cmd.Run().
func incrementCallsMetric(err error) {
	execExitError := &exec.ExitError{}
	execError := &exec.Error{}
	pathError := &fs.PathError{}
	switch {
	case err == nil: // Binary execution succeeded.
		metrics.ExecPluginCalls.Increment(successExitCode, noError)

	case errors.As(err, &execExitError): // Binary execution failed (see "os/exec".Cmd.Run()).
		metrics.ExecPluginCalls.Increment(execExitError.ExitCode(), pluginExecutionError)

	case errors.As(err, &execError), errors.As(err, &pathError): // Binary does not exist (see exec.Error, fs.PathError).
		metrics.ExecPluginCalls.Increment(failureExitCode, pluginNotFoundError)

	default: // We don't know about this error type.
		klog.V(2).InfoS("unexpected exec plugin return error type", "type", reflect.TypeOf(err).String(), "err", err)
		metrics.ExecPluginCalls.Increment(failureExitCode, clientInternalError)
	}
}

func incrementPolicyMetric(err error) {
	if err != nil {
		metrics.ExecPluginPolicyCalls.Increment(pluginDenied)
		return
	}

	metrics.ExecPluginPolicyCalls.Increment(pluginAllowed)
}

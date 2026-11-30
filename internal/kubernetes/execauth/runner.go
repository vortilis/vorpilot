// runner.go — shared types + sentinel errors for the execauth package.
//
// ⚠️ HISTORY: this file USED to hold a from-scratch
// reimplementation of the client-go exec authenticator. That whole
// credential-resolution path was RETIRED when Scout adopted the vendored
// client-go fork (internal/kubernetes/execfork) driven by the per-CM
// execauth.Engine (engine.go). Since the de-fork the engine drives the fork
// EAGERLY via GetCredsEager — the plugin runs NOW under the killable launch plumbing
// and creds are injected into native rest.Config fields by the Scout resolver
// (exec_resolve.go); the lazy fork-baked transport path (token-wrap + next-request
// 401-refresh roundTripper) was DELETED. The Scout LRU Cache + Layer-2
// roundtripper were removed earlier — the fork's own per-CM
// cache provides singleflight + expiry.
//
// What remains here:
//   - the four sentinel errors (ErrInvalidConfig / ErrCancelled / ErrPluginExit
//     / ErrDecode). ErrInvalidConfig is the live one: GetCredsEager
//     returns errors.Join(ErrInvalidConfig, ...) on a config error (nil cfg, bad
//     cluster conversion, unknown apiVersion) and the caller maps it to
//     InvalidArgument. The other three are retained for any future
//     classifier that needs the taxonomy (cluster_health_test asserts the
//     ErrCancelled transient classification).
//   - TypedLogger + noopLogger — the logger seam.
//
// TypedLogger rationale: pkg/logger exports *Logger (concrete struct) but no
// interface. Defining TypedLogger as a package-local interface here lets us
// inject mock loggers in tests AND keeps the production path zero-cost
// (*pkg/logger.Logger structurally satisfies the interface).
//
// Sentinel errors — callers branch on these via errors.Is:
//
//	ErrInvalidConfig — cfg validation failed (caller bug; do not retry) — LIVE
//	ErrCancelled     — engine kill-ctx fired during the plugin (timeout-kill or
//	                    Shutdown — carries context.DeadlineExceeded / Canceled)
//	ErrPluginExit    — plugin not found or exited non-zero (plugin-side error)
//	ErrDecode        — plugin output malformed / wrong APIVersion / missing
//	                    token+cert (kubeconfig may be stale)
//
// Adding new sentinels is a breaking change for callers.
package execauth

import (
	"errors"
)

// Sentinel errors — Layer 2 callers branch on these via errors.Is. The
// engine (engine.go) maps fork errors onto these via errors.Join. Adding new
// sentinels is a breaking change for callers.
var (
	ErrInvalidConfig = errors.New("execauth: invalid config")
	ErrCancelled     = errors.New("execauth: cancelled")
	ErrPluginExit    = errors.New("execauth: plugin exit")
	ErrDecode        = errors.New("execauth: decode failure")
)

// TypedLogger is the minimal logger surface used by the engine. It is
// structurally satisfied by *pkg/logger.Logger (production) and by hand-written
// stubs (tests). NOT exported from pkg/logger because that package exposes the
// concrete *Logger and no other consumer has needed an interface to date. See
// package header for rationale.
// The two formatted variants were added for the launch trace: the engine
// needs a per-launch level that does NOT reach a production INFO log (Debug) and
// a level for the start of a dead-session episode that DOES (Warn). Both already
// exist on *pkg/logger.Logger, so production still satisfies this interface
// structurally.
type TypedLogger interface {
	TypedInfo(logType string, msg string)
	TypedError(logType string, msg string)
	TypedDebugf(logType string, format string, args ...interface{})
	TypedWarnf(logType string, format string, args ...interface{})
}

// noopLogger is the zero-value TypedLogger used when NewEngine is passed a nil
// log. All methods discard the message. Tests that need to assert log calls
// supply their own mock; production callers pass a real *pkg/logger.Logger.
type noopLogger struct{}

func (noopLogger) TypedInfo(string, string)                   {}
func (noopLogger) TypedError(string, string)                  {}
func (noopLogger) TypedDebugf(string, string, ...interface{}) {}
func (noopLogger) TypedWarnf(string, string, ...interface{})  {}

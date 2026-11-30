// Package execfork is a vendored fork of the client-go built-in exec
// credential authenticator (k8s.io/client-go/plugin/pkg/client/auth/exec),
// pinned to v0.37.1. It is NOT first-party Scout code: exec.go and metrics.go
// are copied verbatim from upstream and carry the upstream Apache-2.0
// copyright header.
//
// Why a fork: the upstream authenticator launches credential
// plugins via exec.Command (no context), so Scout cannot kill an in-flight
// plugin (or its grandchildren — tsh helper, gcloud sub-binary) when a probe
// is cancelled or an interactive sign-in is abandoned. The fork applies the
// MINIMUM patch that grants Scout ctx-controlled process kill while preserving
// byte-for-byte parity on request construction, interactivity logic,
// v1/v1beta1 negotiation, cluster-info, TLS GetCert, and parse/validate.
//
// Scout patches (the ONLY divergences from upstream — full diff + re-vendor
// procedure in execfork/PATCHES.md):
//   - package rename exec -> execfork
//   - per-process-global cache removed; caller-owned exported *Cache instead
//     (multi-tenancy — one cache per ClusterManager, not one global)
//   - certificate-expiry Prometheus tracker removed (never-evicted map = leak;
//     Scout exports no such gauge)
//   - an unexported newCmd command factory + an exported, mutex-guarded
//     SetNewCmd setter so the Scout engine can install a ctx-killable launch
//     (GUARD: the closure must NOT set per-launch cmd.Env — the fork rebuilds
//     cmd.Env at the launch site; inject via config.Env/a.env instead. PATCHES.md P4)
//   - the getCreds no-acquire/cooldown gate and clear-on-success hook (P7, P9),
//     the per-launch completion callback (P10), the eager credential carrier
//     GetCredsEager (P11) and the forced re-mint of rejected credentials (P12);
//     the upstream roundTripper is gone
//
// Everything else is upstream. The Scout glue that drives this fork
// (timeout policy, ENV, kill-ctx ownership, classifier binding) lives in the
// sibling package internal/kubernetes/execauth (Typed*/LogTypeAuth logging);
// the vendored files keep klog, already bridged to LogTypeKubernetes via
// pkg/logger/klog_bridge.go.
package execfork

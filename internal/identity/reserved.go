// reserved.go names the user and group names no person may carry because
// Kubernetes keeps them for itself. An extension's guard refuses a verified
// identity that carries one; the users an extension acts as itself are its
// own to name.
package identity

// KubernetesReservedPrefix starts the user and group names Kubernetes keeps
// for itself (system:masters, system:serviceaccount:<ns>:<name>, ...). Acting
// as one would carry that built-in meaning past RBAC, so Scout never sends one:
// an extension's guard refuses such user names, the core refuses a caller
// credential that sends such groups, and a group prefix may not start with it.
const KubernetesReservedPrefix = "system:"

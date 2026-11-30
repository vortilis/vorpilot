/**
 * K8s annotation keys used by VorPilot namespace suspend/resume feature.
 *
 * Centralised so the annotation domain can be migrated in a single place.
 * Consumers MUST import from here — do not duplicate string literals inline.
 *
 * Domain history:
 *   - Before the domain change: legacy VorPilot-branded domain (vorp dot io)
 *   - Current: 'vortilis.com/*' (corporate domain alignment)
 *
 * Pre-migration clusters with legacy-annotated suspended resources are
 * NOT back-compat migrated. Users resume them manually once; subsequent
 * suspensions use 'vortilis.com/*'.
 */

/** Annotation domain prefix. Single source of truth for all K8s annotation keys. */
export const ANN_DOMAIN = 'vortilis.com'

// ─────────────────────────────────────────────────────────────────────────────
// Suspend state annotations (the same strings as Scout's workload_suspend.go)
// ─────────────────────────────────────────────────────────────────────────────

/**
 * Marker: suspended by VorPilot. Value 'true' on a Namespace and a CronJob;
 * also the never-match key (value 'never-match') in a suspended DaemonSet's
 * pod node selector.
 */
export const ANN_SUSPENDED = `${ANN_DOMAIN}/suspended`

/** The never-match key's value in a suspended DaemonSet's node selector: no node carries it. */
export const NEVER_MATCH_VALUE = 'never-match'

/** Namespace: when suspend happened. Value: ISO-8601 string. */
export const ANN_SUSPENDED_AT = `${ANN_DOMAIN}/suspended-at`

/** Snapshot of SuspendStats at suspend time. Value: JSON string. */
export const ANN_SUSPEND_STATS = `${ANN_DOMAIN}/suspend-stats`

// ─────────────────────────────────────────────────────────────────────────────
// Restore-data annotations (DaemonSet / Deployment / STS / orphan ReplicaSet),
// written by workload Suspend and namespace Suspend alike
// ─────────────────────────────────────────────────────────────────────────────

/** DaemonSet: original nodeSelector before suspend (serialised JSON). */
export const ANN_ORIGINAL_NODE_SELECTOR = `${ANN_DOMAIN}/original-node-selector`

/** Deployment/STS/ReplicaSet: replica count before suspend (numeric string). */
export const ANN_ORIGINAL_REPLICAS = `${ANN_DOMAIN}/original-replicas`

// ─────────────────────────────────────────────────────────────────────────────
// GitOps annotations (written on Namespace)
// ─────────────────────────────────────────────────────────────────────────────

/** Namespace: GitOps auto-sync disabled by VorPilot. Value: 'true'. */
export const ANN_GITOPS_SUSPENDED = `${ANN_DOMAIN}/gitops-suspended`

/** Namespace: snapshot of disabled ArgoCD Applications (JSON). */
export const ANN_ARGOCD_APPS = `${ANN_DOMAIN}/argocd-apps`

/** Namespace: snapshot of suspended Flux Kustomizations (JSON). */
export const ANN_FLUX_KUSTOMIZATIONS = `${ANN_DOMAIN}/flux-kustomizations`

/** Namespace: snapshot of suspended Flux HelmReleases (JSON). */
export const ANN_FLUX_HELMRELEASES = `${ANN_DOMAIN}/flux-helmreleases`

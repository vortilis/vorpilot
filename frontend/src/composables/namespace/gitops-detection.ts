/**
 * Namespace suspend/resume — GitOps Detection
 *
 * Detects GitOps management (ArgoCD, Flux) from workload labels
 * and fetches resource details with RBAC fallback strategy.
 */
import { useScoutClient } from '@/services/scoutClient'
import type { GitOpsInfo, GitOpsDetectionResult } from './types'
import { emptyGitOpsInfo } from './types'

// ─────────────────────────────────────────────────────────────────────────────
// Internal Types
// ─────────────────────────────────────────────────────────────────────────────

/** Minimal type for GitOps label detection (uses K8s object structure) */
interface WorkloadWithLabels {
  metadata?: {
    name?: string
    labels?: Record<string, string>
    annotations?: Record<string, string>
    [key: string]: unknown
  }
  [key: string]: unknown
}

// ─────────────────────────────────────────────────────────────────────────────
// Detection Helpers
// ─────────────────────────────────────────────────────────────────────────────

/**
 * Detect GitOps management from workload labels.
 * Runs AFTER workloads are collected (no additional API calls).
 *
 * Labels checked:
 * - argocd.argoproj.io/instance → ArgoCD Application name
 * - kustomize.toolkit.fluxcd.io/name → Flux Kustomization name
 * - helm.toolkit.fluxcd.io/name → Flux HelmRelease name
 *
 * @returns Set of unique GitOps identifiers: "argocd:<name>", "flux-kustomize:<name>", "flux-helm:<name>"
 */
export function detectGitOpsFromLabels(workloads: WorkloadWithLabels[]): Set<string> {
  const detected = new Set<string>()

  for (const workload of workloads) {
    const labels = workload.metadata?.labels || {}

    // ArgoCD
    if (labels['argocd.argoproj.io/instance']) {
      detected.add(`argocd:${labels['argocd.argoproj.io/instance']}`)
    }

    // Flux Kustomize
    if (labels['kustomize.toolkit.fluxcd.io/name']) {
      detected.add(`flux-kustomize:${labels['kustomize.toolkit.fluxcd.io/name']}`)
    }

    // Flux Helm
    if (labels['helm.toolkit.fluxcd.io/name']) {
      detected.add(`flux-helm:${labels['helm.toolkit.fluxcd.io/name']}`)
    }
  }

  return detected
}

/**
 * Convert technical API errors to user-friendly messages.
 * Used in GitOps detection to avoid leaking system errors to UI.
 */
function sanitizeErrorForUser(error: unknown): string {
  const msg = String(error).toLowerCase()
  if (msg.includes('forbidden') || msg.includes('403')) return 'Permission denied'
  if (msg.includes('not found') || msg.includes('404')) return 'Resource not found'
  if (msg.includes('unauthorized') || msg.includes('401')) return 'Unauthorized'
  if (msg.includes('timeout')) return 'Request timeout'
  if (msg.includes('network') || msg.includes('connection')) return 'Network error'
  return 'API error'
}

/**
 * Fetch full GitOps resource details from cluster.
 * Called only when GitOps is detected from labels.
 *
 * Uses two-tier strategy:
 * 1. Try listResources in GitOps namespace (requires list permission)
 * 2. Fallback: getManifest for specific apps by name (requires get permission)
 *
 * @param detected - Set from detectGitOpsFromLabels
 * @returns GitOpsDetectionResult with info and any detection issues
 */
export async function fetchGitOpsDetails(
  clusterId: string,
  namespace: string,
  detected: Set<string>
): Promise<GitOpsDetectionResult> {
  const client = useScoutClient()
  const info: GitOpsInfo = emptyGitOpsInfo()
  const detectionIssues: GitOpsDetectionResult['detectionIssues'] = []

  // Extract unique app names from labels
  const argocdAppNames = [...detected]
    .filter((d) => d.startsWith('argocd:'))
    .map((d) => d.split(':')[1])

  const fluxKustomizationNames = [...detected]
    .filter((d) => d.startsWith('flux-kustomize:'))
    .map((d) => d.split(':')[1])

  const fluxHelmReleaseNames = [...detected]
    .filter((d) => d.startsWith('flux-helm:'))
    .map((d) => d.split(':')[1])

  // ─────────────────────────────────────────────────────────────────────────
  // Fetch ArgoCD Applications
  // ─────────────────────────────────────────────────────────────────────────
  if (argocdAppNames.length > 0) {
    try {
      // Try listing all apps in 'argocd' namespace
      const appsRes = await client.listResources!({
        clusterId,
        namespace: 'argocd',
        resourceType: 'applications',
      })

      for (const app of appsRes.items) {
        const appSpec = app.spec as {
          destination?: { namespace?: string }
          syncPolicy?: { automated?: { prune?: boolean; selfHeal?: boolean } }
        }
        const appMeta = app.metadata as { name: string; namespace: string }

        if (appSpec?.destination?.namespace === namespace) {
          info.argocdApps.push({
            name: appMeta.name,
            namespace: appMeta.namespace,
            autoSyncEnabled: Boolean(appSpec?.syncPolicy?.automated),
            syncPolicy: appSpec?.syncPolicy,
          })
        }
      }

      // Check for apps detected from labels but not found in list
      const foundNames = new Set(info.argocdApps.map((a) => a.name))
      const notFound = argocdAppNames.filter((n) => !foundNames.has(n))
      if (notFound.length > 0) {
        detectionIssues.push({
          tool: 'argocd',
          error: 'Application not found',
          unverifiedApps: notFound,
        })
      }
    } catch (listErr) {
      console.debug('[GitOps] ArgoCD list failed, trying fallback:', listErr)

      // FALLBACK: Try to get each app by name
      const unverified: string[] = []
      for (const appName of argocdAppNames) {
        try {
          const appRes = await client.getManifest!({
            clusterId,
            namespace: 'argocd',
            resourceType: 'applications',
            name: appName,
            format: 'json',
          })

          const app = JSON.parse(appRes.manifest)
          const appSpec = app.spec as {
            destination?: { namespace?: string }
            syncPolicy?: { automated?: unknown }
          }

          if (appSpec?.destination?.namespace === namespace) {
            info.argocdApps.push({
              name: appName,
              namespace: 'argocd',
              autoSyncEnabled: Boolean(appSpec?.syncPolicy?.automated),
              syncPolicy: appSpec?.syncPolicy,
            })
          }
        } catch {
          // Can't access this app at all
          unverified.push(appName)
        }
      }

      if (unverified.length > 0) {
        detectionIssues.push({
          tool: 'argocd',
          error: sanitizeErrorForUser(listErr),
          unverifiedApps: unverified,
        })
      }
    }
  }

  // ─────────────────────────────────────────────────────────────────────────
  // Fetch Flux Kustomizations
  // ─────────────────────────────────────────────────────────────────────────
  if (fluxKustomizationNames.length > 0) {
    try {
      const kustomizationsRes = await client.listResources!({
        clusterId,
        namespace: 'flux-system',
        resourceType: 'kustomizations',
      })

      for (const k of kustomizationsRes.items) {
        const kSpec = k.spec as {
          targetNamespace?: string
          interval?: string
          suspend?: boolean
        }
        const kMeta = k.metadata as { name: string; namespace: string }

        if (
          kSpec?.targetNamespace === namespace ||
          fluxKustomizationNames.includes(kMeta.name)
        ) {
          info.fluxKustomizations.push({
            name: kMeta.name,
            namespace: kMeta.namespace,
            interval: kSpec?.interval || 'unknown',
            suspended: Boolean(kSpec?.suspend),
          })
        }
      }

      // Check for kustomizations detected from labels but not found in list
      const foundNames = new Set(info.fluxKustomizations.map((k) => k.name))
      const notFound = fluxKustomizationNames.filter((n) => !foundNames.has(n))
      if (notFound.length > 0) {
        detectionIssues.push({
          tool: 'flux-kustomize',
          error: 'Kustomization not found',
          unverifiedApps: notFound,
        })
      }
    } catch (listErr) {
      console.debug('[GitOps] Flux Kustomization list failed, trying fallback:', listErr)

      const unverified: string[] = []
      for (const kName of fluxKustomizationNames) {
        try {
          const kRes = await client.getManifest!({
            clusterId,
            namespace: 'flux-system',
            resourceType: 'kustomizations',
            name: kName,
            format: 'json',
          })

          const k = JSON.parse(kRes.manifest)
          const kSpec = k.spec as {
            targetNamespace?: string
            interval?: string
            suspend?: boolean
          }

          if (kSpec?.targetNamespace === namespace) {
            info.fluxKustomizations.push({
              name: kName,
              namespace: 'flux-system',
              interval: kSpec?.interval || 'unknown',
              suspended: Boolean(kSpec?.suspend),
            })
          }
        } catch {
          unverified.push(kName)
        }
      }

      if (unverified.length > 0) {
        detectionIssues.push({
          tool: 'flux-kustomize',
          error: sanitizeErrorForUser(listErr),
          unverifiedApps: unverified,
        })
      }
    }
  }

  // ─────────────────────────────────────────────────────────────────────────
  // Fetch Flux HelmReleases
  // ─────────────────────────────────────────────────────────────────────────
  if (fluxHelmReleaseNames.length > 0) {
    try {
      const helmReleasesRes = await client.listResources!({
        clusterId,
        namespace,
        resourceType: 'helmreleases',
      })

      for (const hr of helmReleasesRes.items) {
        const hrSpec = hr.spec as { suspend?: boolean }
        const hrMeta = hr.metadata as { name: string; namespace: string }

        if (fluxHelmReleaseNames.includes(hrMeta.name)) {
          info.fluxHelmReleases.push({
            name: hrMeta.name,
            namespace: hrMeta.namespace,
            suspended: Boolean(hrSpec?.suspend),
          })
        }
      }

      // Check for HelmReleases detected from labels but not found in list
      const foundNames = new Set(info.fluxHelmReleases.map((h) => h.name))
      const notFound = fluxHelmReleaseNames.filter((n) => !foundNames.has(n))
      if (notFound.length > 0) {
        detectionIssues.push({
          tool: 'flux-helm',
          error: 'HelmRelease not found',
          unverifiedApps: notFound,
        })
      }
    } catch (listErr) {
      console.debug('[GitOps] Flux HelmRelease list failed, trying fallback:', listErr)

      const unverified: string[] = []
      for (const hrName of fluxHelmReleaseNames) {
        try {
          const hrRes = await client.getManifest!({
            clusterId,
            namespace,
            resourceType: 'helmreleases',
            name: hrName,
            format: 'json',
          })

          const hr = JSON.parse(hrRes.manifest)
          info.fluxHelmReleases.push({
            name: hrName,
            namespace,
            suspended: Boolean(hr.spec?.suspend),
          })
        } catch {
          unverified.push(hrName)
        }
      }

      if (unverified.length > 0) {
        detectionIssues.push({
          tool: 'flux-helm',
          error: sanitizeErrorForUser(listErr),
          unverifiedApps: unverified,
        })
      }
    }
  }

  // Determine if any active GitOps (auto-sync enabled)
  info.hasActiveGitOps =
    info.argocdApps.some((a) => a.autoSyncEnabled) ||
    info.fluxKustomizations.some((k) => !k.suspended) ||
    info.fluxHelmReleases.some((h) => !h.suspended)

  // Determine if any GitOps exists (even manual sync / already suspended)
  info.hasAnyGitOps =
    info.argocdApps.length > 0 ||
    info.fluxKustomizations.length > 0 ||
    info.fluxHelmReleases.length > 0

  return { info, detectionIssues }
}

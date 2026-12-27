/**
 * Namespace suspend/resume — GitOps Operations
 *
 * Handles disabling/restoring ArgoCD and Flux GitOps resources
 * during namespace suspend/resume operations.
 */
import { useScoutClient } from '@/services/scoutClient'
import type { GitOpsInfo } from './types'
import { addAnnotations, removeAnnotations } from './annotations'
import {
  ANN_GITOPS_SUSPENDED,
  ANN_ARGOCD_APPS,
  ANN_FLUX_KUSTOMIZATIONS,
  ANN_FLUX_HELMRELEASES,
} from '@/constants/annotations'

/** The namespace's annotations, read fresh */
async function readNamespaceAnnotations(clusterId: string, namespace: string): Promise<Record<string, string>> {
  const nsRes = await useScoutClient().getManifest!({
    clusterId,
    namespace: '',
    resourceType: 'namespaces',
    name: namespace,
    format: 'json',
  })
  const nsObj = JSON.parse(nsRes.manifest || '{}') as { metadata?: { annotations?: Record<string, string> } }
  return nsObj.metadata?.annotations || {}
}

/**
 * The namespace's annotations for joining GitOps records. GitOps is already
 * off when they are read: an unreadable namespace must not keep the new
 * records from being saved, so it counts as having none.
 */
async function readSavedRecords(clusterId: string, namespace: string): Promise<Record<string, string>> {
  try {
    return await readNamespaceAnnotations(clusterId, namespace)
  } catch (err) {
    console.warn(`[GitOps] Could not read saved records of ${namespace}:`, err)
    return {}
  }
}

/**
 * Saved GitOps records joined with the new ones. A Suspend that goes on
 * after a cancel or a partial failure finds its GitOps already off: what the
 * first run saved is the state to restore, so a saved record wins over a new
 * one of the same object (which would say "already off" and keep it off).
 */
export function mergeGitOpsRecords<T extends { name: string; namespace: string }>(
  savedJson: string | undefined,
  fresh: T[]
): T[] {
  let saved: T[] = []
  try {
    saved = savedJson ? (JSON.parse(savedJson) as T[]) : []
  } catch {
    saved = [] // unreadable: only the new records are left to restore
  }
  const key = (r: T) => `${r.namespace}/${r.name}`
  const known = new Set(saved.map(key))
  return [...saved, ...fresh.filter((r) => !known.has(key(r)))]
}

/**
 * Disable ArgoCD auto-sync for Applications targeting this namespace.
 * Saves original syncPolicy to namespace annotation for restore.
 *
 * @returns Object with disabled app names and errors (collect-and-continue pattern)
 */
export async function disableArgoCD(
  clusterId: string,
  namespace: string,
  apps: GitOpsInfo['argocdApps']
): Promise<{ disabled: string[]; errors: Array<{ name: string; error: string }> }> {
  const client = useScoutClient()

  // DEBUG: Trace what apps are being processed
  console.log('[GitOps] disableArgoCD called with apps:', JSON.stringify(apps, null, 2))

  const disabledApps: Array<{ name: string; namespace: string; originalSyncPolicy: unknown }> = []
  const errors: Array<{ name: string; error: string }> = []

  for (const app of apps) {
    console.log(`[GitOps] Processing app: ${app.name}, autoSyncEnabled: ${app.autoSyncEnabled}`)
    if (!app.autoSyncEnabled) continue // Skip apps without auto-sync

    try {
      // Get current Application manifest
      console.log(`[GitOps] Calling getManifest for ${app.name}...`)
      const appRes = await client.getManifest!({
        clusterId,
        namespace: app.namespace,
        resourceType: 'applications',
        name: app.name,
        format: 'json',
      })
      console.log(`[GitOps] getManifest response:`, appRes)

      const appObj = JSON.parse(appRes.manifest) as {
        metadata: { name: string; namespace: string; [key: string]: unknown }
        spec: { syncPolicy?: { automated?: unknown; [key: string]: unknown }; [key: string]: unknown }
      }

      // Save the CURRENT syncPolicy (from the FRESH read above) for restore, BEFORE
      // nulling it. A stale/empty value here would resume GitOps broken — highest-stakes
      // save-for-restore site.
      const originalSyncPolicy = JSON.parse(JSON.stringify(appObj.spec.syncPolicy))

      // Blind minimal merge-patch — null out only spec.syncPolicy.automated
      // (RFC-7386 delete). Never a full object.
      const patch = JSON.stringify({ spec: { syncPolicy: { automated: null } } })
      await client.patchResource!({
        clusterId,
        namespace: app.namespace,
        resourceType: 'applications',
        name: app.name,
        patchType: 'MERGE',
        patch,
      })

      // A returned response = success; a thrown error is caught below (collect-and-
      // continue). Add to disabledApps only after the patch resolves.
      disabledApps.push({
        name: app.name,
        namespace: app.namespace,
        originalSyncPolicy,
      })
    } catch (err) {
      const errMsg = err instanceof Error ? err.message : String(err)
      errors.push({ name: app.name, error: errMsg })
      console.error(`[GitOps] Failed to disable ArgoCD app ${app.name}:`, err)
      // collect-and-continue: proceed to next app
    }
  }

  // Save ONLY successfully disabled apps to namespace annotation, joined with
  // those an earlier Suspend saved
  if (disabledApps.length > 0) {
    console.log(`[GitOps] Calling addAnnotations for namespace ${namespace}...`)
    const saved = await readSavedRecords(clusterId, namespace)
    await addAnnotations(clusterId, '', 'namespaces', namespace, {
      [ANN_GITOPS_SUSPENDED]: 'true',
      [ANN_ARGOCD_APPS]: JSON.stringify(mergeGitOpsRecords(saved[ANN_ARGOCD_APPS], disabledApps)),
    })
    console.log(`[GitOps] addAnnotations complete`)
  }

  console.log(`[GitOps] disableArgoCD returning: disabled=${disabledApps.map((a) => a.name)}, errors=${errors.length}`)
  return { disabled: disabledApps.map((a) => a.name), errors }
}

/**
 * Suspend Flux Kustomizations and HelmReleases targeting this namespace.
 * Saves original suspend state to namespace annotation for restore.
 *
 * @returns Object with suspended resources and errors (collect-and-continue pattern)
 */
export async function disableFlux(
  clusterId: string,
  namespace: string,
  kustomizations: GitOpsInfo['fluxKustomizations'],
  helmReleases: GitOpsInfo['fluxHelmReleases']
): Promise<{
  disabled: { kustomizations: string[]; helmReleases: string[] }
  errors: Array<{ name: string; error: string }>
}> {
  const client = useScoutClient()

  const suspendedKustomizations: Array<{ name: string; namespace: string; wasAlreadySuspended: boolean }> = []
  const suspendedHelmReleases: Array<{ name: string; namespace: string; wasAlreadySuspended: boolean }> = []
  const errors: Array<{ name: string; error: string }> = []

  // Suspend Kustomizations
  for (const k of kustomizations) {
    try {
      if (!k.suspended) {
        // Blind minimal merge-patch — {spec:{suspend:true}}.
        const patch = JSON.stringify({ spec: { suspend: true } })
        await client.patchResource!({
          clusterId,
          namespace: k.namespace,
          resourceType: 'kustomizations',
          name: k.name,
          patchType: 'MERGE',
          patch,
        })
      }

      // Only add to suspended list after successful patch (or if already suspended)
      suspendedKustomizations.push({
        name: k.name,
        namespace: k.namespace,
        wasAlreadySuspended: k.suspended,
      })
    } catch (err) {
      const errMsg = err instanceof Error ? err.message : String(err)
      errors.push({ name: `ks/${k.name}`, error: errMsg })
      console.error(`[GitOps] Failed to suspend Flux Kustomization ${k.name}:`, err)
      // collect-and-continue
    }
  }

  // Suspend HelmReleases
  for (const h of helmReleases) {
    try {
      if (!h.suspended) {
        // Blind minimal merge-patch — {spec:{suspend:true}}.
        const patch = JSON.stringify({ spec: { suspend: true } })
        await client.patchResource!({
          clusterId,
          namespace: h.namespace,
          resourceType: 'helmreleases',
          name: h.name,
          patchType: 'MERGE',
          patch,
        })
      }

      // Only add to suspended list after successful patch (or if already suspended)
      suspendedHelmReleases.push({
        name: h.name,
        namespace: h.namespace,
        wasAlreadySuspended: h.suspended,
      })
    } catch (err) {
      const errMsg = err instanceof Error ? err.message : String(err)
      errors.push({ name: `hr/${h.name}`, error: errMsg })
      console.error(`[GitOps] Failed to suspend Flux HelmRelease ${h.name}:`, err)
      // collect-and-continue
    }
  }

  // Save ONLY successfully suspended resources to namespace annotation, joined
  // with those an earlier Suspend saved
  if (suspendedKustomizations.length > 0 || suspendedHelmReleases.length > 0) {
    const saved = await readSavedRecords(clusterId, namespace)
    const annotations: Record<string, string> = {
      [ANN_GITOPS_SUSPENDED]: 'true',
    }
    if (suspendedKustomizations.length > 0) {
      annotations[ANN_FLUX_KUSTOMIZATIONS] = JSON.stringify(
        mergeGitOpsRecords(saved[ANN_FLUX_KUSTOMIZATIONS], suspendedKustomizations)
      )
    }
    if (suspendedHelmReleases.length > 0) {
      annotations[ANN_FLUX_HELMRELEASES] = JSON.stringify(
        mergeGitOpsRecords(saved[ANN_FLUX_HELMRELEASES], suspendedHelmReleases)
      )
    }

    await addAnnotations(clusterId, '', 'namespaces', namespace, annotations)
  }

  return {
    disabled: {
      kustomizations: suspendedKustomizations.filter((k) => !k.wasAlreadySuspended).map((k) => k.name),
      helmReleases: suspendedHelmReleases.filter((h) => !h.wasAlreadySuspended).map((h) => h.name),
    },
    errors,
  }
}

/**
 * Restore GitOps settings from namespace annotations.
 * Called during resume if vortilis.com/gitops-suspended annotation exists.
 */
export async function restoreGitOps(clusterId: string, namespace: string): Promise<void> {
  const client = useScoutClient()
  const annotations = await readNamespaceAnnotations(clusterId, namespace)

  // Early return if GitOps was not suspended by VorPilot
  if (annotations[ANN_GITOPS_SUSPENDED] !== 'true') {
    return // Nothing to restore
  }

  // Restore ArgoCD
  const argocdAppsJson = annotations[ANN_ARGOCD_APPS]
  if (argocdAppsJson) {
    try {
      const apps = JSON.parse(argocdAppsJson) as Array<{
        name: string
        namespace: string
        originalSyncPolicy: unknown
      }>

      for (const app of apps) {
        try {
          // Restore the saved syncPolicy via a merge-patch of a KNOWN-GOOD value
          // (the originalSyncPolicy captured at disable time) — not a blind null, a targeted
          // set of the one spec field.
          const patch = JSON.stringify({ spec: { syncPolicy: app.originalSyncPolicy } })
          await client.patchResource!({
            clusterId,
            namespace: app.namespace,
            resourceType: 'applications',
            name: app.name,
            patchType: 'MERGE',
            patch,
          })
        } catch (err) {
          console.error(`[GitOps] Failed to restore ArgoCD app ${app.name}:`, err)
        }
      }
    } catch (err) {
      console.error('[GitOps] Failed to parse argocd-apps annotation:', err)
    }
  }

  // Restore Flux Kustomizations
  const fluxKustomizationsJson = annotations[ANN_FLUX_KUSTOMIZATIONS]
  if (fluxKustomizationsJson) {
    try {
      const kustomizations = JSON.parse(fluxKustomizationsJson) as Array<{
        name: string
        namespace: string
        wasAlreadySuspended: boolean
      }>

      for (const k of kustomizations) {
        if (k.wasAlreadySuspended) continue // Don't unsuspend if it was already suspended

        try {
          // Blind minimal merge-patch — {spec:{suspend:false}}.
          const patch = JSON.stringify({ spec: { suspend: false } })
          await client.patchResource!({
            clusterId,
            namespace: k.namespace,
            resourceType: 'kustomizations',
            name: k.name,
            patchType: 'MERGE',
            patch,
          })
        } catch (err) {
          console.error(`[GitOps] Failed to restore Flux Kustomization ${k.name}:`, err)
        }
      }
    } catch (err) {
      console.error('[GitOps] Failed to parse flux-kustomizations annotation:', err)
    }
  }

  // Restore Flux HelmReleases
  const fluxHelmReleasesJson = annotations[ANN_FLUX_HELMRELEASES]
  if (fluxHelmReleasesJson) {
    try {
      const helmReleases = JSON.parse(fluxHelmReleasesJson) as Array<{
        name: string
        namespace: string
        wasAlreadySuspended: boolean
      }>

      for (const h of helmReleases) {
        if (h.wasAlreadySuspended) continue

        try {
          // Blind minimal merge-patch — {spec:{suspend:false}}.
          const patch = JSON.stringify({ spec: { suspend: false } })
          await client.patchResource!({
            clusterId,
            namespace: h.namespace,
            resourceType: 'helmreleases',
            name: h.name,
            patchType: 'MERGE',
            patch,
          })
        } catch (err) {
          console.error(`[GitOps] Failed to restore Flux HelmRelease ${h.name}:`, err)
        }
      }
    } catch (err) {
      console.error('[GitOps] Failed to parse flux-helmreleases annotation:', err)
    }
  }

  // Remove gitops annotations from namespace
  await removeAnnotations(clusterId, '', 'namespaces', namespace, [
    ANN_GITOPS_SUSPENDED,
    ANN_ARGOCD_APPS,
    ANN_FLUX_KUSTOMIZATIONS,
    ANN_FLUX_HELMRELEASES,
  ])
}

/**
 * Check if namespace has vortilis.com/gitops-suspended annotation.
 * Used to show GitOps restore info in resume confirmation dialog.
 */
export async function isGitOpsSuspended(clusterId: string, namespace: string): Promise<boolean> {
  try {
    const annotations = await readNamespaceAnnotations(clusterId, namespace)
    return annotations[ANN_GITOPS_SUSPENDED] === 'true'
  } catch {
    return false
  }
}

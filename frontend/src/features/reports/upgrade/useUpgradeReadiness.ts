/**
 * useUpgradeReadiness.ts — the upgrade-readiness report of a cluster for the
 * Upgrade tab of Cluster Dashboard.
 *
 * One check covers every step up to the newest known minor, so the target is
 * picked here, not asked for again. The last report of each cluster is kept
 * in memory for the page's lifetime: leaving the tab for an object and coming
 * back, or switching targets, does not rescan the cluster (Recheck does). One
 * check per cluster runs at a time; a tab mounted while one runs joins it.
 *
 * Cluster-bound state: useCatalogMembership drops a cluster's entry when the
 * cluster leaves the catalog (forgetUpgradeReadiness) and every entry when the
 * identity changes (forgetAllUpgradeReadiness) — a report read with the old
 * groups must not be shown under the new ones.
 */
import { computed, shallowReactive, type Ref } from 'vue'
import { useScoutClient } from '@/services/scoutClient'
import type { UpgradeReport } from '@/services/adapters/types-upgrade'
// Generic gRPC error helpers of either transport (they live with Helm, their first user).
import { helmErrorMessage, helmUnimplemented } from '@/services/adapters/types-helm'

interface Entry {
  report: UpgradeReport | null
  loading: boolean
  error: string | null
  controller: AbortController | null
}

const entries = shallowReactive(new Map<string, Entry>())

/** Drops a cluster's report and stops its running check. */
export function forgetUpgradeReadiness(clusterId: string): void {
  entries.get(clusterId)?.controller?.abort()
  entries.delete(clusterId)
}

/** Drops every report (identity change). */
export function forgetAllUpgradeReadiness(): void {
  for (const clusterId of [...entries.keys()]) forgetUpgradeReadiness(clusterId)
}

export function useUpgradeReadiness(clusterId: Ref<string>) {
  const client = useScoutClient()
  const entry = computed<Entry | undefined>(() => entries.get(clusterId.value))

  /** Checks the cluster; without force, only when there is no report yet. */
  async function check(force = false): Promise<void> {
    const id = clusterId.value
    const current = entries.get(id)
    if (current?.loading || (!force && current?.report)) return
    if (!client.checkUpgradeReadiness) {
      entries.set(id, { report: null, loading: false, error: 'This connection cannot check upgrades.', controller: null })
      return
    }
    const controller = new AbortController()
    const next: Entry = { report: current?.report ?? null, loading: true, error: null, controller }
    entries.set(id, next)
    try {
      const report = await client.checkUpgradeReadiness(id, controller.signal)
      if (entries.get(id) !== next) return // forgotten or replaced meanwhile
      entries.set(id, { report, loading: false, error: null, controller: null })
    } catch (err) {
      if (entries.get(id) !== next) return
      entries.set(id, { report: next.report, loading: false, error: errorText(err), controller: null })
    }
  }

  return {
    report: computed(() => entry.value?.report ?? null),
    loading: computed(() => entry.value?.loading ?? false),
    error: computed(() => entry.value?.error ?? null),
    check,
  }
}

/** The human part of a failed check, from either transport. */
function errorText(err: unknown): string {
  // A server replica older than this check (during a rollout) does not know it.
  if (helmUnimplemented(err)) return 'This server cannot check upgrades yet. Try again later.'
  return helmErrorMessage(err) || 'The check failed.'
}

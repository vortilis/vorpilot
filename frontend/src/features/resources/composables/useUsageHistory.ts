/**
 * useUsageHistory — polls one object's usage history for its detail page
 * (GetUsageHistory), once per step. The detail page reuses its component across
 * objects: another object starts over, another window of the same one keeps the
 * section shown while it loads. The lifecycle is useUsagePolling's.
 */
import { toValue, type MaybeRefOrGetter, type Ref } from 'vue'
import { useScoutClient } from '@/services/scoutClient'
import type { UsageTargetKind, UsageWindow } from '@/services/adapters/types-stats'
import { useUsagePolling } from './useUsagePolling'

export interface UsageHistoryTarget {
  clusterId: string
  kind: UsageTargetKind
  namespace: string
  name: string
}

export function useUsageHistory(
  target: MaybeRefOrGetter<UsageHistoryTarget | null>,
  window: Ref<UsageWindow>,
) {
  const adapter = useScoutClient()
  const { answer: history, state, stale } = useUsagePolling({
    subject: () => {
      const t = toValue(target)
      return t ? `${t.clusterId}\u0000${t.kind}\u0000${t.namespace}\u0000${t.name}` : ''
    },
    variant: () => window.value,
    request: () => {
      const current = toValue(target)
      if (!current || !adapter.getUsageHistory) return null
      const request = { ...current, window: window.value }
      return signal => adapter.getUsageHistory!(request, signal)
    },
    refreshMs: resp => resp.stepSeconds * 1000,
  })
  return { history, state, stale }
}

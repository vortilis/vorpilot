/**
 * useUsageHistory — polls one object's usage history for its detail page
 * (GetUsageHistory).
 *
 * Lifecycle:
 *  - The detail page reuses its component across objects, so the
 *    target and the window are watched together: on any change the data, the
 *    timer and the call in flight are dropped at once and answers to an older
 *    request are ignored (a request number; gRPC-Web also aborts the call).
 *  - A history is refreshed once per step (at least MIN_REFRESH_MS) while the
 *    page is shown; nothing runs while the tab is hidden or the page is kept
 *    alive off screen, and a stale history is refreshed on return or wake.
 *  - No store (source none): no history, asked again every NO_STORE_POLL_MS
 *    so a store that comes back shows without a reload. Detecting and
 *    transient failures (a cluster not ready, a sign-in to renew included): a
 *    short growing backoff. A refusal (older Scout, object refused or gone):
 *    hidden until the object changes, a wake or a new identity.
 */
import { onActivated, onDeactivated, onUnmounted, ref, toValue, watch, type MaybeRefOrGetter, type Ref } from 'vue'
import { useScoutClient } from '@/services/scoutClient'
import type { UsageHistoryResponse, UsageTargetKind, UsageWindow } from '@/services/adapters/types-stats'
import { MIN_REFRESH_MS, NO_STORE_POLL_MS, historyErrorClass, retryDelayMs } from '../lib/usageHistory'

export interface UsageHistoryTarget {
  clusterId: string
  kind: UsageTargetKind
  namespace: string
  name: string
}

/**
 * idle: nothing to show yet (first call, detecting, retrying before any data);
 * ready: the object has a history — `history` holds it, or is null while
 * another window of it loads; hidden: no history for this object.
 */
export type UsageHistoryState = 'idle' | 'ready' | 'hidden'

export function useUsageHistory(
  target: MaybeRefOrGetter<UsageHistoryTarget | null>,
  window: Ref<UsageWindow>,
) {
  const adapter = useScoutClient()
  const history = ref<UsageHistoryResponse | null>(null)
  const state = ref<UsageHistoryState>('idle')
  /** The last refresh failed; `history` (if any) is older than one step. */
  const stale = ref(false)

  let timer: ReturnType<typeof setTimeout> | null = null
  let controller: AbortController | null = null
  let requestId = 0
  let attempt = 0
  let fetchedAt = 0
  let nextDelay = 0
  let active = true // false while kept alive off screen
  let disposed = false
  let refused = false // no history for this object: nothing to resume until it changes

  function clearTimer() {
    if (timer !== null) clearTimeout(timer)
    timer = null
  }

  function running(): boolean {
    return active && !disposed && !document.hidden
  }

  function schedule(delay: number) {
    clearTimer()
    nextDelay = delay
    if (running()) timer = setTimeout(() => void fetchNow(), delay)
  }

  function refreshDelay(resp: UsageHistoryResponse): number {
    return Math.max(MIN_REFRESH_MS, resp.stepSeconds * 1000)
  }

  async function fetchNow() {
    clearTimer()
    const current = toValue(target)
    if (!current || !adapter.getUsageHistory) {
      state.value = 'hidden'
      refused = true
      return
    }
    const id = ++requestId
    controller?.abort()
    controller = new AbortController()
    try {
      const resp = await adapter.getUsageHistory({ ...current, window: window.value }, controller.signal)
      if (id !== requestId || disposed) return
      fetchedAt = Date.now()
      stale.value = false
      if (resp.source === 'none') {
        history.value = null
        state.value = 'hidden'
        attempt = 0
        schedule(NO_STORE_POLL_MS)
      } else if (resp.source === 'detecting') {
        schedule(retryDelayMs(attempt++))
      } else {
        history.value = resp
        state.value = 'ready'
        attempt = 0
        schedule(refreshDelay(resp))
      }
    } catch (err) {
      if (id !== requestId || disposed || controller?.signal.aborted) return
      if (historyErrorClass(err) === 'hidden') {
        history.value = null
        state.value = 'hidden'
        refused = true
        return
      }
      stale.value = history.value !== null
      schedule(retryDelayMs(attempt++))
    }
  }

  /**
   * Drops everything of the previous target or window and starts over. A new
   * window of the same object keeps the section shown (`ready` with no
   * history: loading), so switching windows does not make it jump away.
   */
  function restart(sameObject: boolean) {
    clearTimer()
    controller?.abort()
    controller = null
    requestId++
    attempt = 0
    fetchedAt = 0
    refused = false
    history.value = null
    state.value = sameObject && state.value === 'ready' ? 'ready' : 'idle'
    stale.value = false
    // Off screen nothing is asked: resume() does it on return (fetchedAt 0).
    if (running()) void fetchNow()
  }

  /** Back on screen: refresh what is due, else wait out the rest of the delay. */
  function resume() {
    if (!running() || refused) return
    const due = fetchedAt + nextDelay - Date.now()
    if (fetchedAt === 0 || due <= 0) void fetchNow()
    else schedule(due)
  }

  function pause() {
    clearTimer()
  }

  function onVisibility() {
    if (document.hidden) pause()
    else resume()
  }

  /**
   * Wake: refresh now, a refusal included (a new sign-in may lift it).
   * Identity: the user's groups changed — what the old identity saw is
   * dropped and asked again.
   */
  function onRecover(event: Event) {
    const reason = (event as CustomEvent<{ reason?: string }>).detail?.reason
    if (reason === 'identity') {
      restart(true) // the section stays, loading, unless the new identity has no history
    } else if (reason === 'wake') {
      refused = false
      if (running()) void fetchNow()
    }
  }

  watch(
    () => {
      const t = toValue(target)
      return t ? `${t.clusterId}\u0000${t.kind}\u0000${t.namespace}\u0000${t.name}` : ''
    },
    () => restart(false),
    { immediate: true },
  )
  watch(window, () => restart(true))

  document.addEventListener('visibilitychange', onVisibility)
  globalThis.addEventListener('vorp:connection-recover', onRecover)
  onDeactivated(() => {
    active = false
    pause()
  })
  onActivated(() => {
    active = true
    resume()
  })
  onUnmounted(() => {
    disposed = true
    clearTimer()
    controller?.abort()
    document.removeEventListener('visibilitychange', onVisibility)
    globalThis.removeEventListener('vorp:connection-recover', onRecover)
  })

  return { history, state, stale }
}

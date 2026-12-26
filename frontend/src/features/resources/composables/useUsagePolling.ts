/**
 * useUsagePolling — polls one answer of the cluster's metrics store: an
 * object's usage history (useUsageHistory), the nodes by their labels (the Node
 * groups tab of Cluster Dashboard).
 *
 * Lifecycle:
 *  - What is asked is named by a subject (an object, a set of labels) and a
 *    variant of it (the window). They are watched together: on any change the
 *    data, the timer and the call in flight are dropped at once and answers to
 *    an older request are ignored (a request number; gRPC-Web also aborts the
 *    call).
 *  - An answer is refreshed after its own delay (at least MIN_REFRESH_MS) while
 *    the page is shown; nothing runs while the tab is hidden or the page is kept
 *    alive off screen, and a stale answer is refreshed on return or wake.
 *  - No store (source none): nothing to show, asked again every NO_STORE_POLL_MS
 *    so a store that comes back shows without a reload. Detecting and
 *    transient failures (a cluster not ready, a sign-in to renew included): a
 *    short growing backoff. A refusal (older Scout, object refused or gone):
 *    hidden until the subject changes, a wake or a new identity.
 */
import { onActivated, onDeactivated, onUnmounted, ref, shallowRef, watch, type ShallowRef } from 'vue'
import type { UsageSource } from '@/services/adapters/types-stats'
import { MIN_REFRESH_MS, NO_STORE_POLL_MS, historyErrorClass, retryDelayMs } from '../lib/usageHistory'

/**
 * idle: nothing to show yet (first call, detecting, retrying before any data);
 * ready: there is an answer — `answer` holds it, or is null while another
 * variant of it loads; hidden: nothing to show for this subject.
 */
export type UsagePollingState = 'idle' | 'ready' | 'hidden'

export interface UsagePollingOptions<T> {
  /** Names the subject; another one starts over. */
  subject: () => string
  /** Names the variant; another one of the same subject keeps the section shown. */
  variant?: () => string
  /** The call for the current subject and variant, null when there is nothing to ask. */
  request: () => ((signal: AbortSignal) => Promise<T>) | null
  /** When to ask again after an answer. */
  refreshMs: (answer: T) => number
}

export function useUsagePolling<T extends { source: UsageSource; reason: string }>(options: UsagePollingOptions<T>) {
  const answer: ShallowRef<T | null> = shallowRef(null)
  const state = ref<UsagePollingState>('idle')
  /** The last refresh failed; `answer` (if any) is older than its delay. */
  const stale = ref(false)
  /** The last call failed and is being repeated, whether there is an answer or not. */
  const retrying = ref(false)
  /** Hidden for want of a store: Scout's reason code; '' otherwise. */
  const noStoreReason = ref('')

  let timer: ReturnType<typeof setTimeout> | null = null
  let controller: AbortController | null = null
  let requestId = 0
  let attempt = 0
  let fetchedAt = 0
  let nextDelay = 0
  let active = true // false while kept alive off screen
  let disposed = false
  let refused = false // nothing for this subject: nothing to resume until it changes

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

  async function fetchNow() {
    clearTimer()
    const call = options.request()
    if (!call) {
      state.value = 'hidden'
      refused = true
      return
    }
    const id = ++requestId
    controller?.abort()
    controller = new AbortController()
    try {
      const resp = await call(controller.signal)
      if (id !== requestId || disposed) return
      fetchedAt = Date.now()
      stale.value = false
      retrying.value = false
      if (resp.source === 'none') {
        answer.value = null
        noStoreReason.value = resp.reason
        state.value = 'hidden'
        attempt = 0
        schedule(NO_STORE_POLL_MS)
      } else if (resp.source === 'detecting') {
        schedule(retryDelayMs(attempt++))
      } else {
        answer.value = resp
        noStoreReason.value = ''
        state.value = 'ready'
        attempt = 0
        schedule(Math.max(MIN_REFRESH_MS, options.refreshMs(resp)))
      }
    } catch (err) {
      if (id !== requestId || disposed || controller?.signal.aborted) return
      if (historyErrorClass(err) === 'hidden') {
        answer.value = null
        noStoreReason.value = ''
        state.value = 'hidden'
        retrying.value = false
        refused = true
        return
      }
      retrying.value = true
      stale.value = answer.value !== null
      schedule(retryDelayMs(attempt++))
    }
  }

  /**
   * Drops everything of the previous subject or variant and starts over. A new
   * variant of the same subject keeps the section shown (`ready` with no
   * answer: loading), so switching windows does not make it jump away.
   */
  function restart(sameSubject: boolean) {
    clearTimer()
    controller?.abort()
    controller = null
    requestId++
    attempt = 0
    fetchedAt = 0
    refused = false
    answer.value = null
    noStoreReason.value = ''
    state.value = sameSubject && state.value === 'ready' ? 'ready' : 'idle'
    stale.value = false
    retrying.value = false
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
      restart(true) // the section stays, loading, unless the new identity has nothing
    } else if (reason === 'wake') {
      refused = false
      if (running()) void fetchNow()
    }
  }

  watch(options.subject, () => restart(false), { immediate: true })
  watch(() => options.variant?.() ?? '', () => restart(true))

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

  return { answer, state, stale, retrying, noStoreReason }
}

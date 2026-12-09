/**
 * Update Store (Pinia)
 *
 * Wails-desktop-only state for the auto-update flow. Polls the
 * backend updater.Binding at startup and every 24h — only when the build
 * has an updater (Binding.Enabled): a build of the open source has none.
 *
 * startPeriodicCheck()/stopPeriodicCheck() are owned by App.vue
 * onMounted/onUnmounted so the interval is always torn down on app unmount.
 *
 * UX rules:
 * - "update available" toast fires exactly ONCE per distinct version —
 *   tracked via `lastNotifiedVersion` in localStorage. A 24h re-check
 *   on the same version is silent.
 * - After a successful Install(), a persistent `ready` state flips on
 *   and the "restart to apply" notification is shown. What the new
 *   version brings is told after the restart by What's new
 *   (features/whatsnew), whatever way the update came.
 * - ErrReleasesUnavailable (release repo not publicly readable) and other backend errors
 *   surface as a dedicated error state + single warning notification
 *   (again, once-per-session).
 *
 * Not imported from non-Wails code paths. Callers must guard with
 * `isWailsMode` before invoking actions.
 */
import { defineStore } from 'pinia'
import { ref, computed } from 'vue'
import type { updater } from '@/../wailsjs/go/models'

/** Tagged state machine — frontend components match on this. */
export type UpdateStatus =
  | 'idle'
  | 'checking'
  | 'available'
  | 'downloading'
  | 'ready'
  | 'error'

/** Re-check interval: 24h. App may run for days. */
const CHECK_INTERVAL_MS = 24 * 60 * 60 * 1000

/**
 * Nothing is persisted here. Toast dedup is intentionally session-scoped —
 * see notifiedSessionVersion below. Persisting it meant that dismissing the
 * toast without clicking Install silently suppressed re-notification across
 * subsequent restarts, leaving the user no re-entry path (NotificationCenter
 * history strips action handlers). Session-scoped dedup lets the toast
 * re-fire on the next app launch while still deduping within a single
 * session's 24h interval.
 */

export const useUpdateStore = defineStore('update', () => {
  // --- State ---
  const status = ref<UpdateStatus>('idle')
  const release = ref<updater.ReleaseInfo | null>(null)
  const error = ref<string | null>(null)
  const lastCheckAt = ref<number | null>(null)

  // Interval handle; null when stopped or when this build has no updater.
  // `generation` numbers each start: a start chain acts only while it is the
  // current one, so a stop (or stop + start) that lands before Enabled()
  // answers never leaves a second interval behind. Non-reactive — never rendered.
  let intervalId: number | null = null
  let generation = 0
  let running = false

  // Session-scoped toast dedup. Holds the version we've already notified
  // for this process lifetime; resets on every restart. Not reactive —
  // callers are toasts, not templates.
  let notifiedSessionVersion: string | null = null

  // Wails binding module — lazy-imported so web builds don't pull it in.
  // Typed via the generated `updater.*` namespace.
  type Bindings = typeof import('@/../wailsjs/go/updater/Binding')
  // The promise is kept, not the module: concurrent first calls share one import.
  let bindings: Promise<Bindings> | null = null

  function ensureBindings(): Promise<Bindings> {
    bindings ??= import('@/../wailsjs/go/updater/Binding')
    return bindings
  }

  // --- Getters ---
  const hasUpdate = computed(() => status.value === 'available' && release.value !== null)
  const isBusy = computed(() => status.value === 'checking' || status.value === 'downloading')
  const isReadyToRestart = computed(() => status.value === 'ready')

  // --- Actions ---

  /**
   * Check GitHub for a newer release. Safe to call multiple times —
   * guarded by status check. Idempotent.
   */
  async function check(): Promise<void> {
    if (isBusy.value || status.value === 'ready') {
      // Either already in flight or waiting for user to restart —
      // a repeated check would be churn.
      return
    }
    status.value = 'checking'
    error.value = null
    try {
      const b = await ensureBindings()
      const result = await b.Check()
      lastCheckAt.value = Date.now()
      if (result.hasUpdate && result.release) {
        release.value = result.release
        status.value = 'available'
      } else if (result.error) {
        error.value = result.error
        status.value = 'error'
      } else {
        release.value = null
        status.value = 'idle'
      }
    } catch (e) {
      error.value = String(e)
      status.value = 'error'
    }
  }

  /**
   * Download + apply the available update. Serialized by the backend
   * (atomic.Bool guard in Binding.Install), so concurrent calls from
   * different UI components return an error rather than racing.
   */
  async function install(): Promise<void> {
    if (status.value !== 'available' || !release.value) return
    status.value = 'downloading'
    error.value = null

    try {
      const b = await ensureBindings()
      const result = await b.Install()
      if (result.success) {
        status.value = 'ready'
      } else {
        error.value = result.error || 'install failed'
        status.value = 'error'
      }
    } catch (e) {
      error.value = String(e)
      status.value = 'error'
    }
  }

  /**
   * Caller's signal that they've shown the "update available" toast for
   * release.value.version within this session. Subsequent 24h-interval
   * checks against the same version won't re-fire. Does NOT persist
   * across process restarts — a fresh launch shows the toast again, so
   * users who dismissed it last time still have a re-entry path through
   * the session-level toast AND the persistent SidebarVersionFooter
   * indicator.
   */
  function markNotified(): void {
    if (!release.value) return
    notifiedSessionVersion = release.value.version
  }

  function shouldNotify(): boolean {
    if (!release.value) return false
    return notifiedSessionVersion !== release.value.version
  }

  /**
   * Whether this build updates itself. A build of the open source stamps no
   * update repository and has none; only a distribution's release build does.
   * Asked once, before the first check.
   */
  async function updatesEnabled(): Promise<boolean> {
    try {
      const b = await ensureBindings()
      return await b.Enabled()
    } catch (e) {
      console.warn('[updateStore] Enabled failed:', e)
      return false
    }
  }

  function startPeriodicCheck(): void {
    if (running) return // already running
    running = true
    const mine = ++generation
    void updatesEnabled()
      .then((enabled) => {
        // No updater in this build: no checks, so no toast and no indicator.
        // A later stop or start has superseded this chain: leave it to that one.
        if (!enabled || mine !== generation || intervalId !== null) return
        // Fire-and-forget first check — non-blocking.
        check()
        intervalId = window.setInterval(() => {
          // Plain setInterval; check() guards against overlap.
          check()
        }, CHECK_INTERVAL_MS)
      })
  }

  function stopPeriodicCheck(): void {
    running = false
    generation++
    if (intervalId !== null) {
      window.clearInterval(intervalId)
      intervalId = null
    }
  }

  return {
    // state
    status,
    release,
    error,
    lastCheckAt,
    // getters
    hasUpdate,
    isBusy,
    isReadyToRestart,
    // actions
    check,
    install,
    markNotified,
    shouldNotify,
    startPeriodicCheck,
    stopPeriodicCheck,
  }
})

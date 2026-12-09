/**
 * useKubeconfigView — loads the kubeconfig page's model (Desktop's
 * GetKubeconfigView) and loads it again when the files may have changed.
 *
 * Nothing tells the page that a file changed, so it reloads on what usually
 * follows a change: the window gets focus back (an edit in a terminal or an
 * editor; throttled), the cluster catalog changes (Scout re-read the files),
 * the app recovers its connections (wake, a tab back after a while). All of
 * them go through one scheduleReload, so a wake that fires several of them
 * reloads once. The previous model stays on screen while a reload runs; an
 * answer to an older request is dropped. Listeners and the timer go with the
 * page (onUnmounted).
 *
 * `active` (optional) pauses reloads while its owner is off screen — a body
 * inside a view KeepAlive keeps cached; a reason to reload that came meanwhile
 * reloads once it is back.
 */
import { computed, onMounted, onUnmounted, ref, shallowRef, toValue, watch, type MaybeRefOrGetter } from 'vue'
import { useClustersStore } from '@/stores/clustersStore'
import { GetKubeconfigView } from '../../../wailsjs/go/backend/ScoutBackend'
import type { backend } from '../../../wailsjs/go/models'

/** Several reasons to reload close together become one reload. */
export const RELOAD_DELAY_MS = 500
/** Focus coming back reloads at most this often. */
export const FOCUS_THROTTLE_MS = 2000

export function useKubeconfigView(active: MaybeRefOrGetter<boolean> = true) {
  const view = shallowRef<backend.KubeconfigView | null>(null)
  const loading = ref(false)
  const error = ref('')
  const clustersStore = useClustersStore()

  let request = 0
  let timer: ReturnType<typeof setTimeout> | null = null
  let lastFocusReload = 0
  /** A reason to reload came while paused. */
  let missed = false

  async function load(): Promise<void> {
    const id = ++request
    loading.value = true
    try {
      const loaded = await GetKubeconfigView()
      if (id !== request) return
      view.value = loaded
      error.value = ''
    } catch (e) {
      if (id === request) error.value = String(e)
    } finally {
      if (id === request) loading.value = false
    }
  }

  function scheduleReload(): void {
    if (!toValue(active)) {
      missed = true
      return
    }
    if (timer !== null) clearTimeout(timer)
    timer = setTimeout(() => {
      timer = null
      void load()
    }, RELOAD_DELAY_MS)
  }

  function onFocus(): void {
    const now = Date.now()
    if (now - lastFocusReload < FOCUS_THROTTLE_MS) return
    lastFocusReload = now
    scheduleReload()
  }

  // What Scout's re-read of the files changes in the catalog; status is in it
  // because a changed user re-checks the cluster.
  const catalogSignature = computed(() => clustersStore.clusters
    .map(c => [c.context, c.server, c.namespace ?? '', c.status].join('\u0000'))
    .join('\u0001'))
  watch(catalogSignature, scheduleReload)
  watch(() => toValue(active), on => {
    if (!on || !missed) return
    missed = false
    scheduleReload()
  })

  onMounted(() => {
    void load()
    window.addEventListener('focus', onFocus)
    window.addEventListener('vorp:connection-recover', scheduleReload)
  })

  onUnmounted(() => {
    window.removeEventListener('focus', onFocus)
    window.removeEventListener('vorp:connection-recover', scheduleReload)
    if (timer !== null) clearTimeout(timer)
    timer = null
    request++ // an answer in flight is dropped
  })

  return { view, loading, error, reload: load }
}

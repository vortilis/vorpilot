/**
 * useConnectionStatusReporter.ts — publish a view's connection-loss status to the
 * global StatusBar (via connectionStatusStore) and keep it in sync with the view's
 * lifecycle.
 *
 * The view maps its OWN native connection state to a message (or null when healthy);
 * this composable owns the store plumbing: reactive push on change, and cleanup that
 * survives KeepAlive. `onDeactivated`/`onActivated` only fire for KeepAlive-cached
 * views (e.g. ResourceView) and are inert elsewhere, so the same call works for both
 * cached and plain routed views.
 *
 * `owner` must be a stable per-view id (e.g. 'resource-list') — it scopes the store
 * entry so a departing view can only clear its own status (see store's clearStatus).
 */
import { watch, onMounted, onUnmounted, onActivated, onDeactivated, toValue, type MaybeRefOrGetter } from 'vue'
import { useConnectionStatusStore } from '@/stores/connectionStatusStore'

export function useConnectionStatusReporter(
  owner: string,
  clusterId: MaybeRefOrGetter<string>,
  /** Connection-loss message, or null/'' when the stream is healthy. */
  message: MaybeRefOrGetter<string | null>,
): void {
  const store = useConnectionStatusStore()

  // A deactivated KeepAlive view (e.g. a cached ResourceView) keeps its watchers running,
  // so its stream can flip to reconnecting in the background. `active` gates publishing so
  // only the VISIBLE page ever paints the bar; a background change just no-ops (clear).
  let active = true

  function push(): void {
    const msg = toValue(message)
    if (msg && active) store.setStatus(owner, toValue(clusterId), msg)
    else store.clearStatus(owner)
  }

  // React to state/cluster changes while the view is live.
  watch(() => [toValue(message), toValue(clusterId)], push, { flush: 'post' })

  onMounted(push)
  onActivated(() => { active = true; push() })         // KeepAlive re-entry: re-assert
  onDeactivated(() => { active = false; store.clearStatus(owner) })  // KeepAlive exit: drop
  onUnmounted(() => store.clearStatus(owner))
}

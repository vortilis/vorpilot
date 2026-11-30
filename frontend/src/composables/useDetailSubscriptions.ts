/**
 * useDetailSubscriptions.ts — Orchestrator for detail view live subscriptions.
 *
 * After LiveDetail refactoring: only 'events' subscription type remains.
 * 'pod-containers' has been removed — container data flows from useResourceDetailLive.
 *
 * Manages lifecycle: start on mount/navigation, cleanup on unmount.
 */
import { watch, onUnmounted, toValue, type MaybeRefOrGetter } from 'vue'
import type { DetailDescriptor, DetailSubscriptionType } from '@/config/detailDescriptorConfig'
import { useDetailEvents } from './useDetailEvents'
import { useClusterSubscriptionGate } from './useClusterSubscriptionGate'

export interface UseDetailSubscriptionsOptions {
  clusterId: MaybeRefOrGetter<string>
  namespace: MaybeRefOrGetter<string | undefined>
  resourceType: MaybeRefOrGetter<string>
  resourceName: MaybeRefOrGetter<string>
  /** K8s kind (e.g. "Pod") — used by watchResourceEvents proto field `kind` */
  resourceKind: MaybeRefOrGetter<string>
  descriptor: MaybeRefOrGetter<DetailDescriptor>
}

export function useDetailSubscriptions(options: UseDetailSubscriptionsOptions) {
  const eventsComposable = useDetailEvents({
    clusterId: options.clusterId,
    namespace: options.namespace,
    resourceKind: options.resourceKind,
    resourceName: options.resourceName,
  })

  // Gate the events stream on cluster readiness (resource-events use a per-sub
  // error channel + 2s reconnect, so this is consistency / avoiding eager FailedPrecondition
  // churn rather than the 70s path). Allow-by-default gate.
  const { canSubscribe } = useClusterSubscriptionGate(options.clusterId)

  /** Stop all active composables, then start applicable ones for current descriptor */
  function syncSubscriptions() {
    const subs: DetailSubscriptionType[] = toValue(options.descriptor).subscriptions
    eventsComposable.stop()
    if (subs.includes('events') && eventsComposable.isAvailable && canSubscribe.value) {
      eventsComposable.start()
    }
  }

  // Watch navigation params — restart subscriptions when resource changes.
  // On initial mount, descriptor is { sections: [], subscriptions: [] } (resource still loading).
  // Watch fires immediately with empty subscriptions → nothing starts. When resource loads,
  // descriptor recomputes → watch fires again → subscriptions start correctly.
  watch(
    [
      () => toValue(options.clusterId),
      () => toValue(options.namespace),
      () => toValue(options.resourceType),
      () => toValue(options.resourceName),
      () => toValue(options.descriptor),
      canSubscribe, // re-sync on the subscribable-state transition
    ],
    () => { syncSubscriptions() },
    { immediate: true }
  )

  onUnmounted(() => eventsComposable.stop())

  return {
    events: eventsComposable.events,
    // containerStatuses removed — provided by useResourceDetailLive via ResourceDetailPage
  }
}

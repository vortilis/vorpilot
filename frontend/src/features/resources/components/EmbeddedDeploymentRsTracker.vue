<script setup lang="ts">
/**
 * EmbeddedDeploymentRsTracker — lifecycle wrapper for the embedded Pods
 * section on the Deployment detail page.
 *
 * Mounted by GenericDetail.vue under v-if="resource.kind === 'Deployment'".
 * Renders its default slot with { activeRsNames, sawFirstEvent } exposed as
 * slot props. The parent (GenericDetail.vue) forwards those into
 * <EmbeddedPodsSection>, which in turn passes them to useEmbeddedPods via
 * getter-form options. useEmbeddedPods then builds the pods fieldSelector
 * from the owner-ref chain (sentinel while warming, `name in (rs-...), kind=ReplicaSet`
 * once active, sentinel again post-GC).
 *
 * Responsibilities:
 *   1. Subscribe to ReplicaSets owned by the Deployment via useOwnedByDeployment.
 *   2. Expose { activeRsNames, sawFirstEvent } as typed slot props.
 *
 * Difference from <DeploymentRsTracker> (drilldown twin):
 *   - NO fieldFilterStore interaction (no setManagedKeys / setKeyValues /
 *     managed keys registration). The embedded flow has no URL, no orange
 *     chip rendering, no user-visible filter UI.
 *   - NO refDebounced. The downstream watch in useEmbeddedPods restarts a
 *     single gRPC subscription; a burst on BULK_SYNC_END + a handful of per-RS
 *     events costs <=3 restarts per rollout. If profiling
 *     ever shows >3 restarts/sec, retrofit refDebounced here — non-breaking.
 *   - NO defineExpose. Slot-prop API is the public contract.
 *
 * Null-prop contract: when clusterId OR deployment is null (transient mount
 * / route-change window), or when deployment.namespace / deployment.name is
 * empty, useOwnedByDeployment's own bailout in its start()
 * skips the subscription entirely. Tracker mounts quietly, exposes initial
 * empty refs, nested <EmbeddedPodsSection> enters the warmup sentinel path.
 * No error, no stale fire.
 *
 * Slot-props reactivity: top-level template bindings `:active-rs-names="activeRsNames"`
 * auto-unwrap the ref to the current Set<string> value (Vue 3 script setup).
 * Parent `v-slot="{ activeRsNames, sawFirstEvent }"` receives the unwrapped
 * values as plain slot-scope props. EmbeddedPodsSection re-wraps them in
 * getter form (`() => props.activeRsNames`) on the composable boundary, where
 * toValue picks up changes on every watch tick. Do NOT use defineExpose or
 * toRef here — they would mislead readers into thinking a template-ref API
 * is required.
 *
 * Cleanup: useOwnedByDeployment owns its own onUnmounted teardown (its
 * stop(): stopStream + state reset). Vue tears
 * down setup effects on tracker unmount, so no explicit onBeforeUnmount hook
 * is required here.
 *
 * 3rd-consumer extraction threshold: this tracker + <DeploymentRsTracker>
 * (drilldown) are the two consumers of the useOwnedByDeployment + slot-props
 * pattern. Rule of three — shared primitive extraction deferred until a
 * third consumer (likely chain-walks or a future workload-ownership
 * aggregator) lands.
 */
import { computed, type Ref } from 'vue'
import { useOwnedByDeployment, type DeploymentLike } from '@/composables/useOwnedByDeployment'

const props = defineProps<{
  clusterId: string | null
  deployment: DeploymentLike | null
}>()

defineSlots<{
  default(props: { activeRsNames: Set<string>; sawFirstEvent: boolean }): unknown
}>()

// Vue 3: ComputedRef<T> is structurally assignable to Ref<T> for read access;
// the composable only reads .value. The cast documents intent that the
// composable does not mutate these inputs. Idiom inherited from
// DeploymentRsTracker.vue (drilldown twin).
const clusterIdRef = computed<string | null>(() => props.clusterId) as Ref<string | null>
const deploymentRef = computed<DeploymentLike | null>(() => props.deployment) as Ref<DeploymentLike | null>

const { activeRsNames, sawFirstEvent } = useOwnedByDeployment(clusterIdRef, deploymentRef)
</script>

<template>
  <!-- Single default slot: top-level ref bindings auto-unwrap to plain values
       in the slot scope. Parent consumes via v-slot="{ activeRsNames, sawFirstEvent }"
       with types pinned by defineSlots. -->
  <slot :active-rs-names="activeRsNames" :saw-first-event="sawFirstEvent" />
</template>

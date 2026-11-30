<template>
  <fieldset class="section-card">
    <legend class="section-title">Containers</legend>

    <p v-if="containerStatuses.length === 0" class="section-empty">
      Waiting for container data...
    </p>

    <div v-else class="containers-stack">
      <ContainerCard
        v-for="c in sortedContainers"
        :key="c.name"
        :container="c"
        :cluster-id="clusterId"
        :namespace="namespace"
        :pod-name="podName"
      />
    </div>
  </fieldset>
</template>

<script setup lang="ts">
/**
 * ContainerCardsSection - Live container status cards for Pod detail view.
 *
 * Groups containers: init → regular → ephemeral.
 * Each card (ContainerCard) shows: name, image, state, ready/restarts,
 * last restart, ports, and resource bars (request vs limit).
 *
 * Receives pre-parsed ContainerStatusEntry[] from parseContainerStatus util.
 * No subscription logic here — rendering only.
 */
import { computed } from 'vue'
import type { ContainerStatusEntry, ContainerKind } from '@/utils/parseContainerStatus'
import ContainerCard from './ContainerCard.vue'

const props = defineProps<{
  containerStatuses: ContainerStatusEntry[]
  clusterId: string
  namespace?: string
  podName: string  // Forwarded to ContainerCard for exec
}>()

/** Containers sorted by kind: init → sidecar → regular → ephemeral */
const kindOrder: Record<ContainerKind, number> = { init: 0, sidecar: 1, regular: 2, ephemeral: 3 }
const sortedContainers = computed(() =>
  [...props.containerStatuses].sort((a, b) => (kindOrder[a.kind] ?? 9) - (kindOrder[b.kind] ?? 9)),
)
</script>

<style scoped>
/* .section-card, .section-title, .section-empty — globals.css */

.containers-stack {
  display: grid;
  grid-template-columns: repeat(auto-fill, minmax(320px, 1fr));
  gap: 0.5rem;
}

</style>

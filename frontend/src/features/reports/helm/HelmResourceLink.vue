<!--
  HelmResourceLink — a manifest object as "Kind name", linking to its detail
  page by the resource key Scout resolved (CRD-safe); plain text when the
  cluster does not serve the kind.
-->
<script setup lang="ts">
import { useResourceNavigation } from '@/composables/useResourceNavigation'
import type { HelmResource } from '@/services/adapters/types-helm'

const props = defineProps<{ resource: HelmResource }>()
const { navigateToByKindKey } = useResourceNavigation()

function open() {
  if (!props.resource.resourceType) return
  navigateToByKindKey(props.resource.resourceType, props.resource.name, {
    namespace: props.resource.namespace || undefined,
  })
}
</script>

<template>
  <button
    v-if="resource.resourceType"
    class="text-left hover:underline underline-offset-2"
    :title="resource.source"
    @click="open"
  >
    <span class="text-muted-foreground">{{ resource.kind }}</span> {{ resource.name }}
  </button>
  <span v-else :title="resource.source">
    <span class="text-muted-foreground">{{ resource.kind }}</span> {{ resource.name }}
  </span>
</template>

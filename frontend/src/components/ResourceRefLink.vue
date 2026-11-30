<template>
  <!--
    ResourceRefLink -- Universal clickable resource reference wrapper.
    If link is provided, renders a clickable button that navigates to the target
    resource detail page. Otherwise renders plain slot content.
    Style: mono font, underline dotted on hover (matches vol-detail-btn in VolumesSection).
    Named ResourceRefLink (not ResourceRef) to avoid conflict with existing ResourceRef
    interface types in bottomPanelStore, keyboard/types, and healthTypes.
  -->
  <button
    v-if="link"
    type="button"
    class="resource-ref"
    :title="`Navigate to ${link.kind}/${link.name}`"
    @click="navigateTo(link)"
  >
    <slot />
  </button>
  <span v-else>
    <slot />
  </span>
</template>

<script setup lang="ts">
/**
 * ResourceRefLink -- Universal clickable resource reference wrapper.
 *
 * Wraps any text content and makes it navigable when a ResourceLink is provided.
 * Uses useResourceNavigation composable for consistent navigation behavior.
 * Falls back to plain span when link is null (e.g., unrecognized resource type).
 */
import { useResourceNavigation } from '@/composables/useResourceNavigation'
import type { ResourceLink } from '@/utils/resourceLinkRegistry'

defineProps<{
  /** Target resource link. When null, content renders as plain text. */
  link: ResourceLink | null
}>()

const { navigateTo } = useResourceNavigation()
</script>

<style scoped>
.resource-ref {
  background: none;
  border: none;
  padding: 0;
  cursor: pointer;
  font-family: ui-monospace, monospace;
  font-size: inherit;
  color: inherit;
  text-decoration: underline;
  text-decoration-style: dotted;
  text-underline-offset: 2px;
  text-decoration-color: var(--muted-foreground);
}

.resource-ref:hover {
  color: var(--foreground);
  text-decoration-color: var(--foreground);
}
</style>

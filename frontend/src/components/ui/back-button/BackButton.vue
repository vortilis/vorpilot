<!--
  BackButton — Shared back-navigation button matching the routed-view pattern.

  Visual:
    ← Back [Esc]

  Single source of truth for the "back affordance" UI primitive used by
  routed views (reports, resource detail, settings, yaml editor, etc.).

  Today's consumers:
    - features/reports/components/ReportPageHeader.vue

  Pre-existing duplicates (each carries its own bespoke `<button class="back-btn">`
  + inline scoped `.back-btn` / `.kbd` styles — to be migrated as a follow-up):
    - features/resources/views/TopologyRouteView.vue
    - features/resources/views/YamlView.vue
    - features/resources/views/LogsView.vue
    - features/resources/views/DeployView.vue
    - features/resources/views/FileBrowserView.vue
    - features/resources/views/NamespaceAllResourcesView.vue
    - features/resources/ResourceDetailPage.vue
    - features/settings/SettingsPage.vue

  Behaviour:
    - Click → emits 'click'; caller handles navigation (router.back / fallback).
    - Keyboard: native Tab focus + Enter/Space activate the button.
      Esc / Backspace global-shortcut → router.back() lives at the route-meta
      layer (route.meta.hasBackNav), consumed by useGlobalKeyboard. This
      component is purely visual; it renders the discoverability badge, not
      the handler.

  Why a bespoke <button> (not shadcn <Button>):
    - Visual parity with the 8 existing routed-view buttons. shadcn Button's
      sizes / variants do not match the rectangular bordered "back affordance"
      style. The legacy `.back-btn` is its own component-class.
-->
<script setup lang="ts">
import { ArrowLeft } from 'lucide-vue-next'

defineEmits<{
  click: []
}>()
</script>

<template>
  <button class="back-btn" @click="$emit('click')">
    <ArrowLeft class="size-4" />
    Back
    <kbd class="kbd">Esc</kbd>
  </button>
</template>

<style scoped>
.back-btn {
  display: flex;
  align-items: center;
  gap: 6px;
  padding: 6px 12px;
  font-size: 0.875rem;
  color: var(--muted-foreground);
  background: transparent;
  border: 1px solid var(--border);
  border-radius: 6px;
  cursor: pointer;
  transition: color 0.15s, border-color 0.15s;
}

.back-btn:hover {
  color: var(--foreground);
  border-color: var(--ring);
}

.kbd {
  margin-left: 4px;
  padding: 2px 6px;
  font-size: 0.65rem;
  font-family: monospace;
  background: var(--muted);
  border-radius: 4px;
  opacity: 0.7;
}
</style>

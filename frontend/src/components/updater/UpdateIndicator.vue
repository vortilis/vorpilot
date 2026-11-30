/**
 * UpdateIndicator - persistent update state icon for the sidebar footer.
 *
 * Complements the one-shot toast from useAutoUpdateNotifications: the
 * toast is attention-grabbing (discovery), this indicator is always-on
 * re-entry. Motivation is that NotificationCenter history can't persist
 * action handlers, so a dismissed toast has no way back to the Install
 * flow otherwise.
 *
 * States (mutually exclusive, rendered in priority order):
 *   isReadyToRestart → rotate-ccw icon, clicking calls RestartApp()
 *   isBusy           → spinner (download in progress)
 *   hasUpdate        → download icon, clicking calls updateStore.install()
 *   idle/error       → nothing (component renders null)
 *
 * Wails-only. Parent (SidebarVersionFooter) guards the mount with
 * v-if="isDesktop". The updateStore itself holds no subscriptions
 * until App.vue's Wails-guarded startPeriodicCheck fires, so this
 * component also stays inert in web mode even if rendered.
 *
 * Style matches the existing lock-button pattern in SidebarVersionFooter
 * (text-muted-foreground → text-foreground on hover, size-3.5 icon).
 */
<script setup lang="ts">
import { computed } from 'vue'
import { storeToRefs } from 'pinia'
import { Download, RotateCcw, Loader2 } from 'lucide-vue-next'
import { useUpdateStore } from '@/stores/updateStore'
import { isDesktopMode } from '@/composables/usePlatform'

const updateStore = useUpdateStore()
// All store-backed reactive state goes through storeToRefs. Avoids the
// subtle trap where destructuring a Pinia store property loses
// reactivity; direct property access (`updateStore.hasUpdate`) happens
// to be reactive inside templates and computed() because those are
// tracked, but uniform indirection is the project convention and
// removes one thing reviewers have to reason about.
const { release, isBusy, isReadyToRestart, hasUpdate } = storeToRefs(updateStore)

const targetVersion = computed(() => release.value?.version ?? '')

const tooltip = computed(() => {
  if (isReadyToRestart.value) {
    return targetVersion.value
      ? `Restart to apply v${targetVersion.value}`
      : 'Restart to apply update'
  }
  if (isBusy.value) {
    return 'Update in progress…'
  }
  if (hasUpdate.value) {
    return targetVersion.value
      ? `Update to v${targetVersion.value}`
      : 'Update available'
  }
  return ''
})

async function handleClick() {
  if (isReadyToRestart.value) {
    // Reuse existing RestartApp binding from ScoutBackend — same path
    // usePlatform.ts uses for full-process restart. Lazy-imported so
    // web builds don't force the binding into the module graph.
    if (!isDesktopMode()) return
    const { RestartApp } = await import('@/../wailsjs/go/backend/ScoutBackend')
    await RestartApp()
    return
  }
  if (hasUpdate.value && !isBusy.value) {
    // install() is serialized both here (via isBusy guard) and in the
    // Go backend (atomic.Bool in Binding.Install). Double click is safe.
    void updateStore.install()
  }
}
</script>

<template>
  <button
    v-if="isReadyToRestart || isBusy || hasUpdate"
    class="text-muted-foreground hover:text-foreground transition-colors shrink-0"
    :title="tooltip"
    :disabled="isBusy"
    @click="handleClick"
  >
    <RotateCcw v-if="isReadyToRestart" class="size-3.5" />
    <Loader2 v-else-if="isBusy" class="size-3.5 animate-spin" />
    <Download v-else class="size-3.5" />
  </button>
</template>

<!--
  ReportPageHeader - Shared header for /reports/* routed views.

  Layout (left → right):
    [<BackButton>] [#icon slot] [title]                    [#actions slot]

  The back button uses the shared `<BackButton>` primitive (components/ui/back-button/),
  rendering the established "← Back [Esc]" affordance from the existing routed-view
  pattern (TopologyRouteView, YamlView, etc.). Click → useBackNavigation.goBack() →
  router.back() or fallback when window.history.length <= 1 (direct-URL load).

  Keyboard:
    - Esc / Backspace navigation is handled by the global keyboard layer,
      which checks `route.meta.hasBackNav`. This component does not register
      its own keyboard listeners. See useGlobalKeyboard.ts:99-106, L143-L146.
    - The visible [Esc] badge inside <BackButton> mirrors the global shortcut
      so users can discover it without opening the keyboard-hints modal.

  Slots:
    - #icon    — leading lucide icon (e.g. <Cable />), styled by caller.
    - #actions — right-aligned action buttons (Refresh / Clear / Settings / etc.).

  Optional `subtitle` renders muted after the title (e.g. the current cluster context),
  so a routed report page names which cluster it is showing.
-->
<script setup lang="ts">
import type { RouteLocationRaw } from 'vue-router'
import { BackButton } from '@/components/ui/back-button'
import { useBackNavigation } from '@/composables/useBackNavigation'

interface Props {
  /** Page title shown in the header. */
  title: string
  /** Optional muted context after the title (e.g. the current cluster name). */
  subtitle?: string
  /**
   * Route to navigate to when there is no prior history (direct-URL load).
   * Typically the cluster root: `/c/${encodeURIComponent(clusterId)}`.
   * Lazy-resolved each click — supply an arrow that captures the current
   * cluster id from `route.params` (and percent-encodes it, per the
   * project-wide convention of useGlobalKeyboard.ts and router/index.ts).
   *
   * NOTE: Wrapping in `() => props.fallbackRoute()` inside the component
   * (vs forwarding `props.fallbackRoute` directly to useBackNavigation)
   * re-reads `props.fallbackRoute` on every click. If a parent re-renders
   * with a new arrow reference (e.g. clusterId changed and the parent
   * re-creates the closure), the most recent arrow is used — preventing
   * stale-closure routes.
   */
  fallbackRoute: () => RouteLocationRaw
}

const props = defineProps<Props>()

const { goBack } = useBackNavigation(() => props.fallbackRoute())
</script>

<template>
  <div
    class="flex items-center gap-2 px-4 py-3 border-b border-border bg-background/95 backdrop-blur-xs"
  >
    <BackButton @click="goBack" />

    <slot name="icon" />

    <h1 class="text-lg font-semibold">{{ title }}</h1>
    <span
      v-if="subtitle"
      class="text-sm text-muted-foreground truncate min-w-0"
    >· {{ subtitle }}</span>

    <div class="ml-auto flex items-center gap-1">
      <slot name="actions" />
    </div>
  </div>
</template>
